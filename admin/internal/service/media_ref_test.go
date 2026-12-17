// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"reflect"
	"testing"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// 本文件是 v1.8.0 media 值形态的**纯函数**表驱动测试（不依赖 DB，共享知识第 25 条）。
//
// ⚠️ 守漂移约定：TestMediaAssetIDsOfShapes 的用例表与
// openapi/internal/service/populate_media_test.go 的 TestExtractAssetIDsShapes
// **必须逐条一致**（同一批输入、同一批期望结果）。两端解析器各有一份实现，
// 用例表是它们的共同规格。

func mediaTestUUID(s string) uuid.UUID {
	return uuid.MustParse(s)
}

// TestMediaAssetIDsOfShapes 覆盖 entry_values.value 的 3 种落库形态 + 脏数据容错。
func TestMediaAssetIDsOfShapes(t *testing.T) {
	idA := "11111111-1111-1111-1111-111111111111"
	idB := "22222222-2222-2222-2222-222222222222"

	cases := []struct {
		name string
		in   model.JSONB
		want []uuid.UUID
	}{
		{
			// 主路径：写侧归一化后的形态，无 value 包装层
			name: "flat asset_ids",
			in:   model.JSONB{"asset_ids": []interface{}{idA}},
			want: []uuid.UUID{mediaTestUUID(idA)},
		},
		{
			name: "flat asset_ids multiple keeps order",
			in:   model.JSONB{"asset_ids": []interface{}{idB, idA}},
			want: []uuid.UUID{mediaTestUUID(idB), mediaTestUUID(idA)},
		},
		{
			name: "wrapped object",
			in: model.JSONB{"value": map[string]interface{}{
				"asset_ids": []interface{}{idA},
			}},
			want: []uuid.UUID{mediaTestUUID(idA)},
		},
		{
			name: "wrapped json string",
			in:   model.JSONB{"value": `{"asset_ids":["` + idB + `"]}`},
			want: []uuid.UUID{mediaTestUUID(idB)},
		},
		{
			name: "wrapped invalid json string",
			in:   model.JSONB{"value": "not-json"},
			want: nil,
		},
		{
			name: "no asset_ids key",
			in:   model.JSONB{"media_id": idA, "url": "/assets/x.png"},
			want: nil,
		},
		{
			name: "asset_ids not an array",
			in:   model.JSONB{"asset_ids": idA},
			want: nil,
		},
		{
			name: "asset_ids null",
			in:   model.JSONB{"asset_ids": nil},
			want: nil,
		},
		{
			name: "empty asset_ids array",
			in:   model.JSONB{"asset_ids": []interface{}{}},
			want: nil,
		},
		{
			name: "nil value",
			in:   nil,
			want: nil,
		},
		{
			// 非字符串元素 / 非法 UUID / 空白 → 逐项跳过，不报错
			name: "skip non-string and invalid uuid elements",
			in: model.JSONB{"asset_ids": []interface{}{
				123,
				"not-a-uuid",
				"",
				"   ",
				nil,
				map[string]interface{}{"id": idA},
				idA,
			}},
			want: []uuid.UUID{mediaTestUUID(idA)},
		},
		{
			// 解析器不去重、不改序（去重在组装期按 field 做）
			name: "keeps order and duplicates",
			in:   model.JSONB{"asset_ids": []interface{}{idB, idA, idB}},
			want: []uuid.UUID{mediaTestUUID(idB), mediaTestUUID(idA), mediaTestUUID(idB)},
		},
		{
			// 首尾空白宽容（uuid.Parse 前 TrimSpace）—— 两端一致
			name: "trims surrounding spaces",
			in:   model.JSONB{"asset_ids": []interface{}{" " + idA + " "}},
			want: []uuid.UUID{mediaTestUUID(idA)},
		},
		{
			// 主路径命中时不看外壳（形态以主路径为准）
			name: "flat wins over wrapped",
			in: model.JSONB{
				"asset_ids": []interface{}{idA},
				"value":     map[string]interface{}{"asset_ids": []interface{}{idB}},
			},
			want: []uuid.UUID{mediaTestUUID(idA)},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := mediaAssetIDsOf(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("mediaAssetIDsOf() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestMediaAssetIDsOfDirtyDataNeverPanics 脏数据（任意嵌套类型）不得 panic、不得报错。
func TestMediaAssetIDsOfDirtyDataNeverPanics(t *testing.T) {
	dirty := []model.JSONB{
		{"asset_ids": []interface{}{[]interface{}{"x"}}},
		{"asset_ids": map[string]interface{}{"asset_ids": []interface{}{"x"}}},
		{"value": map[string]interface{}{"asset_ids": "x"}},
		{"value": 42},
		{"value": []interface{}{"asset_ids"}},
		{"value": map[string]interface{}{"value": map[string]interface{}{"asset_ids": []interface{}{"x"}}}},
		{"refs": []interface{}{map[string]interface{}{"id": "x"}}},
		{},
	}

	for i, in := range dirty {
		if got := mediaAssetIDsOf(in); got != nil {
			t.Errorf("dirty[%d] = %#v, want nil（形态不符必须静默跳过）", i, got)
		}
	}
}

// TestMediaAssetCountsOfDedup 同一字段值内重复 id 只计 1（used_count 口径）。
func TestMediaAssetCountsOfDedup(t *testing.T) {
	idA := "11111111-1111-1111-1111-111111111111"
	idB := "22222222-2222-2222-2222-222222222222"

	got := mediaAssetCountsOf(model.JSONB{"asset_ids": []interface{}{idA, idA, idB}})
	want := map[uuid.UUID]int{mediaTestUUID(idA): 1, mediaTestUUID(idB): 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mediaAssetCountsOf() = %#v, want %#v", got, want)
	}

	if got := mediaAssetCountsOf(model.JSONB{"asset_ids": []interface{}{}}); got != nil {
		t.Errorf("空数组应返回 nil，实际 %#v", got)
	}
	if got := mediaAssetCountsOf(model.JSONB{"text": "hello"}); got != nil {
		t.Errorf("非 media 形态应返回 nil，实际 %#v", got)
	}
}

// TestMediaDeltas 只统计 field_type == "media" 的值；同一 asset 落在两个 media 字段里计 2。
func TestMediaDeltas(t *testing.T) {
	idA := "11111111-1111-1111-1111-111111111111"
	idB := "22222222-2222-2222-2222-222222222222"

	mediaField := func(name string) *model.Field {
		return &model.Field{ID: uuid.New(), Name: name, FieldType: "media"}
	}
	textField := &model.Field{ID: uuid.New(), Name: "title", FieldType: "text"}

	entryValues := []model.EntryValue{
		{Value: model.JSONB{"asset_ids": []interface{}{idA, idA}}, Field: mediaField("cover")},
		// 同一 asset 出现在另一个 media 字段 → 计 2（(entry, field) 对数）
		{Value: model.JSONB{"asset_ids": []interface{}{idA, idB}}, Field: mediaField("gallery")},
		// 非 media 字段里出现同样的 UUID → 不记账
		{Value: model.JSONB{"asset_ids": []interface{}{idB}}, Field: textField},
		// 没有 Field 定义（无法判定类型）→ 跳过
		{Value: model.JSONB{"asset_ids": []interface{}{idB}}},
		// 空值 / 脏值 → 跳过
		{Value: model.JSONB{"asset_ids": []interface{}{}}, Field: mediaField("empty")},
		{Value: model.JSONB{"media_id": idB}, Field: mediaField("legacy")},
	}

	got := mediaDeltas(entryValues)
	want := map[uuid.UUID]int{mediaTestUUID(idA): 2, mediaTestUUID(idB): 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mediaDeltas() = %#v, want %#v", got, want)
	}
}

// TestMediaDeltasEmptyCases 无引用 → nil（AdjustUsedCounts 对空 map 直接跳过）。
func TestMediaDeltasEmptyCases(t *testing.T) {
	cases := []struct {
		name string
		in   []model.EntryValue
	}{
		{name: "nil", in: nil},
		{name: "empty", in: []model.EntryValue{}},
		{name: "no media field", in: []model.EntryValue{
			{Value: model.JSONB{"text": "x"}, Field: &model.Field{FieldType: "text"}},
		}},
		{name: "media field without value", in: []model.EntryValue{
			{Value: model.JSONB{}, Field: &model.Field{FieldType: "media"}},
		}},
		{name: "field not preloaded", in: []model.EntryValue{
			{Value: model.JSONB{"asset_ids": []interface{}{"11111111-1111-1111-1111-111111111111"}}},
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := mediaDeltas(c.in); got != nil {
				t.Errorf("mediaDeltas() = %#v, want nil", got)
			}
		})
	}
}

// TestPopulateKindOf 分派表：只有 relation / media 进展开路径，其余一律 ""（调用方必须 continue）。
func TestMediaRefPopulateKindOf(t *testing.T) {
	cases := []struct {
		fieldType string
		want      string
	}{
		{fieldType: "relation", want: "relation"},
		{fieldType: "media", want: "media"},
		{fieldType: "text", want: ""},
		{fieldType: "rich_text", want: ""},
		{fieldType: "json", want: ""},
		{fieldType: "url", want: ""},
		{fieldType: "enum", want: ""},
		{fieldType: "password", want: ""},
		{fieldType: "Media", want: ""}, // 大小写敏感，不做归一化
		{fieldType: "", want: ""},
	}

	for _, c := range cases {
		t.Run(c.fieldType, func(t *testing.T) {
			if got := populateKindOf(c.fieldType); got != c.want {
				t.Errorf("populateKindOf(%q) = %q, want %q", c.fieldType, got, c.want)
			}
		})
	}
}

// TestMediaConfigOf 字段配置解析：三个键全部可选，脏配置取零值且不 panic。
func TestMediaConfigOf(t *testing.T) {
	cases := []struct {
		name string
		cfg  model.JSONB
		want MediaConfig
	}{
		{
			name: "nil config",
			cfg:  nil,
			want: MediaConfig{},
		},
		{
			name: "no media key",
			cfg:  model.JSONB{"relation": map[string]interface{}{"schema_id": "x"}},
			want: MediaConfig{},
		},
		{
			name: "full config",
			cfg: model.JSONB{"media": map[string]interface{}{
				"multiple":    false,
				"asset_types": []interface{}{"image", "video"},
				"max_count":   float64(1),
			}},
			want: MediaConfig{Multiple: false, AssetTypes: []string{"image", "video"}, MaxCount: 1},
		},
		{
			name: "multiple true is preserved for P1",
			cfg: model.JSONB{"media": map[string]interface{}{
				"multiple": true,
			}},
			want: MediaConfig{Multiple: true},
		},
		{
			name: "go-typed values",
			cfg: model.JSONB{"media": map[string]interface{}{
				"asset_types": []string{"image", " "},
				"max_count":   3,
			}},
			want: MediaConfig{AssetTypes: []string{"image"}, MaxCount: 3},
		},
		{
			name: "media stored as json string",
			cfg:  model.JSONB{"media": `{"asset_types":["file"]}`},
			want: MediaConfig{AssetTypes: []string{"file"}},
		},
		{
			name: "media is not an object",
			cfg:  model.JSONB{"media": "image"},
			want: MediaConfig{},
		},
		{
			name: "invalid json string",
			cfg:  model.JSONB{"media": "{not-json"},
			want: MediaConfig{},
		},
		{
			// 键类型不符 → 该键取零值，其余键仍生效
			name: "wrong typed members are ignored",
			cfg: model.JSONB{"media": map[string]interface{}{
				"multiple":    "yes",
				"asset_types": "image",
				"max_count":   "1",
			}},
			want: MediaConfig{},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			field := model.Field{FieldType: "media", Config: c.cfg}
			if got := mediaConfigOf(field); !reflect.DeepEqual(got, c.want) {
				t.Errorf("mediaConfigOf() = %#v, want %#v", got, c.want)
			}
		})
	}
}
