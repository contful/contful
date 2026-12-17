// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/contful/contful/openapi/internal/model"
)

// 本文件覆盖 ai/release-arch-v1.9.0.md §6 的 openapi 侧 scope 判定：
//   1. RequireScope 的行为（401 无上下文 / 403 code 40301 / 200 放行 / 写类蕴含 read）
//   2. RequireRead / RequireWrite 作为别名（签名不变、语义按 scope）
//   3. openapi/main.go 的路由表是否真的挂上了正确的 scope 门禁（静态断言）
//
// 第 3 项是重点：判定逻辑对但忘挂门禁（或挂错 scope）是这类改动最容易漏的地方，
// 而且 /configs 、/graphql 在 v1.8.0 里是**没有**门禁的。

// newScopeEngine 构造最小 gin 引擎：
// 可选的 TokenContext 注入（模拟 TokenAuthMiddleware 的 c.Set）+ 门禁 + 200 handler。
// tc == nil 表示「未注入上下文」（未鉴权路径）。
func newScopeEngine(tc *model.TokenContext, method, path string, guards ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if tc != nil {
			c.Set(model.TokenContextKey, tc)
		}
		c.Next()
	})
	handlers := make([]gin.HandlerFunc, 0, len(guards)+1)
	handlers = append(handlers, guards...)
	handlers = append(handlers, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.Handle(method, path, handlers...)
	return r
}

// doRequest 发一个无 body 的请求并返回响应记录
func doRequest(r *gin.Engine, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// errorBody 解析统一错误响应
type errorBody struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// TestRequireScopeGuards 表驱动：各种 token scope 组合 × 所需 scope
func TestRequireScopeGuards(t *testing.T) {
	cases := []struct {
		name       string
		scopes     []string
		required   string
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "read token 访问 read 端点 → 200",
			scopes:     []string{model.ScopeRead},
			required:   model.ScopeRead,
			wantStatus: http.StatusOK,
		},
		{
			name:       "read token 访问 write_draft 端点 → 403 并说明缺哪个 scope",
			scopes:     []string{model.ScopeRead},
			required:   model.ScopeWriteDraft,
			wantStatus: http.StatusForbidden,
			wantMsg:    "token lacks required scope: write_draft",
		},
		{
			name:       "write_draft token 访问 read 端点 → 200（写类蕴含 read）",
			scopes:     []string{model.ScopeWriteDraft},
			required:   model.ScopeRead,
			wantStatus: http.StatusOK,
		},
		{
			name:       "publish token 访问 read 端点 → 200（写类蕴含 read）",
			scopes:     []string{model.ScopePublish},
			required:   model.ScopeRead,
			wantStatus: http.StatusOK,
		},
		{
			name:       "delete token 访问 read 端点 → 200（写类蕴含 read）",
			scopes:     []string{model.ScopeDelete},
			required:   model.ScopeRead,
			wantStatus: http.StatusOK,
		},
		{
			name:       "schema_write token 访问 read 端点 → 200（写类蕴含 read）",
			scopes:     []string{model.ScopeSchemaWrite},
			required:   model.ScopeRead,
			wantStatus: http.StatusOK,
		},
		{
			name:       "write_draft token 访问 publish 端点 → 403",
			scopes:     []string{model.ScopeWriteDraft},
			required:   model.ScopePublish,
			wantStatus: http.StatusForbidden,
			wantMsg:    "token lacks required scope: publish",
		},
		{
			name:       "空 scopes 访问 read 端点 → 403",
			scopes:     nil,
			required:   model.ScopeRead,
			wantStatus: http.StatusForbidden,
			wantMsg:    "token lacks required scope: read",
		},
		{
			name:       "脏值 scope 不放开任何能力",
			scopes:     []string{"super"},
			required:   model.ScopeRead,
			wantStatus: http.StatusForbidden,
			wantMsg:    "token lacks required scope: read",
		},
		{
			name:       "read+write_draft 访问 write_draft 端点 → 200",
			scopes:     []string{model.ScopeRead, model.ScopeWriteDraft},
			required:   model.ScopeWriteDraft,
			wantStatus: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newScopeEngine(&model.TokenContext{
				Name:   "probe",
				Scopes: tc.scopes,
			}, http.MethodGet, "/probe", RequireScope(tc.required))
			w := doRequest(r, http.MethodGet, "/probe")

			if w.Code != tc.wantStatus {
				t.Fatalf("HTTP %d，期望 %d（body=%s）", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				return
			}
			var body errorBody
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("响应不是 JSON: %v（%s）", err, w.Body.String())
			}
			if body.Code != model.CodeInsufficientScope {
				t.Fatalf("错误码 = %d，期望 %d（40301）", body.Code, model.CodeInsufficientScope)
			}
			if body.Msg != tc.wantMsg {
				t.Fatalf("msg = %q，期望 %q", body.Msg, tc.wantMsg)
			}
		})
	}
}

// TestRequireScopeWithoutTokenContext 无 TokenContext（未鉴权）→ 401 code 401
func TestRequireScopeWithoutTokenContext(t *testing.T) {
	r := newScopeEngine(nil, http.MethodGet, "/probe", RequireScope(model.ScopeRead))
	w := doRequest(r, http.MethodGet, "/probe")

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("HTTP %d，期望 401（body=%s）", w.Code, w.Body.String())
	}
	var body errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if body.Code != model.CodeUnauthorized {
		t.Fatalf("错误码 = %d，期望 401", body.Code)
	}
}

// TestRequireReadWriteAreAliases RequireRead/RequireWrite 签名不变、语义改按 scope。
//
// 关键行为差异（相对 v1.8.0 的「按 HTTP 方法判定」）：
//   - RequireRead 不再拒绝 POST：POST /graphql 是读操作，必须放行只读 Token；
//   - RequireWrite 不再接受 GET：判定完全由 scope 决定，与方法无关。
func TestRequireReadWriteAreAliases(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("RequireRead 放行带 read 的 POST（/graphql 场景）", func(t *testing.T) {
		r := newScopeEngine(&model.TokenContext{Scopes: []string{model.ScopeRead}},
			http.MethodPost, "/graphql", RequireRead())
		w := doRequest(r, http.MethodPost, "/graphql")
		if w.Code != http.StatusOK {
			t.Fatalf("HTTP %d，期望 200（只读 Token 的 GraphQL Query 必须放行）body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("RequireRead 拒绝没有 read 的 Token", func(t *testing.T) {
		r := newScopeEngine(&model.TokenContext{Scopes: []string{}},
			http.MethodGet, "/content/x", RequireRead())
		w := doRequest(r, http.MethodGet, "/content/x")
		if w.Code != http.StatusForbidden {
			t.Fatalf("HTTP %d，期望 403（body=%s）", w.Code, w.Body.String())
		}
		var body errorBody
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("响应不是 JSON: %v", err)
		}
		if body.Msg != "token lacks required scope: read" {
			t.Fatalf("msg = %q，期望 %q", body.Msg, "token lacks required scope: read")
		}
	})

	t.Run("RequireWrite 等价于要求 write_draft", func(t *testing.T) {
		readOnly := newScopeEngine(&model.TokenContext{Scopes: []string{model.ScopeRead}},
			http.MethodPost, "/content/x", RequireWrite())

		// 只读 Token → 403（v1.9 行为变化，方向更严，CHANGELOG 需写）
		w := doRequest(readOnly, http.MethodPost, "/content/x")
		if w.Code != http.StatusForbidden {
			t.Fatalf("只读 Token 调用 RequireWrite 路由：HTTP %d，期望 403", w.Code)
		}
		var body errorBody
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("响应不是 JSON: %v", err)
		}
		if body.Msg != "token lacks required scope: write_draft" {
			t.Fatalf("msg = %q，期望 %q", body.Msg, "token lacks required scope: write_draft")
		}

		// 带 write_draft → 200
		writable := newScopeEngine(&model.TokenContext{Scopes: []string{model.ScopeWriteDraft}},
			http.MethodPost, "/content/x", RequireWrite())
		w2 := doRequest(writable, http.MethodPost, "/content/x")
		if w2.Code != http.StatusOK {
			t.Fatalf("write_draft Token 调用 RequireWrite 路由：HTTP %d，期望 200", w2.Code)
		}
	})
}

// TestMiddlewareHasScope 包级 HasScope 与 model.HasScope 同语义（nil 安全）
func TestMiddlewareHasScope(t *testing.T) {
	if HasScope(nil, model.ScopeRead) {
		t.Fatal("nil TokenContext 不应通过任何 scope 判定")
	}
	tc := &model.TokenContext{Scopes: []string{model.ScopeWriteDraft}}
	if !HasScope(tc, model.ScopeRead) {
		t.Fatal("write_draft 应蕴含 read")
	}
	if HasScope(tc, model.ScopePublish) {
		t.Fatal("write_draft 不应蕴含 publish")
	}
}

// mainRouteGuard 期望的门禁：路由 → 所需 scope（空串表示不挂门禁）
type mainRouteGuard struct {
	Method    string
	Path      string
	WantScope string // "" = 该路由不应有 scope 门禁
}

var openapiMainGuards = []mainRouteGuard{
	{Method: "GET", Path: "/content/:slug", WantScope: model.ScopeRead},
	{Method: "GET", Path: "/content/:slug/:id", WantScope: model.ScopeRead},
	{Method: "POST", Path: "/content/:slug", WantScope: model.ScopeWriteDraft},
	{Method: "GET", Path: "/configs", WantScope: model.ScopeRead},
	{Method: "GET", Path: "/configs/:key", WantScope: model.ScopeRead},
	{Method: "POST", Path: "/graphql", WantScope: model.ScopeRead},
	{Method: "GET", Path: "/graphql", WantScope: model.ScopeRead},
	{Method: "GET", Path: "/health", WantScope: ""},
}

// TestOpenAPIMainRouteScopeGuards 静态断言 openapi/main.go 的路由门禁表（arch §6）。
//
// 按括号配平取出每条路由注册语句，再在语句里找 RequireScope(model.ScopeXxx) /
// RequireRead() / RequireWrite() 三种写法（后者是别名）。
func TestOpenAPIMainRouteScopeGuards(t *testing.T) {
	src := readOpenAPIMain(t)
	lines := strings.Split(src, "\n")

	registerRe := regexp.MustCompile(`^\s*(\w+)\.(GET|POST|PUT|DELETE|PATCH)\("([^"]*)"`)
	requireScopeRe := regexp.MustCompile(`RequireScope\(model\.(Scope\w+)\)`)

	got := make(map[string]string) // "METHOD /path" → scope（别名也折算成值）
	for i := 0; i < len(lines); i++ {
		m := registerRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		depth := 0
		var block []string
		end := i
		for j := i; j < len(lines) && j < i+40; j++ {
			block = append(block, lines[j])
			depth += strings.Count(lines[j], "(") - strings.Count(lines[j], ")")
			end = j
			if depth <= 0 {
				break
			}
		}
		joined := strings.Join(block, "\n")

		scope := ""
		switch {
		case requireScopeRe.MatchString(joined):
			scope = scopeLiteralValue(requireScopeRe.FindStringSubmatch(joined)[1])
		case strings.Contains(joined, "RequireRead()"):
			scope = model.ScopeRead
		case strings.Contains(joined, "RequireWrite()"):
			scope = model.ScopeWriteDraft
		}
		got[m[2]+" "+m[3]] = scope
		i = end
	}

	for _, want := range openapiMainGuards {
		key := want.Method + " " + want.Path
		scope, ok := got[key]
		if !ok {
			t.Errorf("openapi/main.go 里找不到路由 %s（路由被删或改名）", key)
			continue
		}
		if scope != want.WantScope {
			t.Errorf("路由 %s 的 scope 门禁 = %q，期望 %q", key, scope, want.WantScope)
		}
	}

	// 反向断言：main.go 里的每条路由都必须在上表登记过。
	// 只做正向校验会漏掉最危险的那种改动 —— 「新增路由忘记挂 scope 门禁」
	// （新路由不在 openapiMainGuards 里 → 正向循环压根不看它 → 假绿）。
	known := make(map[string]bool, len(openapiMainGuards))
	for _, want := range openapiMainGuards {
		known[want.Method+" "+want.Path] = true
	}
	for key, scope := range got {
		if known[key] {
			continue
		}
		t.Errorf("openapi/main.go 出现未登记门禁评审的路由 %s（实际 scope=%q）——请在 openapiMainGuards 里登记", key, scope)
	}
}

// scopeLiteralValue 把常量名（ScopeRead）折算成它的字符串值
func scopeLiteralValue(constName string) string {
	switch constName {
	case "ScopeRead":
		return model.ScopeRead
	case "ScopeWriteDraft":
		return model.ScopeWriteDraft
	case "ScopePublish":
		return model.ScopePublish
	case "ScopeDelete":
		return model.ScopeDelete
	case "ScopeSchemaWrite":
		return model.ScopeSchemaWrite
	default:
		return ""
	}
}

// readOpenAPIMain 读取 openapi/main.go（本包位于 openapi/internal/middleware）
func readOpenAPIMain(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", "main.go")
	data, err := os.ReadFile(path)
	if err != nil {
		abs, _ := filepath.Abs(path)
		t.Fatalf("读取 openapi/main.go 失败（%s）: %v", abs, err)
	}
	return string(data)
}
