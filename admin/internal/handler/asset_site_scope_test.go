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

	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/service"
)

// 本文件是 v1.9.2 A3（GET / PUT /assets/:id 无站点归属校验）的 handler 层守卫（不连 DB）。
//
// 覆盖三件不需要数据库就能钉死的事：
//
//	① 缺 X-Site-ID → 401（与 Delete 系列一致，绝不放行到 service）；
//	② Update 的错误必须走 handleAssetError —— service 现在会返回 ErrAssetNotFound，
//	   v1.9.1 的 Update 把它当 500（`c.JSON(500, ...)`）；
//	③ Get / Update 的源码里 getSiteID(c) 与 handleAssetError 必须在位。
//
// 跨站 / 软删的真实判定（service 走 GetByIDsAndSite）依赖 PostgreSQL，属联调验收；
// service 侧的接线由 internal/service/asset_site_scope_test.go 守卫。

// assetSiteScopeSource 读取同包 handler/asset.go 的源码
func assetSiteScopeSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("asset.go")
	if err != nil {
		t.Fatalf("读取 handler/asset.go 失败: %v", err)
	}
	return string(b)
}

// assetSiteScopeBody 切出某个 (h *AssetHandler) 方法的源码段（到下一个顶层 func 声明为止）
func assetSiteScopeBody(src, method string) (string, bool) {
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

// TestAssetGetRequiresSiteHeader GET /assets/:id 缺 X-Site-ID → 401。
//
// 之所以能脱离 DB 测：h.assetService 故意留 nil —— 一旦 401 没拦住，后面的 service
// 调用会 panic → 测试立刻失败（这本身就是断言的一部分）。
func TestAssetGetRequiresSiteHeader(t *testing.T) {
	h := &AssetHandler{}

	c, rec := newPopulateTestContext(http.MethodGet, "/assets/"+uuid.New().String())
	h.Get(c)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401（body=%s）", rec.Code, rec.Body.String())
	}
}

// TestAssetUpdateRequiresSiteHeader PUT /assets/:id 缺 X-Site-ID → 401（且在校验 body 之前）。
func TestAssetUpdateRequiresSiteHeader(t *testing.T) {
	h := &AssetHandler{}

	c, rec := newPopulateTestContext(http.MethodPut, "/assets/"+uuid.New().String())
	h.Update(c)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401（body=%s）", rec.Code, rec.Body.String())
	}
}

// TestAssetGetRejectsInvalidIDWithSite 站点在上下文里时，非法 id 仍是 400（401 之后的下一条规则）。
func TestAssetGetRejectsInvalidIDWithSite(t *testing.T) {
	h := &AssetHandler{}

	for _, path := range []string{"/assets/not-a-uuid", "/assets/" + uuid.New().String()} {
		c, rec := newPopulateTestContext(http.MethodGet, path)
		c.Set(middleware.SiteContextKey, uuid.New())

		h.Get(c)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400（body=%s）", path, rec.Code, rec.Body.String())
		}
	}
}

// TestHandleAssetErrorMapsAssetNotFoundTo404 跨站 / 不存在 / 已软删 → 404 且同一响应。
//
// Get / Update 现在都走这里（v1.9.1 的 Update 把它当 500）。
func TestHandleAssetErrorMapsAssetNotFoundTo404(t *testing.T) {
	h := &AssetHandler{}

	cases := []struct {
		name string
		err  error
		want string // 期望的 msg（跨站与不存在必须同一文案，不泄露存在性）
	}{
		{"asset 不存在/跨站/软删", service.ErrAssetNotFound, service.ErrAssetNotFound.Error()},
		{"folder 不存在/跨站/软删", service.ErrAssetFolderNotFound, service.ErrAssetFolderNotFound.Error()},
		{
			// handler 用 errors.Is 判定，包了一层也要认得出（service 可能 fmt.Errorf("%w") 包装）
			// msg 是包装后的完整文案（handleAssetError 用 err.Error()）
			"wrapped ErrAssetNotFound",
			fmt.Errorf("update asset: %w", service.ErrAssetNotFound),
			"update asset: asset not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newPopulateTestContext(http.MethodGet, "/assets/"+uuid.New().String())

			h.handleAssetError(c, tc.err)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404（body=%s）", rec.Code, rec.Body.String())
			}

			var resp assetErrorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("响应体不是统一错误结构: %v（body=%s）", err, rec.Body.String())
			}
			if resp.Code != http.StatusNotFound {
				t.Errorf("body.code = %d, want 404", resp.Code)
			}
			if resp.Msg != tc.want {
				t.Errorf("msg = %q, want %q", resp.Msg, tc.want)
			}
		})
	}
}

// TestAssetGetAndUpdateWireSiteAndErrorMapping Get / Update 的接线（源码守卫）。
//
// 三条都只能钉在源码层：401 之后就要进 service（要 DB）。
func TestAssetGetAndUpdateWireSiteAndErrorMapping(t *testing.T) {
	src := assetSiteScopeSource(t)

	for _, method := range []string{"Get", "Update"} {
		t.Run(method, func(t *testing.T) {
			body, ok := assetSiteScopeBody(src, method)
			if !ok {
				t.Fatalf("未找到 AssetHandler.%s", method)
			}

			if !strings.Contains(body, "getSiteID(c)") {
				t.Errorf("AssetHandler.%s 必须先取站点（A3：F9 同源，缺站点直接 401）", method)
			}
			if !strings.Contains(body, "handleAssetError(c, err)") {
				t.Errorf("AssetHandler.%s 的错误必须走 handleAssetError（404/409/500 正确映射）", method)
			}
			if strings.Contains(body, "http.StatusInternalServerError") {
				t.Errorf("AssetHandler.%s 不许再自己写 500 —— 会吞掉 ErrAssetNotFound（v1.9.1 的 Update 就是这样）", method)
			}

			// 顺序：先取站点，再解析 id / body
			site := strings.Index(body, "getSiteID(c)")
			parse := strings.Index(body, "uuid.Parse(c.Param(\"id\"))")
			if parse >= 0 && site > parse {
				t.Errorf("AssetHandler.%s 的 getSiteID 必须早于 uuid.Parse（先鉴站点再解析参数）", method)
			}

			// service 调用必须带 siteID
			if !strings.Contains(body, "h.assetService."+method+"(c.Request.Context(), siteID, id") {
				t.Errorf("AssetHandler.%s 必须把 siteID 传给 service", method)
			}
		})
	}
}

// TestAssetGetNoLongerHardCodes404 交叉验证：Get 不再无条件 404（否则 handleAssetError 是摆设）。
func TestAssetGetNoLongerHardCodes404(t *testing.T) {
	src := assetSiteScopeSource(t)
	body, ok := assetSiteScopeBody(src, "Get")
	if !ok {
		t.Fatal("未找到 AssetHandler.Get")
	}
	if strings.Contains(body, `"资源不存在"`) {
		t.Error("AssetHandler.Get 仍硬编码 404 —— 必须走 handleAssetError，与 Delete 系列同一响应")
	}
}
