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

// 跨 module 奇偶校验（ai/release-arch-v1.9.0.md §3.3）。
//
// openapi 与 admin 是两个独立的 Go module，不能互相 import 内部包，因此
// scope 契约在两侧各留一份副本。本测试直接读 admin 侧源码文本做静态比对：
//  1. 常量集合相等（`ScopeXxx = "..."` 的值集合 + 变量名 → 值 一一对应）；
//  2. ScopeOrder 顺序一致（存储/响应/判定三处都依赖这个顺序）；
//  3. admin 的 PermissionScope 每个值都必须是 openapi 侧也有的 scope；
//  4. openapi 侧**不得**出现 PermissionScope（白名单只在 admin，见 arch §5）。

// adminScopePath admin/internal/model/scope.go 相对本测试目录的路径。
//
// 本包位于 openapi/internal/model，三级 .. 回到仓库根，再进 admin/internal/model。
func adminScopePath() string {
	return filepath.Join("..", "..", "..", "admin", "internal", "model", "scope.go")
}

var (
	// scopeConstRe 抓 `ScopeRead = "read"` 这样的常量声明
	scopeConstRe = regexp.MustCompile(`(?m)^\s*(Scope\w+)\s*=\s*"([a-z_]+)"`)
	// scopeOrderRe 抓 ScopeOrder 的复合字面量
	scopeOrderRe = regexp.MustCompile(`(?s)ScopeOrder\s*=\s*\[\]string\{(.*?)\}`)
	// permScopeEntryRe 抓 PermissionScope 的 `"entry:read": ScopeRead,` 条目
	permScopeEntryRe = regexp.MustCompile(`(?m)^\s*"([a-z_]+:[a-z_]+)"\s*:\s*(Scope\w+)\s*,`)
)

// readFileOrFail 读文件，失败时打印绝对路径便于定位
func readFileOrFail(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		abs, _ := filepath.Abs(path)
		t.Fatalf("读取 %s 失败（%s）: %v", path, abs, err)
	}
	return string(data)
}

// parseScopeConsts 抽常量名 → 值
func parseScopeConsts(src string) map[string]string {
	out := make(map[string]string)
	for _, m := range scopeConstRe.FindAllStringSubmatch(src, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// scopeConstValues 抽常量名的有序列表（排序后，用于集合比较）
func scopeConstValues(src string) []string {
	var out []string
	for _, m := range scopeConstRe.FindAllStringSubmatch(src, -1) {
		out = append(out, m[2])
	}
	sort.Strings(out)
	return out
}

// TestScopeParityWithAdminConstants 常量集合与顺序必须与 admin 一致。
func TestScopeParityWithAdminConstants(t *testing.T) {
	adminSrc := readFileOrFail(t, adminScopePath())
	openapiSrc := readFileOrFail(t, "scope.go")

	adminConsts := parseScopeConsts(adminSrc)
	openapiConsts := parseScopeConsts(openapiSrc)

	if len(adminConsts) == 0 {
		t.Fatal("未从 admin/internal/model/scope.go 解析到任何 ScopeXxx 常量")
	}
	if len(adminConsts) != 5 {
		t.Fatalf("admin 侧应恰好 5 个 scope 常量，解析到 %d 个：%v", len(adminConsts), adminConsts)
	}

	// 1) 名字 → 值 一一对应
	for name, want := range adminConsts {
		got, ok := openapiConsts[name]
		if !ok {
			t.Errorf("openapi 侧缺少常量 %s（admin 值为 %q）", name, want)
			continue
		}
		if got != want {
			t.Errorf("常量 %s 值不一致：admin=%q openapi=%q", name, want, got)
		}
	}
	for name, got := range openapiConsts {
		if _, ok := adminConsts[name]; !ok {
			t.Errorf("openapi 侧多出常量 %s = %q（admin 侧没有）", name, got)
		}
	}

	// 2) 值集合相等（双保险：防止常量名改动后漏检）
	if got, want := scopeConstValues(openapiSrc), scopeConstValues(adminSrc); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("scope 常量值集合不一致：admin=%v openapi=%v", want, got)
	}
}

// TestScopeOrderParity ScopeOrder 的顺序两端口径一致
// （DB 里存的数组顺序、API 响应顺序、规范化顺序都依赖它）。
func TestScopeOrderParity(t *testing.T) {
	wantOrder := []string{"read", "write_draft", "publish", "delete", "schema_write"}
	if got := ScopeOrder; len(got) != len(wantOrder) {
		t.Fatalf("openapi ScopeOrder = %v，期望 %v", got, wantOrder)
	}
	for i, w := range wantOrder {
		if ScopeOrder[i] != w {
			t.Fatalf("openapi ScopeOrder = %v，期望 %v", ScopeOrder, wantOrder)
		}
	}

	// 与 admin 源码里的 ScopeOrder 字面量比对
	adminSrc := readFileOrFail(t, adminScopePath())
	m := scopeOrderRe.FindStringSubmatch(adminSrc)
	if m == nil {
		t.Fatal("未从 admin/internal/model/scope.go 解析到 ScopeOrder")
	}
	// 字面量里写的是常量名（ScopeRead 等），先用 admin 自己的常量表把名字折算成值，
	// 再逐项比对顺序 —— 否则「只比长度」等于没比（常量顺序被调换也发现不了）。
	adminConsts := parseScopeConsts(adminSrc)
	var adminOrder []string
	for _, item := range strings.Split(m[1], ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		value, ok := adminConsts[item]
		if !ok {
			t.Fatalf("admin ScopeOrder 引用了未知常量 %q（可解析到的常量：%v）", item, adminConsts)
		}
		adminOrder = append(adminOrder, value)
	}
	if len(adminOrder) != len(wantOrder) {
		t.Fatalf("admin ScopeOrder 元素数 = %d，期望 %d（%v）", len(adminOrder), len(wantOrder), adminOrder)
	}
	for i, w := range wantOrder {
		if adminOrder[i] != w {
			t.Fatalf("admin ScopeOrder 顺序 = %v，期望 %v（与 openapi 侧口径必须一致）", adminOrder, wantOrder)
		}
	}
}

// TestAdminPermissionScopeValuesAreKnownScopes admin 的白名单值必须是 openapi 也认识的 scope，
// 且每个值都出现在 admin 的常量集合里（防止白名单里写了个不存在的 scope 名）。
func TestAdminPermissionScopeValuesAreKnownScopes(t *testing.T) {
	adminSrc := readFileOrFail(t, adminScopePath())
	adminConsts := parseScopeConsts(adminSrc)

	var entries []string
	for _, m := range permScopeEntryRe.FindAllStringSubmatch(adminSrc, -1) {
		entries = append(entries, m[1]+"="+m[2])
	}
	if len(entries) != 10 {
		t.Fatalf("PermissionScope 应恰好 10 个内容域权限串，解析到 %d 个：%v", len(entries), entries)
	}

	for _, m := range permScopeEntryRe.FindAllStringSubmatch(adminSrc, -1) {
		perm, constName := m[1], m[2]
		value, ok := adminConsts[constName]
		if !ok {
			t.Errorf("PermissionScope[%q] 引用了未知常量 %s", perm, constName)
			continue
		}
		if !IsValidScope(value) {
			t.Errorf("PermissionScope[%q] = %q，但 openapi 侧不认识这个 scope", perm, value)
		}
	}
}

// TestOpenAPISideHasNoWhitelist 白名单只属于 admin（arch §5）：
// openapi 没有 RBAC 权限串，也不该出现 PermissionScope —— 一旦出现说明有人把
// admin 的整套权限模型复制过来了，那是设计漂移。
func TestOpenAPISideHasNoWhitelist(t *testing.T) {
	src := readFileOrFail(t, "scope.go")
	if regexp.MustCompile(`PermissionScope\s*(:?=|map\[)`).MatchString(src) {
		t.Fatal("openapi/internal/model/scope.go 不应声明 PermissionScope（白名单只在 admin 侧）")
	}
	if regexp.MustCompile(`"entry:read"|"api_token:read"|"sites:read"`).MatchString(src) {
		t.Fatal("openapi/internal/model/scope.go 出现了 admin 权限串（设计漂移）")
	}
}
