// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9.1 ②（F38：admin Token 通道按 token id 限流）的判据测试。
//
// 守四件事：
//  1. 限流键是 **token id**，且发生在**鉴权成功之后**（无效 token 不消耗配额）；
//  2. 超限 → 429 + admin 信封 {code:429,msg}（**不是** {code,message}）；
//  3. fail-open：限流器报错（Redis 挂）时放行；
//  4. JWT 通道完全不受影响（R1 回归）—— 判据是「限流器零调用」。

// fakeTokenRateLimiter tokenRateLimiter 的替身。
type fakeTokenRateLimiter struct {
	allow bool
	err   error
	calls int32
	last  uuid.UUID
}

func (f *fakeTokenRateLimiter) AllowToken(_ context.Context, tokenID uuid.UUID) (bool, error) {
	atomic.AddInt32(&f.calls, 1)
	f.last = tokenID
	if f.err != nil {
		return f.allow, f.err
	}
	return f.allow, nil
}

func (f *fakeTokenRateLimiter) callCount() int { return int(atomic.LoadInt32(&f.calls)) }

// TestTokenChannelRateLimitExceeded 超限 → 429，且不产生任何后续副作用。
func TestTokenChannelRateLimitExceeded(t *testing.T) {
	siteID := uuid.New()
	tok := newToken(siteID, []string{model.ScopeRead}, nil)
	validator := &fakeTokenValidator{token: tok}
	limiter := &fakeTokenRateLimiter{allow: false}

	r := newTestRouterWithLimiter(&fakeGetter{}, validator, nil, limiter)

	status, body := doRequest(t, r, "Bearer ctf_0123456789abcdef", "")

	if status != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429（body=%v）", status, body)
	}
	// admin 信封：code + msg（**不是** message —— 与其余 4xx 一致）
	if body["code"] != float64(model.CodeTooManyRequests) {
		t.Errorf("code = %v, want %d", body["code"], model.CodeTooManyRequests)
	}
	if msg, ok := body["msg"].(string); !ok || msg == "" {
		t.Errorf("缺少 msg 字段（admin 信封是 {code,msg}，body=%v）", body)
	}
	if _, hasMessage := body["message"]; hasMessage {
		t.Errorf("信封误用了 message 键：body=%v", body)
	}
	// 限流在鉴权之后：token 已经被校验过（否则拿不到 token id）
	if validator.validateCount() != 1 {
		t.Errorf("ValidateForAuth calls = %d, want 1（限流必须在鉴权成功之后）", validator.validateCount())
	}
	// 被限流的请求不该写 last_used（越早拒越省）
	if validator.touchCount() != 0 {
		t.Errorf("TouchLastUsed calls = %d, want 0（429 之后不得再有副作用）", validator.touchCount())
	}
	if limiter.callCount() != 1 {
		t.Errorf("limiter calls = %d, want 1", limiter.callCount())
	}
	if limiter.last != tok.ID {
		t.Errorf("限流键 = %s, want token id %s（按 token id 限流，不是按 IP）", limiter.last, tok.ID)
	}
}

// TestTokenChannelRateLimitAllows 未超限 → 正常放行，且限流键是 token id。
func TestTokenChannelRateLimitAllows(t *testing.T) {
	siteID := uuid.New()
	tok := newToken(siteID, []string{model.ScopeRead}, nil)
	validator := &fakeTokenValidator{token: tok}
	limiter := &fakeTokenRateLimiter{allow: true}

	r := newTestRouterWithLimiter(&fakeGetter{}, validator, nil, limiter)

	status, body := doRequest(t, r, "Bearer ctf_0123456789abcdef", "")

	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200（body=%v）", status, body)
	}
	if limiter.callCount() != 1 || limiter.last != tok.ID {
		t.Errorf("限流判定 = (calls=%d, key=%s)，want (1, %s)", limiter.callCount(), limiter.last, tok.ID)
	}
	if validator.touchCount() != 1 {
		t.Errorf("TouchLastUsed calls = %d, want 1（放行路径行为不变）", validator.touchCount())
	}
}

// TestTokenChannelRateLimitFailOpen 限流器报错（Redis 挂）→ fail-open 放行。
func TestTokenChannelRateLimitFailOpen(t *testing.T) {
	tok := newToken(uuid.New(), []string{model.ScopeRead}, nil)
	validator := &fakeTokenValidator{token: tok}
	limiter := &fakeTokenRateLimiter{allow: false, err: context.DeadlineExceeded}

	r := newTestRouterWithLimiter(&fakeGetter{}, validator, nil, limiter)

	status, body := doRequest(t, r, "Bearer ctf_0123456789abcdef", "")

	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200（Redis 故障必须 fail-open，body=%v）", status, body)
	}
	if limiter.callCount() != 1 {
		t.Errorf("limiter calls = %d, want 1", limiter.callCount())
	}
}

// TestTokenChannelRateLimitHappensAfterAuth 无效 token → 401，且**不消耗**限流配额。
func TestTokenChannelRateLimitHappensAfterAuth(t *testing.T) {
	validator := &fakeTokenValidator{err: model.ErrTokenAuthInvalid}
	limiter := &fakeTokenRateLimiter{allow: false}

	r := newTestRouterWithLimiter(&fakeGetter{}, validator, nil, limiter)

	status, _ := doRequest(t, r, "Bearer ctf_0123456789abcdef", "")

	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401（鉴权失败优先于限流）", status)
	}
	if limiter.callCount() != 0 {
		t.Errorf("limiter calls = %d, want 0（401 的请求不该被限流器计数）", limiter.callCount())
	}
}

// TestJWTChannelNotRateLimited R1 回归：JWT 通道一字节不变 —— 限流器**零调用**。
func TestJWTChannelNotRateLimited(t *testing.T) {
	getter := &fakeGetter{claims: &Claims{UserID: uuid.New()}}
	validator := &fakeTokenValidator{token: newToken(uuid.New(), []string{model.ScopeRead}, nil)}
	// 限流器即使「超限」，也不能影响 JWT 请求
	limiter := &fakeTokenRateLimiter{allow: false}

	r := newTestRouterWithLimiter(getter, validator, nil, limiter)

	status, body := doRequest(t, r, "Bearer a-valid-jwt", "")

	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200（JWT 通道不受 Token 限流约束，body=%v）", status, body)
	}
	if limiter.callCount() != 0 {
		t.Errorf("limiter calls = %d, want 0（JWT 通道必须完全不受限流影响）", limiter.callCount())
	}
	if validator.validateCount() != 0 {
		t.Errorf("JWT 请求调用了 tokenValidator")
	}
}

// TestTokenChannelNoLimiterConfigured 未注入限流器（nil）→ 不限流，Token 通道照常放行。
func TestTokenChannelNoLimiterConfigured(t *testing.T) {
	tok := newToken(uuid.New(), []string{model.ScopeRead}, nil)
	r := newTestRouterWithLimiter(&fakeGetter{}, &fakeTokenValidator{token: tok}, nil, nil)

	status, _ := doRequest(t, r, "Bearer ctf_0123456789abcdef", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
}

// TestRateLimiterAllowTokenWithoutRedis 未配置 Redis（nil）→ fail-open（不阻断）。
//
// 这条同时是「Redis 故障放行」在真实 *RateLimiter 上的投影：rdb 为 nil 时所有判定
// 直接返回放行，不 panic。
func TestRateLimiterAllowTokenWithoutRedis(t *testing.T) {
	rl := NewRateLimiter(nil)
	if rl == nil {
		t.Fatal("NewRateLimiter(nil) 返回了 nil")
	}
	allowed, err := rl.AllowToken(context.Background(), uuid.New())
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !allowed {
		t.Error("allowed = false, want true（无 Redis 必须 fail-open）")
	}

	// nil 接收者同样安全（防止装配时漏传）
	var nilLimiter *RateLimiter
	if allowed, err := nilLimiter.AllowToken(context.Background(), uuid.New()); err != nil || !allowed {
		t.Errorf("(*RateLimiter)(nil).AllowToken = (%v, %v), want (true, nil)", allowed, err)
	}
}

// TestTokenRateLimitFromEnv CONTFUL_ADMIN_TOKEN_RATE_LIMIT 覆盖阈值（非法值回落默认）。
func TestTokenRateLimitFromEnv(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want int
	}{
		{name: "未设置 → 默认 60/min", raw: "", want: DefaultTokenRateLimitPerMinute},
		{name: "显式 120", raw: "120", want: 120},
		{name: "带空白", raw: "  30 ", want: 30},
		{name: "非数字 → 默认", raw: "abc", want: DefaultTokenRateLimitPerMinute},
		{name: "0 → 默认（不能用 0 关掉限流）", raw: "0", want: DefaultTokenRateLimitPerMinute},
		{name: "负数 → 默认", raw: "-5", want: DefaultTokenRateLimitPerMinute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvTokenRateLimit, tt.raw)
			if got := tokenRateLimitFromEnv(); got != tt.want {
				t.Fatalf("tokenRateLimitFromEnv() = %d, want %d（raw=%q）", got, tt.want, tt.raw)
			}
			rl := NewRateLimiter(nil)
			if rl.tokenMax != tt.want {
				t.Fatalf("NewRateLimiter.tokenMax = %d, want %d", rl.tokenMax, tt.want)
			}
			if rl.tokenWindow != DefaultTokenRateLimitWindow {
				t.Fatalf("tokenWindow = %v, want %v", rl.tokenWindow, DefaultTokenRateLimitWindow)
			}
		})
	}
}

// TestTokenRateLimitMiddlewareIgnoresJWTTokenContext 中间件形态：没有 TokenContext → 放行。
//
// TokenRateLimit 是「需要单独挂更严阈值」时的公开入口，它必须只认 TokenContext——
// JWT 请求（无 TokenContext）不能被它拦下。
func TestTokenRateLimitMiddlewareIgnoresJWTTokenContext(t *testing.T) {
	rl := NewRateLimiter(nil)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(rl.TokenRateLimit(1, time.Minute))
	r.GET("/x", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200（没有 TokenContext 的请求必须放行）", w.Code)
	}
}

// TestTokenRateLimitKeyUsesTokenID key 口径：ratelimit:admin:token:<tokenID>。
func TestTokenRateLimitKeyUsesTokenID(t *testing.T) {
	id := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	want := "ratelimit:admin:token:11111111-1111-4111-8111-111111111111"
	if got := tokenRateLimitKey(id); got != want {
		t.Fatalf("tokenRateLimitKey = %q, want %q", got, want)
	}
}
