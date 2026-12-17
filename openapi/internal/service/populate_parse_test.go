// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"reflect"
	"strings"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
)

// 本文件是 ?populate= 解析与 relation 引用提取的表驱动测试（纯函数，不依赖 DB）。
//
// ⚠️ 解析表与 admin/internal/handler/populate_param_test.go 中的表 **逐行一致**：
// 两个 Go module 无法共享测试代码（见 ai/release-arch-v1.7.0.md §12-U1），
// 因此改一处规则必须同步另一处（含错误文案，判等用精确字符串比较）。
//
// 下游任务（T05）注意：ParsePopulate 的用例已在**本文件**，不要在
// populate_test.go 里重复声明 TestParsePopulate（会与本文冲突）；T05 只需新增
// applyPopulate 组装 / PopulateHash canonical / buildRefSummarySQL 谓词断言。

// populateLongName 恰好等于长度上限的字段名（varchar(200) 边界）
var populateLongName = strings.Repeat("a", maxPopulateNameLen)

// populateParseCase ?populate= 解析的单个用例
type populateParseCase struct {
	name    string   // 子测试名
	raw     string   // ?populate= 的原始串
	want    []string // 期望返回（nil 表示"等价于未请求"）
	wantErr string   // 非空表示期望报错，判等用精确文案
}

// populateParseCases 覆盖 §10.2 的 12 行规则表 + 名字白名单边界。
func populateParseCases() []populateParseCase {
	return []populateParseCase{
		// ---- 规则 1/2：空 → 等价于"未请求 populate" ----
		{name: "empty", raw: "", want: nil},
		{name: "blank", raw: "   ", want: nil},
		{name: "only_commas", raw: ",, ,", want: nil},

		// ---- 正常解析 + canonical ----
		{name: "single", raw: "author", want: []string{"author"}},
		{name: "two_already_sorted", raw: "author,tags", want: []string{"author", "tags"}},
		{name: "two_reversed_canonical", raw: "tags,author", want: []string{"author", "tags"}},
		{name: "three_canonical", raw: "tags,category,author", want: []string{"author", "category", "tags"}},
		{name: "duplicate_collapsed", raw: "author,author", want: []string{"author"}},
		{name: "empty_segment_ignored", raw: "author, ,tags", want: []string{"author", "tags"}},
		{name: "whitespace_trimmed", raw: "  author ,\ttags\n", want: []string{"author", "tags"}},

		// ---- 规则 3：深度 > 1（AC9） ----
		{name: "nested_depth2", raw: "author.avatar", wantErr: "nested populate is not supported (max depth 1): author.avatar"},
		{name: "nested_two_dots", raw: "a.b.c", wantErr: "nested populate is not supported (max depth 1): a.b.c"},
		{name: "nested_trailing_dot", raw: "tags.", wantErr: "nested populate is not supported (max depth 1): tags."},
		{name: "nested_inside_list", raw: "author,author.avatar", wantErr: "nested populate is not supported (max depth 1): author.avatar"},

		// ---- 规则 5：字段数上限（去重先于计数） ----
		{name: "too_many_six", raw: "a,b,c,d,e,f", wantErr: "too many populate fields (max 5, got 6)"},
		{name: "exactly_five", raw: "e,d,c,b,a", want: []string{"a", "b", "c", "d", "e"}},
		{name: "five_after_dedupe", raw: "e,d,c,b,a,e,a", want: []string{"a", "b", "c", "d", "e"}},
		{name: "six_after_dedupe_still_six", raw: "a,b,c,d,e,f,a", wantErr: "too many populate fields (max 5, got 6)"},

		// ---- 规则 4：名字白名单 + 长度 ----
		{name: "name_max_len_allowed", raw: populateLongName, want: []string{populateLongName}},
		{name: "name_too_long", raw: populateLongName + "a", wantErr: "invalid populate field name: " + populateLongName + "a"},
		{name: "name_with_inner_space", raw: "author name", wantErr: "invalid populate field name: author name"},
		{name: "name_with_semicolon", raw: "author;drop", wantErr: "invalid populate field name: author;drop"},
		{name: "name_with_brackets", raw: "author[0]", wantErr: "invalid populate field name: author[0]"},
		{name: "name_with_colon", raw: "author:id", wantErr: "invalid populate field name: author:id"},
		{name: "name_non_ascii", raw: "作者", wantErr: "invalid populate field name: 作者"},
		{name: "name_underscore_and_dash_allowed", raw: "author_info-2", want: []string{"author_info-2"}},
	}
}

// TestParsePopulate 表驱动：解析规则 + 错误文案（与 admin 侧同一张表）
func TestParsePopulate(t *testing.T) {
	for _, tc := range populateParseCases() {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePopulate(tc.raw)

			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("raw=%q 应报错 %q，实际返回 %v", tc.raw, tc.wantErr, got)
				}
				if err.Error() != tc.wantErr {
					t.Errorf("raw=%q 错误文案不符:\n want=%q\n  got=%q", tc.raw, tc.wantErr, err.Error())
				}
				if got != nil {
					t.Errorf("raw=%q 报错时应返回 nil，实际 %v", tc.raw, got)
				}
				return
			}

			if err != nil {
				t.Fatalf("raw=%q 不应报错: %v", tc.raw, err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("raw=%q 解析条数不符: want=%v got=%v", tc.raw, tc.want, got)
			}
			if tc.want == nil && got != nil {
				t.Errorf("raw=%q 期望 nil（等价于未请求 populate），实际 %#v", tc.raw, got)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("raw=%q 第 %d 项不符: want=%q got=%q", tc.raw, i, tc.want[i], got[i])
				}
			}
		})
	}
}

// TestParsePopulateEmptyIsNil 空类输入必须返回 nil（不是空切片）：
// nil 表达"未请求 populate" → PopulateHash 返回 ""、缓存 key 不加 :p= 段（AC1/AC10）。
func TestParsePopulateEmptyIsNil(t *testing.T) {
	for _, raw := range []string{"", " ", "\t\n", ",", ",,,", " , , "} {
		got, err := ParsePopulate(raw)
		if err != nil {
			t.Fatalf("raw=%q 不应报错: %v", raw, err)
		}
		if got != nil {
			t.Errorf("raw=%q 应返回 nil，实际 %#v", raw, got)
		}
	}
}

// TestParsePopulateResultIsSorted 成功路径返回的切片必须已排序（canonical），
// PopulateHash 直接吃它，保证 ?populate=a,b 与 ?populate=b,a 同缓存 key（AC10）。
func TestParsePopulateResultIsSorted(t *testing.T) {
	got, err := ParsePopulate("tags,author,category")
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	want := []string{"author", "category", "tags"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("未排序: want=%v got=%v", want, got)
	}
}

// TestPopulateLimitsValue 上限常量对齐契约（字段数 5 / 名字长度 200 / ref 总数 200）
func TestPopulateLimitsValue(t *testing.T) {
	if maxPopulateFields != 5 {
		t.Errorf("maxPopulateFields 应为 5，实际 %d", maxPopulateFields)
	}
	if maxPopulateNameLen != 200 {
		t.Errorf("maxPopulateNameLen 应为 200，实际 %d", maxPopulateNameLen)
	}
	if maxPopulateRefs != 200 {
		t.Errorf("maxPopulateRefs 应为 200，实际 %d", maxPopulateRefs)
	}
}

// TestErrPopulateTooManyRefs 错误哨兵文案固定（main.go 用它映射 400，T05 拼装时复用）
func TestErrPopulateTooManyRefs(t *testing.T) {
	if ErrPopulateTooManyRefs == nil {
		t.Fatal("ErrPopulateTooManyRefs 不应为 nil")
	}
	if ErrPopulateTooManyRefs.Error() != "too many refs to resolve" {
		t.Errorf("错误文案不符: want=%q got=%q", "too many refs to resolve", ErrPopulateTooManyRefs.Error())
	}
}

// refItem 构造 relation 值里的单个 ref 元素
func refItem(schema, id string) map[string]interface{} {
	return map[string]interface{}{"schema": schema, "id": id}
}

// TestExtractRefs relation 值提取：两种落库形态 + 宽松容错（不报错、只跳过）
func TestExtractRefs(t *testing.T) {
	cases := []struct {
		name  string
		value repository.JSONBValue
		want  []RefTarget
	}{
		{
			// 主路径：relation 值是对象，写入侧原样平铺 → 无 value 外壳
			name: "flat_refs",
			value: repository.JSONBValue{
				"refs": []interface{}{refItem("s1", "i1"), refItem("s2", "i2")},
			},
			want: []RefTarget{{Schema: "s1", ID: "i1"}, {Schema: "s2", ID: "i2"}},
		},
		{
			name: "order_preserved",
			value: repository.JSONBValue{
				"refs": []interface{}{refItem("s3", "i3"), refItem("s1", "i1"), refItem("s2", "i2")},
			},
			want: []RefTarget{{Schema: "s3", ID: "i3"}, {Schema: "s1", ID: "i1"}, {Schema: "s2", ID: "i2"}},
		},
		{
			// 带壳形态 ①：{"value":{"refs":[…]}}
			name: "wrapped_object",
			value: repository.JSONBValue{
				"value": map[string]interface{}{
					"refs": []interface{}{refItem("s1", "i1")},
				},
			},
			want: []RefTarget{{Schema: "s1", ID: "i1"}},
		},
		{
			// 带壳形态 ②：{"value":"{\"refs\":[…]}"}（JSON 字符串）
			name: "wrapped_json_string",
			value: repository.JSONBValue{
				"value": `{"refs":[{"schema":"s3","id":"i3"}]}`,
			},
			want: []RefTarget{{Schema: "s3", ID: "i3"}},
		},
		{
			// 两种形态同时存在时以主路径（扁平 refs）为准
			name: "flat_wins_over_wrapped",
			value: repository.JSONBValue{
				"refs":  []interface{}{refItem("flat", "i1")},
				"value": map[string]interface{}{"refs": []interface{}{refItem("wrapped", "i9")}},
			},
			want: []RefTarget{{Schema: "flat", ID: "i1"}},
		},
		{
			name:  "empty_refs_array",
			value: repository.JSONBValue{"refs": []interface{}{}},
			want:  nil,
		},
		{
			name:  "nil_value",
			value: nil,
			want:  nil,
		},
		{
			name:  "no_refs_key",
			value: repository.JSONBValue{"value": "plain text"},
			want:  nil,
		},
		{
			name:  "refs_not_array",
			value: repository.JSONBValue{"refs": "author"},
			want:  nil,
		},
		{
			name:  "wrapped_json_string_garbage",
			value: repository.JSONBValue{"value": "{not json"},
			want:  nil,
		},
		{
			name: "element_missing_id",
			value: repository.JSONBValue{
				"refs": []interface{}{map[string]interface{}{"schema": "s1"}},
			},
			want: nil,
		},
		{
			name: "element_id_not_string",
			value: repository.JSONBValue{
				"refs": []interface{}{map[string]interface{}{"id": 42}},
			},
			want: nil,
		},
		{
			// schema 缺失仍保留（摘要解析只用 id，schema 只是载荷信息）
			name: "element_missing_schema_kept",
			value: repository.JSONBValue{
				"refs": []interface{}{map[string]interface{}{"id": "i1"}},
			},
			want: []RefTarget{{Schema: "", ID: "i1"}},
		},
		{
			name: "non_object_elements_skipped",
			value: repository.JSONBValue{
				"refs": []interface{}{"str", 1.0, nil, refItem("s1", "i1")},
			},
			want: []RefTarget{{Schema: "s1", ID: "i1"}},
		},
		{
			name: "fields_trimmed",
			value: repository.JSONBValue{
				"refs": []interface{}{map[string]interface{}{"schema": " s1 ", "id": " i1 "}},
			},
			want: []RefTarget{{Schema: "s1", ID: "i1"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractRefs(tc.value)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("extractRefs() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestExtractRefsPreservesDuplicates extractRefs 不做去重 —— 去重与排序属于
// 「摘要数组按 refs 顺序输出」的组装阶段（T05），提取层保持原始数据不变。
func TestExtractRefsPreservesDuplicates(t *testing.T) {
	value := repository.JSONBValue{
		"refs": []interface{}{refItem("s1", "i1"), refItem("s1", "i1")},
	}
	got := extractRefs(value)
	want := []RefTarget{{Schema: "s1", ID: "i1"}, {Schema: "s1", ID: "i1"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("extractRefs() = %#v, want %#v", got, want)
	}
}
