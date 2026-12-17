// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/service"
)

// 本文件补齐 v1.9 E2 对 canPublish「Token 分支」的判据
// （ai/release-arch-v1.9.0.md §5.6 / API-Token AC11）。
//
// 为什么必须单独守：
//  1. Token 的 userID 是「责任人」不是「调用者」，HasPermission(责任人,…) 与
//     「这张 token 被授予了什么」无关，会必然 false → 带 publish scope 的 token 也会被 403；
//  2. Token 分支必须在**读 claims 之前**，否则 JWT 路径的 claims 判断会先抢跑
//     （超管 claims 同时存在时会把无 publish scope 的 token 放过去 = 越权）；
//  3. Token 场景**不得触碰 rbacService**（这里传 nil —— 一旦触碰立刻 panic）。

// newCanPublishTokenContext 构造一个只带 TokenContext 的 gin 上下文。
func newCanPublishTokenContext(t *testing.T, scopes []string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(model.TokenContextKey, &model.TokenContext{
		TokenID: uuid.New(),
		SiteID:  uuid.New(),
		Name:    "mcp-agent",
		Scopes:  scopes,
	})
	return c
}

// TestCanPublishTokenBranchUsesScopeOnly Token 通道只看 scope，且不触碰 rbacService。
func TestCanPublishTokenBranchUsesScopeOnly(t *testing.T) {
	// rbacService = nil：Token 分支若误去查 RBAC 会 panic
	h := NewEntryHandler(nil, nil, nil, nil, nil)

	tests := []struct {
		name   string
		scopes []string
		want   bool
	}{
		{name: "有 publish scope → 允许跨 published 边界", scopes: []string{model.ScopePublish}, want: true},
		{name: "write_draft 不蕴含 publish → 拒绝", scopes: []string{model.ScopeWriteDraft}, want: false},
		{name: "只读 token → 拒绝", scopes: []string{model.ScopeRead}, want: false},
		{name: "空 scope 集合 → 拒绝（fail-closed）", scopes: []string{}, want: false},
		{
			name:   "全量 scope → 允许",
			scopes: []string{model.ScopeRead, model.ScopeWriteDraft, model.ScopePublish, model.ScopeDelete, model.ScopeSchemaWrite},
			want:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCanPublishTokenContext(t, tt.scopes)
			if got := h.canPublish(c); got != tt.want {
				t.Errorf("canPublish = %v, want %v（Token 通道只看 scope）", got, tt.want)
			}
		})
	}
}

// TestCanPublishTokenBranchBeatsClaims Token 分支必须在 claims 判断之前。
//
// 上下文里同时放「超管 claims」与「无 publish scope 的 TokenContext」：
// 正确实现走 Token 分支 → false；若 Token 分支被放到 claims 之后（或被删掉），
// 超管分支会先 return true → 本用例 fail。这就是「顺序」的可测判据。
func TestCanPublishTokenBranchBeatsClaims(t *testing.T) {
	// RBACService 零值即可用（HasPermission 在 isSuperAdmin=true 时直接 return true，不碰 DB）
	h := NewEntryHandler(nil, nil, &service.RBACService{}, nil, nil)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(middleware.ClaimsContextKey, &middleware.Claims{UserID: uuid.New(), IsSuperAdmin: true})
	c.Set(model.TokenContextKey, &model.TokenContext{
		TokenID: uuid.New(),
		SiteID:  uuid.New(),
		Scopes:  []string{model.ScopeRead},
	})

	if got := h.canPublish(c); got {
		t.Errorf("canPublish = true, want false（Token 通道不得回落到超管 claims 分支）")
	}
}

// TestCanPublishJWTUnaffected 回归：没有 TokenContext 时 JWT 路径逐字不变。
func TestCanPublishJWTUnaffected(t *testing.T) {
	h := NewEntryHandler(nil, nil, &service.RBACService{}, nil, nil)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(middleware.ClaimsContextKey, &middleware.Claims{UserID: uuid.New(), IsSuperAdmin: true})

	if !h.canPublish(c) {
		t.Errorf("canPublish = false for super admin without token context, want true")
	}
}
