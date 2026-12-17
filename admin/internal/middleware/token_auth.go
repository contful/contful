// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"github.com/contful/contful/admin/internal/model"
)

// TokenPrefix API Token 明文前缀。
//
// 必须与 service.TokenPrefix（service/token.go）保持一致，但**不能**在此 import
// service —— service/audit.go 要 import middleware（取 GetActor），
// middleware→service 会构成 import cycle（arch §7 依赖方向）。
const TokenPrefix = "ctf_"

// tokenLogLen 日志里最多打印多少个明文字符（沿用 openapi 的截断做法）
const tokenLogLen = 10

// tokenValidator Token 校验接口：让 middleware 不依赖 service
// （与 claimsGetter / permissionChecker 同一手法）。
//
// 两个方法的副作用边界刻意为：
//   - ValidateForAuth：**只读**，不写库（鉴权基线，失败不产生任何副作用）
//   - TouchLastUsed ：节流 + 异步写 last_used_time / last_used_ip，不阻塞请求
//
// 错误哨兵定义在 model（model.ErrTokenAuthInvalid / model.ErrTokenAuthExpired），
// 同样是为了不让 middleware 依赖 service。
type tokenValidator interface {
	ValidateForAuth(ctx context.Context, rawToken string) (*model.APIToken, error)
	TouchLastUsed(ctx context.Context, t *model.APIToken, ip string)
}

// tokenRateLimiter Token 通道（按 token id）限流接口（v1.9.1 ②，F38）。
//
// 抽成接口的两个理由：
//  1. 限流判定要有**注入点**——*RateLimiter 依赖 Redis，单测注入 fake 才能覆盖
//     「超限 429 / 未超限放行 / Redis 故障 fail-open」三条分支（本包不许引 miniredis）；
//  2. 契约要显式：err != nil 表示「限流器不可用」，调用方**必须 fail-open（放行）**。
type tokenRateLimiter interface {
	AllowToken(ctx context.Context, tokenID uuid.UUID) (bool, error)
}

// TokenOrJWT 双通道鉴权分派（v1.9，arch §5.2）。
//
//	Authorization 去掉 "Bearer " 后以 ctf_ 开头 → Token 通道（tokenAuth）
//	其余（缺头 / 非 Bearer / 普通 JWT）      → 既有 JWT 通道（JWTAuth）
//
// JWT 路径 bit-for-bit 不变的关键：这里调用的是**同一个 JWTAuth(getter)** 闭包，
// 一行 JWT 逻辑都没有被复制或改写（arch §5.8 J1/J2/J3）。
//
// limiter（v1.9.1 ②）只作用于 Token 通道，且**在鉴权成功之后**才判定（限流键是
// token id，只有通过校验才拿得到）。传 nil 等于不限流（单测 / 裁剪构建）。
func TokenOrJWT(getter claimsGetter, tokens tokenValidator, limiter tokenRateLimiter) gin.HandlerFunc {
	jwt := JWTAuth(getter) // ← 既有函数，原样取用
	return func(c *gin.Context) {
		raw := bearerRaw(c) // "" 表示缺头 / 格式不对 / 空 token
		if raw == "" || !strings.HasPrefix(raw, TokenPrefix) {
			// 逐字走 v1.8.0 逻辑（含它的 401 文案），jwt(c) 内部已 c.Next()
			jwt(c)
			return
		}
		tokenAuth(c, tokens, limiter)
	}
}

// bearerRaw 提取 Authorization 里 Bearer 之后的部分；缺头 / 格式不对 / 空值返回 ""。
//
// 返回 "" 时调用方一律走 JWTAuth，由它产出 v1.8.0 的原始 401 文案
// （missing authorization header / invalid authorization format），
// 保证非 ctf_ 请求的错误链路零变化（arch §5.8 J2）。
func bearerRaw(c *gin.Context) string {
	authHeader := c.GetHeader(AuthorizationHeader)
	if authHeader == "" || !strings.HasPrefix(authHeader, BearerPrefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(authHeader, BearerPrefix))
}

// tokenAuth Token 分支（arch §5.2）。
//
// 不写 claims、不写 "user"：Token 通道绝不伪造人类身份。
func tokenAuth(c *gin.Context, tokens tokenValidator, limiter tokenRateLimiter) {
	if tokens == nil {
		// 未注入（单测 / 裁剪构建）→ fail-closed
		abort401(c, "token auth is not configured")
		return
	}

	raw := bearerRaw(c)
	tok, err := tokens.ValidateForAuth(c.Request.Context(), raw)
	if err != nil {
		if errors.Is(err, model.ErrTokenAuthExpired) {
			abort401(c, "token expired")
			return
		}
		log.Debug().Err(err).Str("token_prefix", truncateToken(raw)).Msg("invalid token (admin channel)")
		abort401(c, "invalid token")
		return
	}

	// Token 通道限流（v1.9.1 ②，F38）：按 **token id** 而不是 IP。
	//
	// 为什么在这里（而不是一个独立的 gin 中间件）：
	//   - 限流键是 token id，只有 ValidateForAuth 通过之后才拿得到；
	//   - 越早拒越好：被限流的请求不该再走站点绑定、写上下文、写 last_used。
	// 顺序契约：鉴权失败（401）优先于限流（429）—— 无效 token 不该消耗窗口配额。
	// fail-open：AllowToken 返回 err（Redis 挂）时放行，限流不能把通道打死。
	if limiter != nil {
		allowed, lerr := limiter.AllowToken(c.Request.Context(), tok.ID)
		switch {
		case lerr != nil:
			// fail-open：限流器不可用（Redis 挂）时放行，只记日志
			log.Warn().Err(lerr).Str("token_id", tok.ID.String()).
				Msg("token rate limiter unavailable, allowing request (fail-open)")
		case !allowed:
			log.Debug().Str("token_id", tok.ID.String()).Msg("token rate limit exceeded (admin channel)")
			abortTokenRateLimit(c, tokenRateLimitExceededMsg)
			return
		}
	}

	// 站点绑定（arch §5.4）：
	//   无 X-Site-ID       → 回填 token.site_id（JWT 通道行为不变，此处仅 Token 分支）
	//   X-Site-ID == token → 正常
	//   X-Site-ID != token → 403（统一 403，避免站点存在性探测）
	//   X-Site-ID 非法     → 400（明确失败优于静默忽略）
	if hdr := c.GetHeader(SiteIDHeader); hdr != "" {
		sid, perr := uuid.Parse(hdr)
		if perr != nil {
			abort400(c, "invalid X-Site-ID header")
			return
		}
		if sid != tok.SiteID {
			abort403(c, "site mismatch: this token is bound to site "+tok.SiteID.String())
			return
		}
		c.Set(SiteContextKey, sid)
	} else {
		c.Set(SiteContextKey, tok.SiteID)
	}

	tc := &model.TokenContext{
		TokenID:   tok.ID,
		SiteID:    tok.SiteID,
		Name:      tok.Name,
		Scopes:    normalizedScopes(tok.Scopes),
		CreatedBy: tok.CreatedBy,
		ExpiresAt: tok.ExpiresTime,
	}
	c.Set(model.TokenContextKey, tc)

	// 操作主体（§5.5 / §7）：责任人可为 nil —— 审计仍然必须写行
	c.Set(ActorContextKey, model.Actor{
		Type:   model.ActorToken,
		ID:     tok.ID,
		UserID: tok.CreatedBy,
		Name:   tok.Name,
	})

	log.Debug().
		Str("token_id", tok.ID.String()).
		Str("site_id", tok.SiteID.String()).
		Msg("token authenticated (admin channel)")

	// last_used 节流更新（内部 1 分钟节流 + 异步，不阻塞）
	tokens.TouchLastUsed(c.Request.Context(), tok, c.ClientIP())

	c.Next()
}

// GetTokenContext 取出 admin 侧的 TokenContext（无则 nil）。
// 只有 Token 通道会写它 —— JWT 通道下恒为 nil（RequirePermission / canPublish 据此分派）。
func GetTokenContext(c *gin.Context) *model.TokenContext {
	val, exists := c.Get(model.TokenContextKey)
	if !exists {
		return nil
	}
	tc, ok := val.(*model.TokenContext)
	if !ok {
		return nil
	}
	return tc
}

// normalizedScopes 把 DB 里的 scopes 规范化为判定口径（去重 + 排序 + 写类蕴含 read）。
//
// 规范化失败（脏值 / 空集合）时返回原样副本：HasScope 判定自身对「写类蕴含 read」
// 有兜底，而未知值不匹配任何 scope → fail-closed，不会静默放大权限。
func normalizedScopes(in model.StringArray) []string {
	if out, err := model.NormalizeScopes([]string(in)); err == nil && len(out) > 0 {
		return out
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// truncateToken 安全截断 Token 明文用于日志（绝不打印完整 Token）
func truncateToken(raw string) string {
	if len(raw) > tokenLogLen {
		return raw[:tokenLogLen] + "..."
	}
	return raw
}

// abort400 400 中止（admin 信封 {code,msg}，与 middleware.BadRequest 同构）
func abort400(c *gin.Context, msg string) {
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "msg": msg})
}

// abort401 401 中止
func abort401(c *gin.Context, msg string) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": http.StatusUnauthorized, "msg": msg})
}

// abort403 403 中止
func abort403(c *gin.Context, msg string) {
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": http.StatusForbidden, "msg": msg})
}
