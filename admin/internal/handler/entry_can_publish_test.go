// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// 本文件覆盖 v1.6.11 的 Issue #115 / R4 —— handler 层的 canPublish 判定。
//
// 为什么必须单独测：service.Update 只认一个 bool（UpdateOptions.AllowPublish），
// 权限判定的全部语义都在 canPublish 里。它有三个必须成立的性质：
//   1) rbacService == nil 时 fail-closed（ai/release-arch-v1.6.11.md §13 R-14）；
//   2) 超管必须放行，否则超管会被自己的 403 挡住（§13 R-13）；
//   3) 拿不到 claims 时 fail-closed。
//
// 这里只覆盖不依赖 DB 的分支（nil / 超管 / 无 claims）。非超管的 entry:publish
// 查询会走 getOrLoadPerms → DB/缓存，属于集成测试范围（§12 的 V5 / V6）。

// newCanPublishTestContext 构造只带 claims 的 gin 上下文。
func newCanPublishTestContext(claims *middleware.Claims) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	if claims != nil {
		c.Set(middleware.ClaimsContextKey, claims)
	}
	return c
}

// TestCanPublishFailClosedWithoutRBAC §13 R-14：未注入 rbacService 一律 false。
//
// 即使 claims 是超管也必须 false —— canPublish 的第一道判断就是 rbacService == nil，
// 保证"没接 RBAC 的环境不会误放行发布权限"（发布仍可走 POST /:id/publish 的路由级检查）。
func TestCanPublishFailClosedWithoutRBAC(t *testing.T) {
	h := NewEntryHandler(nil, nil, nil, nil, nil)

	superAdminClaims := &middleware.Claims{UserID: uuid.New(), IsSuperAdmin: true}

	tests := []struct {
		name   string
		claims *middleware.Claims
	}{
		{name: "rbacService=nil 且超管 claims", claims: superAdminClaims},
		{name: "rbacService=nil 且普通用户 claims", claims: &middleware.Claims{UserID: uuid.New()}},
		{name: "rbacService=nil 且无 claims", claims: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := h.canPublish(newCanPublishTestContext(tt.claims)); got {
				t.Errorf("canPublish = true, want false (rbacService is nil → 必须 fail-closed)")
			}
		})
	}
}

// TestCanPublishSuperAdminAllowed §13 R-13：超管必须放行。
//
// RBACService 的零值即可用：HasPermission 在 isSuperAdmin=true 时直接 return true，
// 不会触碰 db / 缓存，因此这个用例不需要 DB。
// 如果 canPublish 漏了 IsSuperAdmin 分支，超管会被自己的 403 挡住 —— 这个断言就是守它。
func TestCanPublishSuperAdminAllowed(t *testing.T) {
	h := NewEntryHandler(nil, nil, &service.RBACService{}, nil, nil)

	claims := &middleware.Claims{UserID: uuid.New(), IsSuperAdmin: true}
	if got := h.canPublish(newCanPublishTestContext(claims)); !got {
		t.Errorf("canPublish = false for super admin, want true (超管不得被 403 挡住)")
	}
}

// TestCanPublishFailClosedWithoutClaims 拿不到 claims 时必须 false。
//
// 与 middleware.RequirePermission 的语义保持一致：没有可信身份就不给发布权限。
func TestCanPublishFailClosedWithoutClaims(t *testing.T) {
	h := NewEntryHandler(nil, nil, &service.RBACService{}, nil, nil)

	tests := []struct {
		name   string
		claims *middleware.Claims
	}{
		{name: "上下文里没有 claims key", claims: nil},
		{name: "claims 存在但为 nil", claims: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCanPublishTestContext(tt.claims)
			if tt.name == "claims 存在但为 nil" {
				// 显式塞一个 typed-nil，覆盖 claims == nil 的那半个判断
				var nullClaims *middleware.Claims
				c.Set(middleware.ClaimsContextKey, nullClaims)
			}
			if got := h.canPublish(c); got {
				t.Errorf("canPublish = true, want false (取不到 claims 必须 fail-closed)")
			}
		})
	}
}
