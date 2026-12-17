// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9 E2「admin 双通道鉴权」的判据测试（ai/release-arch-v1.9.0.md §5.7 / §5.8）。
//
// 它守住四件事：
//   J1  非 ctf_ 前缀 → tokenValidator **零调用**（唯一硬判据说 "JWT 路径没被污染"）
//   J2  非 ctf_ 前缀的错误链路与 v1.8.0 逐字一致（文案 + 状态码）
//   §5.4 Token 通道的站点绑定（回填 / 相等 / 冲突 403 / 非法 400）
//   §5.7 不变量：Token 请求不写 claims、不写 "user"；RequirePermission 的 Token 分支
//        在读 claims 之前、且不触碰 permissionChecker

// ── 测试替身 ───────────────────────────────────────────────

// fakeGetter claimsGetter 的替身：可配置返回的 claims 或错误，并计数调用次数。
type fakeGetter struct {
	claims *Claims
	err    error
	calls  int32
}

func (g *fakeGetter) GetClaims(token string) (*Claims, error) {
	atomic.AddInt32(&g.calls, 1)
	if g.err != nil {
		return nil, g.err
	}
	return g.claims, nil
}

func (g *fakeGetter) callCount() int32 { return atomic.LoadInt32(&g.calls) }

// fakeTokenValidator tokenValidator 的替身。
//
// validateCalls / touchCalls 是本文件的核心断言对象：
//   - 非 ctf_ 请求 → validateCalls == 0 && touchCalls == 0（J1）
//   - ctf_ 请求成功 → validateCalls == 1 && touchCalls == 1
type fakeTokenValidator struct {
	token         *model.APIToken
	err           error
	validateCalls int32
	touchCalls    int32
	lastIP        string
}

func (v *fakeTokenValidator) ValidateForAuth(ctx context.Context, rawToken string) (*model.APIToken, error) {
	atomic.AddInt32(&v.validateCalls, 1)
	if v.err != nil {
		return nil, v.err
	}
	return v.token, nil
}

func (v *fakeTokenValidator) TouchLastUsed(ctx context.Context, t *model.APIToken, ip string) {
	atomic.AddInt32(&v.touchCalls, 1)
	v.lastIP = ip
}

func (v *fakeTokenValidator) validateCount() int32 { return atomic.LoadInt32(&v.validateCalls) }
func (v *fakeTokenValidator) touchCount() int32    { return atomic.LoadInt32(&v.touchCalls) }

// ── 测试脚手架 ─────────────────────────────────────────────

// newTestRouter 搭一个带 TokenOrJWT 的最小路由（不限流）：
//
//	/ping            → 落在双通道中间件后面，回显上下文里都写入了什么
//	/ping/protected  → 额外挂 RequirePermission(checker, "entry:read")
func newTestRouter(getter claimsGetter, tokens tokenValidator, checker permissionChecker) *gin.Engine {
	return newTestRouterWithLimiter(getter, tokens, checker, nil)
}

// newTestRouterWithLimiter 同上，但注入 Token 通道限流器（v1.9.1 ② 的用例用）。
func newTestRouterWithLimiter(getter claimsGetter, tokens tokenValidator, checker permissionChecker, limiter tokenRateLimiter) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(TokenOrJWT(getter, tokens, limiter))

	r.GET("/ping", func(c *gin.Context) {
		body := gin.H{"ok": true}
		if tc := GetTokenContext(c); tc != nil {
			body["token_id"] = tc.TokenID.String()
			body["token_site_id"] = tc.SiteID.String()
			body["scopes"] = tc.Scopes
		}
		if siteID := GetSiteID(c); siteID != uuid.Nil {
			body["site_id"] = siteID.String()
		}
		// 不变量 1：Token 通道不得写 claims / "user"
		_, hasClaims := c.Get(ClaimsContextKey)
		_, hasUser := c.Get(UserContextKey)
		body["has_claims"] = hasClaims
		body["has_user"] = hasUser
		c.JSON(http.StatusOK, body)
	})

	r.GET("/protected/read", RequirePermission(checker, "entry:read"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/protected/admin", RequirePermission(checker, "users:read"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	return r
}

// doRequest 发一次请求，返回状态码与解析后的 JSON 体。
func doRequest(t *testing.T, r *gin.Engine, authHeader, siteHeader string) (int, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	if authHeader != "" {
		req.Header.Set(AuthorizationHeader, authHeader)
	}
	if siteHeader != "" {
		req.Header.Set(SiteIDHeader, siteHeader)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var body map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

// doProtectedRequest 同上，但打的是 /protected/* 路由。
func doProtectedRequest(t *testing.T, r *gin.Engine, path, authHeader, siteHeader string) (int, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authHeader != "" {
		req.Header.Set(AuthorizationHeader, authHeader)
	}
	if siteHeader != "" {
		req.Header.Set(SiteIDHeader, siteHeader)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var body map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func msgOf(body map[string]interface{}) string {
	if v, ok := body["msg"].(string); ok {
		return v
	}
	return ""
}

// ── J1 / J2：非 ctf_ 前缀必须走 v1.8.0 的 JWT 链路 ─────────────

// TestTokenOrJWTNonTokenPrefixNeverTouchesValidator J1 判据。
//
// 任何不以 ctf_ 开头的 Authorization（含缺头 / 非 Bearer / 普通 JWT）都**不得**
// 调用 tokenValidator —— 这是"JWT 路径没被 v1.9 改动过"的唯一硬判据。
func TestTokenOrJWTNonTokenPrefixNeverTouchesValidator(t *testing.T) {
	userID := uuid.New()

	tests := []struct {
		name            string
		authHeader      string
		getter          *fakeGetter
		wantGetterCalls int32 // 缺头 / 非 Bearer 时 JWTAuth 在取 claims 之前就 401 了
	}{
		{
			name:            "missing header",
			authHeader:      "",
			getter:          &fakeGetter{claims: &Claims{UserID: userID}},
			wantGetterCalls: 0,
		},
		{
			name:            "non-Bearer scheme",
			authHeader:      "Basic dXNlcjpwYXNz",
			getter:          &fakeGetter{claims: &Claims{UserID: userID}},
			wantGetterCalls: 0,
		},
		{
			name:            "Bearer with empty value",
			authHeader:      "Bearer ",
			getter:          &fakeGetter{claims: &Claims{UserID: userID}},
			wantGetterCalls: 1,
		},
		{
			name:            "ordinary JWT",
			authHeader:      "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig",
			getter:          &fakeGetter{claims: &Claims{UserID: userID}},
			wantGetterCalls: 1,
		},
		{
			name:            "jwt-looking but failing claims",
			authHeader:      "Bearer not-a-jwt",
			getter:          &fakeGetter{err: errors.New("signature is invalid")},
			wantGetterCalls: 1,
		},
		{
			name:            "prefix inside token but not at start",
			authHeader:      "Bearer xx_ctf_abcdef",
			getter:          &fakeGetter{claims: &Claims{UserID: userID}},
			wantGetterCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := &fakeTokenValidator{token: &model.APIToken{ID: uuid.New(), SiteID: uuid.New()}}
			r := newTestRouter(tt.getter, validator, nil)

			doRequest(t, r, tt.authHeader, "")

			if got := validator.validateCount(); got != 0 {
				t.Fatalf("tokenValidator.ValidateForAuth calls = %d, want 0（非 ctf_ 前缀必须零调用）", got)
			}
			if got := validator.touchCount(); got != 0 {
				t.Fatalf("tokenValidator.TouchLastUsed calls = %d, want 0", got)
			}
			if got := tt.getter.callCount(); got != tt.wantGetterCalls {
				t.Fatalf("claimsGetter.GetClaims calls = %d, want %d（必须原样走 JWTAuth）", got, tt.wantGetterCalls)
			}
		})
	}
}

// TestTokenOrJWTJWTErrorParity J2 判据：非 ctf_ 前缀的错误链路与 v1.8.0 逐字一致。
func TestTokenOrJWTJWTErrorParity(t *testing.T) {
	tests := []struct {
		name       string
		authHeader string
		getter     *fakeGetter
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "缺头 → missing authorization header",
			authHeader: "",
			getter:     &fakeGetter{claims: &Claims{UserID: uuid.New()}},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "missing authorization header",
		},
		{
			name:       "非 Bearer 前缀 → invalid authorization format",
			authHeader: "Token abc",
			getter:     &fakeGetter{claims: &Claims{UserID: uuid.New()}},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "invalid authorization format",
		},
		{
			name:       "Bearer not-a-jwt → invalid token",
			authHeader: "Bearer not-a-jwt",
			getter:     &fakeGetter{err: errors.New("token is malformed")},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "invalid token",
		},
		{
			name:       "过期 JWT → token expired",
			authHeader: "Bearer expired-jwt",
			getter:     &fakeGetter{err: jwt.ErrTokenExpired},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "token expired",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := &fakeTokenValidator{token: &model.APIToken{ID: uuid.New(), SiteID: uuid.New()}}
			r := newTestRouter(tt.getter, validator, nil)

			status, body := doRequest(t, r, tt.authHeader, "")

			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", status, tt.wantStatus)
			}
			if msg := msgOf(body); msg != tt.wantMsg {
				t.Fatalf("msg = %q, want %q", msg, tt.wantMsg)
			}
			if validator.validateCount() != 0 {
				t.Fatalf("非 ctf_ 请求调用了 tokenValidator")
			}
		})
	}
}

// TestTokenOrJWTJWTStillSucceeds 回归：JWT 通道成功路径照旧（写 claims + user + site_id）。
func TestTokenOrJWTJWTStillSucceeds(t *testing.T) {
	userID := uuid.New()
	siteID := uuid.New()
	getter := &fakeGetter{claims: &Claims{UserID: userID}}
	r := newTestRouter(getter, &fakeTokenValidator{}, nil)

	status, body := doRequest(t, r, "Bearer a-valid-jwt", siteID.String())

	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if body["has_claims"] != true {
		t.Errorf("JWT 通道必须写 claims（v1.8.0 行为）")
	}
	if body["has_user"] != true {
		t.Errorf("JWT 通道必须写 \"user\"（v1.8.0 行为）")
	}
	if body["site_id"] != siteID.String() {
		t.Errorf("site_id = %v, want %s", body["site_id"], siteID.String())
	}
	// JWT 通道不产生 TokenContext
	if _, exists := body["token_id"]; exists {
		t.Errorf("JWT 通道不应写 TokenContext")
	}
}

// ── Token 通道 ──────────────────────────────────────────────

// newToken 造一张测试用 Token
func newToken(siteID uuid.UUID, scopes []string, createdBy *uuid.UUID) *model.APIToken {
	expires := time.Now().Add(24 * time.Hour)
	return &model.APIToken{
		ID:          uuid.New(),
		SiteID:      siteID,
		Name:        "mcp-agent",
		Status:      model.TokenStatusActive,
		Scopes:      model.StringArray(scopes),
		CreatedBy:   createdBy,
		ExpiresTime: &expires,
	}
}

// TestTokenOrJWTTokenChannelAccepted Token 通道成功路径：
// 写 TokenContext + Actor + 回填 site_id，且**不**写 claims / "user"（§5.7 不变量 1/3）。
func TestTokenOrJWTTokenChannelAccepted(t *testing.T) {
	siteID := uuid.New()
	ownerID := uuid.New()
	tok := newToken(siteID, []string{model.ScopeRead}, &ownerID)

	validator := &fakeTokenValidator{token: tok}
	r := newTestRouter(&fakeGetter{err: errors.New("must not be called")}, validator, nil)

	status, body := doRequest(t, r, "Bearer ctf_abcdef0123456789", "")

	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200（body=%v）", status, body)
	}
	if body["token_id"] != tok.ID.String() {
		t.Errorf("token_id = %v, want %s", body["token_id"], tok.ID.String())
	}
	// 不变量 3：Token 请求永远带 site_id（此例没传 X-Site-ID → 必须回填 token 站点）
	if body["site_id"] != siteID.String() {
		t.Errorf("site_id = %v, want %s（缺省必须回填 token.site_id）", body["site_id"], siteID.String())
	}
	// 不变量 1：不写 claims、不写 "user"
	if body["has_claims"] != false {
		t.Errorf("Token 通道不得写 claims")
	}
	if body["has_user"] != false {
		t.Errorf("Token 通道不得写 \"user\"（禁止伪造人类身份）")
	}
	if validator.validateCount() != 1 {
		t.Errorf("ValidateForAuth calls = %d, want 1", validator.validateCount())
	}
	if validator.touchCount() != 1 {
		t.Errorf("TouchLastUsed calls = %d, want 1", validator.touchCount())
	}
}

// TestTokenChannelSiteBinding §5.4 站点绑定矩阵的前三行。
func TestTokenChannelSiteBinding(t *testing.T) {
	siteID := uuid.New()
	otherSite := uuid.New()
	tok := newToken(siteID, []string{model.ScopeRead}, nil)

	tests := []struct {
		name       string
		siteHeader string
		wantStatus int
		wantMsg    string
		wantSite   string
	}{
		{
			name:       "无 X-Site-ID → 回填 token 站点",
			siteHeader: "",
			wantStatus: http.StatusOK,
			wantSite:   siteID.String(),
		},
		{
			name:       "X-Site-ID == token 站点 → 正常",
			siteHeader: siteID.String(),
			wantStatus: http.StatusOK,
			wantSite:   siteID.String(),
		},
		{
			name:       "X-Site-ID != token 站点 → 403 site mismatch",
			siteHeader: otherSite.String(),
			wantStatus: http.StatusForbidden,
			wantMsg:    "site mismatch: this token is bound to site " + siteID.String(),
		},
		{
			name:       "X-Site-ID 非法 UUID → 400",
			siteHeader: "not-a-uuid",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "invalid X-Site-ID header",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := &fakeTokenValidator{token: tok}
			r := newTestRouter(&fakeGetter{}, validator, nil)

			status, body := doRequest(t, r, "Bearer ctf_0123456789abcdef", tt.siteHeader)

			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (msg=%q)", status, tt.wantStatus, msgOf(body))
			}
			if tt.wantMsg != "" && msgOf(body) != tt.wantMsg {
				t.Fatalf("msg = %q, want %q", msgOf(body), tt.wantMsg)
			}
			if tt.wantSite != "" && body["site_id"] != tt.wantSite {
				t.Fatalf("site_id = %v, want %s", body["site_id"], tt.wantSite)
			}
		})
	}
}

// TestTokenChannelRejections Token 校验失败的两个 401 文案 + 未注入 validator 的 fail-closed。
func TestTokenChannelRejections(t *testing.T) {
	tests := []struct {
		name       string
		tokens     tokenValidator
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "token 过期 → 401 token expired",
			tokens:     &fakeTokenValidator{err: model.ErrTokenAuthExpired},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "token expired",
		},
		{
			name:       "包装过的过期错误（%w）仍识别",
			tokens:     &fakeTokenValidator{err: wrapErr(model.ErrTokenAuthExpired, "expired at 2026-01-01")},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "token expired",
		},
		{
			name:       "token 无效 → 401 invalid token",
			tokens:     &fakeTokenValidator{err: model.ErrTokenAuthInvalid},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "invalid token",
		},
		{
			name:       "token 不存在 → 401 invalid token",
			tokens:     &fakeTokenValidator{err: wrapErr(model.ErrTokenAuthInvalid, "lookup failed: record not found")},
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "invalid token",
		},
		{
			name:       "validator 未注入 → fail-closed 401",
			tokens:     nil,
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "token auth is not configured",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRouter(&fakeGetter{}, tt.tokens, nil)

			status, body := doRequest(t, r, "Bearer ctf_0123456789abcdef", "")

			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", status, tt.wantStatus)
			}
			if msg := msgOf(body); msg != tt.wantMsg {
				t.Fatalf("msg = %q, want %q", msg, tt.wantMsg)
			}
		})
	}
}

// wrapErr 模拟 service.ValidateForAuth 的 `fmt.Errorf("%w: …")` 包装
func wrapErr(sentinel error, detail string) error {
	return &wrappedError{sentinel: sentinel, detail: detail}
}

type wrappedError struct {
	sentinel error
	detail   string
}

func (e *wrappedError) Error() string { return e.sentinel.Error() + ": " + e.detail }
func (e *wrappedError) Unwrap() error { return e.sentinel }

// ── RequirePermission 的 Token 分支 ──────────────────────────

// TestRequirePermissionTokenBranch 白名单 / scope 两道路径 + 不触碰 permissionChecker。
//
// 这里的 checker 直接传 nil：若 Token 分支误去查 RBAC 会立刻 panic —— 等于把
// "Token 判定必须在读 claims 之前、且不碰 checker"编码成了断言。
func TestRequirePermissionTokenBranch(t *testing.T) {
	tests := []struct {
		name       string
		scopes     []string
		path       string
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "有 read scope → 放行 entry:read",
			scopes:     []string{model.ScopeRead},
			path:       "/protected/read",
			wantStatus: http.StatusOK,
		},
		{
			name:       "写类 scope 蕴含 read → 放行 entry:read",
			scopes:     []string{model.ScopeWriteDraft},
			path:       "/protected/read",
			wantStatus: http.StatusOK,
		},
		{
			// 5 个合法 scope 里 4 个写类都蕴含 read，所以「缺 read」只能来自
			// DB 脏值（历史行 / 手工改库）—— 脏值不匹配任何 scope → fail-closed。
			name:       "未知 scope 值（DB 脏值）→ 403 lacks required scope",
			scopes:     []string{"bogus"},
			path:       "/protected/read",
			wantStatus: http.StatusForbidden,
			wantMsg:    "token lacks required scope: read (required by entry:read)",
		},
		{
			name:       "空 scope 集合 → 403 lacks required scope",
			scopes:     []string{},
			path:       "/protected/read",
			wantStatus: http.StatusForbidden,
			wantMsg:    "token lacks required scope: read (required by entry:read)",
		},
		{
			name:       "管理面权限串（不在白名单）→ 403 cannot access",
			scopes:     []string{model.ScopeRead, model.ScopeWriteDraft, model.ScopePublish, model.ScopeDelete, model.ScopeSchemaWrite},
			path:       "/protected/admin",
			wantStatus: http.StatusForbidden,
			wantMsg:    "token cannot access users:read",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tok := newToken(uuid.New(), tt.scopes, nil)
			validator := &fakeTokenValidator{token: tok}
			// checker = nil：Token 分支若触碰 RBAC 就会 panic
			r := newTestRouter(&fakeGetter{}, validator, nil)

			status, body := doProtectedRequest(t, r, tt.path, "Bearer ctf_0123456789abcdef", "")

			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (msg=%q)", status, tt.wantStatus, msgOf(body))
			}
			if tt.wantMsg != "" && msgOf(body) != tt.wantMsg {
				t.Fatalf("msg = %q, want %q", msgOf(body), tt.wantMsg)
			}
		})
	}
}

// TestRequirePermissionJWTBranchUnchanged 回归：没有 TokenContext 时走 v1.8.0 的 claims 路径。
func TestRequirePermissionJWTBranchUnchanged(t *testing.T) {
	t.Run("无 claims → 401 unauthorized", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.GET("/protected/read", RequirePermission(&fakeChecker{}, "entry:read"), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/protected/read", nil))

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", w.Code)
		}
		var body map[string]interface{}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if msgOf(body) != "unauthorized" {
			t.Fatalf("msg = %q, want %q", msgOf(body), "unauthorized")
		}
	})

	t.Run("claims 通过 checker → 200", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(ClaimsContextKey, &Claims{UserID: uuid.New()})
			c.Next()
		})
		r.GET("/protected/read", RequirePermission(&fakeChecker{allow: true}, "entry:read"), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/protected/read", nil))

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	})

	t.Run("claims 被 checker 拒绝 → 403 permission denied", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(ClaimsContextKey, &Claims{UserID: uuid.New()})
			c.Next()
		})
		r.GET("/protected/read", RequirePermission(&fakeChecker{allow: false}, "entry:read"), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/protected/read", nil))

		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", w.Code)
		}
	})
}

type fakeChecker struct {
	allow bool
	calls int32
}

func (c *fakeChecker) HasPermission(ctx context.Context, userID uuid.UUID, isSuperAdmin bool, permission string) (bool, error) {
	atomic.AddInt32(&c.calls, 1)
	return c.allow, nil
}

// TestSuperAdminOnlyRejectsToken super admin 网关的 Token 防御（§5.3 F39）。
func TestSuperAdminOnlyRejectsToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(model.TokenContextKey, &model.TokenContext{TokenID: uuid.New(), SiteID: uuid.New(),
			Scopes: []string{model.ScopeRead, model.ScopeWriteDraft, model.ScopePublish, model.ScopeDelete, model.ScopeSchemaWrite}})
		c.Next()
	})
	r.GET("/sa", SuperAdminOnly(), func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sa", nil))

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（Token 不是超级管理员）", w.Code)
	}
}

// ── actor 语义（§5.5）────────────────────────────────────────

// TestGetActorActorUserID actor 取法：Token 责任人可空，JWT 与 v1.8.0 同值。
func TestGetActorActorUserID(t *testing.T) {
	owner := uuid.New()
	tokenID := uuid.New()
	userID := uuid.New()

	t.Run("Token 通道：Actor.UserID = 责任人，GetActorUserID = 责任人", func(t *testing.T) {
		c := newTestContext()
		c.Set(model.TokenContextKey, &model.TokenContext{TokenID: tokenID, SiteID: uuid.New(), Name: "mcp-agent", CreatedBy: &owner})
		c.Set(ActorContextKey, model.Actor{Type: model.ActorToken, ID: tokenID, UserID: &owner, Name: "mcp-agent"})

		actor, ok := GetActor(c)
		if !ok {
			t.Fatalf("GetActor ok = false, want true")
		}
		if actor.Type != model.ActorToken || actor.ID != tokenID {
			t.Fatalf("actor = %+v, want type=token id=%s", actor, tokenID)
		}
		got := GetActorUserID(c)
		if got == nil || *got != owner {
			t.Fatalf("GetActorUserID = %v, want %s（责任人，不是 token id）", got, owner)
		}
		if *got == tokenID {
			t.Fatalf("GetActorUserID 返回了 token id —— 绝不允许")
		}
	})

	t.Run("Token 通道无责任人：ok=true 且 GetActorUserID = nil", func(t *testing.T) {
		c := newTestContext()
		c.Set(model.TokenContextKey, &model.TokenContext{TokenID: tokenID, SiteID: uuid.New()})
		c.Set(ActorContextKey, model.Actor{Type: model.ActorToken, ID: tokenID})

		if _, ok := GetActor(c); !ok {
			t.Fatalf("GetActor ok = false, want true（无责任人也必须能写审计）")
		}
		if got := GetActorUserID(c); got != nil {
			t.Fatalf("GetActorUserID = %v, want nil", got)
		}
	})

	t.Run("JWT 通道：GetActorUserID = claims.UserID（与 GetUserID 同值）", func(t *testing.T) {
		c := newTestContext()
		c.Set(ClaimsContextKey, &Claims{UserID: userID})
		c.Set(UserContextKey, userID)

		actor, ok := GetActor(c)
		if !ok || actor.Type != model.ActorUser || actor.ID != userID {
			t.Fatalf("GetActor = %+v ok=%v, want user actor %s", actor, ok, userID)
		}
		if actor.UserID == nil || *actor.UserID != userID {
			t.Fatalf("actor.UserID = %v, want %s", actor.UserID, userID)
		}
		got := GetActorUserID(c)
		if got == nil || *got != userID {
			t.Fatalf("GetActorUserID = %v, want %s", got, userID)
		}
	})

	t.Run("两者都没有：GetActor ok=false，GetActorUserID = nil", func(t *testing.T) {
		c := newTestContext()
		if _, ok := GetActor(c); ok {
			t.Fatalf("GetActor ok = true, want false")
		}
		if got := GetActorUserID(c); got != nil {
			t.Fatalf("GetActorUserID = %v, want nil", got)
		}
	})
}

// newTestContext 构造一个空的 gin 测试上下文（不经过任何中间件）
func newTestContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/admin/api/v1/content/entries", nil)
	return c
}

// TestGetTokenContextNilWhenAbsent JWT 请求下 GetTokenContext 必须为 nil（分派依据）。
func TestGetTokenContextNilWhenAbsent(t *testing.T) {
	c := newTestContext()
	if tc := GetTokenContext(c); tc != nil {
		t.Fatalf("GetTokenContext = %+v, want nil", tc)
	}
	// 类型不符也不能 panic
	c.Set(model.TokenContextKey, "not-a-token-context")
	if tc := GetTokenContext(c); tc != nil {
		t.Fatalf("GetTokenContext = %+v, want nil（类型不符按未鉴权处理）", tc)
	}
}

// TestTokenContextScopesNormalized DB 里的 scopes 进入上下文时被规范化（写类蕴含 read + 排序）。
func TestTokenContextScopesNormalized(t *testing.T) {
	tok := newToken(uuid.New(), []string{model.ScopeWriteDraft, model.ScopeRead, model.ScopeRead}, nil)
	r := newTestRouter(&fakeGetter{}, &fakeTokenValidator{token: tok}, nil)

	status, body := doRequest(t, r, "Bearer ctf_0123456789abcdef", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}

	raw, ok := body["scopes"].([]interface{})
	if !ok {
		t.Fatalf("scopes 未出现在响应体（%v）", body["scopes"])
	}
	got := make([]string, 0, len(raw))
	for _, v := range raw {
		got = append(got, v.(string))
	}
	want := []string{model.ScopeRead, model.ScopeWriteDraft}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("scopes = %v, want %v（去重 + 按 ScopeOrder 排序）", got, want)
	}
}
