// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// 本文件是 relation 引用摘要 SQL 的**静态断言**（不连 DB）。
//
// 为什么要断言 SQL 字面量：openapi 模块没有 DB fixture（共享知识第 11 条），而
//   - 站点隔离（e.site_id = ?）漏了 → 跨站泄漏（AC7 / N2）；
//   - 软删过滤（e.deleted_time IS NULL）漏了 → 软删条目仍被解析出标题；
//   - 可见性谓词（e.status = 'published'）漏了或被散落到业务层 → AC8 失效、审核流程未来改不动；
// 这三条都只能在 SQL 层验证，因此用字面量断言锁住。

// TestBuildRefSummarySQLRequirePublished requirePublished=true 时三个谓词齐备
func TestBuildRefSummarySQLRequirePublished(t *testing.T) {
	sql := buildRefSummarySQL(true)

	mustContain := []string{
		// 隔离与可见性（本测试的核心）
		"e.id IN ?",
		"e.site_id = ?",
		"e.deleted_time IS NULL",
		"e.status = 'published'",
		// 表名全带 contful_ 前缀（table_prefix_test.go 的运行时等价物）
		"contful_entries",
		"contful_schemas",
		"contful_entry_values",
		"contful_fields",
		// 摘要字段：title 兜底 ""（不是 admin 的 'Untitled'）
		"COALESCE(title_ev.text_value, '') AS title",
		"COALESCE(slug_ev.text_value, '')  AS slug",
		"cs.slug AS schema_slug",
		// 两个 LATERAL 子查询各自按 (entry_id, schema_id) 对齐
		"LEFT JOIN LATERAL",
		") title_ev ON true",
		") slug_ev ON true",
		"ORDER BY CASE f.name WHEN 'title' THEN 1 WHEN 'name' THEN 2 END",
		"LIMIT 1",
	}
	for _, want := range mustContain {
		if !strings.Contains(sql, want) {
			t.Errorf("buildRefSummarySQL(true) 缺少 %q", want)
		}
	}

	// 占位符只应有 2 个：ids（gorm 展开成 IN (?,?,…)）与 siteID —— 多出来的占位符意味着
	// 有人把常量/用户输入拼进了 SQL（注入面）
	if got := strings.Count(sql, "?"); got != 2 {
		t.Errorf("占位符数量 = %d, want 2（ids + siteID）", got)
	}
}

// TestBuildRefSummarySQLWithoutPublished requirePublished=false 时不出现 status 谓词
func TestBuildRefSummarySQLWithoutPublished(t *testing.T) {
	sql := buildRefSummarySQL(false)

	if strings.Contains(sql, "status") {
		t.Error("requirePublished=false 时不应出现 status 谓词（可见性判定由调用方决定）")
	}
	// 其余隔离谓词必须仍在
	for _, want := range []string{"e.id IN ?", "e.site_id = ?", "e.deleted_time IS NULL"} {
		if !strings.Contains(sql, want) {
			t.Errorf("buildRefSummarySQL(false) 缺少 %q", want)
		}
	}
}

// TestResolveEntryRefsEmptyIDsNoQuery ids 为空时直接返回 (nil, nil)，不碰 DB
func TestResolveEntryRefsEmptyIDsNoQuery(t *testing.T) {
	repo := NewEntryRepository(nil) // db 为 nil：任何 SQL 调用都会 panic，等于断言"没发 SQL"

	rows, err := repo.ResolveEntryRefs(context.Background(), uuid.New(), nil, true)
	if err != nil {
		t.Fatalf("ids 为空时不应报错: %v", err)
	}
	if rows != nil {
		t.Errorf("ids 为空时应返回 nil，实际 %#v", rows)
	}

	rows, err = repo.ResolveEntryRefs(context.Background(), uuid.New(), []uuid.UUID{}, false)
	if err != nil || rows != nil {
		t.Errorf("ids 为空切片时应返回 (nil, nil)，实际 (%#v, %v)", rows, err)
	}
}

// TestRefSummaryFieldCount 摘要字段集：4 个语义字段 + SchemaID（内部对齐用，不出现在响应里）
func TestRefSummaryFieldCount(t *testing.T) {
	s := RefSummary{}
	if s.Title != "" || s.Slug != "" || s.SchemaSlug != "" {
		t.Error("RefSummary 零值的字符串字段应为空串（title 兜底 \"\"，不是 \"Untitled\"）")
	}
	if s.ID != uuid.Nil || s.SchemaID != uuid.Nil {
		t.Error("RefSummary 零值的 UUID 字段应为 uuid.Nil")
	}
}
