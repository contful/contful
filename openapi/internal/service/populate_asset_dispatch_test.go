// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
)

// 本文件是 v1.8.0 media 字段 populate 的**分派侧**表驱动测试（纯函数，不依赖 DB / Redis）。
//
// 覆盖范围（T01 的 populate_media_test.go 只覆盖值形态解析与分派表本身）：
//   - collectPopulateIDs 的双路收集（relation 一路、media 一路，互不干扰）
//   - applyPopulate 的 media 分支（保序 / 去重 / 未命中跳过 / 恒非 nil / 未点名字段不动）
//   - buildResolvedAssets 的顺序与幂等
//   - resolveForEntries 的**合并计数**上限（relation + media > 200 → 400）
//   - resolvedAssetOf 的字段投影（filename 取 original_name）
//
// 跨站 / 软删隔离靠 repository 侧 SQL 字面量断言（asset_sql_test.go）+ 联调。

// mediaValue 构造一个 media 字段值（主路径落库形态 {"asset_ids":[…]}）
func mediaValue(fieldName string, assetIDs ...string) repository.EntryValue {
	arr := make([]interface{}, 0, len(assetIDs))
	for _, id := range assetIDs {
		arr = append(arr, id)
	}
	return repository.EntryValue{
		ID:    uuid.New(),
		Value: repository.JSONBValue{"asset_ids": arr},
		Field: repository.Field{ID: uuid.New(), Name: fieldName, FieldType: "media"},
	}
}

// resolvedAsset 构造一条已解析的 media 摘要
func resolvedAsset(id uuid.UUID, name string) ResolvedAsset {
	w, h := 1200, 630
	return ResolvedAsset{
		ID:       id,
		Type:     "image",
		Name:     name,
		Filename: name + ".png",
		URL:      "https://cdn.example.com/" + name + ".png",
		MimeType: "image/png",
		Size:     102400,
		Width:    &w,
		Height:   &h,
	}
}

// TestCollectPopulateIDsMediaPath media 一路只收 asset id，且不污染 relation 一路。
func TestCollectPopulateIDsMediaPath(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	idRef := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{
			mediaValue("cover", idA.String()),
			// 未点名的 media 字段：不收集
			mediaValue("gallery", idB.String()),
			// 点名的 relation 字段：走另一路
			relationValue("author", refsValue(refItem("s1", idRef.String()))),
		}},
		{ID: uuid.New(), Values: []repository.EntryValue{
			// 跨条目重复 → 去重；脏 id → 跳过
			mediaValue("cover", idA.String(), "not-a-uuid", idB.String()),
		}},
	}

	entryIDs, assetIDs := collectPopulateIDs(entries, []string{"cover", "author"})

	if want := []uuid.UUID{idRef}; !reflect.DeepEqual(entryIDs, want) {
		t.Errorf("relation 一路 = %v, want %v", entryIDs, want)
	}
	if want := []uuid.UUID{idA, idB}; !reflect.DeepEqual(assetIDs, want) {
		t.Errorf("media 一路 = %v, want %v（保序 + 去重 + 只收点名字段）", assetIDs, want)
	}
}

// TestCollectPopulateIDsUnregisteredFieldTypeIgnored 未登记类型里的 UUID 绝不能被当引用收集。
//
// 共享知识第 17 条：populateKindOf 返回 "" 必须 continue —— 否则 text 字段里合法出现的
// UUID 也会被当引用去查库（既浪费 SQL 又引入误解析）。
func TestCollectPopulateIDsUnregisteredFieldTypeIgnored(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{
			textValue("cover", idA.String()),
			textValue("summary", idA.String()),
		}},
	}

	entryIDs, assetIDs := collectPopulateIDs(entries, []string{"cover", "summary"})
	if entryIDs != nil || assetIDs != nil {
		t.Errorf("非 relation/media 字段不应被收集，实际 entry=%v asset=%v", entryIDs, assetIDs)
	}
}

// TestApplyPopulateMediaDispatch media 字段被就地改写成 [ResolvedAsset]（保序、跳过未命中）。
func TestApplyPopulateMediaDispatch(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	idMissing := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	assets := map[uuid.UUID]ResolvedAsset{
		idA: resolvedAsset(idA, "a"),
		idB: resolvedAsset(idB, "b"),
	}

	cases := []struct {
		name     string
		values   []repository.EntryValue
		assets   map[uuid.UUID]ResolvedAsset
		populate []string
		want     interface{}
	}{
		{
			name:     "resolves_in_asset_ids_order",
			values:   []repository.EntryValue{mediaValue("cover", idB.String(), idA.String())},
			assets:   assets,
			populate: []string{"cover"},
			// 顺序 = asset_ids 写入顺序（与 map 遍历 / id 排序无关）
			want: []ResolvedAsset{assets[idB], assets[idA]},
		},
		{
			name:     "duplicate_id_keeps_first_occurrence",
			values:   []repository.EntryValue{mediaValue("cover", idA.String(), idB.String(), idA.String())},
			assets:   assets,
			populate: []string{"cover"},
			want:     []ResolvedAsset{assets[idA], assets[idB]},
		},
		{
			name:     "unresolved_asset_is_skipped",
			values:   []repository.EntryValue{mediaValue("cover", idA.String(), idMissing.String())},
			assets:   assets,
			populate: []string{"cover"},
			want:     []ResolvedAsset{assets[idA]},
		},
		{
			// asset 已被删 / 跨站 / 软删 → 该字段是 []（不是 null、不留裸 asset_ids）
			name:     "all_unresolved_writes_empty_array",
			values:   []repository.EntryValue{mediaValue("cover", idMissing.String())},
			assets:   assets,
			populate: []string{"cover"},
			want:     []ResolvedAsset{},
		},
		{
			name:     "empty_asset_ids_writes_empty_array",
			values:   []repository.EntryValue{mediaValue("cover")},
			assets:   assets,
			populate: []string{"cover"},
			want:     []ResolvedAsset{},
		},
		{
			name:     "nil_asset_map_writes_empty_array",
			values:   []repository.EntryValue{mediaValue("cover", idA.String())},
			assets:   nil,
			populate: []string{"cover"},
			want:     []ResolvedAsset{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := repository.Entry{ID: uuid.New(), Values: tc.values}
			items := []EntryItem{flattenEntry(entry)}

			applyPopulate(items, []repository.Entry{entry}, tc.populate, nil, tc.assets)

			got, exists := items[0].Fields["cover"]
			if !exists {
				t.Fatal("fields[\"cover\"] 缺失（点名字段必须被改写）")
			}
			list, ok := got.([]ResolvedAsset)
			if !ok {
				t.Fatalf("fields[\"cover\"] 类型 = %T, want []ResolvedAsset", got)
			}
			if list == nil {
				t.Error("空摘要切片不应为 nil（会序列化成 null 而不是 []）")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("fields[\"cover\"] = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestApplyPopulateMediaUnnamedFieldUntouched 未点名的 media 字段保持原值（AC1 的兼容基础）。
func TestApplyPopulateMediaUnnamedFieldUntouched(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{mediaValue("gallery", idA.String())},
	}
	items := []EntryItem{flattenEntry(entry)}
	before := items[0].Fields["gallery"]

	applyPopulate(items, []repository.Entry{entry}, []string{"cover"}, nil,
		map[uuid.UUID]ResolvedAsset{idA: resolvedAsset(idA, "a")})

	if !reflect.DeepEqual(items[0].Fields["gallery"], before) {
		t.Errorf("未点名的 media 字段不应被改写: before=%#v after=%#v", before, items[0].Fields["gallery"])
	}
}

// TestApplyPopulateRelationAndMediaSameEntry 同一条目同时有 relation 与 media 字段时两路互不干扰。
func TestApplyPopulateRelationAndMediaSameEntry(t *testing.T) {
	idRef := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idAsset := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	entry := repository.Entry{
		ID: uuid.New(),
		Values: []repository.EntryValue{
			relationValue("author", refsValue(refItem("s1", idRef.String()))),
			mediaValue("cover", idAsset.String()),
		},
	}
	items := []EntryItem{flattenEntry(entry)}
	refs := map[uuid.UUID]ResolvedRef{
		idRef: {ID: idRef, SchemaSlug: "author", Title: "张三", Slug: "zhang-san"},
	}
	assets := map[uuid.UUID]ResolvedAsset{idAsset: resolvedAsset(idAsset, "cover")}

	applyPopulate(items, []repository.Entry{entry}, []string{"author", "cover"}, refs, assets)

	if got, ok := items[0].Fields["author"].([]ResolvedRef); !ok || len(got) != 1 {
		t.Errorf("author 应为单元素 [ResolvedRef]，实际 %#v", items[0].Fields["author"])
	}
	if got, ok := items[0].Fields["cover"].([]ResolvedAsset); !ok || len(got) != 1 {
		t.Errorf("cover 应为单元素 [ResolvedAsset]，实际 %#v", items[0].Fields["cover"])
	}
}

// TestBuildResolvedAssetsOrderAndDedupe buildResolvedAssets 是纯函数：保序、去重、跳过未命中。
func TestBuildResolvedAssetsOrderAndDedupe(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	idMissing := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	assets := map[uuid.UUID]ResolvedAsset{
		idA: resolvedAsset(idA, "a"),
		idB: resolvedAsset(idB, "b"),
	}

	got := buildResolvedAssets([]uuid.UUID{idMissing, idB, idA, idB}, assets)
	want := []ResolvedAsset{assets[idB], assets[idA]}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("buildResolvedAssets = %#v, want %#v", got, want)
	}

	if empty := buildResolvedAssets(nil, nil); empty == nil || len(empty) != 0 {
		t.Errorf("无 id 时应返回非 nil 空切片，实际 %#v", empty)
	}
}

// TestResolveForEntriesMediaOnlyNoSQLWhenNoTargets 只有 media 字段但值里无 id → 两路都不发 SQL。
//
// repos 故意留 nil：任何 SQL 调用都会 panic，等于断言"没发 SQL"。
func TestResolveForEntriesMediaOnlyNoSQLWhenNoTargets(t *testing.T) {
	svc := &EntryService{}
	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{mediaValue("cover")}},
	}

	summaries, assets, err := svc.resolveForEntries(context.Background(), uuid.New(), entries, []string{"cover"})
	if err != nil {
		t.Fatalf("无 asset id 时不应报错: %v", err)
	}
	if summaries != nil || assets != nil {
		t.Errorf("无目标时应返回 (nil, nil)，实际 (%#v, %#v)", summaries, assets)
	}
}

// TestResolveForEntriesCombinedRefLimit 上限是 relation 目标数 + asset 数**合并计数**（不放松 DoS 上限）。
func TestResolveForEntriesCombinedRefLimit(t *testing.T) {
	svc := &EntryService{} // nil repos：超限必须在发任何 SQL 之前返回

	relationRefs := make([]map[string]interface{}, 0, 150)
	for i := 0; i < 150; i++ {
		relationRefs = append(relationRefs, refItem("s", uuid.New().String()))
	}
	assetIDs := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		assetIDs = append(assetIDs, uuid.New().String())
	}

	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{
			relationValue("author", refsValue(relationRefs...)),
			mediaValue("cover", assetIDs...),
		}},
	}

	_, _, err := svc.resolveForEntries(context.Background(), uuid.New(), entries, []string{"author", "cover"})
	if err == nil {
		t.Fatal("合并目标数 210 > 200 时应返回错误")
	}
	if !errors.Is(err, ErrPopulateTooManyRefs) {
		t.Errorf("错误应包裹 ErrPopulateTooManyRefs，实际 %v", err)
	}
	if want := "too many refs to resolve: max 200, got 210"; err.Error() != want {
		t.Errorf("错误文案 = %q, want %q（与 v1.7.0 的 400 文案逐字一致）", err.Error(), want)
	}
}

// TestResolvedAssetOfProjection resolvedAssetOf 的字段投影：filename 取 original_name，URL 直透。
func TestResolvedAssetOfProjection(t *testing.T) {
	id := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	w, h := 800, 600
	dur := 3.5
	thumb := "https://cdn.example.com/thumb.png"

	got := resolvedAssetOf(repository.Asset{
		ID:           id,
		SiteID:       uuid.New(),
		Type:         "video",
		Name:         "封面",
		OriginalName: "cover.png",
		MimeType:     "image/png",
		Size:         2048,
		Width:        &w,
		Height:       &h,
		Duration:     &dur,
		URL:          "https://cdn.example.com/cover.png",
		ThumbnailURL: &thumb,
		Alt:          "替代文本",
		Title:        "标题",
	})

	if got.ID != id || got.Type != "video" || got.Name != "封面" {
		t.Errorf("基本字段投影不符: %#v", got)
	}
	// filename 语义固定为 original_name（GraphQL 侧同名语义，评审 D4）
	if got.Filename != "cover.png" {
		t.Errorf("Filename = %q, want %q（original_name）", got.Filename, "cover.png")
	}
	// URL 直透落库值，读侧不重新拼（评审 F17）
	if got.URL != "https://cdn.example.com/cover.png" {
		t.Errorf("URL = %q, want 落库原值", got.URL)
	}
	if got.Size != 2048 || got.Width == nil || *got.Width != 800 || got.Height == nil || *got.Height != 600 {
		t.Errorf("尺寸/大小投影不符: %#v", got)
	}
	if got.ThumbnailURL == nil || *got.ThumbnailURL != thumb {
		t.Errorf("ThumbnailURL 投影不符: %#v", got.ThumbnailURL)
	}
}
