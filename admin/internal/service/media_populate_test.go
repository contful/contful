// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// 本文件是 v1.8.0 T03（admin 读侧 media populate 分派 + 删除保护）的**纯函数 / 静态守卫**测试。
//
// 与既有测试文件的分工（同包内不重叠、不重名）：
//
//	media_ref_test.go           : mediaAssetIDsOf / mediaDeltas / populateKindOf 形态表（T01）
//	relation_ref_test.go        : 收集阶段忽略规则 + ref 上限（T02/v1.7.0）
//	relation_ref_shapes_test.go : resolveFieldItems 的保序/去重
//	本文件                       : (1) 分派表的**行为**（未登记类型必 continue、media 真的进入解析）
//	                              (2) media 上限与 relation **合并计数**
//	                              (3) resolveAssetItems 的保序/去重/空结果
//	                              (4) ResolveAssetRefs 的 0 SQL 契约与缺失依赖的显式报错
//	                              (5) 删除保护：AssetInUseError 契约 + service/asset.go 接线守卫
//
// 全部用例**不触 DB**：EntryService.entryRepo / assetRepo 故意留 nil —— 一旦真的走到 SQL
// 就会 panic，测试立刻失败，这本身就是断言的一部分（仓库无 DB fixture，共享知识第 25 条）。

// mediaEntry 构造一个只带 1 个 media 字段值的条目（落库形态 {"asset_ids":[…]}）
func mediaEntry(fieldName string, assetIDs ...string) *model.Entry {
	arr := make([]interface{}, 0, len(assetIDs))
	for _, id := range assetIDs {
		arr = append(arr, id)
	}
	return &model.Entry{
		ID: uuid.New(),
		Values: []model.EntryValue{{
			Field: &model.Field{ID: uuid.New(), Name: fieldName, FieldType: "media"},
			Value: model.JSONB{"asset_ids": arr},
		}},
	}
}

// mediaAssetIDList 生成 n 个互不相同的 asset UUID 字符串
func mediaAssetIDList(n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, uuid.New().String())
	}
	return out
}

// TestPopulateRelationsMediaSkipsUnregisteredFieldTypes 分派表的铁律（D1 / 共享知识第 17 条）：
// 未登记的字段类型**绝不进展开路径** —— 即使它的值长得像 media / relation 的落库形态。
//
// 判据：返回 (nil, nil) 且不 panic（entryRepo / assetRepo 为 nil，走到 SQL 必炸）。
func TestPopulateRelationsMediaSkipsUnregisteredFieldTypes(t *testing.T) {
	s := &EntryService{}
	assetID := uuid.New().String()
	entryID := uuid.New().String()

	cases := []struct {
		fieldType string
		value     model.JSONB
	}{
		{"text", model.JSONB{"asset_ids": []interface{}{assetID}}},
		{"rich_text", model.JSONB{"asset_ids": []interface{}{assetID}}},
		{"json", model.JSONB{"asset_ids": []interface{}{assetID}}},
		{"url", model.JSONB{"asset_ids": []interface{}{assetID}}},
		{"enum", model.JSONB{"value": map[string]interface{}{"asset_ids": []interface{}{assetID}}}},
		{"password", model.JSONB{"asset_ids": []interface{}{assetID}}},
		{"number", refValueOf(entryID)},                             // text 型 UUID 之外的另一种误解析：relation 形态也要挡
		{"", model.JSONB{"asset_ids": []interface{}{assetID}}},      // 空 field_type
		{"Media", model.JSONB{"asset_ids": []interface{}{assetID}}}, // 大小写敏感，不做归一化
	}

	for _, c := range cases {
		t.Run("field_type="+c.fieldType, func(t *testing.T) {
			entries := []*model.Entry{{
				ID: uuid.New(),
				Values: []model.EntryValue{{
					Field: &model.Field{Name: "cover", FieldType: c.fieldType},
					Value: c.value,
				}},
			}}

			got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"cover"})
			if got != nil || err != nil {
				t.Errorf("未登记类型 %q 不得进展开路径: got=(%#v, %v), want (nil, nil)", c.fieldType, got, err)
			}
		})
	}
}

// TestPopulateRelationsMediaNotNamedIsSkipped 未点名的 media 字段不展开（与 relation 同规则）。
func TestPopulateRelationsMediaNotNamedIsSkipped(t *testing.T) {
	s := &EntryService{}
	entries := []*model.Entry{mediaEntry("cover", uuid.New().String())}

	got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"gallery"})
	if got != nil || err != nil {
		t.Errorf("未点名的 media 字段不应被展开: got=(%#v, %v), want (nil, nil)", got, err)
	}
}

// TestPopulateRelationsMediaWithEmptyValueIsSkipped 空值 / 脏值的 media 字段不产生引用（0 SQL）。
func TestPopulateRelationsMediaWithEmptyValueIsSkipped(t *testing.T) {
	s := &EntryService{}

	for _, value := range []model.JSONB{
		{},
		{"asset_ids": []interface{}{}},
		{"asset_ids": nil},
		{"asset_ids": "not-an-array"},
		{"asset_ids": []interface{}{"not-a-uuid"}},
		{"media_id": uuid.New().String(), "url": "/assets/x.png"}, // v1.7.x 的错键（从未有数据）
		nil,
	} {
		entries := []*model.Entry{{
			ID: uuid.New(),
			Values: []model.EntryValue{{
				Field: &model.Field{Name: "cover", FieldType: "media"},
				Value: value,
			}},
		}}
		got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"cover"})
		if got != nil || err != nil {
			t.Errorf("value=%#v 不应产生解析结果: got=(%#v, %v), want (nil, nil)", value, got, err)
		}
	}
}

// TestPopulateRelationsMediaReachesAssetResolver 分派表**真的**把 media 送进了 asset 解析路径。
//
// 判据：assetRepo 留 nil（没有 DB fixture），因此 media 有有效资产 id 时 ResolveAssetRefs 会
// 返回 errAssetRepoNotConfigured 并被 PopulateRelations 用 %w 包装 —— 只要拿到这个错误，
// 就证明「收集 → 上限 → 分派到 asset 解析」整条链路已通（返回 (nil,nil) 反而说明 media 被漏掉）。
//
// ⚠️ 这是脱离 DB 能断言的**最大范围**：asset 实际解析结果（跨站/软删静默跳过）由
// GetByIDsAndSite 的 SQL 字面量断言（repository/media_used_count_sql_test.go）+ 联调覆盖。
func TestPopulateRelationsMediaReachesAssetResolver(t *testing.T) {
	s := &EntryService{}
	entries := []*model.Entry{mediaEntry("cover", uuid.New().String())}

	got, err := s.PopulateRelations(nil, uuid.New(), entries, []string{"cover"})
	if err == nil {
		t.Fatalf("media 有有效 asset id 时必须进入 asset 解析路径（应为缺少 assetRepo 的错误），实际 got=%#v", got)
	}
	if got != nil {
		t.Errorf("报错时应返回 nil 结果，实际 %#v", got)
	}
	if !errors.Is(err, errAssetRepoNotConfigured) {
		t.Errorf("错误应可 errors.Is(errAssetRepoNotConfigured) 命中，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "failed to resolve referenced assets") {
		t.Errorf("错误应由 PopulateRelations 包装成 asset 解析失败，实际 %q", err.Error())
	}
}

// TestPopulateRelationsMediaCountsTowardRefLimit media 的 asset id 计入整请求上限（不放松 DoS 护栏）。
func TestPopulateRelationsMediaCountsTowardRefLimit(t *testing.T) {
	s := &EntryService{}
	ids := mediaAssetIDList(maxPopulateRefs + 1) // 201 个不同 asset id
	entries := []*model.Entry{mediaEntry("cover", append(ids, ids[:5]...)...)}

	got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"cover"})
	if err == nil {
		t.Fatalf("201 个 asset id 应超限，实际 got=%#v", got)
	}
	if got != nil {
		t.Errorf("报错时应返回 nil 结果，实际 %#v", got)
	}
	if !errors.Is(err, ErrPopulateTooManyRefs) {
		t.Fatalf("错误必须可由 errors.Is(ErrPopulateTooManyRefs) 命中（handler 靠它映射 400）: %v", err)
	}
	if !strings.Contains(err.Error(), "got 201") {
		t.Errorf("计数必须是去重后的 201，实际 %q", err.Error())
	}
}

// TestPopulateRelationsMergedRefLimitAcrossKinds 上限是 **relation + media 合并计数**：
// 150 个 asset id + 51 个 entry ref = 201 → 超限（不能因为分了两类就各拿 200 配额）。
func TestPopulateRelationsMergedRefLimitAcrossKinds(t *testing.T) {
	s := &EntryService{}

	mixed := &model.Entry{
		ID: uuid.New(),
		Values: []model.EntryValue{
			{
				Field: &model.Field{ID: uuid.New(), Name: "cover", FieldType: "media"},
				Value: func() model.JSONB {
					arr := make([]interface{}, 0, 150)
					for _, id := range mediaAssetIDList(150) {
						arr = append(arr, id)
					}
					return model.JSONB{"asset_ids": arr}
				}(),
			},
			{
				Field: &model.Field{ID: uuid.New(), Name: "author", FieldType: "relation"},
				Value: refValueOf(makeRefIDs(maxPopulateRefs - 150 + 1)...), // 51 个
			},
		},
	}

	got, err := s.PopulateRelations(nil, uuid.Nil, []*model.Entry{mixed}, []string{"cover", "author"})
	if err == nil {
		t.Fatalf("150 asset + 51 ref = 201 应超限，实际 got=%#v", got)
	}
	if !errors.Is(err, ErrPopulateTooManyRefs) {
		t.Fatalf("应命中 ErrPopulateTooManyRefs，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "got 201") {
		t.Errorf("合并计数应为 201，实际 %q", err.Error())
	}
}

// TestPopulateRelationsMediaOnlyDoesNotTouchEntryRepo 纯 media 的展开**不得**发起 entry 引用查询
// （该路无 relation ref → 0 SQL；entryRepo 留 nil，若误调会 panic）。
//
// 断言方式：有 media 引用且没有 relation 引用时，拿到的错误必须是 asset 侧的错误，
// 而不是 entry 侧的 panic —— 直接把「每路只在自己有 id 时才发 SQL」钉死。
func TestPopulateRelationsMediaOnlyDoesNotTouchEntryRepo(t *testing.T) {
	s := &EntryService{entryRepo: nil, assetRepo: nil}
	entries := []*model.Entry{mediaEntry("cover", uuid.New().String())}

	_, err := s.PopulateRelations(nil, uuid.New(), entries, []string{"cover"})
	if err == nil {
		t.Fatal("应报缺少 assetRepo")
	}
	if !strings.Contains(err.Error(), "referenced assets") {
		t.Errorf("纯 media 展开只应触发 asset 路，实际错误 %q", err.Error())
	}
}

// TestResolveAssetItemsOrderAndDedup 锁定 media 的输出顺序契约：
// 顺序 = asset_ids 写入顺序（不能用 SQL 返回顺序），同 field 内重复 id 只留第一次，未命中的跳过。
func TestResolveAssetItemsOrderAndDedup(t *testing.T) {
	a := model.AssetSummaryItem{ID: mediaTestUUID("11111111-1111-1111-1111-111111111111"), Name: "a.png", URL: "/assets/a.png"}
	b := model.AssetSummaryItem{ID: mediaTestUUID("22222222-2222-2222-2222-222222222222"), Name: "b.png", URL: "/assets/b.png"}

	// byID 的插入顺序与 ids 相反（模拟 SQL 按 created_time DESC 返回 b 在前）
	byID := map[uuid.UUID]model.AssetSummaryItem{b.ID: b, a.ID: a}

	ids := []uuid.UUID{
		a.ID,
		mediaTestUUID("33333333-3333-3333-3333-333333333333"), // 解析不到（跨站/软删/已删）→ 跳过
		b.ID,
		a.ID, // 重复 → 只出现一次
	}

	got := resolveAssetItems(ids, byID)
	want := []model.AssetSummaryItem{a, b}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveAssetItems() = %#v, want %#v（顺序必须等于 asset_ids 顺序且去重）", got, want)
	}
}

// TestResolveAssetItemsEmptyResult 无任何可展示资源时返回 nil（调用方据此不写该 field 键）。
func TestResolveAssetItemsEmptyResult(t *testing.T) {
	a := model.AssetSummaryItem{ID: uuid.New(), Name: "a.png"}
	byID := map[uuid.UUID]model.AssetSummaryItem{a.ID: a}
	ids := []uuid.UUID{uuid.New()} // 全部未命中

	if got := resolveAssetItems(ids, byID); got != nil {
		t.Errorf("all ids unresolved: got %#v, want nil", got)
	}
	if got := resolveAssetItems(nil, byID); got != nil {
		t.Errorf("nil ids: got %#v, want nil", got)
	}
	if got := resolveAssetItems(ids, nil); got != nil {
		t.Errorf("nil byID: got %#v, want nil", got)
	}
	if got := resolveAssetItems([]uuid.UUID{}, map[uuid.UUID]model.AssetSummaryItem{}); got != nil {
		t.Errorf("empty inputs: got %#v, want nil", got)
	}
}

// TestResolveAssetRefsEmptyIDsIsZeroSQL 无 asset 引用时**不发起任何 SQL**（也不报错）。
// assetRepo 留 nil：真发了 SQL 会 panic —— 这是 AC5 / R2 的回归基线。
func TestResolveAssetRefsEmptyIDsIsZeroSQL(t *testing.T) {
	s := &EntryService{} // assetRepo nil

	for _, ids := range [][]uuid.UUID{nil, {}} {
		got, err := s.ResolveAssetRefs(nil, uuid.Nil, ids, ResolveOptions{})
		if got != nil || err != nil {
			t.Errorf("ids=%#v: got (%#v, %v), want (nil, nil)（无引用即 0 SQL）", ids, got, err)
		}
	}
}

// TestResolveAssetRefsMissingRepoFailsLoudly 装配缺陷（assetRepo 未注入）要显式报错、不 panic。
func TestResolveAssetRefsMissingRepoFailsLoudly(t *testing.T) {
	var nilSvc *EntryService
	ids := []uuid.UUID{uuid.New()}

	if _, err := nilSvc.ResolveAssetRefs(nil, uuid.Nil, ids, ResolveOptions{}); !errors.Is(err, errAssetRepoNotConfigured) {
		t.Errorf("nil service: err = %v, want errAssetRepoNotConfigured", err)
	}
	if _, err := (&EntryService{}).ResolveAssetRefs(nil, uuid.Nil, ids, ResolveOptions{}); !errors.Is(err, errAssetRepoNotConfigured) {
		t.Errorf("missing assetRepo: err = %v, want errAssetRepoNotConfigured", err)
	}
}

// ============ 删除保护（v1.8.0 / Q4） ============

// TestAssetInUseErrorContract 409 错误类型的契约：errors.Is 可命中 + 文案可指认数量。
func TestAssetInUseErrorContract(t *testing.T) {
	t.Run("单个资源 → 文案带 used_count", func(t *testing.T) {
		err := &AssetInUseError{Blocked: []model.AssetInUseItem{
			{AssetID: uuid.New(), Name: "cover.png", UsedCount: 3},
		}}
		if err.Error() != "资源正被 3 处内容引用，无法删除" {
			t.Errorf("Error() = %q", err.Error())
		}
		if !errors.Is(err, ErrAssetInUse) {
			t.Error("必须可 errors.Is(ErrAssetInUse) 命中（handler 的 409 分支唯一依据）")
		}
	})

	t.Run("多个资源 → 文案带资源个数", func(t *testing.T) {
		err := &AssetInUseError{Blocked: []model.AssetInUseItem{
			{AssetID: uuid.New(), Name: "a.png", UsedCount: 1},
			{AssetID: uuid.New(), Name: "b.png", UsedCount: 2},
		}}
		if err.Error() != "2 个资源正被内容引用，无法删除" {
			t.Errorf("Error() = %q", err.Error())
		}
	})

	t.Run("文件夹 → 文案带被引用资源数", func(t *testing.T) {
		folderID := uuid.New()
		err := &AssetInUseError{FolderID: &folderID, FolderBlockedCount: 7}
		if err.Error() != "文件夹内有 7 个资源正被内容引用，无法删除" {
			t.Errorf("Error() = %q", err.Error())
		}
		if !errors.Is(err, ErrAssetInUse) {
			t.Error("文件夹拦截必须共用 ErrAssetInUse（handler 只有一个 409 分支）")
		}
	})

	t.Run("哨兵不与其他删除保护错误混用", func(t *testing.T) {
		if errors.Is(ErrAssetNotFound, ErrAssetInUse) {
			t.Error("ErrAssetNotFound 不得命中 ErrAssetInUse（404 与 409 必须可区分）")
		}
		if errors.Is(ErrAssetFolderNotFound, ErrAssetNotFound) {
			t.Error("文件夹不存在与资源不存在是两条独立哨兵")
		}
	})
}

// TestBlockedAssetsOfFiltersAndOrders 只挑 used_count > 0 的资源，且顺序稳定（引用数降序 + id 升序）。
func TestBlockedAssetsOfFiltersAndOrders(t *testing.T) {
	idA := mediaTestUUID("11111111-1111-1111-1111-111111111111")
	idB := mediaTestUUID("22222222-2222-2222-2222-222222222222")
	idC := mediaTestUUID("33333333-3333-3333-3333-333333333333")
	idFree := mediaTestUUID("44444444-4444-4444-4444-444444444444")

	assets := []model.Asset{
		{ID: idA, Name: "a.png", UsedCount: 1},
		{ID: idFree, Name: "free.png", UsedCount: 0}, // 未被引用 → 不进 blocked
		{ID: idB, Name: "b.png", UsedCount: 5},
		{ID: idC, Name: "c.png", UsedCount: 1},
	}

	got := blockedAssetsOf(assets)
	want := []model.AssetInUseItem{
		{AssetID: idB, Name: "b.png", UsedCount: 5},
		{AssetID: idA, Name: "a.png", UsedCount: 1}, // 同为 1 → 按 id 升序
		{AssetID: idC, Name: "c.png", UsedCount: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blockedAssetsOf() = %#v, want %#v", got, want)
	}

	// 全部未被引用 → nil（调用方据此不抛 409）
	if got := blockedAssetsOf([]model.Asset{{ID: idFree, Name: "free.png"}}); got != nil {
		t.Errorf("无被引用资源应返回 nil，实际 %#v", got)
	}
	if got := blockedAssetsOf(nil); got != nil {
		t.Errorf("nil 入参应返回 nil，实际 %#v", got)
	}
}

// deleteProtectionSource 读取同包 service/asset.go 源码（静态接线守卫用）。
func deleteProtectionSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("asset.go")
	if err != nil {
		t.Fatalf("读取 service/asset.go 失败: %v", err)
	}
	return string(b)
}

// deleteProtectionBody 切出某个 (s *AssetService) 方法的源码段（到下一个顶层 func 声明为止）。
func deleteProtectionBody(src, method string) (string, bool) {
	sig := "func (s *AssetService) " + method + "("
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

// TestAssetDeleteProtectionWiring 源码级接线守卫（F9 / F16 / 共享知识第 21 条）。
//
// 这三条只能在源码层断言（真实跨站/软删行为要 DB，属联调）：
//
//	① Delete / BatchDelete 必须走 GetByIDsAndSite（带 site_id + deleted_time）而不是遗留的 GetByIDs；
//	② 两者都必须在**任何写操作之前**做 used_count 判定（!force → AssetInUseError）；
//	③ DeleteFolder 必须走 CountReferencedInFolder（F16：否则绕过单资源保护）。
func TestAssetDeleteProtectionWiring(t *testing.T) {
	src := deleteProtectionSource(t)

	for _, method := range []string{"Delete", "BatchDelete"} {
		body, ok := deleteProtectionBody(src, method)
		if !ok {
			t.Fatalf("未找到 AssetService.%s", method)
		}
		if !strings.Contains(body, "GetByIDsAndSite(") {
			t.Errorf("AssetService.%s 必须走 GetByIDsAndSite（站点隔离 + 软删过滤的唯一入口）", method)
		}
		if strings.Contains(body, "GetByIDs(") {
			t.Errorf("AssetService.%s 不得再用遗留的 GetByIDs（无 site_id，F9 跨站删除面）", method)
		}
		if !strings.Contains(body, "blockedAssetsOf(") {
			t.Errorf("AssetService.%s 必须用 used_count 判定（blockedAssetsOf）", method)
		}
		if !strings.Contains(body, "AssetInUseError") {
			t.Errorf("AssetService.%s 必须抛出 AssetInUseError（→ 409）", method)
		}
		if !strings.Contains(body, "force") {
			t.Errorf("AssetService.%s 必须有 force 逃生阀", method)
		}
		// 判定必须早于删除：AssetInUseError 的返回位置要在 repo 删除调用之前
		inUse := strings.Index(body, "AssetInUseError")
		del := strings.Index(body, "assetRepo.Delete(")
		if del < 0 {
			del = strings.Index(body, "assetRepo.BatchDelete(")
		}
		if del >= 0 && inUse > del {
			t.Errorf("AssetService.%s 的引用判定必须早于删除调用（inUse@%d, delete@%d）", method, inUse, del)
		}
	}

	folderBody, ok := deleteProtectionBody(src, "DeleteFolder")
	if !ok {
		t.Fatal("未找到 AssetService.DeleteFolder")
	}
	for _, want := range []string{
		"CountReferencedInFolder(", // F16：文件夹删除也必须拦
		"folder.SiteID != siteID",  // 站点归属校验（跨站 → 404）
		"AssetInUseError",
	} {
		if !strings.Contains(folderBody, want) {
			t.Errorf("AssetService.DeleteFolder 缺少 %q", want)
		}
	}
}
