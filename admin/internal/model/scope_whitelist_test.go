// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// 本文件是 D1「白名单外一律拒绝」从"约定"变成"CI 强制"的落点
// （ai/release-arch-v1.9.0.md §3.3）。纯静态断言、不连 DB，符合既有测试口径。
//
// 断言四件事：
//  1. 白名单闭合：内容域路由（/content*、/assets*）里出现的每个权限串都必须在
//     PermissionScope 表内 —— 新增内容域路由用了表外权限串 → fail；
//  2. 白名单最小：PermissionScope 的每个键在路由表里至少出现一次（无死键）；
//  3. 无权限路由快照：需要认证的路由组里「没有紧跟 RequirePermission」的路由
//     必须恰好是那 8 条（/auth/logout、/auth/mfa/* 三条、/users/me 三条 + avatar）。
//     这正是把 JWTAuth 换成 TokenOrJWT 会开洞的那批路由，多一条少一条都 fail；
//  4. 双通道组（v1.9 新增的 dualAuth 组）一旦存在，其权限串必须 ⊆ PermissionScope，
//     且管理面路径（/tokens*、/users*、/sites*、/system*、/audit*、/webhooks*、
//     /dashboard*、/cache*、/integrity*、/auth/*）绝不允许出现在其中。
//
// 解析方式是「按括号配平把一条路由注册语句整体取出来」，而不是逐行匹配 ——
// 逐行匹配会把下一条路由的 RequirePermission 误算成本条路由的（真实行号里
// /users/me 与 /users 就紧挨着，逐行匹配必然假绿）。

// noPermissionRoute 无权限路由（方法 + 路径）
type noPermissionRoute struct {
	Method string
	Path   string
}

// adminMainPath admin/main.go 相对本测试目录的路径。
//
// 注意：架构文档 §3.3 写的是 ../../../main.go，但本包位于 admin/internal/model，
// 回到 admin/ 只需要两级 —— ../../main.go 才是 admin/main.go（实际以能跑通为准）。
func adminMainPath() string {
	return filepath.Join("..", "..", "main.go")
}

// routeRegistration 一条路由注册语句的解析结果
type routeRegistration struct {
	Group   string // 注册所在的路由组变量名（protected / dualAuth / …）
	Method  string // GET / POST / PUT / DELETE / PATCH
	Path    string // 路由路径字面量
	Perm    string // RequirePermission 的权限串，空串表示该路由无权限校验
	HasPerm bool
}

var (
	// routeRegisterRe 匹配一条路由注册语句的起始（`protected.GET("/x",` 这类）
	routeRegisterRe = regexp.MustCompile(`^\s*(\w+)\.(GET|POST|PUT|DELETE|PATCH)\("([^"]*)"`)
	// authGroupRe 匹配「需要认证的路由组」声明（api.Group("") 的写法；带前缀的
	// api.Group("/auth") 是公开组，必须排除）
	authGroupRe = regexp.MustCompile(`(\w+)\s*:?=\s*api\.Group\(""\)`)
	// requirePermissionRe 抓权限串
	requirePermissionRe = regexp.MustCompile(`RequirePermission\([^,]+,\s*"([^"]+)"\)`)
)

// parseAdminRoutes 解析 admin/main.go，返回需要认证的路由组里注册的全部路由。
func parseAdminRoutes(t *testing.T, src string) []routeRegistration {
	t.Helper()

	lines := strings.Split(src, "\n")

	// 1) 找出「需要认证的路由组」变量名：api.Group("") —— protected（v1.8），
	//    v1.9 起还会有 dualAuth。带路径前缀的 api.Group("/auth") 是公开组，不算。
	authGroups := make(map[string]bool)
	for _, line := range lines {
		if m := authGroupRe.FindStringSubmatch(line); m != nil {
			authGroups[m[1]] = true
		}
	}
	if len(authGroups) == 0 {
		t.Fatalf("未在 %s 中找到任何 api.Group(\"\") 需要认证的路由组声明", adminMainPath())
	}

	// 2) 按括号配平把每条路由注册语句整块取出来（最多向后看 40 行）
	var out []routeRegistration
	for i := 0; i < len(lines); i++ {
		m := routeRegisterRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		depth := 0
		var block []string
		end := i
		for j := i; j < len(lines) && j < i+40; j++ {
			block = append(block, lines[j])
			depth += strings.Count(lines[j], "(") - strings.Count(lines[j], ")")
			end = j
			if depth <= 0 {
				break
			}
		}
		joined := strings.Join(block, "\n")
		reg := routeRegistration{Group: m[1], Method: m[2], Path: m[3]}
		if pm := requirePermissionRe.FindStringSubmatch(joined); pm != nil {
			reg.Perm = pm[1]
			reg.HasPerm = true
		}
		if authGroups[reg.Group] {
			out = append(out, reg)
		}
		i = end
	}
	if len(out) == 0 {
		t.Fatalf("未在 %s 的需要认证路由组（%v）里解析到任何路由", adminMainPath(), authGroups)
	}
	return out
}

// readAdminMain 读取 admin/main.go 源码文本
func readAdminMain(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(adminMainPath())
	if err != nil {
		abs, _ := filepath.Abs(adminMainPath())
		t.Fatalf("读取 admin/main.go 失败（%s）: %v", abs, err)
	}
	return string(data)
}

// isContentDomainPath 内容域路径 = 唯一允许 API Token 访问的那一块（/content*、/assets*）
func isContentDomainPath(path string) bool {
	return strings.HasPrefix(path, "/content") || strings.HasPrefix(path, "/assets")
}

// TestWhitelistClosure 白名单闭合 + 最小：内容域权限串集合必须与 PermissionScope 键集完全相等。
func TestWhitelistClosure(t *testing.T) {
	routes := parseAdminRoutes(t, readAdminMain(t))

	usedByContentDomain := make(map[string]bool)
	var missing []string
	for _, r := range routes {
		if !isContentDomainPath(r.Path) {
			continue
		}
		if !r.HasPerm {
			t.Errorf("内容域路由 %s %s 没有 RequirePermission（内容域路由必须逐条带权限串）", r.Method, r.Path)
			continue
		}
		if _, ok := PermissionScope[r.Perm]; !ok {
			missing = append(missing, r.Method+" "+r.Path+" → "+r.Perm)
			continue
		}
		usedByContentDomain[r.Perm] = true
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("权限串不在 PermissionScope 白名单内（新增内容域路由必须先在 model/scope.go 登记）：\n  %s",
			strings.Join(missing, "\n  "))
	}

	// 最小性：白名单里的每个键都必须真实被路由用到（无死键）
	var dead []string
	for _, perm := range SortedScopeKeys() {
		if !usedByContentDomain[perm] {
			dead = append(dead, perm)
		}
	}
	if len(dead) > 0 {
		sort.Strings(dead)
		t.Fatalf("PermissionScope 存在路由表里从未出现的死键：%v", dead)
	}
}

// TestContentDomainRouteCount 内容域路由条数快照（v1.8.0 起 41 条）。
// 条数变化意味着有人动了内容域路由表 —— 必须同步复核白名单与 CHANGELOG。
func TestContentDomainRouteCount(t *testing.T) {
	routes := parseAdminRoutes(t, readAdminMain(t))

	count := 0
	coveredByScope := make(map[string]int)
	for _, r := range routes {
		if !isContentDomainPath(r.Path) {
			continue
		}
		count++
		if scope, ok := PermissionScope[r.Perm]; ok {
			coveredByScope[scope]++
		}
	}
	if count != 41 {
		t.Fatalf("内容域路由条数 = %d，期望 41（与 v1.8.0 一致；变更需同步白名单与 CHANGELOG）", count)
	}
	// 5 个 scope 都要在路由表里出现（否则该 scope 是不可达的死枚举）
	for _, s := range ScopeOrder {
		if coveredByScope[s] == 0 {
			t.Fatalf("scope %q 在内容域路由里没有任何落点（死枚举）", s)
		}
	}
}

// TestPermissionlessRoutesSnapshot 「无权限路由」快照。
//
// 这 8 条是 v1.8.0 里 protected（JWT-only）组中没有 RequirePermission 的路由 ——
// 一旦 JWTAuth 被换成 TokenOrJWT（v1.9 E2），它们就会成为 Token 的越权入口。
// 快照的意义：任何新增/移除都必须显式改这张表，从而被迫复核一遍鉴权边界。
//
// 只统计 protected 组：v1.9 新增的 dualAuth 组里有一条例外 ——
// GET /tokens/self（只回显调用者自己的 token，见 arch §8），它不属于本快照。
func TestPermissionlessRoutesSnapshot(t *testing.T) {
	want := []noPermissionRoute{
		{Method: "POST", Path: "/auth/logout"},
		{Method: "POST", Path: "/auth/mfa/setup"},
		{Method: "POST", Path: "/auth/mfa/enable"},
		{Method: "POST", Path: "/auth/mfa/disable"},
		{Method: "GET", Path: "/users/me"},
		{Method: "PATCH", Path: "/users/me"},
		{Method: "PUT", Path: "/users/me/password"},
		{Method: "POST", Path: "/users/me/avatar"},
	}

	routes := parseAdminRoutes(t, readAdminMain(t))

	var got []string
	for _, r := range routes {
		// 只统计 protected（JWT-only）组：dualAuth 组的 GET /tokens/self 是 §8 的
		// 唯一白名单例外，明确不属于本快照
		if r.Group != "protected" {
			continue
		}
		if r.HasPerm {
			continue
		}
		got = append(got, r.Method+" "+r.Path)
	}
	sort.Strings(got)

	wantKeys := make([]string, 0, len(want))
	for _, w := range want {
		wantKeys = append(wantKeys, w.Method+" "+w.Path)
	}
	sort.Strings(wantKeys)

	if len(got) != len(wantKeys) {
		t.Fatalf("无权限路由条数 = %d，期望 %d\n实际：%v\n期望：%v", len(got), len(wantKeys), got, wantKeys)
	}
	for i := range wantKeys {
		if got[i] != wantKeys[i] {
			t.Fatalf("无权限路由快照不匹配：\n实际：%v\n期望：%v", got, wantKeys)
		}
	}
}

// TestDualAuthGroupIsolated v1.9 双通道组（如果有）必须是结构性默认拒绝：
// 权限串 ⊆ PermissionScope，且管理面路径一条都不许出现。
//
// E1 落地时 dualAuth 组还不存在（属 E2），此时本用例只做「不存在即跳过」的静默通过；
// E2 落地后它自动生效，成为合并门禁。
func TestDualAuthGroupIsolated(t *testing.T) {
	routes := parseAdminRoutes(t, readAdminMain(t))

	var dual []routeRegistration
	for _, r := range routes {
		if r.Group == "dualAuth" {
			dual = append(dual, r)
		}
	}
	if len(dual) == 0 {
		t.Skip("admin/main.go 里还没有 dualAuth 路由组（v1.9 E2 的产物），跳过")
	}

	// 管理面路径前缀：任何 scope 组合都永远拒绝（arch §3.1 的「永远拒绝」清单）
	forbiddenPrefixes := []string{
		"/tokens", "/users", "/sites", "/system", "/audit", "/webhooks",
		"/dashboard", "/cache", "/integrity", "/auth", "/roles",
	}

	for _, r := range dual {
		// 唯一例外：GET /tokens/self（只回显调用者自己的 token，不接受任何入参）
		if r.Method == "GET" && r.Path == "/tokens/self" {
			continue
		}
		for _, prefix := range forbiddenPrefixes {
			if strings.HasPrefix(r.Path, prefix) {
				t.Errorf("管理面路由 %s %s 出现在双通道组 dualAuth 里（默认拒绝边界被打破）", r.Method, r.Path)
			}
		}
		if !r.HasPerm {
			t.Errorf("双通道组路由 %s %s 没有 RequirePermission", r.Method, r.Path)
			continue
		}
		if _, ok := PermissionScope[r.Perm]; !ok {
			t.Errorf("双通道组路由 %s %s 的权限串 %q 不在 PermissionScope 白名单内", r.Method, r.Path, r.Perm)
		}
	}
}
