// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
)

// 本文件是 v1.7.0 QA 补充的**对外契约层**断言（JSON 序列化后的形状），
// 与 populate_test.go 的"进程内结构断言"互补：
//
//	populate_test.go            → 断言 Go 结构体/切片（类型、顺序、nil）
//	populate_contract_test.go   → 断言「线协议」：JSON 字段名、无非预期包装、无裸 refs
//
// 覆盖 AC5（响应形状 {id, schema_slug, title, slug} 且不出现裸 refs）
// 与 R-8（`:p=` 段固定 10 字符、段位在末尾，失效通配仍然匹配）。
//
// 纯函数，不依赖 DB / Redis。

// marshalItem 把一个 EntryItem 序列化成 JSON 字符串（失败即 Fatal）
func marshalItem(t *testing.T, item EntryItem) string {
	t.Helper()
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal EntryItem 失败: %v", err)
	}
	return string(raw)
}

// TestResolvedRefJSONContract AC5 的字段名契约：id / schema_slug / title / slug，一个不多一个不少。
//
// 为什么必须钉字段名：AC5 明写「元素为 {id,schema_slug,title,slug}」，
// 外部消费者按这些键取值 —— struct tag 打错字不会编译报错，只会在接入方静默拿到零值。
func TestResolvedRefJSONContract(t *testing.T) {
	id := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	raw, err := json.Marshal(ResolvedRef{
		ID:         id,
		SchemaSlug: "author",
		Title:      "张三",
		Slug:       "zhang-san",
	})
	if err != nil {
		t.Fatalf("marshal ResolvedRef 失败: %v", err)
	}

	var got map[string]interface{}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal 失败: %v（raw=%s）", err, raw)
	}

	want := []string{"id", "schema_slug", "title", "slug"}
	if len(got) != len(want) {
		t.Errorf("ResolvedRef JSON 键数 = %d, want %d（keys=%v）", len(got), len(want), got)
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("ResolvedRef JSON 缺少键 %q（raw=%s）", key, raw)
		}
	}
	// 反向：schema（无 _slug 后缀）不得出现 —— U3 的歧义规避点
	if _, exists := got["schema"]; exists {
		t.Errorf("ResolvedRef 不应有裸 schema 键（U3：REST 用 schema_slug 规避歧义），raw=%s", raw)
	}
	if got["id"] != id.String() {
		t.Errorf("id = %v, want %s", got["id"], id.String())
	}
}

// TestApplyPopulateDropsRawRefsFromWire AC5：点名的 relation 字段在**序列化后**必须是摘要数组，
// 不得残留 `{"refs":[…]}` 或裸 `{"schema","id"}` 数组。
//
// 主路径落库形态是 {"refs":[…] }（extractValue 对单键 map 会解包成裸数组，
// 所以无 populate 时也没有 "refs" 字面量）→ 这里同时用主路径与带壳形态（R-6）验证。
func TestApplyPopulateDropsRawRefsFromWire(t *testing.T) {
	idResolved := uuid.MustParse("11111111-1111-1111-1111-111111111111")

	shapes := []struct {
		name  string
		value repository.JSONBValue
	}{
		{
			name:  "主路径 {refs:[…]}",
			value: refsValue(refItem("schema-a", idResolved.String())),
		},
		{
			name: "带壳 {value:{refs:[…]}}",
			value: repository.JSONBValue{"value": map[string]interface{}{
				"refs": []interface{}{refItem("schema-a", idResolved.String())},
			}},
		},
	}

	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			entry := repository.Entry{
				ID:     uuid.New(),
				Values: []repository.EntryValue{relationValue("author", shape.value)},
			}
			items := []EntryItem{flattenEntry(entry)}

			summaries := map[uuid.UUID]ResolvedRef{
				idResolved: {ID: idResolved, SchemaSlug: "author", Title: "张三", Slug: "zhang-san"},
			}
			applyPopulate(items, []repository.Entry{entry}, []string{"author"}, summaries, nil)

			wire := marshalItem(t, items[0])
			if strings.Contains(wire, `"refs"`) {
				t.Errorf("populate 后响应仍出现裸 refs（AC5 破）：%s", wire)
			}
			if strings.Contains(wire, `"schema-a"`) {
				t.Errorf("populate 后响应仍残留 refs 载荷里的 schema UUID：%s", wire)
			}
			if !strings.Contains(wire, `"schema_slug":"author"`) {
				t.Errorf("populate 后应出现摘要（schema_slug=author）：%s", wire)
			}
			if !strings.Contains(wire, `"title":"张三"`) {
				t.Errorf("populate 后应出现摘要（title）：%s", wire)
			}
		})
	}
}

// TestApplyPopulateKeepsUnnamedRelationFieldOnWire 未点名的 relation 字段**保持原样**（AC1 的兼容基础）。
//
// 这是 populate 的边界：只有请求里点名的字段才改写成摘要，其余字段一字不动 ——
// 因此「只 populate author、schema 还有 tags」的响应里仍能看到 tags 的裸 refs 载荷。
// 该用例把这条边界钉死，避免有人"顺手"把所有 relation 字段都改写（会破 AC1）。
func TestApplyPopulateKeepsUnnamedRelationFieldOnWire(t *testing.T) {
	idA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	idB := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	entry := repository.Entry{
		ID: uuid.New(),
		Values: []repository.EntryValue{
			relationValue("author", refsValue(refItem("schema-a", idA.String()))),
			relationValue("tags", refsValue(refItem("schema-b", idB.String()))),
		},
	}
	items := []EntryItem{flattenEntry(entry)}
	before := marshalItem(t, items[0])
	if !strings.Contains(before, idB.String()) {
		t.Fatalf("前置条件不成立：未 populate 时 tags 里应能看到 ref id（wire=%s）", before)
	}

	summaries := map[uuid.UUID]ResolvedRef{
		idA: {ID: idA, SchemaSlug: "author", Title: "张三", Slug: "zhang-san"},
		idB: {ID: idB, SchemaSlug: "tag", Title: "技术", Slug: "tech"},
	}
	applyPopulate(items, []repository.Entry{entry}, []string{"author"}, summaries, nil)

	wire := marshalItem(t, items[0])
	if !strings.Contains(wire, `"schema_slug":"author"`) {
		t.Errorf("点名的 author 应被改写为摘要：%s", wire)
	}
	if strings.Contains(wire, `"schema_slug":"tag"`) {
		t.Errorf("未点名的 tags 不应被改写（AC1 兼容基础被破坏）：%s", wire)
	}
	if !strings.Contains(wire, idB.String()) {
		t.Errorf("未点名的 tags 应保持原始 ref 载荷（含 ref id）：%s", wire)
	}
}

// TestApplyPopulateNoRefsSerializesAsEmptyArray 点名字段解析不到任何引用 → 序列化成 `[]`（不是 null、不是 {}）。
//
// AC5 的"不出现裸 refs"在**全解析失败**的场景下最容易退化成 null：
// 一旦 buildResolvedRefs 返回 nil 切片，JSON 就是 null，前端/接入方会拿到 null 而不是空数组。
func TestApplyPopulateNoRefsSerializesAsEmptyArray(t *testing.T) {
	idMissing := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	entry := repository.Entry{
		ID:     uuid.New(),
		Values: []repository.EntryValue{relationValue("author", refsValue(refItem("schema-a", idMissing.String())))},
	}
	items := []EntryItem{flattenEntry(entry)}

	applyPopulate(items, []repository.Entry{entry}, []string{"author"}, nil, nil) // 摘要 map 为空 → 全解析不到

	wire := marshalItem(t, items[0])
	if !strings.Contains(wire, `"author":[]`) {
		t.Errorf("解析不到引用时应序列化为 []（不是 null）：%s", wire)
	}
	if strings.Contains(wire, `"author":null`) {
		t.Errorf("解析不到引用时不得返回 null：%s", wire)
	}
}

// TestPopulateHashSegmentLengthIsFixed R-8：`:p=` 段长度固定 10 字符，不随字段名长度/字段数增长。
//
// 缓存 key 的长度不受用户输入影响（注入面为零 + 不会因为长字段名把 key 撑爆）。
func TestPopulateHashSegmentLengthIsFixed(t *testing.T) {
	cases := [][]string{
		{"a"},
		{"author"},
		{"author", "tags"},
		{"a", "b", "c", "d", "e"},
		{strings.Repeat("x", 200)},
		{strings.Repeat("x", 200), "b", "c", "d", "e"},
	}

	for _, fields := range cases {
		hash := PopulateHash(fields)
		if len(hash) != 8 {
			t.Errorf("PopulateHash(%v) 长度 = %d, want 8（:p= 段总长固定 10）", fields, len(hash))
		}
		segment := appendPopulateSegment("k", hash)
		if len(segment) != len("k")+len(":p=")+8 {
			t.Errorf("appendPopulateSegment 段长不符: %q", segment)
		}
	}
}

// TestCacheKeyPopulateSegmentIsTrailing R-8：`:p=` 段必须追加在 key **末尾**，
// 这样 `{site}:*` / `{site}:{slug}:*` 的失效通配才能自然覆盖它（失效逻辑零改动）。
func TestCacheKeyPopulateSegmentIsTrailing(t *testing.T) {
	svc := &CacheService{}
	siteID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	entryID := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	hash := PopulateHash([]string{"author"})

	listKey := svc.GetEntryListKey(siteID, "article", "zh-CN", "updated_time", "desc", 1, 20, hash)
	if !strings.HasSuffix(listKey, ":p="+hash) {
		t.Errorf("列表 key 的 populate 段不在末尾: %q", listKey)
	}
	detailKey := svc.GetEntryDetailKey(siteID, "article", entryID, hash)
	if !strings.HasSuffix(detailKey, ":p="+hash) {
		t.Errorf("详情 key 的 populate 段不在末尾: %q", detailKey)
	}

	// 空 hash 不加段（AC1：不传 populate 时 key 与 v1.6.11 逐字符相同）
	if got := svc.GetEntryListKey(siteID, "article", "zh-CN", "updated_time", "desc", 1, 20, ""); strings.Contains(got, ":p=") {
		t.Errorf("空 populate 不应加 :p= 段: %q", got)
	}
	if got := svc.GetEntryDetailKey(siteID, "article", entryID, ""); strings.Contains(got, ":p=") {
		t.Errorf("空 populate 不应加 :p= 段: %q", got)
	}

	// 失效通配覆盖：站点前缀与站点+slug 前缀都必须在 :p= 段之前
	base := svc.GetEntryDetailKey(siteID, "article", entryID, "")
	if !strings.HasPrefix(detailKey, base) {
		t.Errorf("带 populate 的详情 key 应以基础 key 为前缀（失效前缀匹配的前提）: base=%q got=%q", base, detailKey)
	}
	if !strings.HasPrefix(listKey, CacheKeyPrefix+siteID.String()+":") {
		t.Errorf("列表 key 应以站点前缀开头: %q", listKey)
	}
}

// TestPopulateHashDifferentSetsDiffer 不同字段集必须得到不同 key（否则会互相串响应）。
func TestPopulateHashDifferentSetsDiffer(t *testing.T) {
	seen := make(map[string][]string, 4)
	sets := [][]string{
		{"author"},
		{"tags"},
		{"author", "tags"},
		{"author", "tags", "category"},
	}
	for _, fields := range sets {
		hash := PopulateHash(fields)
		if prev, dup := seen[hash]; dup {
			t.Errorf("字段集 %v 与 %v 撞了同一个 hash %q（响应会互相串）", prev, fields, hash)
		}
		seen[hash] = fields
	}
}
