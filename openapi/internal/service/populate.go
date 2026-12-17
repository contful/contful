// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/contful/contful/openapi/internal/repository"
)

// 本文件是 ?populate= 参数解析与 relation 引用提取的 openapi 侧实现（v1.7.0：1 跳）。
//
// admin 与 openapi 是两个独立 Go module，无法共享一份代码（ai/release-arch-v1.7.0.md
// §12-U1），因此约定：**规则、错误文案、上限常量必须与 admin 侧
// internal/handler/populate_param.go 逐条一致**，两端各留一张同表用例守漂移。
//
// 本文件只放"纯函数 + 契约常量"；实际展开（resolveForEntries / applyPopulate）与
// 仓库层 SQL（repository.ResolveEntryRefs）由 T05 落地。

const (
	// maxPopulateFields 单请求可点名展开的字段数上限（去重后计数；超限 400 不静默截断）
	maxPopulateFields = 5

	// maxPopulateNameLen 字段名长度上限（与 contful_fields.name 的 varchar(200) 对齐）
	maxPopulateNameLen = 200

	// maxPopulateRefs 单请求内被解析的 ref 总数上限（Q2：超限 400，指出 max 200）
	maxPopulateRefs = 200
)

// ErrPopulateTooManyRefs 单请求 ref 总数超限（main.go 映射为 400）。
var ErrPopulateTooManyRefs = errors.New("too many refs to resolve")

// populateNameRe 字段名白名单：只允许字母 / 数字 / 下划线 / 连字符。
// 白名单外的名字永远拼不出坏的缓存 key（R4④）；长度另由 maxPopulateNameLen 判定。
var populateNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// RefTarget relation 值里的单个引用（schema 是 schema UUID，不是 slug）。
// 由 extractRefs 产出，供 T05 的摘要解析按 ID 查表使用。
type RefTarget struct {
	Schema string
	ID     string
}

// ParsePopulate 解析 ?populate=（逗号分隔的 relation 字段名）。
//
// 规则（与 admin 侧 handler.parsePopulate 逐条一致，见 §10.2）：
//  1. 空串 / 全空白 / 全空段 → (nil, nil)：等价于"未请求 populate"，调用方不得改变响应（AC1）；
//  2. 逗号分隔、逐项 TrimSpace、空段忽略；
//  3. 含 "." → 报错，"nested populate is not supported (max depth 1): <name>"；
//  4. 名字超长或不匹配 ^[A-Za-z0-9_-]+$ → 报错，"invalid populate field name: <name>"；
//  5. 去重后 > maxPopulateFields → 报错，"too many populate fields (max 5, got N)"；
//  6. 返回**已排序**切片（canonical，供 PopulateHash 与同参命中，AC10）。
//
// 纯函数：不依赖 DB / gin.Context，便于表驱动单测。
func ParsePopulate(raw string) ([]string, error) {
	segments := strings.Split(raw, ",")
	fields := make([]string, 0, maxPopulateFields)
	seen := make(map[string]struct{}, len(segments))

	for _, segment := range segments {
		name := strings.TrimSpace(segment)
		if name == "" {
			continue // 空段忽略（规则 2）
		}
		if strings.Contains(name, ".") {
			// 1 跳上限：先给"深度超限"的可指认文案（AC9）
			return nil, fmt.Errorf("nested populate is not supported (max depth 1): %s", name)
		}
		if len(name) > maxPopulateNameLen || !populateNameRe.MatchString(name) {
			return nil, fmt.Errorf("invalid populate field name: %s", name)
		}
		if _, dup := seen[name]; dup {
			continue // 先去重，再计数
		}
		seen[name] = struct{}{}
		fields = append(fields, name)
	}

	if len(fields) == 0 {
		return nil, nil
	}
	if len(fields) > maxPopulateFields {
		return nil, fmt.Errorf("too many populate fields (max %d, got %d)", maxPopulateFields, len(fields))
	}

	sort.Strings(fields) // canonical
	return fields, nil
}

// extractRefs 从 entry_values.value 里取 relation 引用列表。
//
// 落库形态（已核实，见 §3.3 的 ⚠️ 说明）：写入侧"对象原样平铺，非对象才包一层
// {"value": …}"，relation 的值就是对象 {"refs":[…]} → **主路径没有 value 外壳**。
// 但历史数据 / 手工写入 / JSON 字符串形式的旧数据可能带壳，因此两种都兼容：
//
//  1. {"refs":[{"schema":"<uuid>","id":"<uuid>"}]}               ← 主路径
//  2. {"value":{"refs":[…]}} 或 {"value":"{\"refs\":[…]}"}       ← 带壳（对象 / JSON 字符串）
//
// 形态不符（无 refs / refs 非数组 / 元素非对象 / 缺 id）一律跳过，不报错（R7②）。
// 返回顺序 = refs 写入顺序（摘要数组必须按此顺序输出，见共享知识第 7 条）。
func extractRefs(v repository.JSONBValue) []RefTarget {
	if len(v) == 0 {
		return nil
	}

	items := refsArrayOf(v)
	if items == nil {
		// 主路径没有 refs 时再看 value 外壳（对象或 JSON 字符串两种形态）
		items = refsArrayOf(wrappedValueOf(v))
	}
	if len(items) == 0 {
		return nil
	}

	targets := make([]RefTarget, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]interface{})
		if !ok {
			continue // 元素不是对象（字符串 / 数字 / null）→ 跳过
		}
		id, _ := obj["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue // 缺 id 或 id 非字符串 → 无法解析，跳过
		}
		schema, _ := obj["schema"].(string)
		targets = append(targets, RefTarget{
			Schema: strings.TrimSpace(schema),
			ID:     id,
		})
	}
	if len(targets) == 0 {
		return nil
	}
	return targets
}

// refsArrayOf 取 JSONB 对象里的 refs 数组；不存在或类型不符返回 nil。
func refsArrayOf(v repository.JSONBValue) []interface{} {
	if len(v) == 0 {
		return nil
	}
	raw, ok := v["refs"]
	if !ok {
		return nil
	}
	arr, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	return arr
}

// wrappedValueOf 取 {"value": …} 外壳里的内层对象（对象或 JSON 字符串两种形态）。
// 外壳不存在 / 形态不符返回 nil。
func wrappedValueOf(v repository.JSONBValue) repository.JSONBValue {
	if len(v) == 0 {
		return nil
	}
	inner, ok := v["value"]
	if !ok {
		return nil
	}
	switch typed := inner.(type) {
	case map[string]interface{}:
		return repository.JSONBValue(typed)
	case string:
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(typed), &m); err != nil {
			return nil
		}
		return repository.JSONBValue(m)
	}
	return nil
}
