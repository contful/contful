// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/golang-jwt/jwt/v5"

	"github.com/contful/contful/admin/internal/model"
)

// 共享常量
const (
	AuthorizationHeader = "Authorization"
	BearerPrefix        = "Bearer "
	UserContextKey      = "user"
	ClaimsContextKey    = "claims"
	SiteIDHeader        = "X-Site-ID"
	SiteContextKey      = "site_id"
)

// Claims JWT Claims（不含 site_id，由前端通过请求头传递）
type Claims struct {
	UserID           uuid.UUID
	Email            string
	IsSuperAdmin     bool
	MFASetupRequired bool
}

// claimsGetter 接口：允许 handler 层注入 JWT 验证逻辑，避免循环依赖
type claimsGetter interface {
	GetClaims(string) (*Claims, error)
}

// permissionChecker 接口：允许 middleware 层调用权限检查，避免循环依赖
type permissionChecker interface {
	HasPermission(ctx context.Context, userID uuid.UUID, isSuperAdmin bool, permission string) (bool, error)
}

// JWTAuth JWT 认证中间件
func JWTAuth(getter claimsGetter) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader(AuthorizationHeader)
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code": 401,
				"msg":  "missing authorization header",
			})
			return
		}

		if !strings.HasPrefix(authHeader, BearerPrefix) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code": 401,
				"msg":  "invalid authorization format",
			})
			return
		}

		tokenString := strings.TrimPrefix(authHeader, BearerPrefix)

		claims, err := getter.GetClaims(tokenString)
		if err != nil {
			if err == jwt.ErrTokenExpired {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"code": 401,
					"msg":  "token expired",
				})
				return
			}
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code": 401,
				"msg":  "invalid token",
			})
			return
		}

		// 将用户信息存入上下文
		c.Set(ClaimsContextKey, claims)
		c.Set(UserContextKey, claims.UserID)

		// 从请求头获取 site_id（前端必须传递）
		siteIDStr := c.GetHeader(SiteIDHeader)
		if siteIDStr != "" {
			if siteID, err := uuid.Parse(siteIDStr); err == nil {
				c.Set(SiteContextKey, siteID)
			}
		}

		c.Next()
	}
}

// SuperAdminOnly 超级管理员权限中间件
func SuperAdminOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		// v1.9 防御（arch §5.3 F39）：Token 通道不是"超级管理员"，一律 403。
		// 正常路由下 Token 进不到这里（管理面路由都在 JWT-only 组），这是第二道防线。
		if GetTokenContext(c) != nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"code": 403,
				"msg":  "super admin only",
			})
			return
		}

		claimsVal, exists := c.Get(ClaimsContextKey)
		if !exists {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code": 401,
				"msg":  "unauthorized",
			})
			return
		}

		claims, ok := claimsVal.(*Claims)
		if !ok || !claims.IsSuperAdmin {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"code": 403,
				"msg":  "super admin only",
			})
			return
		}

		c.Next()
	}
}

// RequirePermission 细粒度权限检查中间件
// 使用 permissionChecker 接口，避免循环依赖
func RequirePermission(checker permissionChecker, permission string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// ── v1.9 新增：Token 分支（必须放在函数最前面 —— Token 通道不写 claims）──
		//
		// 两道拒绝（arch §5.3）：
		//   权限串不在 model.PermissionScope 白名单 → 403 "token cannot access <perm>"
		//   在白名单但缺 scope                     → 403 "token lacks required scope: ... (required by <perm>)"
		// 通过则直接放行，**不写 claims、不伪造用户身份、不触碰 RBAC**。
		if tc := GetTokenContext(c); tc != nil {
			ok, deniedBy, need := tc.AllowsPermission(permission)
			if !ok {
				msg := "token cannot access " + permission
				if deniedBy == model.DenyReasonLacksScope {
					msg = "token lacks required scope: " + need + " (required by " + permission + ")"
				}
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"code": 403,
					"msg":  msg,
				})
				return
			}
			c.Next()
			return
		}

		// ── 以下为 v1.8.0 JWT 路径，**一行未改** ──
		claimsVal, exists := c.Get(ClaimsContextKey)
		if !exists {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code": 401,
				"msg":  "unauthorized",
			})
			return
		}

		claims, ok := claimsVal.(*Claims)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code": 401,
				"msg":  "invalid claims",
			})
			return
		}

		// 超级管理员直接放行
		if claims.IsSuperAdmin {
			c.Next()
			return
		}

		// 检查权限
		hasPerm, err := checker.HasPermission(c.Request.Context(), claims.UserID, claims.IsSuperAdmin, permission)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"code": 500,
				"msg":  "permission check failed",
			})
			return
		}

		if !hasPerm {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"code": 403,
				"msg":  "permission denied: " + permission,
			})
			return
		}

		c.Next()
	}
}

// GetSiteID 从上下文获取当前站点 ID（需要前端通过 X-Site-ID 头传递）
func GetSiteID(c *gin.Context) uuid.UUID {
	if siteID, exists := c.Get(SiteContextKey); exists {
		if id, ok := siteID.(uuid.UUID); ok {
			return id
		}
	}
	return uuid.Nil
}

// MustSiteID 获取站点 ID，如果不存在则返回错误
func MustSiteID(c *gin.Context) (uuid.UUID, error) {
	siteID := GetSiteID(c)
	if siteID == uuid.Nil {
		return uuid.Nil, ErrSiteIDRequired
	}
	return siteID, nil
}

// ErrSiteIDRequired site_id 缺失错误
var ErrSiteIDRequired = &BizError{Code: "SITE_ID_REQUIRED", Message: "X-Site-ID header is required"}

// BizError 业务错误
type BizError struct {
	Code    string
	Message string
}

func (e *BizError) Error() string {
	return e.Message
}

// LoggerMiddleware 自定义日志中间件
func LoggerMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
	}
}
