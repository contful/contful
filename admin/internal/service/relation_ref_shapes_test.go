// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"reflect"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// ⚠️ 与 T03 的 relation_ref_test.go 分工（避免同包重名）：
//   - 本文件：relationRefsOf 的**落库形态**表 + resolveFieldItems 的**保序/去重**
//   - relation_ref_test.go：populate 参数解析 + 摘要组装（handler 侧用例）

// TestRelationRefsOfShapes 覆盖 entry_values.value 的 4 种落库形态：
// 平坦（admin 写入口径，主路径）、{"value":{...}} 带壳、{"value":"<json 字符串>"} 带壳、以及形态不符。
func TestRelationRefsOfShapes(t *testing.T) {
	cases := []struct {
		name string
		in   model.JSONB
		want []refTarget
	}{
		{
			// 主路径：relation 值就是对象 {"refs":[…]}，无 value 包装层
			name: "flat refs array",
			in: model.JSONB{"refs": []interface{}{
				map[string]interface{}{"schema": "s1", "id": "i1"},
				map[string]interface{}{"schema": "s1", "id": "i2"},
			}},
			want: []refTarget{{Schema: "s1", ID: "i1"}, {Schema: "s1", ID: "i2"}},
		},
		{
			name: "wrapped object",
			in: model.JSONB{"value": map[string]interface{}{"refs": []interface{}{
				map[string]interface{}{"schema": "s1", "id": "i1"},
			}}},
			want: []refTarget{{Schema: "s1", ID: "i1"}},
		},
		{
			name: "wrapped json string",
			in:   model.JSONB{"value": `{"refs":[{"schema":"s1","id":"i9"}]}`},
			want: []refTarget{{Schema: "s1", ID: "i9"}},
		},
		{
			name: "wrapped invalid json string",
			in:   model.JSONB{"value": "not-json"},
			want: nil,
		},
		{
			name: "no refs key",
			in:   model.JSONB{"value": "plain text"},
			want: nil,
		},
		{
			name: "refs not an array",
			in:   model.JSONB{"refs": "x"},
			want: nil,
		},
		{
			name: "empty refs array",
			in:   model.JSONB{"refs": []interface{}{}},
			want: nil,
		},
		{
			name: "nil value",
			in:   nil,
			want: nil,
		},
		{
			// 缺 schema / 缺 id / 非对象的元素一律跳过，不报错
			name: "skip elements missing id or schema",
			in: model.JSONB{"refs": []interface{}{
				map[string]interface{}{"schema": "s1"},
				map[string]interface{}{"id": "i1"},
				map[string]interface{}{"schema": "s2", "id": "i2"},
				"not-an-object",
			}},
			want: []refTarget{{Schema: "s2", ID: "i2"}},
		},
		{
			// relationRefsOf 不去重、不改序（去重在 resolveFieldItems 里按 field 做）
			name: "keeps refs order and duplicates",
			in: model.JSONB{"refs": []interface{}{
				map[string]interface{}{"schema": "s", "id": "b"},
				map[string]interface{}{"schema": "s", "id": "a"},
				map[string]interface{}{"schema": "s", "id": "b"},
			}},
			want: []refTarget{{Schema: "s", ID: "b"}, {Schema: "s", ID: "a"}, {Schema: "s", ID: "b"}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := relationRefsOf(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("relationRefsOf() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestResolveFieldItemsOrderAndDedup 锁定 R-5 的保序契约：
// options SQL 返回 updated_time DESC，直接切片会错序，必须按 refs 顺序重排。
func TestResolveFieldItemsOrderAndDedup(t *testing.T) {
	a := model.EntryOptionItem{ID: uuid.MustParse("11111111-1111-1111-1111-111111111111"), Title: "A"}
	b := model.EntryOptionItem{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Title: "B"}

	// byID 的"插入顺序"与 refs 顺序相反（模拟 SQL 按 updated_time DESC 返回 b 在前）
	byID := map[uuid.UUID]model.EntryOptionItem{b.ID: b, a.ID: a}

	refs := []refTarget{
		{Schema: "s", ID: a.ID.String()},
		{Schema: "s", ID: "33333333-3333-3333-3333-333333333333"}, // 解析不到 → 跳过
		{Schema: "s", ID: "not-a-uuid"},                           // 非法 UUID → 跳过
		{Schema: "s", ID: b.ID.String()},
		{Schema: "s", ID: a.ID.String()}, // 重复 ref → 只出现一次
	}

	got := resolveFieldItems(refs, byID)
	want := []model.EntryOptionItem{a, b}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveFieldItems() = %#v, want %#v（顺序必须等于 refs 顺序且去重）", got, want)
	}
}

// TestResolveFieldItemsEmptyResult 无任何可解析引用时返回 nil（调用方据此不写该 field 键）。
func TestResolveFieldItemsEmptyResult(t *testing.T) {
	byID := map[uuid.UUID]model.EntryOptionItem{}
	refs := []refTarget{{Schema: "s", ID: "44444444-4444-4444-4444-444444444444"}}

	if got := resolveFieldItems(refs, byID); got != nil {
		t.Errorf("all refs unresolved: got %#v, want nil", got)
	}
	if got := resolveFieldItems(nil, byID); got != nil {
		t.Errorf("nil refs: got %#v, want nil", got)
	}
	if got := resolveFieldItems(refs, nil); got != nil {
		t.Errorf("nil byID: got %#v, want nil", got)
	}
}

// TestPopulateRelationsNoOp 空输入/空字段集直接返回 (nil, nil)（不产生 DB 往返）。
func TestPopulateRelationsNoOp(t *testing.T) {
	// entryRepo 故意留 nil：本用例只走提前返回分支，一旦真的发起查询会 panic
	s := &EntryService{}

	entries := []*model.Entry{{ID: uuid.New()}}

	if got, err := s.PopulateRelations(nil, uuid.Nil, nil, []string{"author"}); got != nil || err != nil {
		t.Errorf("nil entries: got (%#v, %v), want (nil, nil)", got, err)
	}
	if got, err := s.PopulateRelations(nil, uuid.Nil, entries, nil); got != nil || err != nil {
		t.Errorf("nil fields: got (%#v, %v), want (nil, nil)", got, err)
	}
	if got, err := s.PopulateRelations(nil, uuid.Nil, entries, []string{"", ""}); got != nil || err != nil {
		t.Errorf("blank fields: got (%#v, %v), want (nil, nil)", got, err)
	}
}
