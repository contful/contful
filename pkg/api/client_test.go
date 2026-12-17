// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// ============================================================================
// 测试脚手架
// ============================================================================

// recordedRequest 服务端收到的一次请求（用于断言请求形态）。
type recordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

// testServer httptest 服务端 + 请求记录器。**不依赖真 DB / 真 admin**。
type testServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

// newTestServer 起一个假服务端；handler 为空时统一返回 200 空信封。
func newTestServer(t *testing.T, handler http.HandlerFunc) *testServer {
	t.Helper()
	ts := &testServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts.mu.Lock()
		ts.requests = append(ts.requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.Query(),
			Header: r.Header.Clone(),
			Body:   body,
		})
		ts.mu.Unlock()

		// 把 body 放回去，供具体 handler 读取（如 multipart 解析）
		r.Body = io.NopCloser(bytes.NewReader(body))
		if handler == nil {
			writeRawJSON(w, http.StatusOK, `{"code":200,"msg":"success","data":null}`)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

// count 已收到的请求数。
func (ts *testServer) count() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.requests)
}

// last 最近一次请求（无请求则 fail）。
func (ts *testServer) last(t *testing.T) recordedRequest {
	t.Helper()
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if len(ts.requests) == 0 {
		t.Fatal("服务端未收到任何请求")
	}
	return ts.requests[len(ts.requests)-1]
}

// writeRawJSON 写一个原始 JSON 响应。
func writeRawJSON(w http.ResponseWriter, status int, payload string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, payload)
}

// okData 写一个成功信封：{"code":200,"msg":"success","data":<data>}。
func okData(w http.ResponseWriter, data string) {
	writeRawJSON(w, http.StatusOK, `{"code":200,"msg":"success","data":`+data+`}`)
}

// newClientFor 构造指向假服务端的客户端（默认 Token 通道 + 站点）。
func newClientFor(ts *testServer, mutate func(*Options)) *Client {
	opts := Options{BaseURL: ts.URL, Token: "ctf_test_token", SiteID: "0f0e0d0c-0000-4000-8000-00000000aaaa"}
	if mutate != nil {
		mutate(&opts)
	}
	return New(opts)
}

// ============================================================================
// 1. baseURL 推导（arch §12.2：/admin/api/v1 + /api/v1）
// ============================================================================

func TestDeriveBaseURLs(t *testing.T) {
	cases := []struct {
		name        string
		in          string
		wantAdmin   string
		wantOpenAPI string
		wantErr     bool
	}{
		{"裸域名", "https://cms.example.com", "https://cms.example.com/admin/api/v1", "https://cms.example.com/api/v1", false},
		{"带尾斜杠", "https://cms.example.com/", "https://cms.example.com/admin/api/v1", "https://cms.example.com/api/v1", false},
		{"带端口", "http://localhost:8080", "http://localhost:8080/admin/api/v1", "http://localhost:8080/api/v1", false},
		{"带 /admin", "https://cms.example.com/admin", "https://cms.example.com/admin/api/v1", "https://cms.example.com/api/v1", false},
		{"已是 admin api", "https://cms.example.com/admin/api/v1", "https://cms.example.com/admin/api/v1", "https://cms.example.com/api/v1", false},
		{"已是 openapi", "https://cms.example.com/api/v1", "https://cms.example.com/admin/api/v1", "https://cms.example.com/api/v1", false},
		{"带子路径", "https://cms.example.com/cms", "https://cms.example.com/cms/admin/api/v1", "https://cms.example.com/cms/api/v1", false},
		{"空", "", "", "", true},
		{"带 query", "https://cms.example.com?x=1", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			admin, openAPI, err := deriveBaseURLs(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望配置错误，实际 admin=%q openAPI=%q", admin, openAPI)
				}
				return
			}
			if err != nil {
				t.Fatalf("意外错误：%v", err)
			}
			if admin != tc.wantAdmin {
				t.Errorf("admin = %q，期望 %q", admin, tc.wantAdmin)
			}
			if openAPI != tc.wantOpenAPI {
				t.Errorf("openAPI = %q，期望 %q", openAPI, tc.wantOpenAPI)
			}
		})
	}
}

func TestNewWithoutBaseURLFailsAtRequestTime(t *testing.T) {
	c := New(Options{Token: "ctf_x"})
	ts := newTestServer(t, nil)
	_ = ts
	if _, err := c.TokenInfo(context.Background()); err == nil {
		t.Fatal("BaseURL 为空时请求应当报配置错误")
	}
}

func TestClientBaseURLsAccessors(t *testing.T) {
	ts := newTestServer(t, nil)
	c := newClientFor(ts, nil)
	if got, want := c.AdminBaseURL(), ts.URL+"/admin/api/v1"; got != want {
		t.Errorf("AdminBaseURL = %q，期望 %q", got, want)
	}
	if got, want := c.OpenAPIBaseURL(), ts.URL+"/api/v1"; got != want {
		t.Errorf("OpenAPIBaseURL = %q，期望 %q", got, want)
	}
}

// ============================================================================
// 2. 鉴权分派：ctf_ Token / JWT + X-Site-ID 注入
// ============================================================================

func TestAuthDispatch(t *testing.T) {
	cases := []struct {
		name        string
		token       string
		jwt         string
		siteID      string
		wantAuth    string
		wantSite    string
		wantAuthMod AuthMode
	}{
		{"token 通道", "ctf_abc", "", "site-1", "Bearer ctf_abc", "site-1", AuthToken},
		{"token 通道无 site（服务端回填）", "ctf_abc", "", "", "Bearer ctf_abc", "", AuthToken},
		{"jwt 通道", "", "jwt.abc.def", "site-2", "Bearer jwt.abc.def", "site-2", AuthJWT},
		{"两者都给 → token 优先", "ctf_abc", "jwt.abc.def", "site-3", "Bearer ctf_abc", "site-3", AuthToken},
		{"都没有", "", "", "site-4", "", "site-4", AuthNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				okData(w, `{"id":"t1","name":"n","site_id":"s","scopes":["read"],"status":"active"}
				`)
			})
			c := newClientFor(ts, func(o *Options) {
				o.Token, o.JWT, o.SiteID = tc.token, tc.jwt, tc.siteID
			})
			if got := c.AuthMode(); got != tc.wantAuthMod {
				t.Fatalf("AuthMode = %q，期望 %q", got, tc.wantAuthMod)
			}
			if _, err := c.TokenInfo(context.Background()); err != nil {
				t.Fatalf("TokenInfo 失败：%v", err)
			}
			req := ts.last(t)
			if got := req.Header.Get("Authorization"); got != tc.wantAuth {
				t.Errorf("Authorization = %q，期望 %q", got, tc.wantAuth)
			}
			if got := req.Header.Get("X-Site-ID"); got != tc.wantSite {
				t.Errorf("X-Site-ID = %q，期望 %q", got, tc.wantSite)
			}
			// 存在性断言（`Header.Get` 对「没发头」和「发了空值头」都返回 ""，
			// 只看 Get 的返回值抓不到「SiteID 为空仍然发头」这类变异）。
			// canonical key 是 "X-Site-Id"（http.Header.Set 走 textproto.CanonicalMIMEHeaderKey）。
			_, siteHeaderPresent := req.Header["X-Site-Id"]
			if tc.wantSite == "" && siteHeaderPresent {
				t.Error("SiteID 为空时**不应发送** X-Site-ID 头（实际发了空值头）")
			}
			if tc.wantSite != "" && !siteHeaderPresent {
				t.Error("SiteID 非空时必须发送 X-Site-ID 头")
			}
			if got := req.Header.Get("User-Agent"); got != DefaultUserAgent {
				t.Errorf("User-Agent = %q，期望 %q", got, DefaultUserAgent)
			}
			if got := req.Header.Get("Accept"); got != "application/json" {
				t.Errorf("Accept = %q", got)
			}
		})
	}
}

// ============================================================================
// 2b. 并发契约：*Client 可被多 goroutine 并发使用（MCP server 是并发服务端）
// ============================================================================

// TestClientConcurrentUse 钉住「Client 并发安全」这条契约。
//
// 为什么必须有这个用例：siteID / tokenSiteID 是运行期可变字段
// （SetSiteID / TokenInfo 写，applyAuth / checkSiteConflict 读）。
// 没有并发用例时，`go test -race` 是绿的 —— 这条契约就没有任何东西守着。
//
// 断言只要求「不 panic、不 data race、不返回非法结果」：
// 并发 SetSiteID 期间请求**允许**失败（可能命中 SiteConflictError 或 401），
// 但绝不允许出现撕裂读（siteID 与 tokenSiteID 来自不同时刻）。
func TestClientConcurrentUse(t *testing.T) {
	const tokenSite = "0f0e0d0c-0000-4000-8000-00000000aaaa"
	const otherSite = "11111111-0000-4000-8000-00000000bbbb"

	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/admin/api/v1/tokens/self":
			okData(w, `{"id":"t1","name":"mcp","site_id":"`+tokenSite+`","scopes":["read"],"status":"active"}`)
		default:
			okData(w, `{"items":[],"total":0,"page":1,"page_size":20}`)
		}
	})

	c := newClientFor(ts, func(o *Options) { o.SiteID = tokenSite })
	// 先学到 token 站点，让 checkSiteConflict 进入「会真的比较」的状态
	if _, err := c.TokenInfo(context.Background()); err != nil {
		t.Fatalf("TokenInfo 失败：%v", err)
	}

	const workers = 8
	const rounds = 6

	var wg sync.WaitGroup

	// 8 个 goroutine 并发打 TokenInfo + Entries.List（读 siteID / 写 tokenSiteID）
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				if _, err := c.TokenInfo(context.Background()); err != nil {
					// 并发 SetSiteID 期间可能命中站点冲突 —— 属预期，不算失败
					var conflict *SiteConflictError
					if !errors.As(err, &conflict) {
						t.Errorf("TokenInfo 意外错误：%v", err)
					}
				}
				if _, err := c.Entries.List(context.Background(), ListEntriesQuery{}); err != nil {
					var conflict *SiteConflictError
					if !errors.As(err, &conflict) {
						t.Errorf("Entries.List 意外错误：%v", err)
					}
				}
			}
		}()
	}

	// 1 个 goroutine 并发改 siteID（与上面的读撞在一起）
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < rounds*workers; j++ {
			if j%2 == 0 {
				c.SetSiteID(otherSite)
			} else {
				c.SetSiteID(tokenSite)
			}
			// 读访问器也要在并发下安全
			_ = c.SiteID()
			_ = c.TokenSiteID()
		}
	}()

	wg.Wait()

	// 并发结束后回到一致状态，客户端仍可用
	c.SetSiteID(tokenSite)
	if _, err := c.Entries.List(context.Background(), ListEntriesQuery{}); err != nil {
		t.Fatalf("并发结束后客户端应恢复可用：%v", err)
	}
}

// TestSiteSnapshotConsistency siteSnapshot 一次性返回两个字段的一致快照。
func TestSiteSnapshotConsistency(t *testing.T) {
	c := New(Options{BaseURL: "https://example.com", Token: "ctf_x", SiteID: "  site-a  "})
	site, tokenSite := c.siteSnapshot()
	if site != "site-a" {
		t.Errorf("siteSnapshot().siteID = %q，期望 site-a（应已 TrimSpace）", site)
	}
	if tokenSite != "" {
		t.Errorf("未调用 TokenInfo 时 tokenSiteID 应为空，实际 %q", tokenSite)
	}
	c.setTokenSite("  site-a  ")
	if _, got := c.siteSnapshot(); got != "site-a" {
		t.Errorf("setTokenSite 后 tokenSiteID = %q，期望 site-a", got)
	}
	// setTokenSite 空值不覆盖已有值
	c.setTokenSite("   ")
	if _, got := c.siteSnapshot(); got != "site-a" {
		t.Errorf("setTokenSite 空值不应覆盖，实际 %q", got)
	}
	if got := c.SiteID(); got != "site-a" {
		t.Errorf("SiteID() = %q", got)
	}
	if got := c.TokenSiteID(); got != "site-a" {
		t.Errorf("TokenSiteID() = %q", got)
	}
}

// ============================================================================
// 3. --site 与 token 站点冲突 → 本地报错，不发请求（arch §5.4）
// ============================================================================

func TestSiteConflictBlockedLocally(t *testing.T) {
	const tokenSite = "0f0e0d0c-0000-4000-8000-00000000aaaa"
	const otherSite = "11111111-0000-4000-8000-00000000bbbb"

	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"id":"t1","name":"mcp","site_id":"`+tokenSite+`","scopes":["read"],"status":"active"}`)
	})
	// 先不带 site 调 TokenInfo → 学到 token 站点
	c := newClientFor(ts, func(o *Options) { o.SiteID = "" })
	if _, err := c.TokenInfo(context.Background()); err != nil {
		t.Fatalf("TokenInfo 失败：%v", err)
	}
	if got := c.TokenSiteID(); got != tokenSite {
		t.Fatalf("TokenSiteID = %q，期望 %q", got, tokenSite)
	}
	before := ts.count()

	// 再把 --site 改成冲突值 → 下一次请求必须本地报错
	c.SetSiteID(otherSite)
	_, err := c.Entries.List(context.Background(), ListEntriesQuery{})
	if err == nil {
		t.Fatal("站点冲突应当本地报错")
	}
	var conflict *SiteConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("期望 *SiteConflictError，实际 %T (%v)", err, err)
	}
	if conflict.Site != otherSite || conflict.TokenSite != tokenSite {
		t.Errorf("冲突字段不对：%+v", conflict)
	}
	if !strings.Contains(err.Error(), "site mismatch") {
		t.Errorf("错误文案应含 site mismatch：%v", err)
	}
	if ts.count() != before {
		t.Errorf("站点冲突不应发请求：请求数 %d → %d", before, ts.count())
	}

	// 改成一致的 site（大小写不同也算一致）→ 恢复可用
	c.SetSiteID(strings.ToUpper(tokenSite))
	if _, err := c.Entries.List(context.Background(), ListEntriesQuery{}); err != nil {
		t.Fatalf("站点一致后仍报错：%v", err)
	}
}

// ============================================================================
// 4. 错误映射（arch §3.4 文案直出）
// ============================================================================

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantMsg     string
		wantCode    int
		wantAuth    bool
		wantScope   bool
		wantConfl   bool
		wantBadReq  bool
		wantScopeID string
	}{
		{
			name:        "openapi 缺 scope（40301）",
			status:      http.StatusForbidden,
			body:        `{"code":40301,"msg":"token lacks required scope: write_draft"}`,
			wantMsg:     "token lacks required scope: write_draft",
			wantCode:    40301,
			wantScope:   true,
			wantScopeID: "write_draft",
		},
		{
			name:        "admin 缺 scope（带 required by 尾巴）",
			status:      http.StatusForbidden,
			body:        `{"code":403,"msg":"token lacks required scope: publish (required by entry:publish)"}`,
			wantMsg:     "token lacks required scope: publish (required by entry:publish)",
			wantCode:    403,
			wantScope:   true,
			wantScopeID: "publish",
		},
		{
			name:      "admin 白名单外",
			status:    http.StatusForbidden,
			body:      `{"code":403,"msg":"token cannot access api_token:read"}`,
			wantMsg:   "token cannot access api_token:read",
			wantCode:  403,
			wantScope: true,
		},
		{
			name:      "admin 站点不匹配",
			status:    http.StatusForbidden,
			body:      `{"code":403,"msg":"site mismatch: this token is bound to site 0f0e"}`,
			wantMsg:   "site mismatch: this token is bound to site 0f0e",
			wantCode:  403,
			wantScope: true,
		},
		{
			name:     "401 token 无效",
			status:   http.StatusUnauthorized,
			body:     `{"code":401,"msg":"invalid token"}`,
			wantMsg:  "invalid token",
			wantCode: 401,
			wantAuth: true,
		},
		{
			name:     "404 条目不存在",
			status:   http.StatusNotFound,
			body:     `{"code":404,"msg":"entry not found"}`,
			wantMsg:  "entry not found",
			wantCode: 404,
		},
		{
			name:      "409 资源被引用（含 blocked[]）",
			status:    http.StatusConflict,
			body:      `{"code":409,"msg":"资源正被 1 处内容引用，无法删除","data":{"blocked":[{"asset_id":"a1","name":"cover.png","used_count":1}]}}`,
			wantMsg:   "资源正被 1 处内容引用，无法删除",
			wantCode:  409,
			wantConfl: true,
		},
		{
			name:       "422 校验失败",
			status:     http.StatusUnprocessableEntity,
			body:       `{"code":422,"msg":"validation failed: values.title is required"}`,
			wantMsg:    "validation failed: values.title is required",
			wantCode:   422,
			wantBadReq: true,
		},
		{
			name:       "400 未知 scope",
			status:     http.StatusBadRequest,
			body:       `{"code":400,"msg":"unknown scope: super"}`,
			wantMsg:    "unknown scope: super",
			wantCode:   400,
			wantBadReq: true,
		},
		{
			name:     "502 非 JSON（网关 HTML）",
			status:   http.StatusBadGateway,
			body:     `<html>502 Bad Gateway</html>`,
			wantMsg:  "<html>502 Bad Gateway</html>",
			wantCode: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeRawJSON(w, tc.status, tc.body)
			})
			c := newClientFor(ts, nil)

			_, err := c.Entries.List(context.Background(), ListEntriesQuery{})
			if err == nil {
				t.Fatal("期望返回错误，实际为 nil")
			}

			apiErr, ok := AsApiError(err)
			if !ok {
				t.Fatalf("期望 *ApiError，实际 %T (%v)", err, err)
			}
			if apiErr.Status != tc.status {
				t.Errorf("Status = %d，期望 %d", apiErr.Status, tc.status)
			}
			if apiErr.Msg != tc.wantMsg {
				t.Errorf("Msg 必须原样透出\n got: %q\nwant: %q", apiErr.Msg, tc.wantMsg)
			}
			if apiErr.Code != tc.wantCode {
				t.Errorf("Code = %d，期望 %d", apiErr.Code, tc.wantCode)
			}
			if apiErr.IsAuth() != tc.wantAuth {
				t.Errorf("IsAuth = %v，期望 %v", apiErr.IsAuth(), tc.wantAuth)
			}
			if apiErr.IsScopeDenied() != tc.wantScope {
				t.Errorf("IsScopeDenied = %v，期望 %v", apiErr.IsScopeDenied(), tc.wantScope)
			}
			if apiErr.IsConflict() != tc.wantConfl {
				t.Errorf("IsConflict = %v，期望 %v", apiErr.IsConflict(), tc.wantConfl)
			}
			if apiErr.IsBadRequest() != tc.wantBadReq {
				t.Errorf("IsBadRequest = %v，期望 %v", apiErr.IsBadRequest(), tc.wantBadReq)
			}
			if got := apiErr.RequiredScope(); got != tc.wantScopeID {
				t.Errorf("RequiredScope = %q，期望 %q", got, tc.wantScopeID)
			}
		})
	}
}

func TestConflictBlockedParsing(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeRawJSON(w, http.StatusConflict,
			`{"code":409,"msg":"资源正被 2 处内容引用，无法删除","data":{"blocked":[`+
				`{"asset_id":"a1","name":"cover.png","used_count":1},`+
				`{"asset_id":"a2","name":"banner.jpg","used_count":1}]}}`)
	})
	c := newClientFor(ts, nil)

	err := c.Assets.Delete(context.Background(), "a1")
	apiErr, ok := AsApiError(err)
	if !ok {
		t.Fatalf("期望 *ApiError，实际 %T (%v)", err, err)
	}
	if !apiErr.IsConflict() {
		t.Fatal("IsConflict 应为 true")
	}
	blocked := apiErr.Blocked()
	if len(blocked) != 2 {
		t.Fatalf("blocked 长度 = %d，期望 2", len(blocked))
	}
	if blocked[0].AssetID != "a1" || blocked[0].Name != "cover.png" || blocked[0].UsedCount != 1 {
		t.Errorf("blocked[0] = %+v", blocked[0])
	}
	if got := apiErr.ReferencingEntries(); got != nil {
		t.Errorf("ReferencingEntries 应为 nil，实际 %+v", got)
	}
}

func TestReferencingEntriesParsing(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeRawJSON(w, http.StatusConflict,
			`{"code":409,"msg":"条目被引用，无法删除","data":{"referencing_entries":[`+
				`{"entry_id":"e1","title":"About us","schema_name":"page"}]}}`)
	})
	c := newClientFor(ts, nil)
	err := c.Entries.Delete(context.Background(), "e9")
	apiErr, ok := AsApiError(err)
	if !ok {
		t.Fatalf("期望 *ApiError，实际 %T (%v)", err, err)
	}
	refs := apiErr.ReferencingEntries()
	if len(refs) != 1 || refs[0].EntryID != "e1" || refs[0].SchemaName != "page" {
		t.Errorf("referencing_entries = %+v", refs)
	}
}

func TestApiErrorMessageIncludesStatus(t *testing.T) {
	err := &ApiError{Status: 403, Code: 403, Msg: "token lacks required scope: publish"}
	if got := err.Error(); got != "api: 403 token lacks required scope: publish" {
		t.Errorf("Error() = %q", got)
	}
	// 空 msg 时回落 status text，不返回空串
	empty := &ApiError{Status: 404}
	if got := empty.Error(); got != "api: 404 Not Found" {
		t.Errorf("Error() = %q", got)
	}
	var nilErr *ApiError
	if got := nilErr.Error(); got != "<nil>" {
		t.Errorf("(*ApiError)(nil).Error() = %q", got)
	}
	if nilErr.IsAuth() || nilErr.IsConflict() || nilErr.RequiredScope() != "" {
		t.Error("nil ApiError 的谓词必须安全返回零值")
	}
}

// ============================================================================
// 5. /tokens/self（arch §8）
// ============================================================================

func TestTokenInfo(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"id":"9f2c","name":"mcp-agent","site_id":"0f0e",`+
			`"scopes":["read","write_draft"],"status":"active",`+
			`"expires_time":null,"created_by":null,"last_used_time":"2026-12-18T10:00:00Z"}`)
	})
	c := newClientFor(ts, func(o *Options) { o.SiteID = "" })

	self, err := c.TokenInfo(context.Background())
	if err != nil {
		t.Fatalf("TokenInfo 失败：%v", err)
	}
	req := ts.last(t)
	if req.Method != http.MethodGet || req.Path != "/admin/api/v1/tokens/self" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if self.ID != "9f2c" || self.Name != "mcp-agent" || self.SiteID != "0f0e" {
		t.Errorf("响应解析不对：%+v", self)
	}
	if len(self.Scopes) != 2 {
		t.Errorf("Scopes = %v", self.Scopes)
	}
	if !self.Active() {
		t.Error("status=active 时 Active() 应为 true")
	}
	if self.ExpiresTime != nil || self.CreatedBy != nil {
		t.Errorf("null 字段应为 nil：%+v", self)
	}
	// 学到的 token 站点被记录下来
	if got := c.TokenSiteID(); got != "0f0e" {
		t.Errorf("TokenSiteID = %q", got)
	}
}

func TestTokenSelfHasScopeSemantics(t *testing.T) {
	cases := []struct {
		scopes []string
		scope  string
		want   bool
	}{
		{[]string{"read"}, ScopeRead, true},
		{[]string{"read"}, ScopeWriteDraft, false},
		{[]string{"write_draft"}, ScopeRead, true}, // 写类蕴含 read（兜底）
		{[]string{"publish"}, ScopeRead, true},
		{[]string{"delete"}, ScopeRead, true},
		{[]string{"schema_write"}, ScopeRead, true},
		{[]string{"write_draft"}, ScopePublish, false},
		{nil, ScopeRead, false},
		{[]string{}, ScopeRead, false},
	}
	for _, tc := range cases {
		self := &TokenSelf{Scopes: tc.scopes}
		if got := self.HasScope(tc.scope); got != tc.want {
			t.Errorf("scopes=%v scope=%q → %v，期望 %v", tc.scopes, tc.scope, got, tc.want)
		}
	}
	// HasAnyScope / nil 安全
	any := &TokenSelf{Scopes: []string{"read"}}
	if !any.HasAnyScope(ScopePublish, ScopeRead) {
		t.Error("HasAnyScope 应命中 read")
	}
	if any.HasAnyScope(ScopePublish, ScopeDelete) {
		t.Error("HasAnyScope 不应命中")
	}
	var nilSelf *TokenSelf
	if nilSelf.HasScope(ScopeRead) || nilSelf.HasAnyScope(ScopeRead) || nilSelf.Active() {
		t.Error("nil TokenSelf 的谓词必须安全返回 false")
	}
}

func TestScopesHelper(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"id":"t","name":"n","site_id":"s","scopes":["read","publish"],"status":"active"}`)
	})
	c := newClientFor(ts, nil)
	scopes, err := c.Scopes(context.Background())
	if err != nil {
		t.Fatalf("Scopes 失败：%v", err)
	}
	want := []string{"read", "publish"}
	if len(scopes) != len(want) {
		t.Fatalf("scopes = %v", scopes)
	}
	for i := range want {
		if scopes[i] != want[i] {
			t.Errorf("scopes[%d] = %q，期望 %q", i, scopes[i], want[i])
		}
	}
}

// ============================================================================
// 6. schemas
// ============================================================================

func TestSchemasListPagination(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"items":[{"id":"s1","slug":"article","name":"Article","kind":"collection"}],`+
			`"total":120,"page":2,"page_size":50}`)
	})
	c := newClientFor(ts, nil)

	page, err := c.Schemas.List(context.Background(), 2, 50)
	if err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	req := ts.last(t)
	if req.Method != http.MethodGet || req.Path != "/admin/api/v1/content/schemas" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if got := req.Query.Get("page"); got != "2" {
		t.Errorf("page = %q", got)
	}
	if got := req.Query.Get("page_size"); got != "50" {
		t.Errorf("page_size = %q", got)
	}
	if page.Total != 120 || len(page.Items) != 1 || page.Items[0].Slug != "article" {
		t.Errorf("响应解析不对：%+v", page)
	}
	if !page.HasMore() {
		t.Error("120 条 / page=2 / size=50 应还有下一页")
	}
}

func TestSchemasPagingClamp(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"items":[],"total":0,"page":1,"page_size":20}`)
	})
	c := newClientFor(ts, nil)
	// page=0 / size=0 → 归一化成 1 / 20
	if _, err := c.Schemas.List(context.Background(), 0, 0); err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	req := ts.last(t)
	if req.Query.Get("page") != "1" || req.Query.Get("page_size") != "20" {
		t.Errorf("分页归一化不对：%v", req.Query)
	}
	// size 超 100 → 收到 100
	if _, err := c.Schemas.List(context.Background(), 1, 999); err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	if got := ts.last(t).Query.Get("page_size"); got != "100" {
		t.Errorf("page_size 应被夹到 100，实际 %q", got)
	}
}

func TestSchemasGetAndGetBySlug(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/admin/api/v1/content/schemas/s1":
			okData(w, `{"id":"s1","slug":"article","name":"Article","kind":"collection","fields":[{"id":"f1","name":"title","label":"标题","field_type":"text"}]}`)
		case r.URL.Path == "/admin/api/v1/content/schemas":
			okData(w, `{"items":[{"id":"s0","slug":"page","name":"Page","kind":"single"},`+
				`{"id":"s1","slug":"article","name":"Article","kind":"collection"}],"total":2,"page":1,"page_size":100}`)
		default:
			writeRawJSON(w, http.StatusNotFound, `{"code":404,"msg":"not found"}`)
		}
	})
	c := newClientFor(ts, nil)

	schema, err := c.Schemas.Get(context.Background(), "s1")
	if err != nil {
		t.Fatalf("Get 失败：%v", err)
	}
	if len(schema.Fields) != 1 || schema.Fields[0].FieldType != "text" {
		t.Errorf("fields 解析不对：%+v", schema.Fields)
	}

	bySlug, err := c.Schemas.GetBySlug(context.Background(), "page")
	if err != nil {
		t.Fatalf("GetBySlug 失败：%v", err)
	}
	if bySlug.ID != "s0" {
		t.Errorf("GetBySlug 命中 %q，期望 s0", bySlug.ID)
	}
	// 也支持直接传 id
	byID, err := c.Schemas.GetBySlug(context.Background(), "s1")
	if err != nil || byID.ID != "s1" {
		t.Errorf("按 id 解析失败：%+v %v", byID, err)
	}
	if _, err := c.Schemas.GetBySlug(context.Background(), "nope"); !errors.Is(err, ErrSchemaNotFound) {
		t.Errorf("期望 ErrSchemaNotFound，实际 %v", err)
	}
	if _, err := c.Schemas.Get(context.Background(), "  "); err == nil {
		t.Error("空 id 应本地报错")
	}
}

// ============================================================================
// 7. entries
// ============================================================================

func TestEntriesListQuery(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"items":[{"id":"e1","schema_id":"s1","status":"draft","version":1}],`+
			`"total":1,"page":1,"page_size":20}`)
	})
	c := newClientFor(ts, nil)

	page, err := c.Entries.List(context.Background(), ListEntriesQuery{
		SchemaID:  "s1",
		Status:    "draft",
		Locale:    "zh-CN",
		Keyword:   "hello",
		Populate:  []string{"cover", "author", "cover", "with,comma", ""},
		SortField: "updated_time",
		SortOrder: "desc",
		Page:      1,
		PageSize:  20,
	})
	if err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	req := ts.last(t)
	if req.Method != http.MethodGet || req.Path != "/admin/api/v1/content/entries" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if got := req.Query.Get("schema_id"); got != "s1" {
		t.Errorf("schema_id = %q（字段名必须是 schema_id 而非 schemaId）", got)
	}
	if got := req.Query.Get("status"); got != "draft" {
		t.Errorf("status = %q", got)
	}
	if got := req.Query.Get("locale"); got != "zh-CN" {
		t.Errorf("locale = %q", got)
	}
	if got := req.Query.Get("keyword"); got != "hello" {
		t.Errorf("keyword = %q", got)
	}
	// 含逗号/空的元素被丢弃，其余按原顺序拼逗号串
	if got := req.Query.Get("populate"); got != "cover,author" {
		t.Errorf("populate = %q，期望 cover,author", got)
	}
	if got := req.Query.Get("sort_field"); got != "updated_time" {
		t.Errorf("sort_field = %q", got)
	}
	if got := req.Query.Get("sort_order"); got != "desc" {
		t.Errorf("sort_order = %q", got)
	}
	if req.Query.Get("page") != "1" || req.Query.Get("page_size") != "20" {
		t.Errorf("分页参数不对：%v", req.Query)
	}
	if len(page.Items) != 1 || page.Items[0].SchemaID != "s1" {
		t.Errorf("响应解析不对：%+v", page.Items)
	}
}

func TestEntriesListOmitsEmptyFilters(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"items":[],"total":0,"page":1,"page_size":20}`)
	})
	c := newClientFor(ts, nil)
	if _, err := c.Entries.List(context.Background(), ListEntriesQuery{}); err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	q := ts.last(t).Query
	for _, key := range []string{"schema_id", "status", "locale", "keyword", "populate", "sort_field", "sort_order"} {
		if _, present := q[key]; present {
			t.Errorf("空字段 %q 不应出现在 query 里", key)
		}
	}
}

func TestEntriesGetPopulate(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"id":"e1","schema_id":"s1","status":"published","version":3,`+
			`"values":{"title":"Hello"},"_resolved":{"cover":[{"id":"a1","name":"c.png"}]}}`)
	})
	c := newClientFor(ts, nil)

	entry, err := c.Entries.Get(context.Background(), "e1", []string{"cover"})
	if err != nil {
		t.Fatalf("Get 失败：%v", err)
	}
	req := ts.last(t)
	if req.Path != "/admin/api/v1/content/entries/e1" {
		t.Errorf("path = %q", req.Path)
	}
	if got := req.Query.Get("populate"); got != "cover" {
		t.Errorf("populate = %q", got)
	}
	if _, ok := entry.Resolved["cover"]; !ok {
		t.Errorf("_resolved 解析不对：%+v", entry.Resolved)
	}
	if entry.Values["title"] != "Hello" {
		t.Errorf("values 解析不对：%+v", entry.Values)
	}

	// 不传 populate → 不带该参数
	if _, err := c.Entries.Get(context.Background(), "e1", nil); err != nil {
		t.Fatalf("Get 失败：%v", err)
	}
	if _, present := ts.last(t).Query["populate"]; present {
		t.Error("nil populate 不应出现在 query 里")
	}
	if _, err := c.Entries.Get(context.Background(), "", nil); err == nil {
		t.Error("空 id 应本地报错")
	}
}

func TestEntriesCreate(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"id":"e2","schema_id":"s1","status":"draft","version":1}`)
	})
	c := newClientFor(ts, nil)

	entry, err := c.Entries.Create(context.Background(), &EntryCreate{
		SchemaID: "s1",
		Locale:   "zh-CN",
		Values:   map[string]interface{}{"title": "新条目"},
		SEOTitle: "SEO",
	})
	if err != nil {
		t.Fatalf("Create 失败：%v", err)
	}
	req := ts.last(t)
	if req.Method != http.MethodPost || req.Path != "/admin/api/v1/content/entries" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if ct := req.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var sent map[string]interface{}
	if err := json.Unmarshal(req.Body, &sent); err != nil {
		t.Fatalf("请求体不是 JSON：%v", err)
	}
	if sent["schema_id"] != "s1" {
		t.Errorf("请求体键名必须是 schema_id：%v", sent)
	}
	if _, bad := sent["schemaId"]; bad {
		t.Error("请求体不得出现 schemaId")
	}
	if entry.Status != "draft" {
		t.Errorf("新建条目应为 draft，实际 %q", entry.Status)
	}
	// 必填校验：不发请求
	before := ts.count()
	if _, err := c.Entries.Create(context.Background(), &EntryCreate{}); err == nil {
		t.Error("缺 schema_id 应本地报错")
	}
	if _, err := c.Entries.Create(context.Background(), nil); err == nil {
		t.Error("nil 请求应本地报错")
	}
	if ts.count() != before {
		t.Errorf("本地校验失败不应发请求：%d → %d", before, ts.count())
	}
}

func TestEntriesUpdatePublishUnpublishVersions(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/versions"):
			okData(w, `[{"id":"v2","entry_id":"e1","version":2,"created_by":null,"change_summary":"tweak"},`+
				`{"id":"v1","entry_id":"e1","version":1,"change_summary":"init"}]`)
		case r.Method == http.MethodPut:
			okData(w, `{"id":"e1","schema_id":"s1","status":"draft","version":2}`)
		default:
			okData(w, `{"id":"e1","schema_id":"s1","status":"published","version":2}`)
		}
	})
	c := newClientFor(ts, nil)

	// Update
	status := "draft"
	summary := "改标题"
	updated, err := c.Entries.Update(context.Background(), "e1", &EntryUpdate{
		Values:        map[string]interface{}{"title": "新标题"},
		ChangeSummary: summary,
		Status:        &status,
	})
	if err != nil {
		t.Fatalf("Update 失败：%v", err)
	}
	req := ts.last(t)
	if req.Method != http.MethodPut || req.Path != "/admin/api/v1/content/entries/e1" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if updated.Version != 2 {
		t.Errorf("version = %d", updated.Version)
	}

	// Publish
	published, err := c.Entries.Publish(context.Background(), "e1", "首次发布")
	if err != nil {
		t.Fatalf("Publish 失败：%v", err)
	}
	req = ts.last(t)
	if req.Method != http.MethodPost || req.Path != "/admin/api/v1/content/entries/e1/publish" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	var publishBody map[string]string
	if err := json.Unmarshal(req.Body, &publishBody); err != nil {
		t.Fatalf("发布请求体不是 JSON：%v", err)
	}
	if publishBody["change_summary"] != "首次发布" {
		t.Errorf("change_summary = %q", publishBody["change_summary"])
	}
	if published.Status != "published" {
		t.Errorf("status = %q", published.Status)
	}

	// Unpublish（无 body）
	if _, err := c.Entries.Unpublish(context.Background(), "e1"); err != nil {
		t.Fatalf("Unpublish 失败：%v", err)
	}
	req = ts.last(t)
	if req.Method != http.MethodPost || req.Path != "/admin/api/v1/content/entries/e1/unpublish" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if len(req.Body) != 0 {
		t.Errorf("Unpublish 不应带 body，实际 %d 字节", len(req.Body))
	}

	// Versions
	versions, err := c.Entries.Versions(context.Background(), "e1")
	if err != nil {
		t.Fatalf("Versions 失败：%v", err)
	}
	req = ts.last(t)
	if req.Method != http.MethodGet || req.Path != "/admin/api/v1/content/entries/e1/versions" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if len(versions) != 2 || versions[0].Version != 2 || versions[1].ChangeSummary != "init" {
		t.Errorf("versions 解析不对：%+v", versions)
	}

	// 空 id 一律本地拦
	if _, err := c.Entries.Update(context.Background(), "", &EntryUpdate{}); err == nil {
		t.Error("空 id 应本地报错")
	}
	if _, err := c.Entries.Publish(context.Background(), "", ""); err == nil {
		t.Error("空 id 应本地报错")
	}
	if _, err := c.Entries.Unpublish(context.Background(), ""); err == nil {
		t.Error("空 id 应本地报错")
	}
	if _, err := c.Entries.Versions(context.Background(), ""); err == nil {
		t.Error("空 id 应本地报错")
	}
}

func TestEntriesDeleteConflict(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeRawJSON(w, http.StatusConflict, `{"code":409,"msg":"条目被引用，无法删除","data":{"referencing_entries":[]}}`)
	})
	c := newClientFor(ts, nil)
	err := c.Entries.Delete(context.Background(), "e1")
	req := ts.last(t)
	if req.Method != http.MethodDelete || req.Path != "/admin/api/v1/content/entries/e1" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	apiErr, ok := AsApiError(err)
	if !ok || !apiErr.IsConflict() {
		t.Fatalf("期望 409 冲突，实际 %v", err)
	}
	if err := c.Entries.Delete(context.Background(), " "); err == nil {
		t.Error("空 id 应本地报错")
	}
}

// ============================================================================
// 8. assets（含 multipart 上传）
// ============================================================================

func TestAssetsListQuery(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"items":[{"id":"a1","name":"cover.png","url":"https://cdn/cover.png","type":"image"}],`+
			`"total":1,"page":1,"page_size":20}`)
	})
	c := newClientFor(ts, nil)

	page, err := c.Assets.List(context.Background(), ListAssetsQuery{
		FolderID:  "f1",
		Type:      "image",
		Extension: "png",
		Tag:       "hero",
		Keyword:   "cover",
		IDs:       []string{"a1", "a2"},
		Page:      1,
		PageSize:  20,
	})
	if err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	req := ts.last(t)
	if req.Path != "/admin/api/v1/assets" {
		t.Errorf("path = %q", req.Path)
	}
	for key, want := range map[string]string{
		"folder_id": "f1",
		"type":      "image",
		"extension": "png",
		"tag":       "hero",
		"keyword":   "cover",
		"ids":       "a1,a2",
	} {
		if got := req.Query.Get(key); got != want {
			t.Errorf("%s = %q，期望 %q", key, got, want)
		}
	}
	if len(page.Items) != 1 || page.Items[0].URL != "https://cdn/cover.png" {
		t.Errorf("响应解析不对：%+v", page.Items)
	}
}

func TestAssetsMultipartUpload(t *testing.T) {
	const assetID = "a1"

	// 服务端：解析 multipart，把解析结果回赋给测试用于断言
	var (
		gotFile     string
		gotFileBody string
		gotFolderID string
		gotAlt      string
		gotTitle    string
		gotCT       string
	)
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		mediaType, params, err := mime.ParseMediaType(gotCT)
		if err != nil || mediaType != "multipart/form-data" {
			writeRawJSON(w, http.StatusBadRequest, `{"code":400,"msg":"not multipart"}`)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		form, err := mr.ReadForm(int64(len(r.Header.Get("Content-Length"))) + 1<<20)
		if err != nil {
			writeRawJSON(w, http.StatusBadRequest, `{"code":400,"msg":"bad form"}`)
			return
		}
		if files := form.File["file"]; len(files) > 0 {
			gotFile = files[0].Filename
			f, _ := files[0].Open()
			buf, _ := io.ReadAll(f)
			_ = f.Close()
			gotFileBody = string(buf)
		}
		gotFolderID = form.Value["folder_id"][0]
		gotAlt = form.Value["alt"][0]
		gotTitle = form.Value["title"][0]

		okData(w, `{"id":"`+assetID+`","name":"hello.txt","original_name":"hello.txt",`+
			`"url":"https://cdn/hello.txt","type":"document","size":11,"folder_id":"f1"}`)
	})
	c := newClientFor(ts, nil)

	// 落一个临时文件
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(path, []byte("hello world"), 0o600); err != nil {
		t.Fatalf("写临时文件失败：%v", err)
	}

	asset, err := c.Assets.Upload(context.Background(), path, "f1", "替代文本", "标题")
	if err != nil {
		t.Fatalf("Upload 失败：%v", err)
	}

	req := ts.last(t)
	if req.Method != http.MethodPost || req.Path != "/admin/api/v1/assets" {
		t.Errorf("请求形态不对：%s %s", req.Method, req.Path)
	}
	if !strings.HasPrefix(gotCT, "multipart/form-data; boundary=") {
		t.Errorf("Content-Type = %q，期望 multipart/form-data", gotCT)
	}
	if gotFile != "hello.txt" {
		t.Errorf("file 字段文件名 = %q", gotFile)
	}
	if gotFileBody != "hello world" {
		t.Errorf("file 字段内容 = %q", gotFileBody)
	}
	if gotFolderID != "f1" || gotAlt != "替代文本" || gotTitle != "标题" {
		t.Errorf("表单字段不对：folder_id=%q alt=%q title=%q", gotFolderID, gotAlt, gotTitle)
	}
	// 鉴权头在 multipart 请求上同样生效
	if got := req.Header.Get("Authorization"); got != "Bearer ctf_test_token" {
		t.Errorf("Authorization = %q", got)
	}
	if asset.ID != assetID || asset.URL != "https://cdn/hello.txt" {
		t.Errorf("响应解析不对：%+v", asset)
	}
}

func TestAssetsUploadMissingFileFailsLocally(t *testing.T) {
	ts := newTestServer(t, nil)
	c := newClientFor(ts, nil)

	if _, err := c.Assets.Upload(context.Background(), filepath.Join(t.TempDir(), "nope.txt"), "", "", ""); err == nil {
		t.Fatal("不存在的文件应本地报错（arch U6：不发请求）")
	}
	if ts.count() != 0 {
		t.Errorf("本地校验失败不应发请求，实际 %d 次", ts.count())
	}
	if _, err := c.Assets.Upload(context.Background(), "", "", "", ""); err == nil {
		t.Error("空路径应本地报错")
	}
	// 目录也不行
	if _, err := c.Assets.Upload(context.Background(), t.TempDir(), "", "", ""); err == nil {
		t.Error("目录应本地报错")
	}
	if ts.count() != 0 {
		t.Errorf("本地校验失败不应发请求，实际 %d 次", ts.count())
	}
}

func TestAssetsUploadReaderOmitsEmptyFields(t *testing.T) {
	var gotFields map[string][]string
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			writeRawJSON(w, http.StatusBadRequest, `{"code":400,"msg":"bad content type"}`)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		form, err := mr.ReadForm(1 << 20)
		if err != nil {
			writeRawJSON(w, http.StatusBadRequest, `{"code":400,"msg":"bad form"}`)
			return
		}
		gotFields = form.Value
		okData(w, `{"id":"a9","name":"x.bin","type":"other"}`)
	})
	c := newClientFor(ts, nil)

	asset, err := c.Assets.UploadReader(context.Background(), "x.bin", strings.NewReader("data"), "", "", "")
	if err != nil {
		t.Fatalf("UploadReader 失败：%v", err)
	}
	if len(gotFields) != 0 {
		t.Errorf("空字段不应写进表单：%v", gotFields)
	}
	if asset.ID != "a9" {
		t.Errorf("响应解析不对：%+v", asset)
	}
	if _, err := c.Assets.UploadReader(context.Background(), "", strings.NewReader("x"), "", "", ""); err == nil {
		t.Error("空 filename 应本地报错")
	}
	if _, err := c.Assets.UploadReader(context.Background(), "x.bin", nil, "", "", ""); err == nil {
		t.Error("nil reader 应本地报错")
	}
}

func TestAssetsGetUpdateFolders(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/admin/api/v1/assets/a1" && r.Method == http.MethodPut:
			okData(w, `{"id":"a1","name":"renamed.png","alt":"新 alt"}`)
		case r.URL.Path == "/admin/api/v1/assets/a1":
			okData(w, `{"id":"a1","name":"cover.png","type":"image"}`)
		case r.URL.Path == "/admin/api/v1/assets/folders":
			okData(w, `{"items":[{"id":"f1","name":"banners","path":"/banners"}],"total":1,"page":1,"page_size":20}`)
		default:
			writeRawJSON(w, http.StatusNotFound, `{"code":404,"msg":"not found"}`)
		}
	})
	c := newClientFor(ts, nil)

	asset, err := c.Assets.Get(context.Background(), "a1")
	if err != nil || asset.Name != "cover.png" {
		t.Fatalf("Get 失败：%+v %v", asset, err)
	}
	newName, newAlt := "renamed.png", "新 alt"
	updated, err := c.Assets.Update(context.Background(), "a1", &AssetUpdate{Name: &newName, Alt: &newAlt})
	if err != nil {
		t.Fatalf("Update 失败：%v", err)
	}
	req := ts.last(t)
	if req.Method != http.MethodPut {
		t.Errorf("method = %q", req.Method)
	}
	var sent map[string]interface{}
	if err := json.Unmarshal(req.Body, &sent); err != nil {
		t.Fatalf("请求体不是 JSON：%v", err)
	}
	if sent["name"] != "renamed.png" || sent["alt"] != "新 alt" {
		t.Errorf("请求体不对：%v", sent)
	}
	if _, has := sent["caption"]; has {
		t.Error("nil 字段不应序列化进请求体")
	}
	if updated.Name != "renamed.png" {
		t.Errorf("响应解析不对：%+v", updated)
	}

	folders, err := c.Assets.Folders(context.Background(), 1, 20)
	if err != nil {
		t.Fatalf("Folders 失败：%v", err)
	}
	if len(folders.Items) != 1 || folders.Items[0].Path != "/banners" {
		t.Errorf("folders 解析不对：%+v", folders.Items)
	}

	if _, err := c.Assets.Get(context.Background(), ""); err == nil {
		t.Error("空 id 应本地报错")
	}
	if _, err := c.Assets.Update(context.Background(), "a1", nil); err == nil {
		t.Error("nil 请求应本地报错")
	}
}

// ============================================================================
// 9. 通用：成功信封解包 / 空 data / Page.HasMore
// ============================================================================

func TestSuccessEnvelopeUnwrap(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"id":"e1","schema_id":"s1","status":"draft","version":7,"locale":"en-US"}`)
	})
	c := newClientFor(ts, nil)
	entry, err := c.Entries.Get(context.Background(), "e1", nil)
	if err != nil {
		t.Fatalf("Get 失败：%v", err)
	}
	if entry.ID != "e1" || entry.Version != 7 || entry.Locale != "en-US" {
		t.Errorf("信封 data 未正确解包：%+v", entry)
	}
}

func TestEmptyDataIsNotAnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent) // 204，空 body
	})
	c := newClientFor(ts, nil)
	if err := c.Assets.Delete(context.Background(), "a1"); err != nil {
		t.Errorf("204/空 body 应当成功，实际 %v", err)
	}
	// data:null 也不算错误
	ts2 := newTestServer(t, nil) // 默认返回 data:null
	c2 := newClientFor(ts2, nil)
	if err := c2.Assets.Delete(context.Background(), "a1"); err != nil {
		t.Errorf("data:null 应当成功，实际 %v", err)
	}
}

func TestPageHasMore(t *testing.T) {
	if (&Page[Schema]{Total: 0, Page: 1, PageSize: 20}).HasMore() {
		t.Error("total=0 不应有下一页")
	}
	if (&Page[Schema]{Total: 20, Page: 1, PageSize: 20}).HasMore() {
		t.Error("刚好取满不应有下一页")
	}
	if !(&Page[Schema]{Total: 21, Page: 1, PageSize: 20}).HasMore() {
		t.Error("total=21 / page=1 / size=20 应有下一页")
	}
	if (&Page[Schema]{Total: 100, Page: 1, PageSize: 0}).HasMore() {
		t.Error("page_size=0 不应有下一页")
	}
	var nilPage *Page[Schema]
	if nilPage.HasMore() {
		t.Error("nil Page 不应有下一页")
	}
}

func TestJoinCSV(t *testing.T) {
	if got := joinCSV(nil); got != "" {
		t.Errorf("joinCSV(nil) = %q", got)
	}
	if got := joinCSV([]string{" a ", "", "b,c", "d"}); got != "a,d" {
		t.Errorf("joinCSV = %q，期望 a,d", got)
	}
}

// 保证上下文取消能透传（client 用 NewRequestWithContext）。
func TestContextCancellationPropagates(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"items":[],"total":0,"page":1,"page_size":20}`)
	})
	c := newClientFor(ts, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Entries.List(ctx, ListEntriesQuery{}); err == nil {
		t.Fatal("已取消的 ctx 应当报错")
	}
}
