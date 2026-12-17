// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"reflect"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
)

// 本文件是 v1.8.0 media 值形态解析的**纯函数**表驱动测试（不依赖 DB / Redis）。
//
// ⚠️ 守漂移约定：TestExtractAssetIDsShapes 的用例表与
// admin/internal/service/media_ref_test.go 的 TestMediaAssetIDsOfShapes
// **必须逐条一致**（同一批输入、同一批期望结果）。admin 与 openapi 是两个独立
// Go module 无法共享代码，用例表就是两份实现的共同规格（同 v1.7.0 populate 的约定）。

func assetTestUUID(s string) uuid.UUID {
	return uuid.MustParse(s)
}

// TestExtractAssetIDsShapes 覆盖 entry_values.value 的 3 种落库形态 + 脏数据容错。
func TestExtractAssetIDsShapes(t *testing.T) {
	idA := "11111111-1111-1111-1111-111111111111"
	idB := "22222222-2222-2222-2222-222222222222"

	cases := []struct {
		name string
		in   repository.JSONBValue
		want []uuid.UUID
	}{
		{
			// 主路径：写侧归一化后的形态，无 value 包装层
			name: "flat asset_ids",
			in:   repository.JSONBValue{"asset_ids": []interface{}{idA}},
			want: []uuid.UUID{assetTestUUID(idA)},
		},
		{
			name: "flat asset_ids multiple keeps order",
			in:   repository.JSONBValue{"asset_ids": []interface{}{idB, idA}},
			want: []uuid.UUID{assetTestUUID(idB), assetTestUUID(idA)},
		},
		{
			name: "wrapped object",
			in: repository.JSONBValue{"value": map[string]interface{}{
				"asset_ids": []interface{}{idA},
			}},
			want: []uuid.UUID{assetTestUUID(idA)},
		},
		{
			name: "wrapped json string",
			in:   repository.JSONBValue{"value": `{"asset_ids":["` + idB + `"]}`},
			want: []uuid.UUID{assetTestUUID(idB)},
		},
		{
			name: "wrapped invalid json string",
			in:   repository.JSONBValue{"value": "not-json"},
			want: nil,
		},
		{
			name: "no asset_ids key",
			in:   repository.JSONBValue{"media_id": idA, "url": "/assets/x.png"},
			want: nil,
		},
		{
			name: "asset_ids not an array",
			in:   repository.JSONBValue{"asset_ids": idA},
			want: nil,
		},
		{
			name: "asset_ids null",
			in:   repository.JSONBValue{"asset_ids": nil},
			want: nil,
		},
		{
			name: "empty asset_ids array",
			in:   repository.JSONBValue{"asset_ids": []interface{}{}},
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
			in: repository.JSONBValue{"asset_ids": []interface{}{
				123,
				"not-a-uuid",
				"",
				"   ",
				nil,
				map[string]interface{}{"id": idA},
				idA,
			}},
			want: []uuid.UUID{assetTestUUID(idA)},
		},
		{
			// 解析器不去重、不改序（去重在组装期按 field 做）
			name: "keeps order and duplicates",
			in:   repository.JSONBValue{"asset_ids": []interface{}{idB, idA, idB}},
			want: []uuid.UUID{assetTestUUID(idB), assetTestUUID(idA), assetTestUUID(idB)},
		},
		{
			// 首尾空白宽容（uuid.Parse 前 TrimSpace）—— 与 admin 侧一致
			name: "trims surrounding spaces",
			in:   repository.JSONBValue{"asset_ids": []interface{}{" " + idA + " "}},
			want: []uuid.UUID{assetTestUUID(idA)},
		},
		{
			// 主路径命中时不看外壳（形态以主路径为准）
			name: "flat wins over wrapped",
			in: repository.JSONBValue{
				"asset_ids": []interface{}{idA},
				"value":     map[string]interface{}{"asset_ids": []interface{}{idB}},
			},
			want: []uuid.UUID{assetTestUUID(idA)},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := extractAssetIDs(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("extractAssetIDs() = %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestExtractAssetIDsDirtyDataNeverPanics 脏数据（任意嵌套类型）不得 panic。
// 与 admin 侧 TestMediaAssetIDsOfDirtyDataNeverPanics 同一批输入。
func TestExtractAssetIDsDirtyDataNeverPanics(t *testing.T) {
	dirty := []repository.JSONBValue{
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
		if got := extractAssetIDs(in); got != nil {
			t.Errorf("dirty[%d] = %#v, want nil（形态不符必须静默跳过）", i, got)
		}
	}
}

// TestExtractAssetIDsExported 导出入口与内部实现同一行为（graphql 包复用这条路径）。
func TestExtractAssetIDsExported(t *testing.T) {
	idA := "11111111-1111-1111-1111-111111111111"
	in := repository.JSONBValue{"asset_ids": []interface{}{idA}}

	if got, want := ExtractAssetIDs(in), []uuid.UUID{assetTestUUID(idA)}; !reflect.DeepEqual(got, want) {
		t.Errorf("ExtractAssetIDs() = %#v, want %#v", got, want)
	}
}

// TestPopulateKindOf 分派表：只有 relation / media 进展开路径，其余一律 ""（必须 continue）。
// 与 admin 侧 TestPopulateKindOf 同一张表。
func TestPopulateKindOfDispatch(t *testing.T) {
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
