// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"net/http"
	"testing"
)

// 本文件补齐 *ApiError 谓词里此前 0 覆盖的三处（go tool cover 显示未执行）：
// IsNotFound / IsSiteConflict / nil 接收者安全。
//
// 为什么值得单独守：IsSiteConflict 是 E5（MCP，AC21）区分「缺 scope」与
// 「--site 与 token 绑定站点不一致」的唯一依据（arch §3.4 三种 403 成因），
// 它靠 Msg 前缀判定 —— 前缀一旦被改写（arch §3.4 明确禁止），这里就会红。

// TestApiErrorNilSafety nil 接收者上所有谓词必须安全返回 false / 空值。
func TestApiErrorNilSafety(t *testing.T) {
	var err *ApiError
	if err.IsAuth() || err.IsScopeDenied() || err.IsConflict() ||
		err.IsNotFound() || err.IsBadRequest() || err.IsSiteConflict() {
		t.Error("nil *ApiError 的所有谓词必须为 false")
	}
	if got := err.RequiredScope(); got != "" {
		t.Errorf("RequiredScope() = %q，期望空串", got)
	}
	if got := err.Blocked(); got != nil {
		t.Errorf("Blocked() = %v，期望 nil", got)
	}
	if got := err.ReferencingEntries(); got != nil {
		t.Errorf("ReferencingEntries() = %v，期望 nil", got)
	}
	if got := err.Error(); got != "<nil>" {
		t.Errorf("Error() = %q，期望 %q", got, "<nil>")
	}
}

// TestApiErrorStatusPredicates 状态码 → 谓词矩阵（含 IsNotFound 的 0 覆盖）。
func TestApiErrorStatusPredicates(t *testing.T) {
	cases := []struct {
		status      int
		msg         string
		wantAuth    bool
		wantScope   bool
		wantConfl   bool
		wantFound   bool
		wantBadReq  bool
		wantSiteCon bool
	}{
		{http.StatusUnauthorized, "invalid token", true, false, false, false, false, false},
		{http.StatusForbidden, "token lacks required scope: read", false, true, false, false, false, false},
		{http.StatusForbidden, "token cannot access api_token:read", false, true, false, false, false, false},
		{http.StatusForbidden, "site mismatch: this token is bound to site x", false, true, false, false, false, true},
		{http.StatusNotFound, "entry not found", false, false, false, true, false, false},
		{http.StatusConflict, "资源正被 1 处内容引用，无法删除", false, false, true, false, false, false},
		{http.StatusBadRequest, "unknown scope: super", false, false, false, false, true, false},
		{http.StatusUnprocessableEntity, "validation failed", false, false, false, false, true, false},
		{http.StatusInternalServerError, "internal error", false, false, false, false, false, false},
	}

	for _, tc := range cases {
		t.Run(http.StatusText(tc.status)+" "+tc.msg, func(t *testing.T) {
			err := &ApiError{Status: tc.status, Msg: tc.msg}
			if got := err.IsAuth(); got != tc.wantAuth {
				t.Errorf("IsAuth = %v，期望 %v", got, tc.wantAuth)
			}
			if got := err.IsScopeDenied(); got != tc.wantScope {
				t.Errorf("IsScopeDenied = %v，期望 %v", got, tc.wantScope)
			}
			if got := err.IsConflict(); got != tc.wantConfl {
				t.Errorf("IsConflict = %v，期望 %v", got, tc.wantConfl)
			}
			if got := err.IsNotFound(); got != tc.wantFound {
				t.Errorf("IsNotFound = %v，期望 %v", got, tc.wantFound)
			}
			if got := err.IsBadRequest(); got != tc.wantBadReq {
				t.Errorf("IsBadRequest = %v，期望 %v", got, tc.wantBadReq)
			}
			if got := err.IsSiteConflict(); got != tc.wantSiteCon {
				t.Errorf("IsSiteConflict = %v，期望 %v", got, tc.wantSiteCon)
			}
		})
	}
}

// TestIsSiteConflictIsPrefixScoped 站点冲突判定必须同时满足「403」+「site mismatch: 前缀」，
// 不能只看 403（否则缺 scope / 白名单外的 403 会被误判成站点冲突）。
func TestIsSiteConflictIsPrefixScoped(t *testing.T) {
	cases := []struct {
		name string
		err  *ApiError
		want bool
	}{
		{"403 + site mismatch 前缀", &ApiError{Status: http.StatusForbidden, Msg: "site mismatch: bound to site abc"}, true},
		{"403 但文案是缺 scope → 不算站点冲突", &ApiError{Status: http.StatusForbidden, Msg: "token lacks required scope: read"}, false},
		{"403 但文案是白名单外 → 不算站点冲突", &ApiError{Status: http.StatusForbidden, Msg: "token cannot access api_token:read"}, false},
		{"文案命中但状态不是 403（如网关改写）→ 不算", &ApiError{Status: http.StatusBadGateway, Msg: "site mismatch: x"}, false},
		{"前缀必须带冒号：site mismatch without colon 不算", &ApiError{Status: http.StatusForbidden, Msg: "site mismatch without colon"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.IsSiteConflict(); got != tc.want {
				t.Fatalf("IsSiteConflict = %v，期望 %v（msg=%q status=%d）", got, tc.want, tc.err.Msg, tc.err.Status)
			}
		})
	}
}

// TestClientSiteIDAccessor SiteID() 返回构造/覆盖后的站点（前后空格被裁剪）。
func TestClientSiteIDAccessor(t *testing.T) {
	c := New(Options{BaseURL: "https://cms.example.com", Token: "ctf_x", SiteID: "  site-1  "})
	if got := c.SiteID(); got != "site-1" {
		t.Fatalf("SiteID() = %q，期望 %q（两端空白应被裁剪）", got, "site-1")
	}
	c.SetSiteID("  site-2 ")
	if got := c.SiteID(); got != "site-2" {
		t.Fatalf("SetSiteID 后 SiteID() = %q，期望 %q", got, "site-2")
	}
	c.SetSiteID("")
	if got := c.SiteID(); got != "" {
		t.Fatalf("清空后 SiteID() = %q，期望空串", got)
	}
}
