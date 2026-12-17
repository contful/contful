// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"testing"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9.3 方案 B 在 **service 落库形态**上的判据（纯函数，不依赖 DB）。
//
// 两个方向必须分开（列的可空性不同，db/init_pg.sql:475-481）：
//
//	config / validation / display        JSONB NOT NULL DEFAULT '{}' → 清空 = `{}`
//	default_value / conditional_display   JSONB（可空）              → 清空 = NULL
//
// 为什么不能「清空一律落 NULL」：前三列 NOT NULL，落 NULL 直接 23502 → 500。
// 为什么不能「清空一律落 `{}`」：后两列的 NULL 是它们本来就有的语义
// （FieldResponse 里两个字段带 `omitempty`，NULL 才是「没有条件显示 / 没有默认值」）。
//
// 这里直接断言 `driver.Value()` —— 那才是 PG 真正收到的东西（SQL NULL vs `{}` 文本），
// 与 entry_value_no_null_row_test.go 的判据同一套路。

// TestClearableJSONB 清空 → 空对象（绝不能是 SQL NULL）。
func TestClearableJSONB(t *testing.T) {
	t.Run("显式 null → 空对象（落 `{}`，不是 NULL）", func(t *testing.T) {
		got := clearableJSONB(model.Null[model.JSONB]())
		if got == nil {
			t.Fatal("clearableJSONB(null) = nil —— 会撞 config/validation/display 的 NOT NULL")
		}
		if len(got) != 0 {
			t.Fatalf("clearableJSONB(null) 应为空对象，实际 %#v", got)
		}
		dv, err := got.Value()
		if err != nil {
			t.Fatalf("Value(): %v", err)
		}
		if dv == nil {
			t.Fatal("空对象落库不该是 SQL NULL")
		}
		if string(dv.([]byte)) != "{}" {
			t.Fatalf("落库形态 = %s, want {}", dv)
		}
	})

	t.Run("显式 {} → 还是空对象", func(t *testing.T) {
		got := clearableJSONB(model.Some(model.JSONB{}))
		if got == nil || len(got) != 0 {
			t.Fatalf("clearableJSONB({}) = %#v, want 空对象", got)
		}
	})

	t.Run("有值 → 原样", func(t *testing.T) {
		in := model.JSONB{"media": map[string]interface{}{"multiple": true}}
		got := clearableJSONB(model.Some(in))
		if got["media"] == nil {
			t.Fatalf("有值应原样透传，实际 %#v", got)
		}
	})

	// 缺省键（未出现）也落成空对象是**兜底**：service 里 `if req.X.IsSet()` 会先挡住，
	// 走到本函数时 IsSet() 必为 true。这里只钉住「兜底也不会造出 NULL」。
	t.Run("缺省（兜底）→ 空对象", func(t *testing.T) {
		got := clearableJSONB(model.Optional[model.JSONB]{})
		if got == nil || len(got) != 0 {
			t.Fatalf("兜底应给空对象，实际 %#v", got)
		}
	})
}

// TestNullableJSONB 清空 → NULL（两列本来就可空）。
func TestNullableJSONB(t *testing.T) {
	t.Run("显式 null → nil（落 NULL）", func(t *testing.T) {
		if got := nullableJSONB(model.Null[model.JSONB]()); got != nil {
			t.Fatalf("nullableJSONB(null) = %#v, want nil（清空 default_value/conditional_display）", got)
		}
	})

	t.Run("有值 → 指针指向该值", func(t *testing.T) {
		got := nullableJSONB(model.Some(model.JSONB{"field": "x"}))
		if got == nil {
			t.Fatal("有值不该是 nil")
		}
		if (*got)["field"] != "x" {
			t.Fatalf("有值应原样透传，实际 %#v", *got)
		}
	})

	// `{}` 与 null 必须区分开：`default_value: {}` 是「默认值为空对象」，
	// 不是「没有默认值」。
	t.Run("显式 {} 与 null 可区分", func(t *testing.T) {
		got := nullableJSONB(model.Some(model.JSONB{}))
		if got == nil {
			t.Fatal("`{}` 被当成了 null —— 两者必须可区分")
		}
		if len(*got) != 0 {
			t.Fatalf("应为空对象，实际 %#v", *got)
		}
	})

	t.Run("缺省（兜底）→ nil", func(t *testing.T) {
		if got := nullableJSONB(model.Optional[model.JSONB]{}); got != nil {
			t.Fatalf("兜底应为 nil，实际 %#v", got)
		}
	})
}

// TestNullableJSONBPointerIsIndependent 返回的指针不别名到 Optional 内部：
// 同一个 req 复用两次（重试 / 双写）不会让两次赋值互相覆盖。
//
// 注意 map 的内容是共享的（map 是引用类型，`*JSONB` 只是复制了 map header）——
// 这是刻意的：服务层拿到指针后直接赋给 entity 字段，不做深拷贝（无必要开销）。
func TestNullableJSONBPointerIsIndependent(t *testing.T) {
	req := model.Some(model.JSONB{"a": float64(1)})
	first := nullableJSONB(req)
	second := nullableJSONB(req)
	if first == second {
		t.Fatal("两次调用返回了同一个指针（别名到 Optional 内部）")
	}
	// 改指针指向的值（不是 map 内容）不该影响 Optional 内部状态。
	*first = model.JSONB{"a": float64(2)}
	if v, _ := req.Get(); v["a"] != float64(1) {
		t.Fatalf("改指针目标污染了请求对象：%#v", v)
	}
	if (*second)["a"] != float64(1) {
		t.Fatalf("两次赋值互相覆盖：%#v", *second)
	}
}
