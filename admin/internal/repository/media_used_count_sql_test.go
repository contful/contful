// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"os"
	"strings"
	"testing"
)

// 本文件是 v1.8.0 T02（used_count 记账 / asset 读取入口）的**SQL 字面量静态断言**（不连 DB）。
//
// 与 entry_sql_guard_test.go 同款约定（共享知识第 25 条）：admin 模块没有 DB fixture，
// 下面这几条只能在源码 / SQL 层验证 ——
//
//	① GetByIDsAndSite 漏 site_id 或 deleted_time → 跨站资源被判为合法（R-1，最严重）
//	② 记账又冒出 Increment/DecrementUsedCount → 两条并行的记账口径（共享知识第 20 条）
//	③ MediaAssetRefsByEntryIDs 漏 f.field_type = 'media' → 别的类型里的 UUID 被扣减
//	④ 跨仓储共用事务的两个入口（Tx / WithTx）被删 → 记账退化为非事务写（U1 失效）
//	⑤ ids 回查分支被绕过 → 前端按 asset_ids 顺序回填拿到全量列表
//
// 做法：读源码、切出方法体或 const 段、对 SQL 字面量做包含断言。纯字符串检查，无 DB / 网络依赖。

// assetRepoSource 读取同包 asset.go 的源码
func assetRepoSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("asset.go")
	if err != nil {
		t.Fatalf("读取 repository/asset.go 失败: %v", err)
	}
	return string(b)
}

// TestGetByIDsAndSiteHasSiteIsolation asset 按 ID 批量读取的**唯一入口**必须自带站点隔离与软删过滤。
//
// R-1：把 v1.7.0 的 N2（条目批量查询漏 site_id）复制到 asset 上 —— 写侧校验会放行别的站点的
// 资源 id，读侧 populate 会把别人的资源摘要返回出去。
func TestGetByIDsAndSiteHasSiteIsolation(t *testing.T) {
	src := assetRepoSource(t)
	body, ok := repoMethodBody(src, "func (r *AssetRepository) GetByIDsAndSite(")
	if !ok {
		t.Fatal("未找到 GetByIDsAndSite（写侧校验与读侧解析的唯一入口）")
	}

	for _, want := range []string{
		"id IN ?",              // 批量取
		"site_id = ?",          // 站点隔离（R-1）
		"deleted_time IS NULL", // 软删过滤
		"Find(&assets)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GetByIDsAndSite 缺少 %q", want)
		}
	}

	// 占位符只应有 2 个：ids + siteID（多出来的说明有人把变量拼进了 SQL）
	if got := strings.Count(body, "?"); got != 2 {
		t.Errorf("GetByIDsAndSite 占位符数量 = %d, want 2（ids + siteID）", got)
	}
}

// TestNoUnscopedAssetBatchRead 防「再写一个只按 id 查」的变体。
//
// 与 entry_sql_guard_test.go 的 TestNoUnscopedBatchQueryByIDs 同款：任何带 `id IN ?` 且
// 会读出资源数据的方法都必须同时带 site_id（唯一允许的例外是 GetByIDs —— v1.8.0 之前就存在
// 的遗留方法，见下方白名单）。
func TestNoUnscopedAssetBatchRead(t *testing.T) {
	src := assetRepoSource(t)

	// v1.8.0 之前的遗留方法：GetByIDs 只按 id 查。T03 已把 service/asset.go 的
	// Delete / BatchDelete 改成走 GetByIDsAndSite（站点隔离 + 软删过滤），因此当前
	// **没有任何生产路径**调用它；保留白名单只为免误报，新代码一律走 GetByIDsAndSite。
	const legacy = "(r *AssetRepository) GetByIDs("

	blocks := strings.Split(src, "\nfunc ")
	checked := 0
	for _, block := range blocks {
		if !strings.Contains(block, "id IN ?") {
			continue
		}
		isRead := strings.Contains(block, "Find(") ||
			strings.Contains(block, "First(") ||
			strings.Contains(block, "Scan(")
		if !isRead {
			continue // 写路径
		}
		checked++
		head := strings.TrimSpace(strings.SplitN(block, "\n", 2)[0])
		if strings.HasPrefix(head, legacy) {
			continue
		}
		if !strings.Contains(block, "site_id") {
			t.Errorf("出现不带 site_id 的按 ID 批量读查询（R-1 回归风险）：%s", head)
		}
	}
	if checked == 0 {
		t.Error("扫描未命中任何读路径 —— 切块规则可能已失效（asset.go 结构变了？）")
	}
}

// TestUsedCountAccountingIsUnified used_count 只有一个记账入口 AdjustUsedCounts。
//
// 共享知识第 20 条：IncrementUsedCount / DecrementUsedCount 是死代码（零调用、单条 +1/-1
// 无法表达「一个字段多个 id」与差量语义），v1.8.0 删除；任何重新引入的并行口径都会让
// used_count 与真实引用漂移（R-7）。
func TestUsedCountAccountingIsUnified(t *testing.T) {
	src := assetRepoSource(t)

	for _, gone := range []string{
		"func (r *AssetRepository) IncrementUsedCount(",
		"func (r *AssetRepository) DecrementUsedCount(",
	} {
		if strings.Contains(src, gone) {
			t.Errorf("已删除的死代码复活：%s（统一走 AdjustUsedCounts）", gone)
		}
	}

	body, ok := repoMethodBody(src, "func (r *AssetRepository) AdjustUsedCounts(")
	if !ok {
		t.Fatal("未找到 AdjustUsedCounts（唯一的 used_count 记账入口）")
	}

	for _, want := range []string{
		`UpdateColumn("used_count"`,
		"GREATEST(used_count + ?, 0)", // 负数兜底，不允许 used_count < 0
		"id = ?",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("AdjustUsedCounts 缺少 %q", want)
		}
	}

	// 空 map / 0 差值必须直接跳过（不产生 SQL）；一个字段多 id 的差量靠循环逐条更新
	if !strings.Contains(body, "if len(deltas) == 0") {
		t.Error("AdjustUsedCounts 必须对空 deltas 直接返回（0 SQL）")
	}
	if !strings.Contains(body, "if delta == 0") {
		t.Error("AdjustUsedCounts 必须跳过差值为 0 的键")
	}
}

// TestAdjustUsedCountsDoesNotOpenOwnTransaction U1：事务由调用方（entry 的 tx）持有。
//
// 这里明确断言 AdjustUsedCounts **不**自己开事务 —— 否则在已开启的 tx 内会多出
// SAVEPOINT / 独立事务，破坏「条目写入 + 记账」的原子性边界（service 层用
// assetRepo.WithTx(txRepo.Tx()) 复用同一个 *gorm.DB）。
func TestAdjustUsedCountsDoesNotOpenOwnTransaction(t *testing.T) {
	src := assetRepoSource(t)
	body, ok := repoMethodBody(src, "func (r *AssetRepository) AdjustUsedCounts(")
	if !ok {
		t.Fatal("未找到 AdjustUsedCounts")
	}

	if strings.Contains(body, ".Transaction(") {
		t.Error("AdjustUsedCounts 不应自行开事务（U1：由调用方在 entry tx 内调用）")
	}
}

// TestSharedTransactionAccessors 跨仓储共用同一个 *gorm.DB 的两个入口必须在位（U1）。
//
// 缺 Tx() → 拿不到 entry 的 tx，记账只能退化为事务后写（计数漂移）；缺 WithTx(tx) →
// AssetRepository 无法绑定到别人的事务。
func TestSharedTransactionAccessors(t *testing.T) {
	entrySrc := entryRepoSource(t)
	if !strings.Contains(entrySrc, "func (r *EntryRepository) Tx() *gorm.DB") {
		t.Error("EntryRepository.Tx() 缺失（U1：需要把 tx 外露给 AssetRepository.WithTx）")
	}
	if !strings.Contains(entrySrc, "\treturn r.db\n") {
		t.Error("EntryRepository.Tx() 必须返回 r.db（事务内即 tx）")
	}

	assetSrc := assetRepoSource(t)
	assetBody, ok := repoMethodBody(assetSrc, "func (r *AssetRepository) WithTx(")
	if !ok {
		t.Fatal("未找到 AssetRepository.WithTx(tx *gorm.DB)")
	}
	if !strings.Contains(assetBody, "&AssetRepository{db: tx}") {
		t.Error("WithTx 必须返回绑定到 tx 的仓储副本（否则记账不在同一事务里）")
	}
	if !strings.Contains(assetBody, "if tx == nil") {
		t.Error("WithTx 必须处理 tx == nil（降级返回原仓储，避免 nil 解引用）")
	}
}

// TestMediaAssetRefsByEntryIDsFiltersMediaFields 删条目时扣减 used_count 的取数 SQL。
//
// 共享知识第 17 条：必须带 f.field_type = 'media'，否则 text 字段里合法出现的 UUID
// 会被当成引用去扣减别人的 used_count。
// 共享知识第 20 条：口径是 (entry, field) 对数 → COUNT(DISTINCT (entry_id || ':' || field_id))。
func TestMediaAssetRefsByEntryIDsFiltersMediaFields(t *testing.T) {
	src := entryRepoSource(t)

	sqlBody, ok := repoMethodBody(src, "const mediaAssetRefsSQL =")
	if !ok {
		t.Fatal("未找到 mediaAssetRefsSQL（删条目 / 批量删条目的取数 SQL）")
	}

	for _, want := range []string{
		"f.field_type = 'media'",              // 只统计 media 字段
		"ev.entry_id IN ?",                    // 批量（1 条 SQL）
		"jsonb_array_elements_text",           // 展开 asset_ids
		"jsonb_typeof(ev.value->'asset_ids')", // 脏数据（非数组）不报错
		"COUNT(DISTINCT (mv.entry_id::text || ':' || mv.field_id::text))", // (entry, field) 对数口径
		"GROUP BY aid.a",
	} {
		if !strings.Contains(sqlBody, want) {
			t.Errorf("mediaAssetRefsSQL 缺少 %q", want)
		}
	}

	if strings.Contains(sqlBody, "COUNT(*)") {
		t.Error("mediaAssetRefsSQL 不能用 COUNT(*)：同字段内重复 id 会被重复计数（口径 = (entry, field) 对数）")
	}

	methodBody, ok := repoMethodBody(src, "func (r *EntryRepository) MediaAssetRefsByEntryIDs(")
	if !ok {
		t.Fatal("未找到 MediaAssetRefsByEntryIDs")
	}
	if !strings.Contains(methodBody, "mediaAssetRefsSQL") {
		t.Error("MediaAssetRefsByEntryIDs 必须使用共享的 mediaAssetRefsSQL 常量")
	}
	if !strings.Contains(methodBody, "if len(entryIDs) == 0") {
		t.Error("MediaAssetRefsByEntryIDs 必须对空入参直接返回（0 SQL）")
	}
}

// TestAssetListHasIDsBranch 「ids 优先」的过滤分支（GET /assets?ids=，§5.6）。
//
// 语义与 options?ids= 一致：ids 非空时忽略其它过滤条件。
func TestAssetListHasIDsBranch(t *testing.T) {
	src := assetRepoSource(t)
	body, ok := repoMethodBody(src, "func (r *AssetRepository) List(")
	if !ok {
		t.Fatal("未找到 AssetRepository.List")
	}

	if !strings.Contains(body, "if len(filter.IDs) > 0") {
		t.Error("List 缺少 filter.IDs 的过滤分支（§5.2 / §5.6）")
	}
	if !strings.Contains(body, `query = query.Where("id IN ?", filter.IDs)`) {
		t.Error("List 的 ids 分支必须写成 `Where(\"id IN ?\", filter.IDs)`")
	}
	// ids 优先：该分支必须是 if/else（非 ids 时才应用 keyword / folder 等过滤）
	if !strings.Contains(body, "} else {") {
		t.Error("List 的 ids 分支必须是 if/else 结构（ids 优先，忽略其它过滤）")
	}
}

// TestCountReferencedInFolderRecurses 文件夹删除保护的统计口径（T03 的 DeleteFolder 消费）。
//
// 必须是「站点隔离 + 软删过滤 + used_count > 0 + 递归含子孙文件夹」，全局 1 条 SQL。
func TestCountReferencedInFolderRecurses(t *testing.T) {
	src := assetRepoSource(t)
	body, ok := repoMethodBody(src, "func (r *AssetRepository) CountReferencedInFolder(")
	if !ok {
		t.Fatal("未找到 CountReferencedInFolder")
	}

	for _, want := range []string{
		"WITH RECURSIVE",
		"site_id = ?",
		"deleted_time IS NULL",
		"used_count > 0",
		"COUNT(*)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("CountReferencedInFolder 缺少 %q", want)
		}
	}
}
