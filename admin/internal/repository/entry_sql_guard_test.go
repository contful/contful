// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"os"
	"strings"
	"testing"
)

// 本文件是 admin 侧 relation 相关 SQL 的**静态断言**（不连 DB）。
//
// 与 openapi/internal/repository/entry_ref_sql_test.go 同款约定（共享知识第 11 条）：
// admin 模块也没有 DB fixture，而下面这几条都只能在 SQL 层验证 ——
//
//	① 站点隔离（e.site_id = ?）漏了     → 跨站泄漏（AC7 / N2，影响最大）
//	② 软删过滤（e.deleted_time IS NULL）漏了 → 软删条目仍被解析出标题
//	③ 无 site_id 的按 ID 批量查询又冒出来  → N2 复发（GetByIDsWithValues 已删，不得再加回来）
//	④ `ev.entry_id = entries.id`        → PG 报 missing FROM-clause entry（N8②）
//
// 做法：读 entry.go 源码、切出方法体、对 SQL 字面量做包含断言。
// 纯字符串检查，无 DB / 无网络依赖。

// entryRepoSource 读取同包 entry.go 的源码
func entryRepoSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("entry.go")
	if err != nil {
		t.Fatalf("读取 repository/entry.go 失败: %v", err)
	}
	return string(b)
}

// repoMethodBody 切出某个顶层函数（含方法）的源码段，直到下一个顶层 func 声明。
//
// gofmt 保证顶层 func 声明只在行首（"\nfunc "），因此朴素切分足够；
// 若签名未找到则返回 ("", false)。
func repoMethodBody(src, signature string) (string, bool) {
	i := strings.Index(src, signature)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest[len(signature):], "\nfunc "); j >= 0 {
		return rest[:len(signature)+j], true
	}
	return rest, true
}

// TestGetEntryOptionsByIDsHasSiteIsolation 唯一按 ID 批量回查入口必须自带站点隔离与软删过滤。
//
// 这是 AC7（跨站 ref 不返回）与 N2 修复的**根**：populate 的引用解析全部委托给这个方法，
// 只要这里的两个谓词在，admin 侧就不可能把别的站点条目的标题返回出去。
//
// 注意：本用例是 T02 验收第 6 条的源码守卫，同时也是"不要改这个 SQL"的提示 ——
// 它同时承担 options?ids= 的对外契约。
func TestGetEntryOptionsByIDsHasSiteIsolation(t *testing.T) {
	src := entryRepoSource(t)
	body, ok := repoMethodBody(src, "func (r *EntryRepository) GetEntryOptionsByIDs(")
	if !ok {
		t.Fatal("未找到 GetEntryOptionsByIDs（唯一定义，N2 修复的根）")
	}

	for _, want := range []string{
		"e.id IN ?",              // 批量回查
		"e.site_id = ?",          // 站点隔离（AC7）
		"e.deleted_time IS NULL", // 软删过滤
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GetEntryOptionsByIDs 缺少 %q（AC7 / N2 回归）", want)
		}
	}

	// 占位符只应有 2 个：ids + siteID（多出来的说明有人把变量拼进了 SQL）
	if got := strings.Count(body, "?"); got != 2 {
		t.Errorf("GetEntryOptionsByIDs 占位符数量 = %d, want 2（ids + siteID）", got)
	}
}

// TestFindReferencingEntriesHasSiteIsolation 反向引用 / 删除保护查询必须带站点隔离（AC7 / AC12）。
//
// 原实现只有 e.deleted_time IS NULL —— 会把"哪个站点的条目引用了你"连同 schema 名泄漏出去。
func TestFindReferencingEntriesHasSiteIsolation(t *testing.T) {
	src := entryRepoSource(t)
	body, ok := repoMethodBody(src, "func (r *EntryRepository) FindReferencingEntries(")
	if !ok {
		t.Fatal("未找到 FindReferencingEntries")
	}

	for _, want := range []string{
		"e.site_id = ?",          // 站点隔离（v1.7.0 修复）
		"e.deleted_time IS NULL", // 软删过滤
		"f.field_type = 'relation'",
		"GROUP BY", // 取代 DISTINCT：LATERAL 的 title 列需参与分组
		"ORDER BY e.updated_time DESC",
		"LIMIT ?",                // 上限保护（§12-U8：LIMIT 200）
		"cs.name AS schema_name", // AC12：元素含 schema_name
		"'Untitled'",             // title 兜底（与 options 契约一致）
		"title_ev.text_value",    // 复用 options 的 LATERAL 标题片段
	} {
		if !strings.Contains(body, want) {
			t.Errorf("FindReferencingEntries 缺少 %q", want)
		}
	}

	// 反向引用展示字段（AC12）：schema_id / schema_slug / title / updated_at
	for _, field := range []string{"AS schema_id", "AS schema_slug", "AS title", "AS updated_at"} {
		if !strings.Contains(body, field) {
			t.Errorf("FindReferencingEntries 的 SELECT 缺少 %q（AC12 展示字段）", field)
		}
	}
}

// TestNoUnscopedBatchQueryByIDs N2 的载体（不带 site_id 的按 ID 批量**读**查询）不得复活。
//
// v1.6.11 的 GetByIDsWithValues 只有 `id IN ?`，是跨站引用泄漏的直接成因，v1.7.0 已删。
// 这条用例防的是"有人图省事再加一个类似的方法"：任何带 `id IN ?` 且会读出条目数据的
// 方法，都必须同时带 site_id（批量回查一律走 GetEntryOptionsByIDs）。
//
// ⚠️ 覆盖范围刻意限定在**读**查询（Find / First / Scan）：
// 批量**写**操作（BatchDelete/BatchUpdateStatus/BatchPublish/BatchUnpublish）同样只有
// `id IN ?`，但那是 v1.7.0 之前既有的缺陷，已登记在 ai/release-arch-v1.7.0.md §20-①
// 建议单独开 issue，本轮不改（改它属于行为变更，不在 v1.7.0 范围）。用 Update/Delete
// 的写路径由 handler 侧的站点校验兜底，不构成读侧泄漏。
func TestNoUnscopedBatchQueryByIDs(t *testing.T) {
	src := entryRepoSource(t)

	if strings.Contains(src, "func (r *EntryRepository) GetByIDsWithValues") {
		t.Fatal("GetByIDsWithValues 已删除（N2 载体），不得恢复")
	}

	// 按顶层 func 切块（gofmt 保证 "\nfunc " 只在行首）
	blocks := strings.Split(src, "\nfunc ")
	checked := 0
	for _, block := range blocks {
		if strings.Contains(block, "id IN ?") {
			// 是否"读"查询：读用 Find/First/Scan 落地
			isRead := strings.Contains(block, ".Find(") ||
				strings.Contains(block, ".First(") ||
				strings.Contains(block, ".Scan(")
			if !isRead {
				continue // 写路径（批量更新/删除），见上面的 §20-① 说明
			}
			checked++
			if !strings.Contains(block, "site_id") {
				t.Errorf("出现不带 site_id 的按 ID 批量读查询（N2 回归风险）：%s",
					strings.TrimSpace(strings.SplitN(block, "\n", 2)[0]))
			}
		}
	}
	if checked == 0 {
		t.Error("扫描未命中任何读路径 —— 切块规则可能已失效（entry.go 结构变了？）")
	}
}

// TestNoBareEntriesAliasInKeywordFilter N8②：子查询里必须写全 contful_entries.id。
//
// GORM 对 ListByContentSchema 只生成 `FROM contful_entries`（无别名），
// 写 `entries.id` 会让 PG 报 "missing FROM-clause entry for table entries"（关键字搜索直接 500）。
func TestNoBareEntriesAliasInKeywordFilter(t *testing.T) {
	src := entryRepoSource(t)

	if strings.Contains(src, "ev.entry_id = entries.id") {
		t.Error("N8②：仍存在 `ev.entry_id = entries.id`（必须写成 contful_entries.id）")
	}

	body, ok := repoMethodBody(src, "func (r *EntryRepository) ListByContentSchema(")
	if !ok {
		t.Fatal("未找到 ListByContentSchema")
	}
	if !strings.Contains(body, "ev.entry_id = contful_entries.id") {
		t.Error("ListByContentSchema 的关键字子查询必须使用 contful_entries.id（N8②）")
	}
	// 关键字分支必须仍在 EXISTS 子查询里（不能因为改表名把逻辑改没了）
	if !strings.Contains(body, "EXISTS (") {
		t.Error("ListByContentSchema 的关键字过滤应是 EXISTS 子查询")
	}
}

// TestListBySiteConditionalPreloadValues AC3 / R-15：ListBySite 的 Values(+Field) 预载必须是**有条件**的。
//
//   - 无条件预载 → 不传 populate 的请求 SQL 数从 3 变 5，破 AC3 的回归基线；
//   - 完全不预载 → 不带 schema_id 的列表 populate 恒空（R-15）；
//   - 忘了 Preload("Field") → 拿不到 FieldType，relation 判定失效。
//
// 因此三个条件都要在源码里可指认。
func TestListBySiteConditionalPreloadValues(t *testing.T) {
	src := entryRepoSource(t)
	body, ok := repoMethodBody(src, "func (r *EntryRepository) ListBySite(")
	if !ok {
		t.Fatal("未找到 ListBySite")
	}

	if !strings.Contains(body, "filter.WithValues") {
		t.Error("ListBySite 的 Values 预载必须受 filter.WithValues 控制（R-15）")
	}
	if !strings.Contains(body, `Preload("Values"`) {
		t.Error("ListBySite 缺少 Preload(\"Values\")（R-15）")
	}
	if !strings.Contains(body, `Preload("Field")`) {
		t.Error("ListBySite 的 Values 预载内必须再预载 Field（否则拿不到 FieldType，relation 判定失效）")
	}
	// 条件必须是 if 分支（不能是无条件执行）
	if !strings.Contains(body, "if filter != nil && filter.WithValues") {
		t.Error("ListBySite 的 Values 预载应在 `if filter != nil && filter.WithValues` 分支内")
	}
}

// TestGetEntryOptionsByIDsSharedWithOptionsSQL options?ids= 与 populate 解析共用同一份 SQL 片段，
// 契约（EntryOptionItem 的 5 个字段）只有一个定义点。
//
// 一旦有人给 populate 另造一段 SELECT，两边摘要字段就会漂移（AC2 的 5 字段契约）。
func TestGetEntryOptionsByIDsSharedWithOptionsSQL(t *testing.T) {
	src := entryRepoSource(t)

	if n := strings.Count(src, "const entryOptionSelectSQL"); n != 1 {
		t.Errorf("entryOptionSelectSQL 应只有 1 处定义，实际 %d 处", n)
	}
	// 摘要 5 字段（AC2 / EntryOptionItem 契约）
	for _, want := range []string{
		"SELECT e.id, e.schema_id, cs.name AS schema_name",
		`COALESCE(title_ev.text_value, 'Untitled') AS title`,
		"AS updated_at",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("entryOptionSelectSQL 缺少 %q（AC2 的 5 字段契约）", want)
		}
	}

	// 使用方：GetEntryOptions（搜索）/ GetEntryOptionsByIDs（回查）两处
	for _, method := range []string{"GetEntryOptions(", "GetEntryOptionsByIDs("} {
		body, ok := repoMethodBody(src, "func (r *EntryRepository) "+method)
		if !ok {
			t.Fatalf("未找到 %s", method)
		}
		if !strings.Contains(body, "entryOptionSelectSQL") {
			t.Errorf("%s 未使用共享的 entryOptionSelectSQL 片段", method)
		}
	}
}
