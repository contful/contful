// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/json"
	"testing"
)

// 本文件钉住 v1.9.1 ⑤ 的前提：EntryUpdate.Values 的「没传」与「传了空对象」在 JSON
// 解码后必须是两种不同状态，否则「清空最后一个字段」永远表达不出来。
//
// 判据（encoding/json 的既定语义）：
//   - 请求体里没有 values 键 → map 保持 nil；
//   - 请求体里 `"values": {}` → 分配一个**非 nil** 的空 map；
//   - 请求体里 `"values": null` → nil（与「没传」同义，= 不动字段值）。

func TestEntryUpdateValuesNilVsEmpty(t *testing.T) {
	t.Run("缺省 values 键 → nil（不动字段值）", func(t *testing.T) {
		var req EntryUpdate
		if err := json.Unmarshal([]byte(`{"seo_title":"T"}`), &req); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if req.Values != nil {
			t.Fatalf("Values = %v, want nil", req.Values)
		}
	})

	t.Run("显式空对象 {} → 非 nil 空 map（清空全部字段值）", func(t *testing.T) {
		var req EntryUpdate
		if err := json.Unmarshal([]byte(`{"values":{}}`), &req); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if req.Values == nil {
			t.Fatal("Values = nil, want 非 nil 空 map（否则「清空最后一个字段」不可表达）")
		}
		if len(req.Values) != 0 {
			t.Fatalf("len(Values) = %d, want 0", len(req.Values))
		}
	})

	t.Run("显式 null → nil（与缺省同义）", func(t *testing.T) {
		var req EntryUpdate
		if err := json.Unmarshal([]byte(`{"values":null}`), &req); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if req.Values != nil {
			t.Fatalf("Values = %v, want nil", req.Values)
		}
	})

	t.Run("有值 → 原样", func(t *testing.T) {
		var req EntryUpdate
		if err := json.Unmarshal([]byte(`{"values":{"title":"新标题"}}`), &req); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if req.Values == nil || req.Values["title"] != "新标题" {
			t.Fatalf("Values = %v, want {\"title\":\"新标题\"}", req.Values)
		}
	})
}

// TestEntryCreateValuesEmptyObjectIsHarmless 创建路径不受影响：values:{} 就是「没有字段值」。
func TestEntryCreateValuesEmptyObjectIsHarmless(t *testing.T) {
	var req EntryCreate
	if err := json.Unmarshal([]byte(`{"schema_id":"11111111-1111-4111-8111-111111111111","values":{}}`), &req); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(req.Values) != 0 {
		t.Fatalf("len(Values) = %d, want 0", len(req.Values))
	}
}
