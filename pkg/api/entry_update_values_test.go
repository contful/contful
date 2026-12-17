// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// 本文件钉住 v1.9.1 ⑤ 在客户端一侧的前提：EntryUpdate.Values 的「没传」与「传了空对象」
// 必须序列化成两种不同的 JSON。
//
// 为什么这条测试必须存在：admin 侧的 PUT 用 `req.Values != nil` 区分「不动字段值」与
// 「清空全部字段值」。而 `EntryUpdate.Values` 原来带 `json:"values,omitempty"` ——
// 空 map 会被整个键吞掉，服务端只看到「没传」，于是「清空最后一个字段」永远发不出去。

func TestEntryUpdateValuesJSONNilVsEmpty(t *testing.T) {
	t.Run("nil → \"values\":null（服务端视为不动字段值）", func(t *testing.T) {
		raw, err := json.Marshal(&EntryUpdate{})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if !strings.Contains(string(raw), `"values":null`) {
			t.Fatalf("序列化结果缺 \"values\":null：%s", raw)
		}
	})

	t.Run("空 map → \"values\":{}（服务端清空全部字段值）", func(t *testing.T) {
		raw, err := json.Marshal(&EntryUpdate{Values: map[string]interface{}{}})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if !strings.Contains(string(raw), `"values":{}`) {
			t.Fatalf("序列化结果缺 \"values\":{}（omitempty 又把空 map 吞了？）：%s", raw)
		}
	})

	t.Run("有值 → 原样", func(t *testing.T) {
		raw, err := json.Marshal(&EntryUpdate{Values: map[string]interface{}{"title": "T"}})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if !strings.Contains(string(raw), `"values":{"title":"T"}`) {
			t.Fatalf("values 序列化不对：%s", raw)
		}
	})

	t.Run("回读：{} 解成非 nil 空 map，null/缺省解成 nil", func(t *testing.T) {
		var withEmpty, withNull, absent EntryUpdate
		if err := json.Unmarshal([]byte(`{"values":{}}`), &withEmpty); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if withEmpty.Values == nil {
			t.Fatal("`{\"values\":{}}` 应解成非 nil 空 map")
		}
		if err := json.Unmarshal([]byte(`{"values":null}`), &withNull); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if withNull.Values != nil {
			t.Fatal("`{\"values\":null}` 应解成 nil")
		}
		if err := json.Unmarshal([]byte(`{}`), &absent); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if absent.Values != nil {
			t.Fatal("缺省 values 应解成 nil")
		}
	})
}
