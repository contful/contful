// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"strings"
	"testing"
)

// 本文件是 ?populate= 参数解析的表驱动测试（纯函数，不依赖 DB）。
//
// ⚠️ 本表与 openapi/internal/service/populate_parse_test.go 中的表 **逐行一致**：
// 两个 Go module 无法共享测试代码（见 ai/release-arch-v1.7.0.md §12-U1），
// 因此改一处规则必须同步另一处（含错误文案，判等用精确字符串比较）。
//
// 下游任务（T03）注意：parsePopulate 的用例已在**本文件**，不要在
// entry_populate_test.go 里重复声明 TestParsePopulate（会与本文冲突）。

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

// TestParsePopulate 表驱动：解析规则 + 错误文案（与 openapi 侧同一张表）
func TestParsePopulate(t *testing.T) {
	for _, tc := range populateParseCases() {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parsePopulate(tc.raw)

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
// 调用方用 len(fields) > 0 判定是否展开，空切片虽然等价，但 nil 更明确地表达
// "未请求 populate"（AC1：此时响应必须与 v1.6.11 逐字节一致）。
func TestParsePopulateEmptyIsNil(t *testing.T) {
	for _, raw := range []string{"", " ", "\t\n", ",", ",,,", " , , "} {
		got, err := parsePopulate(raw)
		if err != nil {
			t.Fatalf("raw=%q 不应报错: %v", raw, err)
		}
		if got != nil {
			t.Errorf("raw=%q 应返回 nil，实际 %#v", raw, got)
		}
	}
}

// TestParsePopulateResultIsSorted 成功路径返回的切片必须已排序（canonical），
// 供缓存 key 生成与"同参命中"使用（AC10）。
func TestParsePopulateResultIsSorted(t *testing.T) {
	got, err := parsePopulate("tags,author,category")
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	want := []string{"author", "category", "tags"}
	if len(got) != len(want) {
		t.Fatalf("条数不符: want=%v got=%v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("未排序: want=%v got=%v", want, got)
		}
	}
}

// TestPopulateLimitsValue 上限常量对齐契约（字段数 5 / 名字长度 200）
func TestPopulateLimitsValue(t *testing.T) {
	if maxPopulateFields != 5 {
		t.Errorf("maxPopulateFields 应为 5，实际 %d", maxPopulateFields)
	}
	if maxPopulateNameLen != 200 {
		t.Errorf("maxPopulateNameLen 应为 200，实际 %d", maxPopulateNameLen)
	}
}
