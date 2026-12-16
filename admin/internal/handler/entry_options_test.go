// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// makeIDs 生成 n 个互不相同的 UUID
func makeIDs(n int) []uuid.UUID {
	ids := make([]uuid.UUID, n)
	for i := 0; i < n; i++ {
		ids[i] = uuid.New()
	}
	return ids
}

// joinIDs 将 UUID 列表拼接为逗号分隔字符串
func joinIDs(ids []uuid.UUID) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id.String()
	}
	return strings.Join(parts, ",")
}

// equalIDs 比较两个 UUID 列表是否完全一致（顺序敏感）
func equalIDs(a, b []uuid.UUID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestParseOptionIDsSingle 单个 id 正常解析
func TestParseOptionIDsSingle(t *testing.T) {
	ids := makeIDs(1)
	got, err := parseOptionIDs(ids[0].String())
	if err != nil {
		t.Fatalf("单 id 解析不应报错: %v", err)
	}
	if !equalIDs(got, ids) {
		t.Fatalf("解析结果不符: want=%v got=%v", ids, got)
	}
}

// TestParseOptionIDsMultiple 多个 id 正常解析，且保持原顺序
func TestParseOptionIDsMultiple(t *testing.T) {
	ids := makeIDs(3)
	got, err := parseOptionIDs(joinIDs(ids))
	if err != nil {
		t.Fatalf("多 id 解析不应报错: %v", err)
	}
	if !equalIDs(got, ids) {
		t.Fatalf("解析结果不符: want=%v got=%v", ids, got)
	}
}

// TestParseOptionIDsWhitespaceAndEmptySegments 空白与空段被忽略
func TestParseOptionIDsWhitespaceAndEmptySegments(t *testing.T) {
	ids := makeIDs(2)
	raw := fmt.Sprintf("  %s ,, %s , ,", ids[0].String(), ids[1].String())
	got, err := parseOptionIDs(raw)
	if err != nil {
		t.Fatalf("含空白与空段时应可正常解析: %v", err)
	}
	if !equalIDs(got, ids) {
		t.Fatalf("解析结果不符: want=%v got=%v", ids, got)
	}
}

// TestParseOptionIDsDedupe 重复 id 去重（保留首次出现位置）
func TestParseOptionIDsDedupe(t *testing.T) {
	ids := makeIDs(2)
	raw := fmt.Sprintf("%s,%s,%s", ids[0], ids[1], ids[0])
	got, err := parseOptionIDs(raw)
	if err != nil {
		t.Fatalf("重复 id 不应报错: %v", err)
	}
	if !equalIDs(got, ids) {
		t.Fatalf("去重结果不符: want=%v got=%v", ids, got)
	}
}

// TestParseOptionIDsInvalidUUID 非法 UUID 报错，且错误信息包含原始片段
func TestParseOptionIDsInvalidUUID(t *testing.T) {
	valid := uuid.New()
	raw := fmt.Sprintf("%s,not-a-uuid", valid)
	got, err := parseOptionIDs(raw)
	if err == nil {
		t.Fatalf("非法 UUID 应报错，但返回了 %v", got)
	}
	if got != nil {
		t.Errorf("报错时应返回 nil，实际 %v", got)
	}
	if !strings.Contains(err.Error(), "invalid ids") {
		t.Errorf("错误信息应包含 'invalid ids'，实际: %v", err.Error())
	}
	if !strings.Contains(err.Error(), "not-a-uuid") {
		t.Errorf("错误信息应包含非法片段，实际: %v", err.Error())
	}
}

// TestParseOptionIDsEmpty 空串报错
func TestParseOptionIDsEmpty(t *testing.T) {
	got, err := parseOptionIDs("")
	if err == nil {
		t.Fatalf("空串应报错，但返回了 %v", got)
	}
	if got != nil {
		t.Errorf("报错时应返回 nil，实际 %v", got)
	}
	if err.Error() != "ids is empty" {
		t.Errorf("错误信息不符: want=%q got=%q", "ids is empty", err.Error())
	}
}

// TestParseOptionIDsOnlyCommas 全逗号/空白报错
func TestParseOptionIDsOnlyCommas(t *testing.T) {
	for _, raw := range []string{",", ",,,", " , , ", "\t,\n"} {
		got, err := parseOptionIDs(raw)
		if err == nil {
			t.Fatalf("fragment=%q 应报错，但返回了 %v", raw, got)
		}
		if err.Error() != "ids is empty" {
			t.Errorf("fragment=%q 错误信息不符: %q", raw, err.Error())
		}
	}
}

// TestParseOptionIDsLimitExact 恰好 100 个 id 允许（边界值）
func TestParseOptionIDsLimitExact(t *testing.T) {
	ids := makeIDs(maxOptionIDs)
	got, err := parseOptionIDs(joinIDs(ids))
	if err != nil {
		t.Fatalf("%d 个 id 应允许: %v", maxOptionIDs, err)
	}
	if len(got) != maxOptionIDs {
		t.Fatalf("解析条数不符: want=%d got=%d", maxOptionIDs, len(got))
	}
}

// TestParseOptionIDsOverLimit 超过 100 个 id 报错（不静默截断）
func TestParseOptionIDsOverLimit(t *testing.T) {
	ids := makeIDs(maxOptionIDs + 1)
	got, err := parseOptionIDs(joinIDs(ids))
	if err == nil {
		t.Fatalf("超过上限应报错，但返回了 %d 个 id", len(got))
	}
	if got != nil {
		t.Errorf("报错时应返回 nil，实际 %v", got)
	}
	if err.Error() != "too many ids (max 100)" {
		t.Errorf("错误信息不符: want=%q got=%q", "too many ids (max 100)", err.Error())
	}
}

// TestParseOptionIDsDedupeBeforeLimit 去重发生在上限检查之前：
// 101 个片段但只有 100 个唯一 id 时允许通过
func TestParseOptionIDsDedupeBeforeLimit(t *testing.T) {
	ids := makeIDs(maxOptionIDs)
	raw := joinIDs(ids) + "," + ids[0].String()
	got, err := parseOptionIDs(raw)
	if err != nil {
		t.Fatalf("去重后未超上限，不应报错: %v", err)
	}
	if !equalIDs(got, ids) {
		t.Fatalf("解析结果不符: want=%d 个，got=%d 个", len(ids), len(got))
	}
}

// TestMaxOptionIDsValue 上限常量为 100（与前端 MAX_IDS_PER_REQUEST 对齐）
func TestMaxOptionIDsValue(t *testing.T) {
	if maxOptionIDs != 100 {
		t.Errorf("maxOptionIDs 应为 100，实际 %d", maxOptionIDs)
	}
}
