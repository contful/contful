// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"reflect"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
)

// 本文件是 v1.7.0 QA 补充的**resolver 输出层**断言（AC6）。
//
// 与 relation_ref_test.go 的分工：
//
//	relation_ref_test.go         → 类型层：relation 是 [RelationRef]、字段全可空
//	relation_ref_resolver_test.go → 取值层：resolver 交给 graphql-go 的 map 键名/顺序/降级
//
// 为什么必须测这一层：graphql-go 是「按名字取值」的 —— resolver 返回的 map 里键名写错
// （例如 schema_slug 而类型里叫 schemaSlug）**不会报错**，只会让客户端静默拿到 null。
// 类型层断言查不出这个，只有把 entryToMap 的输出打出来才能发现。
//
// 纯函数，不连 DB：entryToMap / extractFieldValue 都不碰 repository。

// relationFieldValue 构造一个 relation 字段值（Value 是 refs 载荷）
func relationFieldValue(fieldName string, refIDs ...string) repository.EntryValue {
	arr := make([]interface{}, 0, len(refIDs))
	for _, id := range refIDs {
		arr = append(arr, map[string]interface{}{"schema": "schema-uuid", "id": id})
	}
	return repository.EntryValue{
		Field: repository.Field{Name: fieldName, FieldType: "relation"},
		Value: repository.JSONBValue{"refs": arr},
	}
}

// summaryOf 构造一条被引用条目摘要
func summaryOf(id uuid.UUID, schemaSlug, title, slug string) repository.RefSummary {
	return repository.RefSummary{ID: id, SchemaSlug: schemaSlug, Title: title, Slug: slug}
}

// relationRefMaps 把 entryToMap 结果里的 relation 字段取成 []map[string]interface{}
func relationRefMaps(t *testing.T, result map[string]interface{}, field string) []map[string]interface{} {
	t.Helper()
	raw, ok := result[field]
	if !ok {
		t.Fatalf("resolver 输出缺少字段 %q（结果=%v）", field, result)
	}
	list, ok := raw.([]map[string]interface{})
	if !ok {
		t.Fatalf("resolver 输出 %q 类型 = %T, want []map[string]interface{}", field, raw)
	}
	return list
}

// TestEntryToMapRelationKeysMatchGraphQLType AC6：resolver 输出的 map 键必须与 RelationRef 的
// 类型字段**逐个对应**（id / schemaSlug / title / slug）。
//
// 判据是双向的：类型里声明的每个字段都在 map 里（否则客户端拿到 null），
// map 里也不多出类型没声明的键（多余键会被 graphql-go 忽略，但说明前后不一致）。
func TestEntryToMapRelationKeysMatchGraphQLType(t *testing.T) {
	refID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{relationFieldValue("author", refID.String())},
	}
	fields := []repository.Field{{Name: "author", FieldType: "relation"}}
	refs := map[uuid.UUID]repository.RefSummary{
		refID: summaryOf(refID, "author", "张三", "zhang-san"),
	}

	result := (&Resolver{}).entryToMap(&entry, fields, refs, nil)
	list := relationRefMaps(t, result, "author")
	if len(list) != 1 {
		t.Fatalf("author 应返回 1 个摘要，实际 %d 个", len(list))
	}

	item := list[0]
	wantKeys := make([]string, 0, 4)
	for name := range RelationRefType.Fields() {
		wantKeys = append(wantKeys, name)
	}
	if len(item) != len(wantKeys) {
		t.Errorf("resolver 输出键数 = %d, want %d（got=%v, type=%v）", len(item), len(wantKeys), item, wantKeys)
	}
	for _, name := range wantKeys {
		if _, ok := item[name]; !ok {
			t.Errorf("resolver 输出缺少 RelationRef 声明的字段 %q（客户端会拿到 null）：%v", name, item)
		}
	}

	// U3：值是内容模型 slug，键名带 Slug 后缀
	if item["schemaSlug"] != "author" {
		t.Errorf("schemaSlug = %v, want %q", item["schemaSlug"], "author")
	}
	if _, exists := item["schema"]; exists {
		t.Errorf("resolver 不应输出裸 schema 键（U3：字段名定为 schemaSlug）：%v", item)
	}
	if item["id"] != refID.String() {
		t.Errorf("id = %v, want %s", item["id"], refID.String())
	}
	if item["title"] != "张三" || item["slug"] != "zhang-san" {
		t.Errorf("title/slug 不符: title=%v slug=%v", item["title"], item["slug"])
	}
}

// TestEntryToMapRelationPreservesRefsOrder R-5：摘要数组顺序 = refs 写入顺序（不是 SQL 返回顺序）。
func TestEntryToMapRelationPreservesRefsOrder(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	idC := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	entry := repository.Entry{
		ID: uuid.New(),
		// refs 写入顺序刻意是 C → A → B（与 id 排序、与建 map 顺序都不同）
		Values: []repository.EntryValue{relationFieldValue("author", idC.String(), idA.String(), idB.String())},
	}
	fields := []repository.Field{{Name: "author", FieldType: "relation"}}
	refs := map[uuid.UUID]repository.RefSummary{
		idA: summaryOf(idA, "author", "A", "a"),
		idB: summaryOf(idB, "author", "B", "b"),
		idC: summaryOf(idC, "author", "C", "c"),
	}

	result := (&Resolver{}).entryToMap(&entry, fields, refs, nil)
	list := relationRefMaps(t, result, "author")

	got := make([]string, 0, len(list))
	for _, item := range list {
		got = append(got, item["id"].(string))
	}
	want := []string{idC.String(), idA.String(), idB.String()}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("摘要顺序未按 refs 写入顺序:\n want=%v\n  got=%v", want, got)
	}
}

// TestEntryToMapRelationSkipsUnresolvedRefs 解析不到（跨站 / draft / 软删 / 不存在）静默跳过，
// 且结果仍是**非 nil 空切片**（可空类型下返回 []，不返回 nil 让整字段变 null）。
func TestEntryToMapRelationSkipsUnresolvedRefs(t *testing.T) {
	crossSite := uuid.MustParse("44444444-4444-4444-4444-444444444444") // 不在 refs 里（模拟跨站被滤掉）
	okID := uuid.MustParse("11111111-1111-1111-1111-111111111111")

	t.Run("部分解析不到 → 只剩解析到的", func(t *testing.T) {
		entry := repository.Entry{
			ID:     uuid.New(),
			Values: []repository.EntryValue{relationFieldValue("author", crossSite.String(), okID.String())},
		}
		fields := []repository.Field{{Name: "author", FieldType: "relation"}}
		refs := map[uuid.UUID]repository.RefSummary{okID: summaryOf(okID, "author", "张三", "zhang-san")}

		result := (&Resolver{}).entryToMap(&entry, fields, refs, nil)
		list := relationRefMaps(t, result, "author")
		if len(list) != 1 {
			t.Fatalf("应只剩 1 个摘要（跨站被滤掉），实际 %d 个: %v", len(list), list)
		}
		if list[0]["id"] != okID.String() {
			t.Errorf("保留的应是解析到的那条: %v", list[0])
		}
	})

	t.Run("全部解析不到 → 空数组（不是 null）", func(t *testing.T) {
		entry := repository.Entry{
			ID:     uuid.New(),
			Values: []repository.EntryValue{relationFieldValue("author", crossSite.String())},
		}
		fields := []repository.Field{{Name: "author", FieldType: "relation"}}

		result := (&Resolver{}).entryToMap(&entry, fields, nil, nil) // 无任何摘要
		list := relationRefMaps(t, result, "author")
		if list == nil {
			t.Error("解析不到引用时应返回非 nil 空切片（nil 会让 GraphQL 返回 null）")
		}
		if len(list) != 0 {
			t.Errorf("应返回空数组，实际 %v", list)
		}
	})

	t.Run("ref 里的 id 不是 UUID → 跳过（不 panic）", func(t *testing.T) {
		entry := repository.Entry{
			ID:     uuid.New(),
			Values: []repository.EntryValue{relationFieldValue("author", "not-a-uuid")},
		}
		fields := []repository.Field{{Name: "author", FieldType: "relation"}}

		result := (&Resolver{}).entryToMap(&entry, fields, nil, nil)
		list := relationRefMaps(t, result, "author")
		if len(list) != 0 {
			t.Errorf("非法 UUID 的 ref 应被跳过，实际 %v", list)
		}
	})
}

// TestEntryToMapRelationDoesNotLeakRawRefs AC6：resolver 输出的 relation 字段里
// **不得**出现 refs 载荷（schema UUID / 裸 refs 结构）—— 只允许摘要。
func TestEntryToMapRelationDoesNotLeakRawRefs(t *testing.T) {
	refID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{relationFieldValue("author", refID.String())},
	}
	fields := []repository.Field{{Name: "author", FieldType: "relation"}}
	refs := map[uuid.UUID]repository.RefSummary{refID: summaryOf(refID, "author", "张三", "zhang-san")}

	result := (&Resolver{}).entryToMap(&entry, fields, refs, nil)
	list := relationRefMaps(t, result, "author")
	if len(list) != 1 {
		t.Fatalf("期望 1 个摘要，实际 %d", len(list))
	}
	// 载荷里的 "schema" 是 schema UUID，摘要里绝不能把它透出去（AC6 的隔离语义）
	if got := list[0]["schema"]; got == "schema-uuid" {
		t.Errorf("resolver 把 refs 载荷里的 schema UUID 透出去了: %v", list[0])
	}
}

// TestEntryToMapRelationMissingValueIsNull 该条目没有这个 relation 字段值 → 字段为 nil（GraphQL 输出 null）。
//
// 这是"数据缺失"的既定降级：类型全可空 → null 而不是查询报错（共享知识第 9 条）。
func TestEntryToMapRelationMissingValueIsNull(t *testing.T) {
	entry := repository.Entry{ID: uuid.New()}
	fields := []repository.Field{{Name: "author", FieldType: "relation"}}

	result := (&Resolver{}).entryToMap(&entry, fields, nil, nil)
	got, ok := result["author"]
	if !ok {
		t.Fatal("resolver 输出应包含 author 键（值为 nil）")
	}
	if got != nil {
		t.Errorf("无该字段值时 author 应为 nil，实际 %#v", got)
	}
}
