// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"os"
	"strings"
	"testing"
)

// 本文件是 v1.8.0 media 的 **used_count 记账接线守卫**（AC7 / 共享知识第 20 条）。
//
// 为什么需要它：`TestAssetDeleteProtectionWiring`（media_populate_test.go）守住了
// service/asset.go 的删除保护，但 service/entry.go 里的 **4 个记账点**没有静态守卫 ——
// 一旦后续改动把 `adjustMediaUsedCounts` 的某一路调用摘掉，代码照样编译、照样跑，
// 而 used_count 会静默漂移（引用计数只涨不落 → 资源删不掉；只落不涨 → 保护失效）。
// 真实的增减结果依赖 DB（属联调），这里只钉死「写了没写、写在哪、按什么顺序写」。
//
// 覆盖 6 条：
//
//	① Create / Update / Delete / BatchDelete 四个方法都必须调用 adjustMediaUsedCounts（4 路径齐备）；
//	② 4 处调用都必须在 WithTransaction 的回调里（U1：与条目写入同一事务，不能静默降级为事务外记账）；
//	③ Create 走 newValuesMediaDeltas（+）；Update 走 mediaDeltaDiff(new − old)，且旧值必须在
//	   DeleteValues 之前取（F13：删完再取就恒为 0 差值）；
//	④ Delete / BatchDelete 走 MediaAssetRefsByEntryIDs + negatedDeltas，且取引用必须在删除之前；
//	⑤ adjustMediaUsedCounts 必须用 assetRepo.WithTx(txRepo.Tx())（唯一同事务入口）；
//	⑥ parseAndValidateValues 必须带 siteID（F12：media 校验要做站点隔离）。

// usedCountEntrySource 读取同包 service/entry.go 源码（静态接线守卫用）。
func usedCountEntrySource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("entry.go")
	if err != nil {
		t.Fatalf("读取 service/entry.go 失败: %v", err)
	}
	return string(b)
}

// usedCountMethodBody 切出某个 (s *EntryService) 方法的源码段（到下一个顶层 func 声明为止）。
func usedCountMethodBody(src, method string) (string, bool) {
	sig := "func (s *EntryService) " + method + "("
	i := strings.Index(src, sig)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest[len(sig):], "\nfunc "); j >= 0 {
		return rest[:len(sig)+j], true
	}
	return rest, true
}

// TestMediaUsedCountAllFourPathsWired AC7 的四条路径一条不落。
func TestMediaUsedCountAllFourPathsWired(t *testing.T) {
	src := usedCountEntrySource(t)

	cases := []struct {
		method string
		// wantDeltas 该路径算出差值的唯一实现点（不同路径口径不同，不许互换）
		wantDeltas []string
	}{
		{method: "Create", wantDeltas: []string{"newValuesMediaDeltas("}},
		{method: "Update", wantDeltas: []string{
			"mediaDeltas(entry.Values)",
			"newValuesMediaDeltas(",
			"mediaDeltaDiff(",
		}},
		{method: "Delete", wantDeltas: []string{
			"MediaAssetRefsByEntryIDs(",
			"negatedDeltas(",
		}},
		{method: "BatchDelete", wantDeltas: []string{
			"MediaAssetRefsByEntryIDs(",
			"negatedDeltas(",
		}},
	}

	for _, c := range cases {
		t.Run(c.method, func(t *testing.T) {
			body, ok := usedCountMethodBody(src, c.method)
			if !ok {
				t.Fatalf("未找到 EntryService.%s", c.method)
			}

			// ① 记账调用必须存在
			if !strings.Contains(body, "adjustMediaUsedCounts(") {
				t.Errorf("EntryService.%s 未调用 adjustMediaUsedCounts —— used_count 会静默漂移", c.method)
			}

			// ② 必须在 WithTransaction 的回调内（U1：同一事务）
			txIdx := strings.Index(body, "WithTransaction(")
			if txIdx < 0 {
				t.Fatalf("EntryService.%s 找不到 WithTransaction（无法保证记账与写入同事务）", c.method)
			}
			if adjIdx := strings.Index(body, "adjustMediaUsedCounts("); adjIdx >= 0 && adjIdx < txIdx {
				t.Errorf("EntryService.%s 的 adjustMediaUsedCounts 出现在 WithTransaction 之前"+
					"（U1：必须在事务回调内记账，adj@%d, tx@%d）", c.method, adjIdx, txIdx)
			}

			// 该路径的差值口径（unique implementation point）
			for _, want := range c.wantDeltas {
				if !strings.Contains(body, want) {
					t.Errorf("EntryService.%s 缺少差值口径 %q", c.method, want)
				}
			}
		})
	}
}

// TestMediaUsedCountOrderingBeforeDelete 取旧值 / 取引用必须早于删除（F13 / F14）。
//
// Update 是「DeleteValues 全删 + 重建」，删完再读旧值恒为 0 差值 → used_count 只涨不落。
func TestMediaUsedCountOrderingBeforeDelete(t *testing.T) {
	src := usedCountEntrySource(t)

	updateBody, ok := usedCountMethodBody(src, "Update")
	if !ok {
		t.Fatal("未找到 EntryService.Update")
	}
	oldIdx := strings.Index(updateBody, "mediaDeltas(entry.Values)")
	delValuesIdx := strings.Index(updateBody, "DeleteValues(")
	if oldIdx < 0 || delValuesIdx < 0 {
		t.Fatalf("Update 缺少关键调用（oldDeltas@%d, DeleteValues@%d）", oldIdx, delValuesIdx)
	}
	if oldIdx > delValuesIdx {
		t.Errorf("Update 取旧 media 引用必须在 DeleteValues 之前（F13：old@%d, deleteValues@%d）",
			oldIdx, delValuesIdx)
	}

	// Delete / BatchDelete：取引用必须在删条目之前，否则拿到的引用恒为空
	for _, c := range []struct {
		method     string
		deleteCall string
	}{
		{method: "Delete", deleteCall: "txRepo.Delete("},
		{method: "BatchDelete", deleteCall: "txRepo.BatchDelete("},
	} {
		body, ok := usedCountMethodBody(src, c.method)
		if !ok {
			t.Fatalf("未找到 EntryService.%s", c.method)
		}
		refIdx := strings.Index(body, "MediaAssetRefsByEntryIDs(")
		delIdx := strings.Index(body, c.deleteCall)
		if refIdx < 0 || delIdx < 0 {
			t.Fatalf("%s 缺少关键调用（refs@%d, %s@%d）", c.method, refIdx, c.deleteCall, delIdx)
		}
		if refIdx > delIdx {
			t.Errorf("%s 取 media 引用必须在删除之前（refs@%d, %s@%d）—— 否则扣减恒为 0",
				c.method, refIdx, c.deleteCall, delIdx)
		}
	}
}

// TestAdjustMediaUsedCountsUsesSharedTx 同事务的唯一入口（U1）。
//
// 只有走 assetRepo.WithTx(txRepo.Tx()) 才会复用 entry 的 *gorm.DB；换成 assetRepo 自身
// （或 WithTransaction）会在已开启的事务里另开一条连接 → 记账与写入不再原子。
func TestAdjustMediaUsedCountsUsesSharedTx(t *testing.T) {
	src := usedCountEntrySource(t)

	body, ok := usedCountMethodBody(src, "adjustMediaUsedCounts")
	if !ok {
		t.Fatal("未找到 EntryService.adjustMediaUsedCounts")
	}

	for _, want := range []string{
		"WithTx(txRepo.Tx())", // U1：跨仓储复用同一 tx
		"AdjustUsedCounts(",   // 统一记账入口（不再有 Increment/DecrementUsedCount）
	} {
		if !strings.Contains(body, want) {
			t.Errorf("adjustMediaUsedCounts 缺少 %q", want)
		}
	}

	// 负数 / 空差值不该产生 SQL —— 由 AdjustUsedCounts 内部兜底，这里只钉住「无差值直接返回」
	if !strings.Contains(body, "len(deltas) == 0") {
		t.Error("adjustMediaUsedCounts 必须对空 deltas 直接返回（0 SQL，R2 基线）")
	}

	// 禁止另开事务（会破坏原子性 / 产生 savepoint 噪音）
	if strings.Contains(body, "WithTransaction(") {
		t.Error("adjustMediaUsedCounts 不得自行开事务（U1：事务由 entry 的 tx 持有）")
	}
}

// TestParseAndValidateValuesTakesSiteID F12：校验必须能拿到 siteID 才能做站点隔离。
//
// 签名里没有 siteID → validateMediaValue 无法比对 asset.site_id（跨站资源会被当成本站资源）。
func TestParseAndValidateValuesTakesSiteID(t *testing.T) {
	src := usedCountEntrySource(t)

	sig := "func (s *EntryService) parseAndValidateValues("
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatal("未找到 EntryService.parseAndValidateValues")
	}
	end := strings.Index(src[i:], "{")
	if end < 0 {
		t.Fatal("无法定位 parseAndValidateValues 的签名结尾")
	}
	signature := src[i : i+end]

	if !strings.Contains(signature, "siteID uuid.UUID") {
		t.Errorf("parseAndValidateValues 的签名缺少 siteID（F12 站点隔离）：%s", signature)
	}

	body, ok := usedCountMethodBody(src, "parseAndValidateValues")
	if !ok {
		t.Fatal("未找到 EntryService.parseAndValidateValues 的方法体")
	}
	for _, want := range []string{
		`field.FieldType == "media"`, // media 走归一化覆盖
		"validateMediaValue(",        // 8 条规则在校验函数里
		"setAuxiliaryValue(",         // text_value 落值
	} {
		if !strings.Contains(body, want) {
			t.Errorf("parseAndValidateValues 缺少 %q", want)
		}
	}

	// setAuxiliaryValue 的调用必须晚于 media 校验/归一化（否则 text_value 取不到归一化后的 id）
	validateIdx := strings.Index(body, "validateMediaValue(")
	auxIdx := strings.Index(body, "setAuxiliaryValue(")
	if validateIdx >= 0 && auxIdx >= 0 && auxIdx < validateIdx {
		t.Errorf("setAuxiliaryValue 必须在校验/归一化之后（aux@%d, validate@%d）", auxIdx, validateIdx)
	}
}

// TestMediaUsedCountNoLegacyIncrementCalls 不许再出现分叉的记账口径（共享知识第 20 条）。
//
// Increment/DecrementUsedCount 已在 v1.8.0 删除（单条 +1/-1 的老口径）；service 层若再调用
// 它们（或直接 UpdateColumn("used_count")），就会绕开 GREATEST(...,0) 兜底与事务。
func TestMediaUsedCountNoLegacyIncrementCalls(t *testing.T) {
	src := usedCountEntrySource(t)

	for _, gone := range []string{
		"IncrementUsedCount(",
		"DecrementUsedCount(",
		`UpdateColumn("used_count"`,
	} {
		if strings.Contains(src, gone) {
			t.Errorf("service/entry.go 出现了被禁的旧记账口径 %q —— 一律走 adjustMediaUsedCounts", gone)
		}
	}
}
