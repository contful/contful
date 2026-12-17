// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
)

// Optional 表达 JSON 里的**三态**可选字段（v1.9.3 / 方案 B）。
//
// 为什么需要它：`*T` 在 encoding/json 解码后无法区分「键缺省」与「显式 null」——
// 两者都是 nil。于是 service 里的 `if req.X != nil` 只能表达「不改」，
// 「清空」在 API 语义上无解（`draft_autosave_interval` / `default_value` /
// `conditional_display` 一直清不掉，v1.9.1 的 CLI 只好记 `kept` 绕过）。
//
// 三态：
//
//	{}             → set=false            缺省：不改这个字段
//	{"x": null}    → set=true, value=nil  清空：把字段落成 NULL / {}
//	{"x": 5}       → set=true, value=&5   改成 5
//
// 注意 `Optional[int]` 的 `0` 是**合法值**（`draft_autosave_interval=0`），
// 不是清空 —— 清空只有 `null` 这一条路（`IsNull()`）。
//
// 字段用 `set` / `value` 两个**未导出**字段而不是导出的 `Set bool` / `Value T`：
// T 不一定是可空类型（`Optional[int]` 的零值 0 与 null 无法区分），
// 只有 `*T` 才能把「有值」与「null」分开。对外一律走 IsSet / IsNull / Get / Ptr。
type Optional[T any] struct {
	// set 该键是否在 JSON 里出现过（含显式 null）。
	set bool
	// value 实际值；nil（且 set=true）表示显式 null。
	value *T
}

// Some 构造「有值」的 Optional（`{"x": v}`）。
func Some[T any](v T) Optional[T] {
	return Optional[T]{set: true, value: &v}
}

// Null 构造「显式 null」的 Optional（`{"x": null}`，即清空）。
func Null[T any]() Optional[T] {
	return Optional[T]{set: true}
}

// IsSet 该键是否出现在 JSON 里（显式 null 也算出现）。
//
// 这是 service 层唯一该判断的东西：IsSet()==false = 不改。
func (o Optional[T]) IsSet() bool {
	return o.set
}

// IsNull 该键是否被**显式**置空（`{"x": null}`）。
//
// 未出现在 JSON 里（IsSet()==false）时返回 false —— 「缺省」不是「清空」。
func (o Optional[T]) IsNull() bool {
	return o.set && o.value == nil
}

// HasValue 该键是否带实际值（出现且不是 null）。
func (o Optional[T]) HasValue() bool {
	return o.set && o.value != nil
}

// Get 取实际值；缺省或 null 时返回 (零值, false)。
func (o Optional[T]) Get() (T, bool) {
	var zero T
	if !o.set || o.value == nil {
		return zero, false
	}
	return *o.value, true
}

// Ptr 取实际值的副本指针；缺省或 null 时返回 nil。
//
// 给「目标字段是 `*T`，清空要落 NULL」的场景用：`field.X = req.X.Ptr()`。
func (o Optional[T]) Ptr() *T {
	if o.value == nil {
		return nil
	}
	v := *o.value
	return &v
}

// UnmarshalJSON 解码三态。
//
// 字段**缺省**时 encoding/json 根本不会调用本方法 → set 保持 false（零值），
// 这是三态里的第一态，不需要额外代码。
func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	o.set = true
	if isJSONNull(data) {
		o.value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		// 错误文案会被 handler 原样 400 给客户端（`middleware.BadRequest(c, err.Error())`），
		// 所以**不能**把 `json: cannot unmarshal string into Go value of type model.JSONB`
		// 这种内部类型名透出去（v1.9.3 QA L1）。这里只报「期望什么、实际是什么」。
		return fmt.Errorf("invalid value: expected %s, got %s", jsonTypeName[T](), describeJSONKind(data))
	}
	o.value = &v
	return nil
}

// jsonTypeName 给类型参数 T 一个**用户可读**的 JSON 类型名（不透出 Go 内部类型名）。
func jsonTypeName[T any]() string {
	var zero T
	// 取 *T 的 Elem：即使 T 的零值是 nil map / nil pointer，静态类型仍然拿得到。
	switch reflect.TypeOf(&zero).Elem().Kind() {
	case reflect.Map, reflect.Struct:
		return "an object"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "an integer"
	default:
		return "a valid value"
	}
}

// describeJSONKind 按首字节给出一段 JSON 的用户可读类型（用于错误文案里的「实际是什么」）。
func describeJSONKind(data []byte) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "empty input"
	}
	switch trimmed[0] {
	case '{':
		return "an object"
	case '[':
		return "an array"
	case '"':
		return "a string"
	case 't', 'f':
		return "a boolean"
	case 'n':
		return "null"
	default:
		return "a number"
	}
}

// MarshalJSON 编码三态：缺省与 null 都输出 `null`，有值输出值本身。
//
// 说明：JSON 层面「缺省」与「null」编码成同一个字节串是刻意的 —— 这两个类型的
// 存在意义在**解码**侧（区分不改 / 清空）。DTO 只用于入参，回写场景请用响应 DTO。
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if !o.set || o.value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*o.value)
}

// isJSONNull 判断一段 JSON 字节是否是字面量 null（容忍首尾空白）。
func isJSONNull(data []byte) bool {
	return bytes.Equal(bytes.TrimSpace(data), []byte("null"))
}
