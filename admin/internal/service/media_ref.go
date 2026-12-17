// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"encoding/json"
	"strings"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// 本文件是 media 字段**值形态**的唯一事实源（v1.8.0，共享知识第 15 条）。
//
// 落库形态（写侧只落这一种，见 T02 的 validateMediaValue）：
//
//	{"asset_ids":["<uuid>", ...]}   // P0 单选也是数组（去重后长度 ≤ 1）
//
// 读侧兼容形态（历史 / 手工数据）：
//
//	{"asset_ids":[…]}
//	{"value":{"asset_ids":[…]}}
//	{"value":"{\"asset_ids\":[…]}"
//
// ⚠️ admin 与 openapi 是两个独立 Go module，无法共享一份代码，因此 openapi 侧在
// internal/service/populate.go 有一份**同名同语义**的实现（ExtractAssetIDs /
// populateKindOf）。两端规则必须逐条一致，各自留一张同表用例守漂移：
//   - admin：internal/service/media_ref_test.go
//   - openapi：internal/service/populate_media_test.go
//
// 禁止在第三处再写一份解析（v1.7.0 的教训：media_id / url 两个键是错的，从未有数据）。

// MediaConfig media 字段配置（contful_fields.config 里的 "media" 对象）。
//
// 三个键**全部可选**，缺省即零值（multiple=false / 不限类型 / 不限数量）。
// P0 恒按 multiple=false 处理：写侧硬限 1（共享知识第 16 条），multiple 与 max_count
// 存但不用，是 P1 多选的接入点（届期只改 validateMediaValue 的数量判据）。
type MediaConfig struct {
	Multiple   bool     `json:"multiple"`    // P0 恒按 false 处理
	AssetTypes []string `json:"asset_types"` // 可选：允许的 asset.type 白名单（空 = 不限）
	MaxCount   int      `json:"max_count"`   // 可选：P1 生效
}

// mediaConfigOf 从字段配置里取 media 配置。
//
// 宽容解析：config 为空 / 缺 media 键 / 键类型不符 / 内部字段类型不符 → 取零值，
// 不报错也不 panic（config 是历史 JSONB，脏形态不得让写路径或读路径炸掉）。
func mediaConfigOf(field model.Field) MediaConfig {
	cfg := MediaConfig{}
	if len(field.Config) == 0 {
		return cfg
	}

	raw, ok := field.Config["media"]
	if !ok {
		return cfg
	}

	var media map[string]interface{}
	switch v := raw.(type) {
	case map[string]interface{}:
		media = v
	case model.JSONB:
		media = v
	case string:
		// 历史数据可能把 config.media 存成 JSON 字符串
		var parsed map[string]interface{}
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return cfg
		}
		media = parsed
	default:
		return cfg
	}
	if media == nil {
		return cfg
	}

	if b, ok := media["multiple"].(bool); ok {
		cfg.Multiple = b
	}
	switch n := media["max_count"].(type) {
	case float64:
		cfg.MaxCount = int(n)
	case int:
		cfg.MaxCount = n
	}
	switch arr := media["asset_types"].(type) {
	case []interface{}:
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				continue
			}
			if s = strings.TrimSpace(s); s != "" {
				cfg.AssetTypes = append(cfg.AssetTypes, s)
			}
		}
	case []string:
		for _, s := range arr {
			if s = strings.TrimSpace(s); s != "" {
				cfg.AssetTypes = append(cfg.AssetTypes, s)
			}
		}
	}

	return cfg
}

// mediaAssetIDsOf 从 entry_values.value 里取出 asset id 序列。
//
// 兼容形态（与 openapi 侧 ExtractAssetIDs 逐条一致）：
//  1. {"asset_ids":["a","b"]}              ← 主路径（写侧保证）
//  2. {"value":{"asset_ids":["a","b"]}}    ← 带壳（历史 / 手工数据）
//  3. {"value":"{\"asset_ids\":[\"a\"]}"}  ← 带壳 JSON 字符串
//
// 形态不符（无 asset_ids / 非数组 / 非法 JSON / 元素非字符串 / id 非法 UUID）一律逐项跳过，
// 不报错、不 panic（脏数据读侧全部容错，U3）。
//
// 返回顺序 = asset_ids 写入顺序；**不去重不改序**（去重在组装期按 field 做，见 resolveAssetItems）。
// 无有效 id 时返回 nil（调用方据此不发起解析、不写该 field 键）。
func mediaAssetIDsOf(value model.JSONB) []uuid.UUID {
	if len(value) == 0 {
		return nil
	}

	raw, ok := value["asset_ids"]
	if !ok {
		// 主路径没有 asset_ids 时再看 {"value": …} 外壳（对象 / JSON 字符串两种形态）
		inner := mediaInnerObjectOf(value)
		if inner == nil {
			return nil
		}
		raw, ok = inner["asset_ids"]
		if !ok {
			return nil
		}
	}

	arr, ok := raw.([]interface{})
	if !ok {
		return nil
	}

	ids := make([]uuid.UUID, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			continue // 元素非字符串（数字 / null / 对象）→ 跳过
		}
		id, err := uuid.Parse(strings.TrimSpace(s))
		if err != nil {
			continue // id 非法 UUID → 跳过
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

// mediaInnerObjectOf 取 {"value": …} 外壳里的内层对象（对象 / JSON 字符串两种形态）。
// 外壳不存在或形态不符返回 nil。
func mediaInnerObjectOf(value model.JSONB) model.JSONB {
	if len(value) == 0 {
		return nil
	}
	inner, ok := value["value"]
	if !ok {
		return nil
	}
	switch v := inner.(type) {
	case map[string]interface{}:
		return model.JSONB(v)
	case model.JSONB:
		return v
	case string:
		var parsed map[string]interface{}
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return nil
		}
		return model.JSONB(parsed)
	}
	return nil
}

// mediaAssetCountsOf 统计**单个** media 字段值里的 asset 引用（asset id → 计数）。
//
// 同字段内重复出现的同一 id 只计 1（used_count 口径 = (entry, field) 对数，共享知识第 20 条）。
// 无有效引用时返回 nil。
func mediaAssetCountsOf(value model.JSONB) map[uuid.UUID]int {
	ids := mediaAssetIDsOf(value)
	if len(ids) == 0 {
		return nil
	}
	out := make(map[uuid.UUID]int, len(ids))
	for _, id := range ids {
		out[id] = 1
	}
	return out
}

// mediaDeltas 从一组 entry_values 里算出 asset → 引用次数。
//
// 规则：
//   - 只统计 field_type == "media" 的字段值（共享知识第 17 条：未登记类型绝不进引用路径，
//     否则 text 字段里合法出现的 UUID 会被当成引用记账）；
//   - 同字段内重复 id 计 1；同一 asset 出现在同一条目的两个 media 字段里计 2
//     （used_count 口径 = (entry, field) 对数）；
//   - ⚠️ ev.Field == nil 时无法判定字段类型 → 跳过。调用方必须传入**带 Field** 的
//     EntryValue（GetByIDWithValues 的 Preload 结果）；若新值路径里 Field 尚未挂上，
//     用 mediaAssetCountsOf 逐字段调用。
//
// 返回的是**该组值的引用次数（非负）**，不是差值：Create 直接作为 +deltas 使用，
// Update 由调用方做 new − old 差分。无引用时返回 nil（AdjustUsedCounts 对空 map 直接跳过）。
//
// 纯函数（不碰 DB），表驱动单测见 media_ref_test.go。
func mediaDeltas(entryValues []model.EntryValue) map[uuid.UUID]int {
	if len(entryValues) == 0 {
		return nil
	}

	var out map[uuid.UUID]int
	for _, ev := range entryValues {
		if ev.Field == nil || ev.Field.FieldType != "media" {
			continue
		}
		counts := mediaAssetCountsOf(ev.Value)
		if len(counts) == 0 {
			continue
		}
		if out == nil {
			out = make(map[uuid.UUID]int, len(counts))
		}
		for id := range counts {
			out[id]++
		}
	}
	return out
}

// populateKindOf 按 field_type 决定 ?populate= 的展开类别；返回 "" = 不展开（调用方必须 continue）。
//
// 铁律（D1 / 共享知识第 17 条）：未登记的字段类型绝不能进展开路径 —— 否则 text 字段里
// 合法出现的 UUID 也会被当引用去查库，既浪费 SQL 又引入误解析。
//
// 与 openapi 侧 populateKindOf（internal/service/populate.go）逐条一致：
// 语义、错误文案、上限（200）两端都不得分叉。
func populateKindOf(fieldType string) string {
	switch fieldType {
	case "relation":
		return "relation"
	case "media":
		return "media"
	}
	return ""
}
