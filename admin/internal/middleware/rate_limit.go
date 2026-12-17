// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package middleware

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/contful/contful/admin/internal/model"
)

// 限流 key 前缀（与 openapi 的 ratelimit:openapi: 同一命名约定，便于运维一眼分清通道）。
const (
	// rateLimitKeyPrefix 全局限流 key 前缀
	rateLimitKeyPrefix = "ratelimit:admin:"
	// tokenRateLimitKeyPrefix Token 通道的限流 key 前缀：
	// key = ratelimit:admin:token:<tokenID>（按**凭据身份**限流，不是按 IP ——
	// 一个 token 背后可能是一台被授权的自动化服务器，也可能是一个泄漏的凭据）。
	tokenRateLimitKeyPrefix = rateLimitKeyPrefix + "token:"
)

// Token 通道限流默认阈值（v1.9.1 ②，F38）。
const (
	// DefaultTokenRateLimitPerMinute 每个 token 每分钟允许的请求数。
	//
	// 60/min 的口径：MCP（stdio 本地进程）与 CLI 的正常用法是「一次操作 2–3 个请求」
	// （read-modify-write 的 update_entry 就是 GET+PUT+GET），60 足够；再高就失去了
	// 「一个失控的 agent / 泄漏的 token 打爆 admin」的防护意义。
	DefaultTokenRateLimitPerMinute = 60
	// DefaultTokenRateLimitWindow 限流滑动窗口长度
	DefaultTokenRateLimitWindow = time.Minute
)

// EnvTokenRateLimit Token 通道阈值的环境变量覆盖（每 token 每分钟请求数）。
//
// 只认正整数：空 / 非数字 / <= 0 一律回落 DefaultTokenRateLimitPerMinute。
// 之所以走 env 而不是 config.yaml：这是运维侧的紧急旋钮（线上发现某个 agent 打爆
// admin 时改 env 重启即可），加进 viper 配置结构体反而要多维护一份默认值与校验。
const EnvTokenRateLimit = "CONTFUL_ADMIN_TOKEN_RATE_LIMIT"

// RateLimiter Admin API 限流中间件（Redis ZSET 滑动窗口，fail-open）
type RateLimiter struct {
	rdb *redis.Client

	// tokenMax / tokenWindow Token 通道（按 token id）的阈值。
	// 零值会被 NewRateLimiter 填成默认值（60/min），见 tokenRateLimitFromEnv。
	tokenMax    int
	tokenWindow time.Duration
}

// NewRateLimiter 创建限流中间件。
//
// rdb 为 nil 时所有限流判定一律放行（fail-open）—— 与「Redis 故障放行」同一口径，
// 也让不依赖 Redis 的单测能直接构造一个可用的 *RateLimiter。
func NewRateLimiter(rdb *redis.Client) *RateLimiter {
	return &RateLimiter{
		rdb:         rdb,
		tokenMax:    tokenRateLimitFromEnv(),
		tokenWindow: DefaultTokenRateLimitWindow,
	}
}

// tokenRateLimitFromEnv 读 CONTFUL_ADMIN_TOKEN_RATE_LIMIT（每 token 每分钟请求数）。
func tokenRateLimitFromEnv() int {
	raw := strings.TrimSpace(os.Getenv(EnvTokenRateLimit))
	if raw == "" {
		return DefaultTokenRateLimitPerMinute
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return DefaultTokenRateLimitPerMinute
	}
	return n
}

// LoginRateLimit 登录接口限流：5次/分钟/IP
func (rl *RateLimiter) LoginRateLimit() gin.HandlerFunc {
	return rl.rateLimitByIP(5, time.Minute, "login")
}

// rateLimitByIP 基于 IP 的滑动窗口限流
func (rl *RateLimiter) rateLimitByIP(maxRequests int, window time.Duration, limitType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := rateLimitKeyPrefix + limitType + ":" + getClientIP(c)

		allowed, err := rl.allowByKey(c.Request.Context(), key, maxRequests, window)
		if err != nil || allowed {
			// Redis 故障时允许请求通过（fail open）
			c.Next()
			return
		}

		c.JSON(http.StatusTooManyRequests, gin.H{
			"code":    429,
			"message": "请求过于频繁，请稍后再试",
		})
		c.Abort()
	}
}

// allowByKey 滑动窗口限流的核心实现（Redis ZSET）。所有限流动作都走这里。
//
// 返回 (是否放行, 错误)：
//   - err != nil → Redis 不可用。**调用方必须 fail-open（放行）**，限流不是业务事实，
//     不能因为 Redis 抖动把整条通道打死；
//   - allowed == false → 窗口内请求数已超过 maxRequests。
//
// 入参与出参都不碰 gin.Context，因此可以被「中间件」和「鉴权成功后的内联调用」共用。
func (rl *RateLimiter) allowByKey(ctx context.Context, key string, maxRequests int, window time.Duration) (bool, error) {
	if rl == nil || rl.rdb == nil {
		return true, nil // 未配置 Redis → fail-open
	}
	if maxRequests <= 0 || window <= 0 {
		return true, nil
	}

	now := time.Now().UnixNano()
	windowStart := now - window.Nanoseconds()

	pipe := rl.rdb.Pipeline()
	pipe.ZRemRangeByScore(ctx, key, "0", strconv.FormatInt(windowStart, 10))
	pipe.ZAdd(ctx, key, redis.Z{Score: float64(now), Member: strconv.FormatInt(now, 10)})
	pipe.ZCard(ctx, key)
	pipe.Expire(ctx, key, window)

	results, err := pipe.Exec(ctx)
	if err != nil {
		return true, err
	}
	card, ok := results[2].(*redis.IntCmd)
	if !ok {
		return true, nil
	}
	return card.Val() <= int64(maxRequests), nil
}

// AllowToken 判定某个 token 本次请求是否放行（v1.9.1 ②，F38）。
//
// 实现 tokenRateLimiter 接口，供 tokenAuth 在**鉴权成功之后**内联调用
// （token id 只有通过了校验才存在，所以限流只能放在那一步之后）。
//
// 阈值/窗口取 RateLimiter 自身配置（默认 60 次/分钟/token，可用
// CONTFUL_ADMIN_TOKEN_RATE_LIMIT 覆盖）；Redis 故障时返回 (true, err)，调用方放行。
func (rl *RateLimiter) AllowToken(ctx context.Context, tokenID uuid.UUID) (bool, error) {
	if rl == nil || rl.rdb == nil {
		return true, nil
	}
	maxRequests := rl.tokenMax
	if maxRequests <= 0 {
		maxRequests = DefaultTokenRateLimitPerMinute
	}
	window := rl.tokenWindow
	if window <= 0 {
		window = DefaultTokenRateLimitWindow
	}
	return rl.allowByKey(ctx, tokenRateLimitKey(tokenID), maxRequests, window)
}

// TokenRateLimit 按 token id 限流的 gin 中间件形态（v1.9.1 ②）。
//
// 与 AllowToken 共用 allowByKey 与同一个 key（ratelimit:admin:token:<tokenID>）；
// 区别只是判定时机：本中间件从 gin 上下文里取 TokenContext，因此**必须挂在
// TokenOrJWT 之后**。没有 TokenContext 的请求（JWT 通道）一律放行 ——
// R1 回归：JWT 通道的行为一个字节都不变。
//
// 生产装配里 admin 用的是 tokenAuth 内的内联判定（AllowToken）——因为限流必须发生在
// 「token id 已知」之后、且越早越省（被限流的请求不该再写 last_used）。本函数保留为
// 公开入口：需要给某条路由单独加更严阈值时，直接 `dualAuth.Use(rl.TokenRateLimit(10, time.Minute))` 即可。
func (rl *RateLimiter) TokenRateLimit(maxRequests int, window time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		tc := GetTokenContext(c)
		if tc == nil {
			c.Next() // JWT 通道 / 未鉴权请求：不受 Token 限流约束
			return
		}
		allowed, err := rl.allowByKey(c.Request.Context(), tokenRateLimitKey(tc.TokenID), maxRequests, window)
		if err != nil || allowed {
			c.Next()
			return
		}
		abortTokenRateLimit(c, tokenRateLimitMessage(maxRequests, window))
	}
}

// tokenRateLimitKey Token 通道的限流 key。
func tokenRateLimitKey(tokenID uuid.UUID) string {
	return tokenRateLimitKeyPrefix + tokenID.String()
}

// abortTokenRateLimit 429 中止（admin 信封 {code,msg}；code 用 model.CodeTooManyRequests=429）。
//
// ⚠️ 信封键是 msg 不是 message —— 与 admin 其它 4xx（abort400/abort401/abort403、
// model.NewErrorResponse）保持一致，消费端只解析一个键名。
func abortTokenRateLimit(c *gin.Context, msg string) {
	c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
		"code": model.CodeTooManyRequests,
		"msg":  msg,
	})
}

// tokenRateLimitMessage 超限文案（含阈值，便于消费端决定退避时长）。
func tokenRateLimitMessage(maxRequests int, window time.Duration) string {
	return "token rate limit exceeded: at most " + strconv.Itoa(maxRequests) +
		" requests per " + window.String() + " for this token"
}

// tokenRateLimitExceededMsg 不知道阈值时（内联判定走 AllowToken，阈值由 RateLimiter
// 自己持有）的通用超限文案。不编造数字，避免与实际阈值不一致。
const tokenRateLimitExceededMsg = "token rate limit exceeded: this token is sending too many requests, retry later"

// getClientIP 获取客户端真实 IP
func getClientIP(c *gin.Context) string {
	// 优先使用 X-Forwarded-For
	if xff := c.GetHeader("X-Forwarded-For"); xff != "" {
		// X-Forwarded-For: client, proxy1, proxy2
		parts := splitComma(xff)
		if len(parts) > 0 {
			return trimSpace(parts[0])
		}
	}
	// 其次使用 X-Real-IP
	if xrip := c.GetHeader("X-Real-IP"); xrip != "" {
		return xrip
	}
	// 最后使用直接连接的 IP
	return c.ClientIP()
}

// splitComma 分割逗号分隔的字符串
func splitComma(s string) []string {
	var parts []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			if start < i {
				parts = append(parts, s[start:i])
			}
			start = i + 1
		}
	}
	return parts
}

// trimSpace 去除前后空格
func trimSpace(s string) string {
	start := 0
	end := len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}
