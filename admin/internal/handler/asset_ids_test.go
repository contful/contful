// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// 本文件是 v1.8.0 T03 的 **handler 层**守卫（不依赖 DB —— admin 模块没有 DB fixture）。
//
// 覆盖四件在 handler 里、且不需要数据库就能钉死的事：
//  1. parseAssetIDs 的 5 条规则（/assets?ids= 的 400 判定全部发生在进 service 之前）；
//  2. List 真的把 ids= 接上了（非法 ids → 400，不会掉进 service）；
//  3. handleAssetError 的 409/404 映射（AC7：409 必须携带 data.blocked[{asset_id,name,used_count}]）；
//  4. Delete / BatchDelete / DeleteFolder 的站点归属校验（F9）+ ?force= 逃生阀。
//
// 跨站/软删的真实删除行为（service 层走 GetByIDsAndSite 的判定）依赖 PostgreSQL，属联调验收；
// service 侧的接线由 internal/service/media_populate_test.go 的源码守卫钉住。

// assetErrorBody 解析 409/404 统一响应体（data 用 map 承接，便于断言 blocked[] 形状）
type assetErrorBody struct {
	Code int                    `json:"code"`
	Msg  string                 `json:"msg"`
	Data map[string]interface{} `json:"data"`
}

// parseAssetIDsCases 纯函数用例表（与 entry_options_test.go 的 parseOptionIDs 用例对齐，
// 唯一刻意的差异：**空串返回 (nil, nil) 而不是报错** —— ?ids= 是「可选过滤」，见 §5.6）
func parseAssetIDsCases() []struct {
	name    string
	raw     string
	want    []uuid.UUID
	wantErr string
} {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idB := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	return []struct {
		name    string
		raw     string
		want    []uuid.UUID
		wantErr string
	}{
		{name: "空串 → 忽略（不报错）", raw: "", want: nil},
		{name: "全空白 → 忽略", raw: "   ", want: nil},
		{name: "只有逗号 → 忽略", raw: ",,,", want: nil},
		{name: "单个 id", raw: idA.String(), want: []uuid.UUID{idA}},
		{name: "多个 id 保持顺序", raw: idB.String() + "," + idA.String(), want: []uuid.UUID{idB, idA}},
		{name: "空段与空白被忽略", raw: " " + idA.String() + " , ," + idB.String() + " ", want: []uuid.UUID{idA, idB}},
		{name: "重复去重", raw: idA.String() + "," + idA.String(), want: []uuid.UUID{idA}},
		{name: "非法 uuid → 报错并指出该项", raw: "not-a-uuid", wantErr: "invalid ids: not-a-uuid"},
		{
			name:    "混合合法与非法 → 报错（不静默丢弃）",
			raw:     idA.String() + ",oops",
			wantErr: "invalid ids: oops",
		},
	}

}

// TestParseAssetIDs parseAssetIDs 的规则表（纯函数，无需 DB / gin.Context）
func TestParseAssetIDs(t *testing.T) {
	for _, c := range parseAssetIDsCases() {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseAssetIDs(c.raw)
			if c.wantErr != "" {
				if err == nil {
					t.Fatalf("应报错 %q，实际 got=%#v, err=nil", c.wantErr, got)
				}
				if err.Error() != c.wantErr {
					t.Errorf("错误文案 = %q, want %q", err.Error(), c.wantErr)
				}
				if got != nil {
					t.Errorf("报错时应返回 nil，实际 %#v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错，实际 %v", err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("got %d 个 id, want %d 个（%#v）", len(got), len(c.want), got)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("got[%d] = %v, want %v", i, got[i], c.want[i])
				}
			}
		})
	}
}

// TestParseAssetIDsLimit 上限 = 100（对称 maxOptionIDs），**去重后**判定，超限报错不截断。
func TestParseAssetIDsLimit(t *testing.T) {
	ids := make([]string, 0, maxAssetIDs+1)
	for i := 0; i < maxAssetIDs+1; i++ {
		ids = append(ids, uuid.New().String())
	}

	// 恰好 100 → 通过
	if got, err := parseAssetIDs(strings.Join(ids[:maxAssetIDs], ",")); err != nil || len(got) != maxAssetIDs {
		t.Fatalf("恰好 %d 个应通过: len=%d, err=%v", maxAssetIDs, len(got), err)
	}

	// 101 → 报错（不静默截断）
	wantErr := fmt.Sprintf("too many ids (max %d, got %d)", maxAssetIDs, maxAssetIDs+1)
	if _, err := parseAssetIDs(strings.Join(ids, ",")); err == nil || err.Error() != wantErr {
		t.Fatalf("超限应报 %q，实际 %v", wantErr, err)
	}

	// 去重先于上限：100 个不同 id 重复 3 次仍只有 100 个 → 通过
	dup := make([]string, 0, maxAssetIDs*3)
	for i := 0; i < 3; i++ {
		dup = append(dup, ids[:maxAssetIDs]...)
	}
	if got, err := parseAssetIDs(strings.Join(dup, ",")); err != nil || len(got) != maxAssetIDs {
		t.Errorf("去重后应只有 %d 个并通过: len=%d, err=%v", maxAssetIDs, len(got), err)
	}
}

// TestMaxAssetIDsValue 与 options?ids= 的上限保持对齐（改这个值必须同步前端 MAX_IDS_PER_REQUEST）。
func TestMaxAssetIDsValue(t *testing.T) {
	if maxAssetIDs != 100 {
		t.Errorf("maxAssetIDs 应为 100，实际 %d", maxAssetIDs)
	}
	if maxAssetIDs != maxOptionIDs {
		t.Errorf("maxAssetIDs(%d) 必须与 maxOptionIDs(%d) 对齐（前端同一分片常量）", maxAssetIDs, maxOptionIDs)
	}
}

// TestForceRequested force 逃生阀的取值规则：只有 "true" / "1" 才生效。
func TestForceRequested(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		{"", false},
		{"?force=true", true},
		{"?force=1", true},
		{"?force=false", false},
		{"?force=0", false},
		{"?force=TRUE", false}, // 大小写敏感，避免歧义
		{"?force=yes", false},
	}

	for _, tc := range cases {
		ctx, _ := newPopulateTestContext(http.MethodDelete, "/assets/"+uuid.New().String()+tc.query)
		if got := forceRequested(ctx); got != tc.want {
			t.Errorf("forceRequested(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

// TestAssetListRejectsInvalidIDs List 在 handler 入口就 400（AC7 的 ids 回查入口守卫）。
//
// 之所以能脱离 DB 测：List 先解析参数、再调 service。这里 h.assetService 故意留 nil ——
// 一旦解析没拦住，后面的 service 调用会 panic → 测试立刻失败（这本身就是断言的一部分）。
// 注意 site 必须先进上下文，否则第一道 getSiteID 会先返回 401。
func TestAssetListRejectsInvalidIDs(t *testing.T) {
	h := &AssetHandler{}

	c, rec := newPopulateTestContext(http.MethodGet, "/assets?ids=not-a-uuid")
	c.Set(middleware.SiteContextKey, uuid.New())

	h.List(c)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body=%s）", rec.Code, rec.Body.String())
	}
	var resp assetErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应体不是统一错误结构: %v（body=%s）", err, rec.Body.String())
	}
	if resp.Msg != "invalid ids: not-a-uuid" {
		t.Errorf("msg = %q, want %q", resp.Msg, "invalid ids: not-a-uuid")
	}
}

// TestAssetListRejectsTooManyIDs 超限同样在入口 400（不静默截断）。
func TestAssetListRejectsTooManyIDs(t *testing.T) {
	h := &AssetHandler{}

	ids := make([]string, 0, maxAssetIDs+1)
	for i := 0; i < maxAssetIDs+1; i++ {
		ids = append(ids, uuid.New().String())
	}

	c, rec := newPopulateTestContext(http.MethodGet, "/assets?ids="+strings.Join(ids, ","))
	c.Set(middleware.SiteContextKey, uuid.New())

	h.List(c)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body=%s）", rec.Code, rec.Body.String())
	}
	var resp assetErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应体不是统一错误结构: %v", err)
	}
	want := fmt.Sprintf("too many ids (max %d, got %d)", maxAssetIDs, maxAssetIDs+1)
	if resp.Msg != want {
		t.Errorf("msg = %q, want %q", resp.Msg, want)
	}
}

// TestHandleAssetErrorMapsInUseTo409WithBlocked AC7 的 409 形态守卫：
// code/msg 齐备，data.blocked[0] 必须带 asset_id + name + used_count（前端弹窗靠它列清单）。
func TestHandleAssetErrorMapsInUseTo409WithBlocked(t *testing.T) {
	h := &AssetHandler{}
	c, rec := newPopulateTestContext(http.MethodDelete, "/assets/x")

	assetID := uuid.New()
	h.handleAssetError(c, &service.AssetInUseError{Blocked: []model.AssetInUseItem{
		{AssetID: assetID, Name: "cover.png", UsedCount: 3},
	}})

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409（body=%s）", rec.Code, rec.Body.String())
	}

	var resp assetErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应体不是统一错误结构: %v（body=%s）", err, rec.Body.String())
	}
	if resp.Code != http.StatusConflict {
		t.Errorf("code = %d, want 409", resp.Code)
	}
	if resp.Msg != "资源正被 3 处内容引用，无法删除" {
		t.Errorf("msg = %q", resp.Msg)
	}

	blocked, ok := resp.Data["blocked"].([]interface{})
	if !ok || len(blocked) != 1 {
		t.Fatalf("data.blocked 应为 1 元素数组，实际 %#v（body=%s）", resp.Data["blocked"], rec.Body.String())
	}
	item, ok := blocked[0].(map[string]interface{})
	if !ok {
		t.Fatalf("blocked[0] 应为对象，实际 %#v", blocked[0])
	}
	if item["asset_id"] != assetID.String() {
		t.Errorf("blocked[0].asset_id = %#v, want %q", item["asset_id"], assetID.String())
	}
	if item["name"] != "cover.png" {
		t.Errorf("blocked[0].name = %#v, want %q", item["name"], "cover.png")
	}
	if item["used_count"] != float64(3) {
		t.Errorf("blocked[0].used_count = %#v, want 3", item["used_count"])
	}
	// 资源形态的 409 不应出现文件夹字段
	if _, has := resp.Data["folder_id"]; has {
		t.Errorf("资源删除的 409 不应带 folder_id: %#v", resp.Data)
	}
}

// TestHandleAssetErrorMapsFolderInUseTo409 文件夹删除被拦：data 给 folder_id + blocked_count
// （文件夹下资源可能很多，不逐个列 blocked[]）。
func TestHandleAssetErrorMapsFolderInUseTo409(t *testing.T) {
	h := &AssetHandler{}
	c, rec := newPopulateTestContext(http.MethodDelete, "/assets/folders/x")

	folderID := uuid.New()
	h.handleAssetError(c, &service.AssetInUseError{FolderID: &folderID, FolderBlockedCount: 7})

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409（body=%s）", rec.Code, rec.Body.String())
	}
	var resp assetErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应体不是统一错误结构: %v", err)
	}
	if resp.Msg != "文件夹内有 7 个资源正被内容引用，无法删除" {
		t.Errorf("msg = %q", resp.Msg)
	}
	if resp.Data["folder_id"] != folderID.String() {
		t.Errorf("data.folder_id = %#v, want %q", resp.Data["folder_id"], folderID.String())
	}
	if resp.Data["blocked_count"] != float64(7) {
		t.Errorf("data.blocked_count = %#v, want 7", resp.Data["blocked_count"])
	}
	if _, has := resp.Data["blocked"]; has {
		t.Errorf("文件夹形态不应带 blocked[]: %#v", resp.Data)
	}
}

// TestHandleAssetErrorMapsNotFoundTo404 跨站 / 不存在一律 404（不泄露存在性，F9）。
func TestHandleAssetErrorMapsNotFoundTo404(t *testing.T) {
	for _, err := range []error{service.ErrAssetNotFound, service.ErrAssetFolderNotFound} {
		h := &AssetHandler{}
		c, rec := newPopulateTestContext(http.MethodDelete, "/assets/x")
		h.handleAssetError(c, err)

		if rec.Code != http.StatusNotFound {
			t.Errorf("err=%v: status = %d, want 404（body=%s）", err, rec.Code, rec.Body.String())
		}
	}
}

// TestHandleAssetErrorFallsBackTo500 未识别错误仍走 500（不得被吞成 404/409）。
func TestHandleAssetErrorFallsBackTo500(t *testing.T) {
	h := &AssetHandler{}
	c, rec := newPopulateTestContext(http.MethodDelete, "/assets/x")
	h.handleAssetError(c, fmt.Errorf("some db failure"))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// TestAssetDeleteHandlersRequireSiteContext F9：Delete / BatchDelete / DeleteFolder
// 都必须先取 siteID —— 上下文没有站点时一律 401（关闭跨站删除面）。
//
// service 留 nil：只要走到 service 就会 panic，所以「拿到 401」本身就证明站点校验在最前面。
func TestAssetDeleteHandlersRequireSiteContext(t *testing.T) {
	cases := []struct {
		name string
		call func(h *AssetHandler, c *gin.Context)
	}{
		{"Delete", func(h *AssetHandler, c *gin.Context) { h.Delete(c) }},
		{"BatchDelete", func(h *AssetHandler, c *gin.Context) { h.BatchDelete(c) }},
		{"DeleteFolder", func(h *AssetHandler, c *gin.Context) { h.DeleteFolder(c) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &AssetHandler{}
			c, rec := newPopulateTestContext(http.MethodDelete, "/assets/"+uuid.New().String())
			// 不设置 SiteContextKey → getSiteID 失败
			tc.call(h, c)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401（缺 X-Site-ID 时必须先拒，F9）", rec.Code)
			}
		})
	}
}

// TestAssetDeleteHandlersRejectInvalidID 带站点但 id 非 UUID → 400（仍不触库）。
func TestAssetDeleteHandlersRejectInvalidID(t *testing.T) {
	cases := []struct {
		name string
		call func(h *AssetHandler, c *gin.Context)
	}{
		{"Delete", func(h *AssetHandler, c *gin.Context) { h.Delete(c) }},
		{"DeleteFolder", func(h *AssetHandler, c *gin.Context) { h.DeleteFolder(c) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &AssetHandler{}
			c, rec := newPopulateTestContext(http.MethodDelete, "/assets/not-a-uuid")
			c.Set(middleware.SiteContextKey, uuid.New())
			c.Params = gin.Params{{Key: "id", Value: "not-a-uuid"}}
			tc.call(h, c)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400（body=%s）", rec.Code, rec.Body.String())
			}
		})
	}
}

// assetHandlerSource 读取 handler/asset.go 源码（接线守卫用）
func assetHandlerSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("asset.go")
	if err != nil {
		t.Fatalf("读取 handler/asset.go 失败: %v", err)
	}
	return string(b)
}

// assetHandlerBody 切出某个 (h *AssetHandler) 方法的源码段。
func assetHandlerBody(src, method string) (string, bool) {
	sig := "func (h *AssetHandler) " + method + "("
	i := strings.Index(src, sig)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest[len(sig):], "\nfunc "); j >= 0 {
		return rest[:len(sig)+j], true
	}
	return rest, true
}

// TestAssetDeleteHandlersWiring 源码级接线守卫（F9）：三个删除入口必须
//   - 取 siteID 并传给 service（否则等于没做站点校验）；
//   - 传 force 逃生阀；
//   - 用统一的 handleAssetError（409/404 映射只有一处实现）。
func TestAssetDeleteHandlersWiring(t *testing.T) {
	src := assetHandlerSource(t)

	for _, method := range []string{"Delete", "BatchDelete", "DeleteFolder"} {
		body, ok := assetHandlerBody(src, method)
		if !ok {
			t.Fatalf("未找到 AssetHandler.%s", method)
		}
		for _, want := range []string{"getSiteID(c)", "forceRequested(c)", "handleAssetError(c, err)"} {
			if !strings.Contains(body, want) {
				t.Errorf("AssetHandler.%s 缺少 %q", method, want)
			}
		}
		// 站点归属校验必须在最前面（先 401，再解析 id / 绑定 body）
		site := strings.Index(body, "getSiteID(c)")
		parse := strings.Index(body, "uuid.Parse(c.Param")
		if parse < 0 {
			parse = strings.Index(body, "ShouldBindJSON")
		}
		if parse >= 0 && site > parse {
			t.Errorf("AssetHandler.%s 必须先取 siteID 再解析入参（site@%d, parse@%d）", method, site, parse)
		}
	}

	// List 必须解析 ids 并填进 filter.IDs（否则 /assets?ids= 静默退化成分页列表）
	listBody, ok := assetHandlerBody(src, "List")
	if !ok {
		t.Fatal("未找到 AssetHandler.List")
	}
	for _, want := range []string{"parseAssetIDs(", "filter.IDs", "pageSizeProvided"} {
		if !strings.Contains(listBody, want) {
			t.Errorf("AssetHandler.List 缺少 %q", want)
		}
	}
	// ids 模式必须放过「未显式传 page_size → 取满整批」这一步：
	// 否则 31 个 id 只回 20 条，后端静默丢数据（前端 ensureAssets 一次最多发 100 个 id）。
	if !strings.Contains(listBody, "pageSize = len(ids)") {
		t.Error("AssetHandler.List 的 ids 模式必须先取满整批（pageSize = len(ids)），否则默认分页会静默丢数据")
	}
}
