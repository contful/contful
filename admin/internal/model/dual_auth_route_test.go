// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"sort"
	"strings"
	"testing"
)

// 本文件补齐 v1.9 E2「路由组拆分 = 结构性默认拒绝」的守卫
// （ai/release-arch-v1.9.0.md §5.1 / API-Token AC10）。
//
// scope_whitelist_test.go 已有 3 个用例，但它们的判据在 E2 落地后仍有 3 个缺口：
//   - TestDualAuthGroupIsolated 只说「dualAuth 里不许有管理面路由」，**没说**
//     dualAuth 必须恰好是那 42 条 —— 少搬/漏搬都不会让它 fail；
//   - TestContentDomainRouteCount 统计的是**跨组**总数（protected + dualAuth），
//     所以「某条内容域路由忘了搬、仍留在 JWT-only 组」它照样 PASS；
//   - 没有任何用例断言 protected（JWT-only）组里**一条内容域路由都没有**。
//
// 本文件就用这三条补上：dualAuth = 41 内容域 + 1 例外（共 42）、
// protected = 0 条内容域、无权限路由在 dualAuth 里唯一。

// dualAuthRouteCount / protectedRouteCount 路由条数快照（v1.9 E2）。
//
// 这两个数字变化意味着有人动了路由分组边界 —— 必须显式复核鉴权面后再改这里。
const (
	dualAuthRouteCount  = 42 // 41 内容域 + GET /tokens/self
	protectedRouteCount = 70 // 原 111 − 41（v1.8.0 的 JWT-only 组）
)

// TestDualAuthGroupExactMembership dualAuth 组必须**恰好**是 42 条：
// 41 条内容域路由（每条带白名单内权限串）+ 唯一的 GET /tokens/self。
func TestDualAuthGroupExactMembership(t *testing.T) {
	routes := parseAdminRoutes(t, readAdminMain(t))

	var dual []routeRegistration
	for _, r := range routes {
		if r.Group == "dualAuth" {
			dual = append(dual, r)
		}
	}
	if len(dual) == 0 {
		t.Fatalf("未在 admin/main.go 里找到 dualAuth 路由组（E2 的产物）")
	}
	if len(dual) != dualAuthRouteCount {
		t.Fatalf("dualAuth 组路由条数 = %d，期望 %d（41 内容域 + 1 个 GET /tokens/self）", len(dual), dualAuthRouteCount)
	}

	var permissionless []string
	contentCount := 0
	for _, r := range dual {
		if !r.HasPerm {
			permissionless = append(permissionless, r.Method+" "+r.Path)
			continue
		}
		if !isContentDomainPath(r.Path) {
			t.Errorf("dualAuth 组出现内容域之外的路由 %s %s（默认拒绝边界被扩大）", r.Method, r.Path)
		}
		if _, ok := PermissionScope[r.Perm]; !ok {
			t.Errorf("dualAuth 路由 %s %s 的权限串 %q 不在 PermissionScope 白名单内", r.Method, r.Path, r.Perm)
		}
		contentCount++
	}

	// 无权限路由在 dualAuth 里必须**恰好**是那一条例外
	if len(permissionless) != 1 || permissionless[0] != "GET /tokens/self" {
		t.Fatalf("dualAuth 组无权限路由 = %v，期望恰好 [GET /tokens/self]（arch §8 的唯一例外）", permissionless)
	}
	if contentCount != 41 {
		t.Fatalf("dualAuth 组「内容域 + 带权限」路由 = %d，期望 41", contentCount)
	}
}

// TestProtectedGroupHasNoContentRoute JWT-only 组里绝不允许残留内容域路由。
//
// 这是「结构性默认拒绝」的正面表述：内容域整块搬进 dualAuth 后，protected
// 应当只剩管理面。只要有一条 /content* 或 /assets* 留在这里，Token 就进不去它
// （功能缺陷），同时也说明拆分做了一半（结构性混乱）。
func TestProtectedGroupHasNoContentRoute(t *testing.T) {
	routes := parseAdminRoutes(t, readAdminMain(t))

	var protected []routeRegistration
	var leaked []string
	for _, r := range routes {
		if r.Group != "protected" {
			continue
		}
		protected = append(protected, r)
		if isContentDomainPath(r.Path) {
			leaked = append(leaked, r.Method+" "+r.Path)
		}
	}

	if len(protected) == 0 {
		t.Fatalf("未在 admin/main.go 里找到 protected（JWT-only）路由组")
	}
	if len(leaked) > 0 {
		sort.Strings(leaked)
		t.Fatalf("内容域路由仍残留在 JWT-only 组 protected 里（应整块在 dualAuth）：\n  %s", strings.Join(leaked, "\n  "))
	}
	if len(protected) != protectedRouteCount {
		t.Fatalf("protected 组路由条数 = %d，期望 %d（原 111 − 41 内容域；改动路由分组请先复核鉴权面再更新本快照）",
			len(protected), protectedRouteCount)
	}
}

// TestManagementRoutesStayJWTOnly 管理面路由必须全部留在 protected（一条都不能在 dualAuth）。
//
// 逐条核对而不是只看前缀：dualAuth 里除了 /tokens/self 之外，路径必须以
// /content 或 /assets 开头 —— 这条同时也是 §5.7 不变量 6 的静态判据。
func TestManagementRoutesStayJWTOnly(t *testing.T) {
	routes := parseAdminRoutes(t, readAdminMain(t))

	management := []string{
		"/tokens", "/users", "/sites", "/system", "/audit", "/webhooks",
		"/dashboard", "/cache", "/integrity", "/auth", "/roles", "/permissions",
	}

	for _, r := range routes {
		if r.Group != "dualAuth" {
			continue
		}
		if r.Method == "GET" && r.Path == "/tokens/self" {
			continue // arch §8 的唯一例外
		}
		for _, prefix := range management {
			if r.Path == prefix || strings.HasPrefix(r.Path, prefix+"/") || strings.HasPrefix(r.Path, prefix) {
				t.Errorf("管理面路由 %s %s 出现在 dualAuth 组（API Token 越权入口）", r.Method, r.Path)
				break
			}
		}
	}
}
