// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// 本文件是 T03 的 handler 层接线守卫（不依赖 DB —— admin 模块没有 DB fixture）。
//
// 覆盖三件在 handler 里、且**不需要数据库**就能钉死的事：
//  1. ?populate= 的三类超限/非法参数在 handler 入口就 400（AC9），且不会掉进 service（无 DB 也能测）；
//  2. handleError 对 ErrPopulateTooManyRefs 的 400 映射（文案含 "max 200"，AC9 可断言）；
//  3. `_resolved` 的 omitempty 契约（AC1）：不带 populate 时该键**必须不出现**。
//
// parsePopulate 的规则表与错误文案已由 T01 的 populate_param_test.go 覆盖（含 25 个子用例），
// 摘要组装顺序/去重由 T02 的 service/relation_ref_shapes_test.go 覆盖 —— 本文件**不重复**这两块，
// 也**不重新声明** TestParsePopulate（同包重名会编译失败）。
//
// 跨站隔离 / status 过滤 / SQL 条数 / options 路由（N9）与 /references 的 200 语义
// 都依赖真实 PostgreSQL，属联调验收（V列表），不在本文件。

// newPopulateTestContext 构造带 query / path 参数的 gin 上下文（不启服务）
func newPopulateTestContext(method, target string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, target, nil)
	return c, rec
}

// errorResponseOf 解析 middleware 的统一错误响应体
type errorResponseOf struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// TestListRejectsInvalidPopulate 非法 populate 参数在 handler 入口直接 400（AC9）。
//
// 之所以能脱离 DB 测：List 先解析参数、再调 service.List。这里 h.entryService 故意留 nil，
// 一旦解析没有拦住，后面的 service 调用会 panic → 测试立刻失败（这本身就是断言的一部分）。
func TestListRejectsInvalidPopulate(t *testing.T) {
	cases := []struct {
		name     string
		populate string
		wantMsg  string // 精确文案（与 openapi 侧同一份契约）
	}{
		{
			name:     "深度 2 → 400 指出 max depth 1",
			populate: "author.avatar",
			wantMsg:  "nested populate is not supported (max depth 1): author.avatar",
		},
		{
			name:     "6 个字段 → 400 指出 max 5",
			populate: "a,b,c,d,e,f",
			wantMsg:  "too many populate fields (max 5, got 6)",
		},
		{
			name:     "非法字段名（白名单外）→ 400",
			populate: "author;drop",
			wantMsg:  "invalid populate field name: author;drop",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewEntryHandler(nil, nil, nil, nil, nil)
			// 必须转义：populate 里可能含 ";" 等字符，裸拼进 URL 会让 net/url 直接判查询串非法、
			// c.Query("populate") 返回空串，用例就测不到解析失败了。
			target := "/content/entries?populate=" + url.QueryEscape(tc.populate)
			c, rec := newPopulateTestContext(http.MethodGet, target)

			h.List(c)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400（body=%s）", rec.Code, rec.Body.String())
			}
			var resp errorResponseOf
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("响应体不是统一错误结构: %v（body=%s）", err, rec.Body.String())
			}
			if resp.Msg != tc.wantMsg {
				t.Errorf("msg 不符:\n want=%q\n  got=%q", tc.wantMsg, resp.Msg)
			}
		})
	}
}

// TestGetUsesSamePopulateRules Get 与 List 共用同一个 parsePopulate（没有第二套规则）。
//
// 之所以不能像 List 那样"脱离 DB 直接打 Get"：Get 的第一件事就是 GetByID（要 DB），
// 非法 populate 的 400 发生在它之后。因此这里只钉住"两边同一规则"这一点，
// 真正的「GET /content/entries/:id?populate=author.avatar → 400 含 depth 1」由联调（AC9）覆盖。
func TestGetUsesSamePopulateRules(t *testing.T) {
	for _, raw := range []string{"author.avatar", "a,b,c,d,e,f", "author;drop"} {
		if _, err := parsePopulate(raw); err == nil {
			t.Errorf("parsePopulate(%q) 应报错 —— Get 与 List 共用这条规则", raw)
		}
	}
}

// TestHandleErrorMapsPopulateTooManyRefsTo400 ErrPopulateTooManyRefs → 400，文案含 "max 200"（AC9）。
//
// service.PopulateRelations 用 fmt.Errorf("%w: max %d, got %d", …) 包装哨兵，
// 因此这里必须验证 errors.Is 能穿透包装 —— 这是 handler 映射 400 的唯一依据。
func TestHandleErrorMapsPopulateTooManyRefsTo400(t *testing.T) {
	h := NewEntryHandler(nil, nil, nil, nil, nil)
	c, rec := newPopulateTestContext(http.MethodGet, "/content/entries?populate=author")

	// 与 service.PopulateRelations 的包装方式完全一致
	err := fmt.Errorf("%w: max 200, got 201", service.ErrPopulateTooManyRefs)

	h.handleError(c, err)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body=%s）", rec.Code, rec.Body.String())
	}
	var resp errorResponseOf
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应体不是统一错误结构: %v", err)
	}
	if !strings.Contains(resp.Msg, "max 200") {
		t.Errorf("msg 应指出 max 200，实际 %q", resp.Msg)
	}
	if !strings.Contains(resp.Msg, "too many refs to resolve") {
		t.Errorf("msg 应保留哨兵文案，实际 %q", resp.Msg)
	}
}

// TestGetReferencesRejectsInvalidID /references 的 :id 非 UUID → 400（在 service 之前拦下，无需 DB）。
func TestGetReferencesRejectsInvalidID(t *testing.T) {
	h := NewEntryHandler(nil, nil, nil, nil, nil)
	c, rec := newPopulateTestContext(http.MethodGet, "/content/entries/not-a-uuid/references")
	c.Params = gin.Params{{Key: "id", Value: "not-a-uuid"}}

	h.GetReferences(c)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body=%s）", rec.Code, rec.Body.String())
	}
	var resp errorResponseOf
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应体不是统一错误结构: %v", err)
	}
	if resp.Msg != "invalid entry id" {
		t.Errorf("msg = %q, want %q", resp.Msg, "invalid entry id")
	}
}

// TestInvalidateOpenAPICacheNilServiceIsNoop cacheService 未注入时静默跳过（不得 panic）。
//
// 这条保证单测环境与「未启用 Redis 的部署」不会因为 R5 的失效逻辑崩掉业务请求。
func TestInvalidateOpenAPICacheNilServiceIsNoop(t *testing.T) {
	h := NewEntryHandler(nil, nil, nil, nil, nil)
	c, _ := newPopulateTestContext(http.MethodPost, "/content/entries")
	h.invalidateOpenAPICache(c.Request.Context(), uuid.New())
}

// TestResolvedOmitEmptyKeepsAC1ResponseShape AC1 的 JSON 形状守卫：
// 不带 populate 时响应里**不得**出现 `_resolved` 键（omitempty），带了才出现。
//
// 这是「不传 populate 与 v1.6.11 逐字节一致」在序列化层的最后一道闸：
// 一旦有人给 Resolved 赋空 map（而非留 nil），AC1 立刻破。
func TestResolvedOmitEmptyKeepsAC1ResponseShape(t *testing.T) {
	// ① 不传 populate：Resolved 保持 nil
	plain := model.EntryResponseWithType{}
	raw, err := json.Marshal(plain)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "_resolved") {
		t.Errorf("不带 populate 时不应出现 _resolved 键，实际 %s", raw)
	}

	// ② 带 populate 但解析不到任何引用：Resolved 仍为 nil（不写空 map）→ 键同样不出现
	unresolved := model.EntryResponseWithType{}
	unresolved.Resolved = nil
	raw, err = json.Marshal(unresolved)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "_resolved") {
		t.Errorf("解析不到引用时不应出现 _resolved 键，实际 %s", raw)
	}

	// ③ 带 populate 且解析到引用：键出现，元素是 EntryOptionItem 摘要（不是完整 EntryResponse）
	item := model.EntryOptionItem{
		ID:         uuid.New(),
		SchemaID:   uuid.New(),
		SchemaName: "作者",
		Title:      "张三",
		UpdatedAt:  "2026-12-17T00:00:00Z",
	}
	withRefs := model.EntryResponseWithType{}
	withRefs.Resolved = map[string]interface{}{"author": []model.EntryOptionItem{item}}
	raw, err = json.Marshal(withRefs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"_resolved"`) {
		t.Errorf("带 populate 时应出现 _resolved 键，实际 %s", raw)
	}
	if !strings.Contains(string(raw), `"schema_name":"作者"`) {
		t.Errorf("_resolved 元素应是 EntryOptionItem 摘要（含 schema_name），实际 %s", raw)
	}
	// 摘要化（Q4/U5）：不得再带完整 EntryResponse 的 values / version_history
	if strings.Contains(string(raw), `"version_history"`) || strings.Contains(string(raw), `"values"`) {
		t.Errorf("_resolved 元素不应含完整 EntryResponse 字段（values/version_history），实际 %s", raw)
	}
}

// ============ N9：options 路由不被 :id 捕获（路由注册守卫） ============
//
// 上面几条守卫覆盖了 handler 内的行为；但 N9 的根因在 **路由装配**（main.go），
// 表现为「GET /content/entries/options 落到 /content/entries/:id → uuid.Parse("options")
// 失败 → 恒 400 invalid entry id」，前后端都静默吞掉了（前端 ensureRelationLabels catch）。
// 因此这里补两道守卫：一道行为（gin 引擎），一道源码（main.go 注册顺序）。

// entryRoutesEngine 按 admin/main.go 的注册顺序装配条目相关路由（静态路径在 :id 之前）。
//
// main.go 属于 main 包，无法被 handler 包 import，故这里镜像其顺序；
// main.go 本身是否注册到位由 TestMainGoEntryRoutesRegistered 的源码断言守住。
func entryRoutesEngine(h *EntryHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1")
	// ↓ 顺序必须与 main.go 一致：静态路径 options 在前，:id 在后
	g.GET("/content/entries/options", h.GetOptions)
	g.GET("/content/entries/:id", h.Get)
	g.GET("/content/entries/:id/references", h.GetReferences)
	return r
}

// getAndDecode 发一个 GET 请求并解析出统一响应体
func getAndDecode(t *testing.T, r *gin.Engine, target string) (int, errorResponseOf) {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))

	var resp errorResponseOf
	if body := rec.Body.Bytes(); len(body) > 0 {
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatalf("GET %s 响应不是 JSON: %v（body=%s）", target, err, body)
		}
	}
	return rec.Code, resp
}

// TestEntryOptionsRouteNotShadowedByIDParam 锁定 N9：/content/entries/options 必须落到 GetOptions。
//
// 判据：缺 schema_id 时 GetOptions 报 "schema_id is required"；若被 :id 捕获则是
// "invalid entry id"。两者都在参数校验阶段返回，因此 h 可以只带 nil service（不触库）。
func TestEntryOptionsRouteNotShadowedByIDParam(t *testing.T) {
	r := entryRoutesEngine(&EntryHandler{})

	t.Run("options 命中 GetOptions", func(t *testing.T) {
		code, resp := getAndDecode(t, r, "/api/v1/content/entries/options")
		if code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400（msg=%q）", code, resp.Msg)
		}
		if resp.Msg == "invalid entry id" {
			t.Fatalf("N9 回归：options 被 /:id 捕获了（msg=%q）", resp.Msg)
		}
		if resp.Msg != "schema_id is required" {
			t.Errorf("msg = %q, want %q（请求没有落到 GetOptions）", resp.Msg, "schema_id is required")
		}
	})

	t.Run("options?ids= 进入回查模式", func(t *testing.T) {
		code, resp := getAndDecode(t, r, "/api/v1/content/entries/options?ids=")
		if code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", code)
		}
		if resp.Msg != "ids is empty" {
			t.Errorf("msg = %q, want %q", resp.Msg, "ids is empty")
		}
	})

	t.Run("options?ids=<非法> 由 parseOptionIDs 报错", func(t *testing.T) {
		code, resp := getAndDecode(t, r, "/api/v1/content/entries/options?ids=not-a-uuid")
		if code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", code)
		}
		if resp.Msg != "invalid ids: not-a-uuid" {
			t.Errorf("msg = %q, want %q", resp.Msg, "invalid ids: not-a-uuid")
		}
	})
}

// TestEntryIDRouteStillWorks 静态路径不能把 :id 挤掉（反过来也要成立）。
func TestEntryIDRouteStillWorks(t *testing.T) {
	r := entryRoutesEngine(&EntryHandler{})

	code, resp := getAndDecode(t, r, "/api/v1/content/entries/not-a-uuid")
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", code)
	}
	if resp.Msg != "invalid entry id" {
		t.Errorf("msg = %q, want %q（:id 路由必须仍然可达）", resp.Msg, "invalid entry id")
	}
}

// TestEntryReferencesRouteReachable /references 路由必须已注册（否则是 404 而不是 400）。
func TestEntryReferencesRouteReachable(t *testing.T) {
	r := entryRoutesEngine(&EntryHandler{})

	code, resp := getAndDecode(t, r, "/api/v1/content/entries/not-a-uuid/references")
	if code == http.StatusNotFound {
		t.Fatalf("/content/entries/:id/references 路由未注册（404）")
	}
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", code)
	}
	if resp.Msg != "invalid entry id" {
		t.Errorf("msg = %q, want %q", resp.Msg, "invalid entry id")
	}
}

// handlerEntrySource 读取 handler/entry.go 源码
func handlerEntrySource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("entry.go")
	if err != nil {
		t.Fatalf("读取 handler/entry.go 失败: %v", err)
	}
	return string(b)
}

// handlerMethodBody 切出某个 (h *EntryHandler) 方法的源码段（到下一个顶层 func 声明为止）。
// 这些方法体内没有嵌套顶层函数，朴素切分足够（Go 源码由 gofmt 保证 "\nfunc " 只出现在顶层）。
func handlerMethodBody(src, method string) (string, bool) {
	sig := "func (h *EntryHandler) " + method + "("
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

// TestMainGoEntryRoutesRegistered 源码级守卫（与 openapi 的 table_prefix_test.go 同款约定）：
// main.go 必须自己注册 options / references 路由，且 options 在 :id 之前，
// 并且 NewEntryHandler 拿到了 cacheService（R5 的注入点）。
//
// 为什么用源码断言：路由漏注册只在联调暴露（R-14），编译期不报错；
// 而 "options 注册在 :id 之后" 会让 gin 把 "options" 当成 :id —— 这正是 N9 的正因。
func TestMainGoEntryRoutesRegistered(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "main.go"))
	if err != nil {
		t.Fatalf("读取 admin/main.go 失败: %v", err)
	}
	src := string(b)

	const (
		// v1.9 E2：内容域 41 条路由整块搬到 dualAuth 组（arch §5.1 结构性默认拒绝），
		// 因此这里不再绑定路由组变量名 —— 本用例要守的是"这三条路由确实注册在
		// main.go 里"且"options 在 :id 之前"（N9），与组名无关。
		optionsRoute    = `GET("/content/entries/options"`
		idRoute         = `GET("/content/entries/:id",`
		referencesRoute = `GET("/content/entries/:id/references"`
		handlerCtor     = `handler.NewEntryHandler(entryService, configService, rbacService, auditService, cacheService)`
	)
	for _, want := range []string{optionsRoute, idRoute, referencesRoute, handlerCtor} {
		if !strings.Contains(src, want) {
			t.Errorf("admin/main.go 缺少 %q", want)
		}
	}

	optIdx := strings.Index(src, optionsRoute)
	idIdx := strings.Index(src, idRoute)
	if optIdx < 0 || idIdx < 0 {
		t.Fatal("路由片段未找到，无法比较注册顺序")
	}
	if optIdx > idIdx {
		t.Errorf("N9：/content/entries/options 必须注册在 /content/entries/:id 之前（options@%d, :id@%d）", optIdx, idIdx)
	}
}

// TestPopulateWithValuesOnlySetInList R-15：filter.WithValues 只能由 List 在带 populate 时置位。
//
// 既是 R9 的修复点（不带 schema_id 的 ListBySite 必须先预载 Values 才能拿到 refs），
// 也是 AC3 的回归基线（不传 populate 时 WithValues 必须为 false，SQL 数不变）。
func TestPopulateWithValuesOnlySetInList(t *testing.T) {
	src := handlerEntrySource(t)

	if got := strings.Count(src, "filter.WithValues"); got != 1 {
		t.Errorf("filter.WithValues 在 handler/entry.go 出现 %d 次，期望恰好 1 次（唯一设置点在 List，R-15）", got)
	}

	body, ok := handlerMethodBody(src, "List")
	if !ok {
		t.Fatal("未找到 EntryHandler.List")
	}
	if !strings.Contains(body, "filter.WithValues") {
		t.Error("EntryHandler.List 内未设置 filter.WithValues（R9 修复缺失）")
	}
	if !strings.Contains(body, "PopulateRelations") {
		t.Error("EntryHandler.List 内未调用 PopulateRelations（列表 populate 未接线）")
	}
	if !strings.Contains(body, "Resolved") {
		t.Error("EntryHandler.List 内未把解析结果写回 items[i].Resolved（AC2）")
	}

	// Get 也必须走 PopulateRelations（单条 populate）
	getBody, ok := handlerMethodBody(src, "Get")
	if !ok {
		t.Fatal("未找到 EntryHandler.Get")
	}
	if !strings.Contains(getBody, "parsePopulate") {
		t.Error("EntryHandler.Get 必须使用 parsePopulate（与 List 同一套规则，不得内联 strings.Split）")
	}
	if !strings.Contains(getBody, "PopulateRelations") {
		t.Error("EntryHandler.Get 内未调用 PopulateRelations")
	}
}

// TestR5InvalidateCallSites 锁定 R5 的 7 个清缓存调用点与"不调"约定（架构文档 §7 表）。
func TestR5InvalidateCallSites(t *testing.T) {
	src := handlerEntrySource(t)

	mustInvalidate := []string{
		"Update",         // 跨 published 边界时（条件下面单独断言）
		"Delete",         // 总是（拿不到原状态）
		"Publish",        // 总是
		"Unpublish",      // 总是
		"BatchDelete",    // SuccessCount > 0
		"BatchPublish",   // SuccessCount > 0
		"BatchUnpublish", // SuccessCount > 0
	}
	for _, method := range mustInvalidate {
		body, ok := handlerMethodBody(src, method)
		if !ok {
			t.Errorf("未找到 EntryHandler.%s", method)
			continue
		}
		if !strings.Contains(body, "invalidateOpenAPICache(") {
			t.Errorf("EntryHandler.%s 缺少 invalidateOpenAPICache 调用（R5）", method)
		}
	}

	mustNotInvalidate := []string{
		"Create",      // 新建条目必为 draft，不在投递面
		"SetSchedule", // 只写排期字段
		"ClearSchedule",
		"Get",
		"List",
		"GetOptions",
		"GetVersions",
		"GetReferences",
	}
	for _, method := range mustNotInvalidate {
		body, ok := handlerMethodBody(src, method)
		if !ok {
			t.Errorf("未找到 EntryHandler.%s", method)
			continue
		}
		if strings.Contains(body, "invalidateOpenAPICache(") {
			t.Errorf("EntryHandler.%s 不应清 OpenAPI 缓存（§7 表：该路径不改变投递面）", method)
		}
	}

	// Update：只有跨 published 边界才清（只改 draft 不打 SCAN）
	updateBody, ok := handlerMethodBody(src, "Update")
	if !ok {
		t.Fatal("未找到 EntryHandler.Update")
	}
	for _, cond := range []string{"transition.From == model.EntryStatusPublished", "transition.To == model.EntryStatusPublished"} {
		if !strings.Contains(updateBody, cond) {
			t.Errorf("Update 的清缓存条件必须包含 %q（只改 draft 不清）", cond)
		}
	}

	// 批量：全失败不必清
	for _, method := range []string{"BatchDelete", "BatchPublish", "BatchUnpublish"} {
		body, _ := handlerMethodBody(src, method)
		if !strings.Contains(body, "SuccessCount > 0") {
			t.Errorf("EntryHandler.%s 的清缓存条件必须包含 SuccessCount > 0", method)
		}
	}

	// 清缓存必须在响应写出之后（不得因清缓存失败改变响应）—— 检查在本方法内的出现顺序
	mustBeAfterResponse := map[string]string{
		"Update":    "middleware.OK(c, entry.ToResponse())",
		"Publish":   "middleware.OK(c, entry.ToResponse())",
		"Unpublish": "middleware.OK(c, entry.ToResponse())",
		"Delete":    "c.Status(http.StatusNoContent)",
	}
	for method, anchor := range mustBeAfterResponse {
		body, _ := handlerMethodBody(src, method)
		a := strings.Index(body, anchor)
		b := strings.Index(body, "invalidateOpenAPICache(")
		if a < 0 || b < 0 {
			t.Errorf("EntryHandler.%s 找不到锚点（anchor=%q, invalidate@%d）", method, anchor, b)
			continue
		}
		if b < a {
			t.Errorf("EntryHandler.%s 必须在响应写出之后再清缓存（invalidate@%d < anchor@%d）", method, b, a)
		}
	}
}
