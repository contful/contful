// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// 本文件是 v1.9.3 方案 B（`Optional[T]` 三态）的编解码守卫。
//
// 三态是整套改造的地基：`*T` 把「缺省」和「显式 null」都解成 nil，
// 「清空」因此在 API 层无解。这里逐态钉死：
//
//	{}          → IsSet()==false（不改）
//	{"x":null}  → IsSet()==true && IsNull()==true（清空）
//	{"x":5}     → IsSet()==true && Get()==5（改值）
//
// 外加一条**最容易踩的坑**：`0` 是合法值，不是清空。

// optionalHolder 用真实字段名包一层，模拟 DTO 里的用法
// （struct tag 是 `json:"x"`，缺省键时 encoding/json 不会调用 UnmarshalJSON）。
type optionalHolder struct {
	X Optional[int]   `json:"x"`
	M Optional[JSONB] `json:"m"`
}

// TestOptionalIntThreeStates `Optional[int]` 的三态解码。
func TestOptionalIntThreeStates(t *testing.T) {
	t.Run("缺省键 → 未设置（不改）", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if h.X.IsSet() {
			t.Fatal("缺省键不应 IsSet（否则每次 PUT 都会被当成改值）")
		}
		if h.X.IsNull() {
			t.Fatal("缺省键不是清空")
		}
		if _, ok := h.X.Get(); ok {
			t.Fatal("缺省键不应有值")
		}
		if h.X.Ptr() != nil {
			t.Fatal("缺省键的 Ptr 应为 nil")
		}
	})

	t.Run("显式 null → 已设置且为空（清空）", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{"x":null}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !h.X.IsSet() {
			t.Fatal("显式 null 必须 IsSet（否则清空退化成不改）")
		}
		if !h.X.IsNull() {
			t.Fatal("显式 null 必须 IsNull")
		}
		if _, ok := h.X.Get(); ok {
			t.Fatal("null 不应有值")
		}
		if h.X.Ptr() != nil {
			t.Fatal("null 的 Ptr 应为 nil（落库 NULL）")
		}
	})

	t.Run("有值 → 已设置且有值", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{"x":5}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !h.X.IsSet() || h.X.IsNull() {
			t.Fatal("有值应为 IsSet 且非 IsNull")
		}
		v, ok := h.X.Get()
		if !ok || v != 5 {
			t.Fatalf("Get = (%v, %v), want (5, true)", v, ok)
		}
		p := h.X.Ptr()
		if p == nil || *p != 5 {
			t.Fatalf("Ptr = %v, want 5", p)
		}
	})

	// 最容易踩的坑：0 是合法值（draft_autosave_interval=0），不是清空。
	t.Run("0 是合法值而不是清空", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{"x":0}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !h.X.IsSet() {
			t.Fatal("0 必须 IsSet")
		}
		if h.X.IsNull() {
			t.Fatal("0 不是清空 —— 清空只有 null 这一条路")
		}
		v, ok := h.X.Get()
		if !ok || v != 0 {
			t.Fatalf("Get = (%v, %v), want (0, true)", v, ok)
		}
		p := h.X.Ptr()
		if p == nil || *p != 0 {
			t.Fatalf("Ptr = %v, want 0（不能是 nil：nil 会落成 NULL）", p)
		}
	})
}

// TestOptionalJSONBThreeStates `Optional[JSONB]` 的三态，与 SQL 落库形态挂钩：
// 清空（null）在 config / validation / display 上要落 `{}`（列 NOT NULL），
// 在 default_value / conditional_display 上要落 NULL —— 判别完全靠 IsNull()。
func TestOptionalJSONBThreeStates(t *testing.T) {
	t.Run("缺省键", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if h.M.IsSet() || h.M.IsNull() {
			t.Fatal("缺省键既不该 IsSet 也不该 IsNull")
		}
	})

	t.Run("显式 null", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{"m":null}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !h.M.IsSet() || !h.M.IsNull() {
			t.Fatal("显式 null 应为 IsSet && IsNull")
		}
		if h.M.Ptr() != nil {
			t.Fatal("null 的 Ptr 应为 nil")
		}
	})

	t.Run("显式空对象 {} 与 null 可区分", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{"m":{}}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !h.M.IsSet() {
			t.Fatal("`{}` 必须 IsSet")
		}
		if h.M.IsNull() {
			t.Fatal("`{}` 不是 null —— 两者必须可区分（否则 clearableJSONB 无从判别）")
		}
		v, ok := h.M.Get()
		if !ok {
			t.Fatal("`{}` 应有值")
		}
		if v == nil || len(v) != 0 {
			t.Fatalf("`{}` 应解成非 nil 空 map，实际 %#v", v)
		}
		// 空 map（非 nil）落库是 `{}`，不是 NULL —— 这正是 config 列 NOT NULL 需要的形态。
		dv, err := v.Value()
		if err != nil {
			t.Fatalf("Value(): %v", err)
		}
		if dv == nil {
			t.Fatal("空对象不应落成 SQL NULL")
		}
	})

	t.Run("有内容", func(t *testing.T) {
		var h optionalHolder
		if err := json.Unmarshal([]byte(`{"m":{"required":true}}`), &h); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		v, ok := h.M.Get()
		if !ok || v["required"] != true {
			t.Fatalf("Get = (%#v, %v), want required=true", v, ok)
		}
	})
}

// TestOptionalDecodeIntoNestedDTO 真实的 DTO 字段也要能被解成三态（`json` tag 一致）。
func TestOptionalDecodeIntoNestedDTO(t *testing.T) {
	var req FieldUpdate
	if err := json.Unmarshal([]byte(`{"config":null,"validation":{"required":true}}`), &req); err != nil {
		t.Fatalf("unmarshal FieldUpdate: %v", err)
	}
	if !req.Config.IsSet() || !req.Config.IsNull() {
		t.Fatal("config:null 应解成 IsSet && IsNull")
	}
	if !req.Validation.IsSet() || req.Validation.IsNull() {
		t.Fatal("validation 应解成 IsSet 且有值")
	}
	if req.Display.IsSet() {
		t.Fatal("未出现的 display 不应 IsSet")
	}
	if req.DefaultValue.IsSet() || req.ConditionalDisplay.IsSet() {
		t.Fatal("未出现的 default_value / conditional_display 不应 IsSet")
	}

	var ct ContentSchemaUpdate
	if err := json.Unmarshal([]byte(`{"draft_autosave_interval":null}`), &ct); err != nil {
		t.Fatalf("unmarshal ContentSchemaUpdate: %v", err)
	}
	if !ct.DraftAutosaveInterval.IsSet() || !ct.DraftAutosaveInterval.IsNull() {
		t.Fatal("draft_autosave_interval:null 应解成 IsSet && IsNull")
	}
	if ct.Name != nil || ct.SortOrder != nil {
		t.Fatal("未出现的 *T 字段应保持 nil")
	}
}

// TestOptionalConstructorsAndMarshal 构造器与编码（回写用）。
func TestOptionalConstructorsAndMarshal(t *testing.T) {
	if got, err := json.Marshal(Some(7)); err != nil || string(got) != "7" {
		t.Fatalf("Some(7) → %s (err=%v), want 7", got, err)
	}
	if got, err := json.Marshal(Null[int]()); err != nil || string(got) != "null" {
		t.Fatalf("Null[int]() → %s (err=%v), want null", got, err)
	}
	if got, err := json.Marshal(Optional[int]{}); err != nil || string(got) != "null" {
		t.Fatalf("零值 → %s (err=%v), want null", got, err)
	}

	if !Some(1).IsSet() || Some(1).IsNull() || !Some(1).HasValue() {
		t.Fatal("Some 应为 IsSet && !IsNull && HasValue")
	}
	if !Null[int]().IsSet() || !Null[int]().IsNull() || Null[int]().HasValue() {
		t.Fatal("Null 应为 IsSet && IsNull && !HasValue")
	}
	if (Optional[int]{}).IsSet() || (Optional[int]{}).IsNull() || (Optional[int]{}).HasValue() {
		t.Fatal("零值应为 !IsSet && !IsNull && !HasValue")
	}
}

// TestOptionalPtrIsCopy Ptr 返回副本 —— 改它不能回写到 Optional 上
// （否则 service 里的赋值会互相污染，同一个 req 复用两次就出错）。
func TestOptionalPtrIsCopy(t *testing.T) {
	o := Some(3)
	p := o.Ptr()
	*p = 99
	if v, _ := o.Get(); v != 3 {
		t.Fatalf("改 Ptr() 回写到了 Optional：Get = %d, want 3", v)
	}
}

// TestOptionalTypeMismatchErrorIsClientReadable 类型不匹配时的错误文案必须**用户可读**。
//
// 这条文案会被 handler 原样 400 给客户端（`middleware.BadRequest(c, err.Error())`，
// handler/schema.go 的 ShouldBindJSON 失败分支），所以绝不能让
// `json: cannot unmarshal string into Go value of type model.JSONB` 这种内部类型名
// 出现在 API 响应里（v1.9.3 QA L1）。
func TestOptionalTypeMismatchErrorIsClientReadable(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantText string
	}{
		{name: "JSONB 列收到字符串", body: `{"m":"不是对象"}`, wantText: "invalid value: expected an object, got a string"},
		{name: "JSONB 列收到数组", body: `{"m":[1,2]}`, wantText: "invalid value: expected an object, got an array"},
		{name: "int 列收到字符串", body: `{"x":"30"}`, wantText: "invalid value: expected an integer, got a string"},
		{name: "int 列收到对象", body: `{"x":{}}`, wantText: "invalid value: expected an integer, got an object"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var h optionalHolder
			err := json.Unmarshal([]byte(tt.body), &h)
			if err == nil {
				t.Fatalf("应解码失败：%s", tt.body)
			}
			msg := err.Error()
			if msg != tt.wantText {
				t.Fatalf("错误文案 = %q, want %q", msg, tt.wantText)
			}
			// 负向：不得透出 Go 内部类型名 / encoding/json 的原始措辞
			for _, leak := range []string{"model.", "Go value", "cannot unmarshal", "optional:"} {
				if strings.Contains(msg, leak) {
					t.Errorf("错误文案透出了内部细节 %q：%s", leak, msg)
				}
			}
		})
	}
}
