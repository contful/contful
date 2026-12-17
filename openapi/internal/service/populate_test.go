// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
)

// 本文件是 v1.7.0 populate 的**组装侧**表驱动测试（纯函数，不依赖 DB / Redis）。
//
// ⚠️ ParsePopulate 的解析用例已在 populate_parse_test.go（T01 交付），本文件**不重复声明**
// TestParsePopulate / TestExtractRefs 等，只覆盖 T05 新增的部分：
//   - applyPopulate 组装（两种落库形态、空 → []、未命中跳过、未点名字段不动）
//   - collectPopulateIDs（去重 / 保序 / 只收点名的 relation 字段；v1.8.0 起双路返回）
//   - PopulateHash canonical（{a,b} == {b,a}、空 → ""）
//   - 缓存 key 的 `:p=<hash>` 段（空 hash 不加段 → 与 v1.6.11 完全一致）
//   - resolveForEntries 的两个早退分支（无目标不发 SQL / 超限 400，两路合并计数）
//
// 跨站隔离 / status 过滤靠 repository 侧的 SQL 字面量断言 + 联调（共享知识第 11 条）。

// refsValue 构造 relation 值的主路径落库形态：{"refs":[{schema,id}…]}
func refsValue(items ...map[string]interface{}) repository.JSONBValue {
	arr := make([]interface{}, 0, len(items))
	for _, it := range items {
		arr = append(arr, it)
	}
	return repository.JSONBValue{"refs": arr}
}

// relationValue 构造一个 relation 字段值（带 Field 定义，模拟 Preload("Field") 的结果）
func relationValue(fieldName string, value repository.JSONBValue) repository.EntryValue {
	return repository.EntryValue{
		ID:    uuid.New(),
		Value: value,
		Field: repository.Field{ID: uuid.New(), Name: fieldName, FieldType: "relation"},
	}
}

// textValue 构造一个非 relation 字段值（用于验证"点名了但不是 relation 字段"不改响应）
func textValue(fieldName, text string) repository.EntryValue {
	return repository.EntryValue{
		ID:    uuid.New(),
		Value: repository.JSONBValue{"text": text},
		Field: repository.Field{ID: uuid.New(), Name: fieldName, FieldType: "text"},
	}
}

// TestApplyPopulateAssembly applyPopulate：裸 refs → 摘要数组的就地改写
func TestApplyPopulateAssembly(t *testing.T) {
	idResolved := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idBlank := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	idMissing := uuid.MustParse("33333333-3333-3333-3333-333333333333")
	notAUUID := "not-a-uuid"

	summaries := map[uuid.UUID]ResolvedRef{
		idResolved: {ID: idResolved, SchemaSlug: "author", Title: "张三", Slug: "zhang-san"},
		idBlank:    {ID: idBlank, SchemaSlug: "author", Title: "", Slug: ""},
	}

	resolvedRef := summaries[idResolved]
	blankRef := summaries[idBlank]
	// 未点名（或未被改写）的 relation 字段保持 extractValue 的原样：refs 数组
	nakedTags := []interface{}{refItem("schema-uuid", idResolved.String())}

	cases := []struct {
		name     string
		values   []repository.EntryValue
		populate []string
		check    map[string]interface{} // 需要断言的 fields 键（未列出的不检查）
	}{
		{
			name: "resolves_named_field_in_ref_order",
			values: []repository.EntryValue{relationValue("author", refsValue(
				refItem("s1", idBlank.String()),
				refItem("s2", idResolved.String()),
			))},
			populate: []string{"author"},
			// 顺序 = refs 写入顺序（不是 SQL 返回顺序、不是 id 排序）
			check: map[string]interface{}{
				"author": []ResolvedRef{blankRef, resolvedRef},
			},
		},
		{
			name: "unresolved_refs_are_skipped_silently",
			values: []repository.EntryValue{relationValue("author", refsValue(
				refItem("s1", idResolved.String()),
				refItem("s2", idMissing.String()),
				refItem("s3", notAUUID),
			))},
			populate: []string{"author"},
			check: map[string]interface{}{
				"author": []ResolvedRef{resolvedRef},
			},
		},
		{
			name: "all_unresolved_still_writes_empty_array",
			values: []repository.EntryValue{relationValue("author", refsValue(
				refItem("s1", idMissing.String()),
			))},
			populate: []string{"author"},
			// AC5：点名字段恒为数组；解析不到写 []，绝不留下裸 refs
			check: map[string]interface{}{
				"author": []ResolvedRef{},
			},
		},
		{
			name:     "empty_refs_array_becomes_empty_array",
			values:   []repository.EntryValue{relationValue("author", refsValue())},
			populate: []string{"author"},
			check: map[string]interface{}{
				"author": []ResolvedRef{},
			},
		},
		{
			name: "wrapped_value_shape_is_also_resolved",
			values: []repository.EntryValue{relationValue("author", repository.JSONBValue{
				"value": map[string]interface{}{
					"refs": []interface{}{refItem("s1", idResolved.String())},
				},
			})},
			populate: []string{"author"},
			// 带壳形态（{"value":{"refs":[…]}}）走同一条组装路径（R-6）
			check: map[string]interface{}{
				"author": []ResolvedRef{resolvedRef},
			},
		},
		{
			name:     "unnamed_relation_field_keeps_naked_refs",
			values:   []repository.EntryValue{relationValue("tags", refsValue(refItem("schema-uuid", idResolved.String())))},
			populate: []string{"author"},
			// AC1：只影响请求里点名的字段
			check: map[string]interface{}{
				"tags": nakedTags,
			},
		},
		{
			name:     "named_non_relation_field_is_untouched",
			values:   []repository.EntryValue{textValue("author", "纯文本作者名")},
			populate: []string{"author"},
			// §10.2：名字合法但不是 relation 字段 → 静默无操作（不改响应）
			check: map[string]interface{}{
				"author": "纯文本作者名",
			},
		},
		{
			name:     "unknown_field_name_is_noop",
			values:   []repository.EntryValue{textValue("title", "标题")},
			populate: []string{"author"},
			check: map[string]interface{}{
				"title": "标题",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := repository.Entry{ID: uuid.New(), Values: tc.values}
			items := []EntryItem{flattenEntry(entry)}

			applyPopulate(items, []repository.Entry{entry}, tc.populate, summaries, nil)

			for key, want := range tc.check {
				got, exists := items[0].Fields[key]
				if !exists {
					t.Errorf("fields[%q] 缺失", key)
					continue
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("fields[%q] = %#v, want %#v", key, got, want)
				}
			}
		})
	}
}

// TestApplyPopulateKeepsEmptySliceNonNull 空摘要必须序列化成 [] 而不是 null（AC5）
func TestApplyPopulateKeepsEmptySliceNonNull(t *testing.T) {
	idMissing := uuid.New()
	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{relationValue("author", refsValue(refItem("s1", idMissing.String())))},
	}
	items := []EntryItem{flattenEntry(entry)}

	applyPopulate(items, []repository.Entry{entry}, []string{"author"}, nil, nil)

	refs, ok := items[0].Fields["author"].([]ResolvedRef)
	if !ok {
		t.Fatalf("fields[\"author\"] 类型 = %T, want []ResolvedRef", items[0].Fields["author"])
	}
	if refs == nil {
		t.Error("空摘要切片不应为 nil（会序列化成 null 而不是 []）")
	}
	if len(refs) != 0 {
		t.Errorf("期望空数组，实际 %d 个元素", len(refs))
	}
}

// TestApplyPopulateNoPopulateIsNoop populate 为空时完全不碰 fields（AC1 的进程内等价物）
func TestApplyPopulateNoPopulateIsNoop(t *testing.T) {
	id := uuid.New()
	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{relationValue("author", refsValue(refItem("s1", id.String())))},
	}
	items := []EntryItem{flattenEntry(entry)}
	before := items[0].Fields["author"]

	applyPopulate(items, []repository.Entry{entry}, nil, nil, nil)

	if !reflect.DeepEqual(items[0].Fields["author"], before) {
		t.Error("populate 为空时不应改写 fields")
	}
}

// TestApplyPopulateMultiEntryIndexing 多条条目按下标一一对应改写（ListBySlug 的场景）
func TestApplyPopulateMultiEntryIndexing(t *testing.T) {
	idA := uuid.New()
	idB := uuid.New()
	summaries := map[uuid.UUID]ResolvedRef{
		idA: {ID: idA, SchemaSlug: "author", Title: "A", Slug: "a"},
		idB: {ID: idB, SchemaSlug: "author", Title: "B", Slug: "b"},
	}

	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{relationValue("author", refsValue(refItem("s", idA.String())))}},
		{ID: uuid.New(), Values: []repository.EntryValue{relationValue("author", refsValue(refItem("s", idB.String())))}},
		{ID: uuid.New(), Values: []repository.EntryValue{textValue("title", "无 relation 的条目")}},
	}
	items := make([]EntryItem, len(entries))
	for i := range entries {
		items[i] = flattenEntry(entries[i])
	}

	applyPopulate(items, entries, []string{"author"}, summaries, nil)

	for i, wantID := range []uuid.UUID{idA, idB} {
		refs, ok := items[i].Fields["author"].([]ResolvedRef)
		if !ok || len(refs) != 1 {
			t.Fatalf("items[%d].fields.author = %#v, want 单元素摘要数组", i, items[i].Fields["author"])
		}
		if refs[0].ID != wantID {
			t.Errorf("items[%d] 摘要 id = %s, want %s", i, refs[0].ID, wantID)
		}
	}
	if _, exists := items[2].Fields["author"]; exists {
		t.Error("没有该字段值的条目不应被写入 author 键（§10.2：不改响应）")
	}
}

// TestCollectPopulateRefIDs 收集 ref ID：只收点名的 relation 字段、去重、保序
func TestCollectPopulateRefIDs(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	idC := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{
			relationValue("author", refsValue(
				refItem("s1", idB.String()),
				refItem("s2", idA.String()),
			)),
			// 未点名的 relation 字段：不收集
			relationValue("tags", refsValue(refItem("s3", idC.String()))),
			// 不是 relation 字段（名字碰巧叫 author2）：不收集
			textValue("author2", idC.String()),
		}},
		{ID: uuid.New(), Values: []repository.EntryValue{
			// 跨条目重复 → 去重
			relationValue("author", refsValue(
				refItem("s1", idA.String()),
				refItem("s2", idC.String()),
				refItem("s3", "not-a-uuid"),
			)),
		}},
	}

	got, assetIDs := collectPopulateIDs(entries, []string{"author"})
	want := []uuid.UUID{idB, idA, idC}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("collectPopulateIDs(entries) = %v, want %v（保序 + 去重 + 只收点名 relation 字段）", got, want)
	}
	if assetIDs != nil {
		t.Errorf("整页没有 media 字段时 asset id 路应为 nil，实际 %v", assetIDs)
	}
}

// TestCollectPopulateRefIDsEmptyCases 无 populate / 无 ref 一律返回 nil（调用方据此不发 SQL）
func TestCollectPopulateRefIDsEmptyCases(t *testing.T) {
	idA := uuid.New()
	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{relationValue("author", refsValue(refItem("s", idA.String())))}},
	}
	noRef := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{relationValue("author", refsValue())}},
	}
	noValues := []repository.Entry{{ID: uuid.New()}}

	cases := []struct {
		name     string
		entries  []repository.Entry
		populate []string
	}{
		{name: "no_populate", entries: entries, populate: nil},
		{name: "empty_populate", entries: entries, populate: []string{}},
		{name: "blank_populate", entries: entries, populate: []string{""}},
		{name: "no_refs", entries: noRef, populate: []string{"author"}},
		{name: "no_values", entries: noValues, populate: []string{"author"}},
		{name: "no_entries", entries: nil, populate: []string{"author"}},
		{name: "not_named", entries: entries, populate: []string{"tags"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotEntries, gotAssets := collectPopulateIDs(tc.entries, tc.populate)
			if gotEntries != nil {
				t.Errorf("collectPopulateIDs entry 路 = %v, want nil", gotEntries)
			}
			if gotAssets != nil {
				t.Errorf("collectPopulateIDs asset 路 = %v, want nil", gotAssets)
			}
		})
	}
}

// TestResolveForEntriesSkipsSQLWhenNoRefs 无 ref 的路径不得碰 DB（entryRepo 故意留 nil）
func TestResolveForEntriesSkipsSQLWhenNoRefs(t *testing.T) {
	svc := &EntryService{} // entryRepo 为 nil：任何 SQL 调用都会 panic，等于断言"没发 SQL"
	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{relationValue("author", refsValue())}},
		{ID: uuid.New(), Values: []repository.EntryValue{textValue("title", "无 relation")}},
	}

	got, assets, err := svc.resolveForEntries(context.Background(), uuid.New(), entries, []string{"author"})
	if err != nil {
		t.Fatalf("resolveForEntries 返回错误: %v", err)
	}
	if got != nil {
		t.Errorf("无 ref 时应返回 nil map，实际 %#v", got)
	}
	if assets != nil {
		t.Errorf("无 media id 时应返回 nil map，实际 %#v", assets)
	}
}

// TestResolveForEntriesTooManyRefs 目标数 > 200 → ErrPopulateTooManyRefs（main.go 映射 400）
func TestResolveForEntriesTooManyRefs(t *testing.T) {
	svc := &EntryService{} // 同样用 nil entryRepo：超限必须在发 SQL 之前就返回

	items := make([]map[string]interface{}, 0, maxPopulateRefs+1)
	for i := 0; i < maxPopulateRefs+1; i++ {
		items = append(items, refItem("s", uuid.New().String()))
	}
	entries := []repository.Entry{
		{ID: uuid.New(), Values: []repository.EntryValue{relationValue("author", refsValue(items...))}},
	}

	_, _, err := svc.resolveForEntries(context.Background(), uuid.New(), entries, []string{"author"})
	if err == nil {
		t.Fatal("ref 数超限时应返回错误")
	}
	if !errors.Is(err, ErrPopulateTooManyRefs) {
		t.Errorf("错误应包裹 ErrPopulateTooManyRefs，实际 %v", err)
	}
	want := "too many refs to resolve: max 200, got 201"
	if err.Error() != want {
		t.Errorf("错误文案 = %q, want %q（§10.2 的 400 口径）", err.Error(), want)
	}
}

// TestPopulateHashCanonical canonical 化：顺序无关、去重、空 → ""
func TestPopulateHashCanonical(t *testing.T) {
	cases := []struct {
		name    string
		fields  []string
		want    string // 非空时精确断言
		wantLen int    // want 为空时断言长度
	}{
		{name: "nil", fields: nil, want: ""},
		{name: "empty", fields: []string{}, want: ""},
		{name: "blank_name", fields: []string{""}, want: ""},
		{name: "blanks_only", fields: []string{"", ""}, want: ""},
		{name: "single", fields: []string{"author"}, wantLen: 8},
		{name: "blank_dropped", fields: []string{"author", ""}, wantLen: 8},
		{name: "unsorted_and_duplicated", fields: []string{"tags", "author", "tags"}, wantLen: 8},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PopulateHash(tc.fields)
			if tc.want != "" || tc.wantLen == 0 {
				if got != tc.want {
					t.Errorf("PopulateHash(%v) = %q, want %q", tc.fields, got, tc.want)
				}
				return
			}
			if len(got) != tc.wantLen {
				t.Errorf("PopulateHash(%v) = %q, 长度 %d, want %d", tc.fields, got, len(got), tc.wantLen)
			}
			for _, c := range got {
				if !strings.ContainsRune("0123456789abcdef", c) {
					t.Errorf("PopulateHash(%v) = %q 应为小写 hex", tc.fields, got)
					break
				}
			}
		})
	}
}

// TestPopulateHashOrderIndependent AC10：{a,b} 与 {b,a} 同 key
func TestPopulateHashOrderIndependent(t *testing.T) {
	ab := PopulateHash([]string{"author", "tags"})
	ba := PopulateHash([]string{"tags", "author"})
	if ab != ba {
		t.Errorf("顺序不同的同一字段集应同 hash: %q vs %q", ab, ba)
	}
	if ab == PopulateHash([]string{"author"}) {
		t.Error("不同字段集不应碰撞到同一 hash")
	}
	// 与 ParsePopulate 的 canonical 输出串起来也要一致
	parsedAB, err := ParsePopulate("author,tags")
	if err != nil {
		t.Fatalf("ParsePopulate(author,tags) 出错: %v", err)
	}
	parsedBA, err := ParsePopulate("tags,author")
	if err != nil {
		t.Fatalf("ParsePopulate(tags,author) 出错: %v", err)
	}
	if PopulateHash(parsedAB) != PopulateHash(parsedBA) {
		t.Error("经 ParsePopulate 解析后仍应同 hash")
	}
}

// TestCacheKeyPopulateSegment 缓存 key：空 hash 不加段（与 v1.6.11 完全一致），非空追加 `:p=<hash>`
func TestCacheKeyPopulateSegment(t *testing.T) {
	svc := &CacheService{} // 只用纯函数，不需要 redis 连接
	siteID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entryID := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	legacyList := "contful:content:" + siteID.String() + ":article:zh-CN:updated_time:desc:1:20"
	legacyDetail := "contful:content:" + siteID.String() + ":article:" + entryID.String()

	if got := svc.GetEntryListKey(siteID, "article", "zh-CN", "updated_time", "desc", 1, 20, ""); got != legacyList {
		t.Errorf("空 populateHash 的列表 key = %q, want %q（AC1：必须与 v1.6.11 一致）", got, legacyList)
	}
	if got := svc.GetEntryDetailKey(siteID, "article", entryID, ""); got != legacyDetail {
		t.Errorf("空 populateHash 的详情 key = %q, want %q（AC1：必须与 v1.6.11 一致）", got, legacyDetail)
	}

	hash := PopulateHash([]string{"author"})
	listKey := svc.GetEntryListKey(siteID, "article", "zh-CN", "updated_time", "desc", 1, 20, hash)
	detailKey := svc.GetEntryDetailKey(siteID, "article", entryID, hash)

	if listKey != legacyList+":p="+hash {
		t.Errorf("列表 key = %q, want %q", listKey, legacyList+":p="+hash)
	}
	if detailKey != legacyDetail+":p="+hash {
		t.Errorf("详情 key = %q, want %q", detailKey, legacyDetail+":p="+hash)
	}

	// 段数口径（与 cache.go 的注释、§10.3 一致）= 冒号分隔部分数 − 1（去掉最前面的 "contful"）
	// 列表 8/9 段、详情 4/5 段
	if segs := len(strings.Split(legacyList, ":")) - 1; segs != 8 {
		t.Errorf("列表 key 段数 = %d, want 8", segs)
	}
	if segs := len(strings.Split(listKey, ":")) - 1; segs != 9 {
		t.Errorf("带 populate 的列表 key 段数 = %d, want 9", segs)
	}
	if segs := len(strings.Split(legacyDetail, ":")) - 1; segs != 4 {
		t.Errorf("详情 key 段数 = %d, want 4", segs)
	}
	if segs := len(strings.Split(detailKey, ":")) - 1; segs != 5 {
		t.Errorf("带 populate 的详情 key 段数 = %d, want 5", segs)
	}

	// 末尾段：`p=<hash>`，且 SCAN 通配仍然匹配（失效逻辑零改动）
	parts := strings.Split(listKey, ":")
	last := parts[len(parts)-1]
	if !strings.HasPrefix(last, "p=") || len(last) != len("p=")+8 {
		t.Errorf("末尾段 = %q, want p=<8 hex>", last)
	}
	if !strings.HasPrefix(listKey, svc.GetSitePattern(siteID)[:len(svc.GetSitePattern(siteID))-1]) {
		t.Error("populate key 应以站点通配前缀开头（InvalidateSite 依赖）")
	}
}
