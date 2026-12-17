// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/contful/contful/openapi/internal/model"
	"github.com/contful/contful/openapi/internal/service"
)

const (
	AuthorizationHeader = "Authorization"
	BearerPrefix        = "Bearer "
)

// TokenAuthMiddleware API Token 认证中间件
// 验证流程：
//  1. 从 Header 提取 Bearer Token
//  2. 校验格式（ctf_ 前缀 + 长度）
//  3. SHA-256 Hash 后查询数据库
//  4. 验证状态（未撤销、未过期）
//  5. 将 TokenContext 存入 Context
func TokenAuthMiddleware(tokenService *service.APITokenService, logger zerolog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader(AuthorizationHeader)
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "missing authorization header"))
			return
		}

		if !strings.HasPrefix(authHeader, BearerPrefix) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeInvalidToken, "invalid authorization format, expected: Bearer ctf_xxxxx"))
			return
		}

		rawToken := strings.TrimPrefix(authHeader, BearerPrefix)
		rawToken = strings.TrimSpace(rawToken)

		ctx := c.Request.Context()
		tokenCtx, err := tokenService.ValidateToken(ctx, rawToken)
		if err != nil {
			switch err {
			case service.ErrTokenNotFound, service.ErrInvalidTokenFormat:
				logger.Debug().Err(err).Str("token_prefix", rawToken[:minLen(rawToken)]).Msg("invalid token")
				c.AbortWithStatusJSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeInvalidToken, "invalid token"))
			case service.ErrTokenExpired:
				logger.Debug().Err(err).Msg("token expired")
				c.AbortWithStatusJSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeTokenExpired, "token expired"))
			case service.ErrTokenRevoked:
				logger.Debug().Err(err).Msg("token revoked")
				c.AbortWithStatusJSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeTokenRevoked, "token revoked"))
			default:
				logger.Error().Err(err).Msg("token validation error")
				c.AbortWithStatusJSON(http.StatusInternalServerError, model.NewErrorResponse(model.CodeInternalError, "internal error"))
			}
			return
		}

		// 存入 Context，供后续 Handler 和 Scope 检查使用
		c.Set(model.TokenContextKey, tokenCtx)

		// 将 SiteID 注入请求上下文（给 GORM 使用）
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), "site_id", tokenCtx.SiteID))

		logger.Debug().
			Str("token_id", tokenCtx.TokenID.String()).
			Str("site_id", tokenCtx.SiteID.String()).
			Msg("token authenticated")

		c.Next()
	}
}

// HasScope 判断当前 Token 是否具备指定 scope（0 SQL，纯内存）。
// 与 admin 侧同语义（写类 scope 蕴含 read）—— 双端同表用例守漂移，
// 详见 openapi/internal/model/scope.go。
func HasScope(tc *model.TokenContext, scope string) bool {
	return model.HasScope(tc, scope)
}

// RequireScope 要求 Token 具备指定 scope（v1.9 起所有 scope 门禁的统一实现）。
//
// 两个分支（arch §3.4 / §6）：
//
//	缺 TokenContext（未鉴权上下文）→ 401 code 401  "unauthorized"
//	缺 scope                        → 403 code 40301 "token lacks required scope: <scope>"
//
// 文案必须让 LLM/CLI 能读懂并据此改行为（例如去申请带该 scope 的 Token）。
func RequireScope(scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		tc := GetTokenContext(c)
		if tc == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
			return
		}
		if !HasScope(tc, scope) {
			c.AbortWithStatusJSON(http.StatusForbidden,
				model.NewErrorResponse(model.CodeInsufficientScope, "token lacks required scope: "+scope))
			return
		}
		c.Next()
	}
}

// RequireRead 只要求读（v1.9 起语义改为按 scope 判定：RequireRead ≡ RequireScope("read")）。
// 保留函数与签名不变，是为了让既有路由与外部引用零改动平滑过渡。
func RequireRead() gin.HandlerFunc {
	return RequireScope(model.ScopeRead)
}

// RequireWrite 要求写草稿权限（v1.9 起语义改为 RequireWrite ≡ RequireScope("write_draft")）。
func RequireWrite() gin.HandlerFunc {
	return RequireScope(model.ScopeWriteDraft)
}

// minLen 安全截取 token 前缀用于日志（不打印完整 token）
func minLen(token string) int {
	if len(token) > 10 {
		return 10
	}
	return len(token)
}

// GetTokenContext 从 Gin Context 中取出 TokenContext，若不存在返回 nil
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
