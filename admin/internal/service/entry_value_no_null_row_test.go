// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// 本文件是 v1.8.0「清空 / null 字面量 → 不落 value NULL 行」的两个**不变量**守卫
// （纯函数，不依赖 DB；QA 复核轮补充，与 media_validate_test.go 的用例互补）。
//
// 背景：`contful_entry_values.value` 是 JSONB NOT NULL（db/init_pg.sql:584），
// 而 `model.JSONB(nil).Value()` 返回 `(nil, nil)`（model/jsonb.go:33-37）→ SQL NULL → 23502 → 500。
// 因此 parseAndValidateValues 必须满足两条不变量：
//
//	A. 兜底闸（`cleared || entryValue.Value == nil`）**绝不能吞掉合法输入** —— 它是
//	   「不写 NULL 行」的最后一道闸，不是清空判定。否则用户输入会被静默丢弃（数据丢失）。
//	B. 无论输入多畸形，**返回的任何一行都不得 value == nil**（DB NOT NULL 在函数层的投影）。

// invariantRowValue checks the invariant "a returned row never carries a NULL value".
// 断言 row.Value 非 nil **且** 其 driver 值非 nil —— 后者才是真正决定 PG 收到 SQL NULL 还是 JSON 文本的那一步。
func invariantRowValue(t *testing.T, i int, v model.EntryValue) {
	t.Helper()

	if v.Value == nil {
		t.Errorf("values[%d].Value = nil（会撞 value JSONB NOT NULL → 23502）", i)
		return
	}
	dv, err := v.Value.Value()
	if err != nil {
		t.Errorf("values[%d].Value.Value() err = %v, want nil", i, err)
		return
	}
	if dv == nil {
		t.Errorf("values[%d].Value.Value() = nil（PG 会收到 SQL NULL → 23502）", i)
	}
}

// TestParseAndValidateValuesNeverDropsLegitValues 守卫不变量 A：
// 各种「看起来像空 / 像 null」的**合法**输入都必须落出 1 行且 value 非 NULL。
//
// 重点覆盖 3 类容易被兜底闸误杀的输入：
//   - 字面量 "null" / " null "（带空白）—— 是文本，不是清空；
//   - "" / " "（空串、纯空白）—— 是文本，不是清空；
//   - 0 / false / {} / [] —— falsy 但不是「没值」。
func TestParseAndValidateValuesNeverDropsLegitValues(t *testing.T) {
	ctx := context.Background()
	siteID := uuid.New()
	svc := &EntryService{}

	cases := []struct {
		name      string
		fieldType string
		in        interface{}
	}{
		{name: "text/empty string", fieldType: "text", in: ""},
		{name: "text/whitespace only", fieldType: "text", in: " "},
		{name: "text/null literal", fieldType: "text", in: "null"},
		{name: "text/null literal with spaces", fieldType: "text", in: " null "},
		{name: "text/string 0", fieldType: "text", in: "0"},
		{name: "text/string false", fieldType: "text", in: "false"},
		{name: "text/json array string", fieldType: "text", in: "[]"},
		{name: "text/json object string", fieldType: "text", in: `{"a":1}`},
		{name: "rich_text/null literal", fieldType: "rich_text", in: "null"},
		{name: "number/zero", fieldType: "number", in: float64(0)},
		{name: "number/int zero", fieldType: "number", in: 0},
		{name: "number/null literal", fieldType: "number", in: "null"},
		{name: "boolean/false", fieldType: "boolean", in: false},
		{name: "date/valid", fieldType: "date", in: "2026-01-02"},
		{name: "date/null literal", fieldType: "date", in: "null"},
		{name: "datetime/valid", fieldType: "datetime", in: "2026-01-02T03:04:05Z"},
		{name: "empty object", fieldType: "text", in: map[string]interface{}{}},
		{name: "empty array", fieldType: "text", in: []interface{}{}},
		{name: "nested object", fieldType: "text", in: map[string]interface{}{"a": map[string]interface{}{"b": float64(1)}}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			field := model.Field{ID: uuid.New(), Name: "f", FieldType: c.fieldType}
			values, err := svc.parseAndValidateValues(ctx, siteID,
				[]model.Field{field}, uuid.New(), map[string]interface{}{"f": c.in})
			if err != nil {
				t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
			}
			if len(values) != 1 {
				t.Fatalf("len(values) = %d, want 1（合法输入被兜底闸吞掉了 → 数据丢失）", len(values))
			}
			invariantRowValue(t, 0, values[0])
		})
	}

	// 字面量 "null" 的落库形态：按文本存，文案逐字保留（含前后空白）
	t.Run("null literal keeps the text verbatim", func(t *testing.T) {
		for _, in := range []string{"null", " null "} {
			field := model.Field{ID: uuid.New(), Name: "f", FieldType: "text"}
			values, err := svc.parseAndValidateValues(ctx, siteID,
				[]model.Field{field}, uuid.New(), map[string]interface{}{"f": in})
			if err != nil {
				t.Fatalf("in = %q: err = %v, want nil", in, err)
			}
			if len(values) != 1 {
				t.Fatalf("in = %q: len(values) = %d, want 1", in, len(values))
			}
			if got, want := values[0].Value, (model.JSONB{"value": in}); !jsonbEqual(got, want) {
				t.Errorf("in = %q: Value = %#v, want %#v", in, got, want)
			}
			if values[0].TextValue == nil || *values[0].TextValue != in {
				t.Errorf("in = %q: TextValue = %v, want %q（文案必须保住）", in, values[0].TextValue, in)
			}
		}
	})
}

// TestParseAndValidateValuesNoInputYieldsNullValueRow 守卫不变量 B：
// 枚举「清空 / 畸形 / 未知字段」输入，返回的所有行都不得 value == nil（0 行合法）。
func TestParseAndValidateValuesNoInputYieldsNullValueRow(t *testing.T) {
	ctx := context.Background()
	siteID := uuid.New()
	svc := &EntryService{}

	fields := []model.Field{
		{ID: uuid.New(), Name: "title", FieldType: "text"},
		{ID: uuid.New(), Name: "cover", FieldType: "media"},
		{
			ID:        uuid.New(),
			Name:      "author",
			FieldType: "relation",
			Config: model.JSONB{"relation": map[string]interface{}{
				"target_schemas": []interface{}{"post"},
				"multiple":       false,
			}},
		},
	}

	var typedNilMap map[string]interface{}

	cases := []struct {
		name string
		in   map[string]interface{}
	}{
		{name: "untyped nil text", in: map[string]interface{}{"title": nil}},
		{name: "typed nil map text", in: map[string]interface{}{"title": typedNilMap}},
		{name: "media null", in: map[string]interface{}{"cover": nil}},
		{name: "media empty asset_ids", in: map[string]interface{}{"cover": map[string]interface{}{"asset_ids": []interface{}{}}}},
		{name: "relation null", in: map[string]interface{}{"author": nil}},
		{name: "typed nil map media", in: map[string]interface{}{"cover": typedNilMap}},
		{name: "all cleared", in: map[string]interface{}{"title": nil, "cover": nil, "author": nil}},
		{name: "unknown field only", in: map[string]interface{}{"nope": "x"}},
		{name: "empty values map", in: map[string]interface{}{}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			values, err := svc.parseAndValidateValues(ctx, siteID, fields, uuid.New(), c.in)
			if err != nil {
				t.Fatalf("parseAndValidateValues() err = %v, want nil", err)
			}
			for i, v := range values {
				invariantRowValue(t, i, v)
			}
		})
	}
}

// jsonbEqual 比较两个 JSONB（DeepEqual 会因为 float64/int 等数值类型差异误判，这里只比结构）。
func jsonbEqual(a, b model.JSONB) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}
