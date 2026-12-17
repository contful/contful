// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// ============================================================================
// scope 契约的第三份副本 —— 跨 module 源码奇偶校验（ai/release-arch-v1.9.0.md §3.3）
// ============================================================================
//
// scope 契约在仓库里有三份副本，物理上无法互相 import（admin / openapi 的类型都在
// internal/ 下，pkg/api 是独立 module 且**禁止**依赖它们 —— arch F35）：
//
//	① admin/internal/model/scope.go        ← 唯一事实源
//	② openapi/internal/model/scope.go      ← 由 openapi/internal/model/scope_parity_test.go 守
//	③ pkg/api/types.go                     ← 由本文件守
//
// 本测试照 ② 的范式，直接读 admin 侧源码文本做静态比对，不依赖 DB、不依赖编译期耦合：
//
//	1. 5 个 scope 常量「名字 → 值」一一对应；
//	2. 值集合相等（双保险：防常量名改动后漏检）；
//	3. ScopeOrder 顺序一致（存储 / 响应 / 判定 / 前端 UI 四处都依赖这个顺序）；
//	4. writeScopes（写类蕴含 read 的集合）一致 —— 客户端的 TokenSelf.HasScope
//	   和 MCP 的工具裁剪都依赖它，漂了会静默多授权或少授权；
//	5. pkg/api **不得**出现 PermissionScope（那是 admin 的管理面白名单，
//	   admin 权限串泄漏到客户端 = 设计漂移）。

// adminScopePath admin/internal/model/scope.go 相对本测试目录的路径。
//
// 本包位于 contful/pkg/api：两级 .. 回到仓库根，再进 admin/internal/model。
func adminScopePath() string {
	return filepath.Join("..", "..", "admin", "internal", "model", "scope.go")
}

// pkgScopePath 本 module 里的 scope 副本（pkg/api/types.go）。
func pkgScopePath() string {
	return "types.go"
}

var (
	// scopeConstRe 抓 `ScopeRead = "read"` 这样的常量声明（与 openapi 侧同一条正则）。
	scopeConstRe = regexp.MustCompile(`(?m)^\s*(Scope\w+)\s*=\s*"([a-z_]+)"`)
	// scopeOrderRe 抓 ScopeOrder 的复合字面量 `[]string{...}`。
	scopeOrderRe = regexp.MustCompile(`(?s)ScopeOrder\s*=\s*\[\]string\{(.*?)\}`)
	// writeScopesRe 抓 writeScopes 的 map 字面量 `map[string]bool{...}`。
	writeScopesRe = regexp.MustCompile(`(?s)writeScopes\s*=\s*map\[string\]bool\{(.*?)\}`)
	// writeScopeKeyRe 抓 map 字面量里的键 `ScopeWriteDraft:`。
	writeScopeKeyRe = regexp.MustCompile(`(Scope\w+)\s*:`)
)

// readScopeFile 读文件，失败时打印绝对路径便于定位。
func readScopeFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		abs, _ := filepath.Abs(path)
		t.Fatalf("读取 %s 失败（%s）: %v", path, abs, err)
	}
	return string(data)
}

// parseScopeConsts 抽「常量名 → 值」。
func parseScopeConsts(src string) map[string]string {
	out := make(map[string]string)
	for _, m := range scopeConstRe.FindAllStringSubmatch(src, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// sortedScopeConstValues 抽常量值的排序列表（用于集合比较）。
func sortedScopeConstValues(src string) []string {
	var out []string
	for _, m := range scopeConstRe.FindAllStringSubmatch(src, -1) {
		out = append(out, m[2])
	}
	sort.Strings(out)
	return out
}

// parseScopeOrder 解析 ScopeOrder 字面量为「值的有序列表」。
//
// 字面量里写的是常量名（ScopeRead 等），必须先用该文件自己的常量表折算成值 ——
// 否则「只比长度」等于没比（常量顺序被调换也发现不了）。
func parseScopeOrder(t *testing.T, src, label string) []string {
	t.Helper()
	m := scopeOrderRe.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("未从 %s 解析到 ScopeOrder 字面量", label)
	}
	consts := parseScopeConsts(src)
	var order []string
	for _, item := range strings.Split(m[1], ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		value, ok := consts[item]
		if !ok {
			t.Fatalf("%s 的 ScopeOrder 引用了未知常量 %q（可解析到的常量：%v）", label, item, consts)
		}
		order = append(order, value)
	}
	return order
}

// parseWriteScopes 解析 writeScopes 的字面量键集合，折算成「值的有序列表」。
func parseWriteScopes(t *testing.T, src, label string) []string {
	t.Helper()
	m := writeScopesRe.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("未从 %s 解析到 writeScopes 字面量", label)
	}
	consts := parseScopeConsts(src)
	var values []string
	for _, km := range writeScopeKeyRe.FindAllStringSubmatch(m[1], -1) {
		value, ok := consts[km[1]]
		if !ok {
			t.Fatalf("%s 的 writeScopes 引用了未知常量 %q", label, km[1])
		}
		values = append(values, value)
	}
	sort.Strings(values)
	return values
}

// TestScopeParityConstants pkg/api 的 5 个 scope 常量必须与 admin 逐一对齐。
func TestScopeParityConstants(t *testing.T) {
	adminSrc := readScopeFile(t, adminScopePath())
	pkgSrc := readScopeFile(t, pkgScopePath())

	adminConsts := parseScopeConsts(adminSrc)
	pkgConsts := parseScopeConsts(pkgSrc)

	if len(adminConsts) == 0 {
		t.Fatal("未从 admin/internal/model/scope.go 解析到任何 ScopeXxx 常量")
	}
	if len(adminConsts) != 5 {
		t.Fatalf("admin 侧应恰好 5 个 scope 常量，解析到 %d 个：%v", len(adminConsts), adminConsts)
	}
	if len(pkgConsts) != 5 {
		t.Fatalf("pkg/api 侧应恰好 5 个 scope 常量，解析到 %d 个：%v", len(pkgConsts), pkgConsts)
	}

	// 1) 名字 → 值 一一对应
	for name, want := range adminConsts {
		got, ok := pkgConsts[name]
		if !ok {
			t.Errorf("pkg/api 缺少常量 %s（admin 值为 %q）", name, want)
			continue
		}
		if got != want {
			t.Errorf("常量 %s 值不一致：admin=%q pkg/api=%q", name, want, got)
		}
	}
	for name, got := range pkgConsts {
		if _, ok := adminConsts[name]; !ok {
			t.Errorf("pkg/api 多出常量 %s = %q（admin 侧没有）", name, got)
		}
	}

	// 2) 值集合相等（双保险：防常量名改动后漏检）
	if got, want := sortedScopeConstValues(pkgSrc), sortedScopeConstValues(adminSrc); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("scope 常量值集合不一致：admin=%v pkg/api=%v", want, got)
	}
}

// TestScopeParityOrder ScopeOrder 顺序两端口径必须一致。
//
// 顺序被四处依赖：DB 里存的数组顺序（规范化后落库）、API 响应顺序、
// admin/openapi 的判定、Console 的 normalizeScopes（前端按同一顺序展示）。
func TestScopeParityOrder(t *testing.T) {
	wantOrder := []string{"read", "write_draft", "publish", "delete", "schema_write"}

	// 运行时值（真正被 pkg/api 使用的那个）
	if got := ScopeOrder; strings.Join(got, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("pkg/api ScopeOrder = %v，期望 %v", got, wantOrder)
	}

	// 源码字面量（防「改源码但没改到被使用的那份」）
	pkgOrder := parseScopeOrder(t, readScopeFile(t, pkgScopePath()), "pkg/api/types.go")
	if strings.Join(pkgOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("pkg/api/types.go 的 ScopeOrder 字面量 = %v，期望 %v", pkgOrder, wantOrder)
	}

	adminOrder := parseScopeOrder(t, readScopeFile(t, adminScopePath()), "admin/internal/model/scope.go")
	if strings.Join(adminOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("admin ScopeOrder 顺序 = %v，期望 %v（与 pkg/api 口径必须一致）", adminOrder, wantOrder)
	}
}

// TestScopeParityWriteScopes 「写类 scope 蕴含 read」的集合两端必须一致。
//
// 这份集合在客户端也有语义（TokenSelf.HasScope 判定兜底 + MCP 工具裁剪），
// 漂了会静默「多授权」（把 publish 误判成含 read 之外的权限）或「少授权」。
func TestScopeParityWriteScopes(t *testing.T) {
	want := []string{"delete", "publish", "schema_write", "write_draft"} // sorted

	pkgWrite := parseWriteScopes(t, readScopeFile(t, pkgScopePath()), "pkg/api/types.go")
	if strings.Join(pkgWrite, ",") != strings.Join(want, ",") {
		t.Fatalf("pkg/api 的 writeScopes = %v，期望 %v", pkgWrite, want)
	}

	adminWrite := parseWriteScopes(t, readScopeFile(t, adminScopePath()), "admin/internal/model/scope.go")
	if strings.Join(adminWrite, ",") != strings.Join(want, ",") {
		t.Fatalf("admin 的 writeScopes = %v，期望 %v（与 pkg/api 口径必须一致）", adminWrite, want)
	}

	// 运行时值也要一致（上面比的是源码字面量）
	var runtimeWrite []string
	for _, scope := range ScopeOrder {
		if writeScopes[scope] {
			runtimeWrite = append(runtimeWrite, scope)
		}
	}
	sort.Strings(runtimeWrite)
	if strings.Join(runtimeWrite, ",") != strings.Join(want, ",") {
		t.Fatalf("pkg/api 运行期 writeScopes = %v，期望 %v", runtimeWrite, want)
	}
}

// TestScopeParityWriteImpliesReadInHasScope 「写类蕴含 read」在客户端的判定语义。
//
// 与 admin model.TokenContext.HasScope / openapi HasScope 同语义：
// 服务端规范化已补 read，客户端判定再兜底一次（防脏数据 / 旧响应）。
func TestScopeParityWriteImpliesReadInHasScope(t *testing.T) {
	for _, scope := range ScopeOrder {
		self := &TokenSelf{Scopes: []string{scope}}
		if !self.HasScope(ScopeRead) {
			t.Errorf("HasScope(read) 对 scopes=[%s] 应为 true（写类蕴含 read / read 自身）", scope)
		}
		// 非 read 且非自己 → 必须 false（不能「有写就全能」）
		if scope == ScopeRead {
			continue
		}
		for _, other := range ScopeOrder {
			if other == ScopeRead || other == scope {
				continue
			}
			if self.HasScope(other) {
				t.Errorf("HasScope(%s) 对 scopes=[%s] 应为 false（scope 之间不互相蕴含）", other, scope)
			}
		}
	}
	// 空集合不是「有 read」
	if (&TokenSelf{}).HasScope(ScopeRead) {
		t.Error("scopes 为空时 HasScope(read) 应为 false")
	}
}

// TestScopeParityClientHasNoWhitelist 白名单只属于 admin（arch §5）。
//
// pkg/api 持有 PermissionScope 会让人以为客户端也在做权限判定 —— 那是服务端的职责。
// 客户端只需认识 5 个 scope 值做展示 / 裁剪，不认识 admin 的权限串。
func TestScopeParityClientHasNoWhitelist(t *testing.T) {
	src := readScopeFile(t, pkgScopePath())

	if regexp.MustCompile(`PermissionScope\s*(:?=|map\[)`).MatchString(src) {
		t.Fatal("pkg/api/types.go 不应声明 PermissionScope（白名单只在 admin 侧）")
	}
	if regexp.MustCompile(`"entry:read"|"entry:publish"|"api_token:read"|"sites:read"`).MatchString(src) {
		t.Fatal("pkg/api/types.go 出现了 admin 权限串（设计漂移：客户端不做权限判定）")
	}
}

// TestScopeParityAdminWhitelistValuesAreKnown 白名单的**值**必须都是 pkg/api 认识的 scope。
//
// 客户端拿到的 403 文案里可能出现白名单映射出来的 scope 名，若白名单写了个
// pkg/api 不认识的 scope，MCP 的「缺哪个 scope」提示会给出一个前端/CLI 渲染不出来的值。
func TestScopeParityAdminWhitelistValuesAreKnown(t *testing.T) {
	adminSrc := readScopeFile(t, adminScopePath())
	adminConsts := parseScopeConsts(adminSrc)

	permScopeEntryRe := regexp.MustCompile(`(?m)^\s*"([a-z_]+:[a-z_]+)"\s*:\s*(Scope\w+)\s*,`)
	matches := permScopeEntryRe.FindAllStringSubmatch(adminSrc, -1)
	if len(matches) != 10 {
		t.Fatalf("admin PermissionScope 应恰好 10 个内容域权限串，解析到 %d 个", len(matches))
	}

	known := make(map[string]bool, len(ScopeOrder))
	for _, scope := range ScopeOrder {
		known[scope] = true
	}

	for _, m := range matches {
		perm, constName := m[1], m[2]
		value, ok := adminConsts[constName]
		if !ok {
			t.Errorf("PermissionScope[%q] 引用了未知常量 %s", perm, constName)
			continue
		}
		if !known[value] {
			t.Errorf("PermissionScope[%q] = %q，但 pkg/api 不认识这个 scope（ScopeOrder=%v）", perm, value, ScopeOrder)
		}
	}
}
