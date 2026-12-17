// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// 本文件是 media 资源解析 SQL 的**静态断言**（不连 DB，共享知识第 25 条）。
//
// 为什么要断言 SQL 字面量：openapi 模块没有 DB fixture，而
//   - 站点隔离（site_id = ?）漏了 → 跨站资源被解析出来（评审 F15 / R-1）；
//   - 软删过滤（deleted_time IS NULL）漏了 → 已被删除的资源仍被返回；
//   - 表名写成裸 assets → Issue #114 的翻版（table_prefix_test.go 的等价断言）；
// 这三条都只在 SQL 层可验证，因此用字面量断言锁死。

// TestAssetResolveSQLIsolationPredicates 隔离谓词齐备 + 表名带前缀 + 占位符数量固定。
func TestAssetResolveSQLIsolationPredicates(t *testing.T) {
	mustContain := []string{
		// 站点隔离 + 软删过滤（本测试的核心）
		"site_id = ?",
		"id IN ?",
		"deleted_time IS NULL",
		// 表名必须带 contful_ 前缀
		"FROM contful_assets",
		// 投影列（ResolvedAsset / GraphQL Asset 的字段来源）
		"original_name",
		"thumbnail_url",
		"mime_type",
		"duration",
		"url",
		"alt",
		"title",
	}
	for _, want := range mustContain {
		if !strings.Contains(assetResolveSQL, want) {
			t.Errorf("assetResolveSQL 缺少 %q", want)
		}
	}

	// 占位符只应有 2 个：ids（gorm 展开成 IN (?,?,…)）与 siteID
	if got := strings.Count(assetResolveSQL, "?"); got != 2 {
		t.Errorf("占位符数量 = %d, want 2（ids + siteID）", got)
	}

	// 不得出现 *（SELECT * 会让投影随表结构漂移，投递契约静默变形）
	if strings.Contains(assetResolveSQL, "*") {
		t.Error("assetResolveSQL 不得 SELECT *：投递层只投影明确的列")
	}
}

// TestAssetResolveSQLNoBareTableName 裸表名（不带 contful_ 前缀）不得出现。
//
// 判定口径与 table_prefix_test.go 一致：裸表名必须以独立标识符出现
// （"contful_assets" 里的 assets 前面是 `_`，属标识符字符 → 不算命中）。
func TestAssetResolveSQLNoBareTableName(t *testing.T) {
	if containsTableToken(assetResolveSQL, "assets") {
		t.Errorf("assetResolveSQL 里出现了裸表名 assets（应为 contful_assets）:\n%s", assetResolveSQL)
	}
	// 反向确认：带前缀的表名确实能被 SQL 关键字匹配识别（避免上面那条恒真的假通过）
	if !sqlKeywordRe.MatchString(assetResolveSQL) {
		t.Error("前提不成立：assetResolveSQL 应被识别为 SQL 语句")
	}
	if !containsTableToken(assetResolveSQL, "contful_assets") {
		t.Error("前提不成立：assetResolveSQL 应包含 contful_assets")
	}
}

// TestAssetTableNamePrefixed Asset.TableName() 带 contful_ 前缀（table_prefix_test.go 的补充断言）
func TestAssetTableNamePrefixed(t *testing.T) {
	var asset Asset
	if got, want := asset.TableName(), "contful_assets"; got != want {
		t.Errorf("Asset.TableName() = %q, want %q", got, want)
	}
}

// TestResolveAssetsEmptyIDsNoQuery ids 为空时直接返回 (nil, nil)，不碰 DB。
//
// db 为 nil：任何 SQL 调用都会 panic，等于断言「没发 SQL」。
func TestResolveAssetsEmptyIDsNoQuery(t *testing.T) {
	repo := NewAssetRepository(nil)

	rows, err := repo.ResolveAssets(context.Background(), uuid.New(), nil)
	if err != nil {
		t.Fatalf("ids 为空时不应报错: %v", err)
	}
	if rows != nil {
		t.Errorf("ids 为空时应返回 nil，实际 %#v", rows)
	}

	rows, err = repo.ResolveAssets(context.Background(), uuid.New(), []uuid.UUID{})
	if err != nil || rows != nil {
		t.Errorf("ids 为空切片时应返回 (nil, nil)，实际 (%#v, %v)", rows, err)
	}
}
