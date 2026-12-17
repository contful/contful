// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"encoding/json"
	"fmt"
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

// ============ 写侧：media 值校验 + 归一化（v1.8.0 / T02） ============

// maxMediaAssetsP0 P0 单选的硬上限：数组长度 ≤ 1（共享知识第 16 条）。
//
// 为什么 P0 必须硬限：GraphQL 侧 `mapFieldType` 返回的是**单对象** AssetType，
// 写入 2 个 id 会让投递侧静默只给第一个（静默丢数据）。P1 打开多选时只改这一处判据
// + `mapFieldType` 签名，数据结构（数组）不变。
const maxMediaAssetsP0 = 1

// validateMediaValue 校验并**归一化** media 字段值。
//
// 返回归一化后的落库对象（`{"asset_ids":[…]}`），调用方直接用它覆盖 entryValue.Value；
// 返回 (nil, nil) 表示「清空」，不落空对象。任何一条规则不满足 → *FieldValueError
// （handler 映射 400，F8；文案自带字段名，US4）。
//
// 规则表（8 条，顺序即检查顺序，逐条对应设计文档 §3.1）：
//
//  1. rawValue == nil → 清空（允许）
//  2. 必须是对象（字符串 / 数字 / 裸数组一律 400）
//  3. asset_ids 缺省或 null → 空数组（允许）；存在则必须是字符串数组
//  4. 每个元素必须是合法 uuid
//  5. 数量上限：去重后 len > 1 → 400（P0 硬编码 1；config.media.multiple=true 也显式拒绝）
//  6. 存在性 + 站点隔离：assetRepo.GetByIDsAndSite（唯一入口，1 条 SQL）
//  7. config.media.asset_types 白名单
//  8. 归一化：去重保序 → `{"asset_ids":[…]}`
func (s *EntryService) validateMediaValue(ctx context.Context, siteID uuid.UUID, field model.Field, rawValue interface{}) (map[string]interface{}, error) {
	cfg := mediaConfigOf(field)

	// 规则 1–5（纯函数，可表驱动单测）
	ids, err := parseMediaRawValue(field.Name, cfg, rawValue)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil // 规则 1 / 规则 8：清空
	}

	// 规则 6/7 需要查库。assetRepo 未注入属装配缺陷（不是用户输入问题）→ 返回普通 error（500）。
	if s == nil || s.assetRepo == nil {
		return nil, fmt.Errorf("field %s: media validation is unavailable (asset repository not configured)", field.Name)
	}

	// 规则 6：存在性 + 站点隔离 —— 唯一入口 GetByIDsAndSite（id IN ? AND site_id = ? AND deleted_time IS NULL）
	assets, err := s.assetRepo.GetByIDsAndSite(ctx, siteID, ids)
	if err != nil {
		return nil, err
	}

	// 规则 6/7：按 asset_ids 顺序逐个判定（报错指向第一个有问题的 id）
	if err := checkMediaAssets(field.Name, cfg, ids, assets); err != nil {
		return nil, err
	}

	// 规则 8：归一化落库形态
	return mediaValueOf(ids), nil
}

// parseMediaRawValue 规则 1–5：把请求里的 media 值解析成**去重保序**的 asset id 序列。
//
// 返回 (nil, nil) 表示清空（nil / asset_ids 缺省或 null / 空数组）。
// 纯函数（不碰 DB）；存在性与类型白名单由 checkMediaAssets 负责（规则 6/7）。
func parseMediaRawValue(fieldName string, cfg MediaConfig, rawValue interface{}) ([]uuid.UUID, error) {
	// 规则 1：null → 清空
	if rawValue == nil {
		return nil, nil
	}

	// 规则 2：必须是对象（字符串 / 数字 / 裸数组一律 400）
	obj, ok := rawValue.(map[string]interface{})
	if !ok {
		return nil, newFieldValueError(fieldName, "media value must be an object with asset_ids")
	}

	// 规则 3：asset_ids 缺省或 null → 空数组；否则必须是字符串数组
	rawIDs, hasIDs := obj["asset_ids"]
	if !hasIDs || rawIDs == nil {
		return nil, nil
	}

	var arr []interface{}
	switch v := rawIDs.(type) {
	case []interface{}:
		arr = v
	case []string:
		// Go 侧直接构造的值（内部调用 / 测试）；JSON 解码路径恒为 []interface{}
		arr = make([]interface{}, 0, len(v))
		for _, s := range v {
			arr = append(arr, s)
		}
	default:
		return nil, newFieldValueError(fieldName, "asset_ids must be an array of strings")
	}

	// 规则 4：每个元素必须是字符串且能 uuid.Parse
	ids := make([]uuid.UUID, 0, len(arr))
	for i, item := range arr {
		str, ok := item.(string)
		if !ok {
			return nil, newFieldValueError(fieldName, "asset_ids must be an array of strings")
		}
		id, err := uuid.Parse(strings.TrimSpace(str))
		if err != nil {
			return nil, newFieldValueError(fieldName, fmt.Sprintf("asset_ids[%d] is not a valid uuid", i))
		}
		ids = append(ids, id)
	}

	// 规则 5：数量上限（去重后判定，重复 id 不算多选）
	ids = dedupeUUIDs(ids)
	if len(ids) > maxMediaAssetsP0 {
		if cfg.Multiple {
			// 配置里 multiple=true（历史 / API 直写）：P0 显式拒绝，优于静默截断
			return nil, newFieldValueError(fieldName, "multi-select media is not supported yet (v1.8.0)")
		}
		return nil, newFieldValueError(fieldName,
			fmt.Sprintf("media single select only accepts 1 asset, got %d", len(ids)))
	}

	return ids, nil
}

// checkMediaAssets 规则 6/7：存在性 + 站点隔离 + 资源类型白名单（纯函数）。
//
// assets 是 GetByIDsAndSite 的结果（**已**强制 site_id = ? AND deleted_time IS NULL），
// 所以「查不到」等价于「不存在 / 跨站 / 已软删」，统一同一文案（不泄露存在性）。
// ids 顺序 = asset_ids 写入顺序，返回第一个有问题的 id。
func checkMediaAssets(fieldName string, cfg MediaConfig, ids []uuid.UUID, assets []model.Asset) error {
	if len(ids) == 0 {
		return nil
	}

	byID := make(map[uuid.UUID]model.Asset, len(assets))
	for _, a := range assets {
		byID[a.ID] = a
	}

	allowed := make(map[string]struct{}, len(cfg.AssetTypes))
	for _, t := range cfg.AssetTypes {
		allowed[t] = struct{}{}
	}

	for _, id := range ids {
		asset, ok := byID[id]
		if !ok {
			// 规则 6
			return newFieldValueError(fieldName, fmt.Sprintf("asset %s not found in this site", id))
		}
		if len(allowed) == 0 {
			continue // 未配白名单 = 不限类型
		}
		assetType := string(asset.Type)
		if _, ok := allowed[assetType]; !ok {
			// 规则 7
			return newFieldValueError(fieldName, fmt.Sprintf(
				"asset %s type '%s' is not allowed, allowed: %v", id, assetType, cfg.AssetTypes))
		}
	}

	return nil
}

// mediaValueOf 规则 8：归一化落库对象（去重保序，顺序 = asset_ids 写入顺序）。
// 空序列返回 nil（不落空对象）。
func mediaValueOf(ids []uuid.UUID) map[string]interface{} {
	ids = dedupeUUIDs(ids)
	if len(ids) == 0 {
		return nil
	}

	arr := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		arr = append(arr, id.String())
	}
	return map[string]interface{}{"asset_ids": arr}
}

// dedupeUUIDs 保序去重（保留第一次出现的位置，不改其余顺序）。
func dedupeUUIDs(ids []uuid.UUID) []uuid.UUID {
	if len(ids) < 2 {
		return ids
	}

	seen := make(map[uuid.UUID]struct{}, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// ============ used_count 差值计算（口径的唯一实现点） ============
//
// 口径（共享知识第 20 条）：used_count = 引用该资源的 (entry, field) 对数
// （同一字段内重复出现同一 asset id 只计 1）。

// newValuesMediaDeltas 从「即将落库的新字段值」算出 asset → 引用次数。
//
// 为什么不能直接用 mediaDeltas：mediaDeltas 依赖 EntryValue.Field 判定字段类型，而新值
// 路径的 EntryValue 没有（也不能）挂 Field —— CreateValues 是 GORM 关联保存，挂了会把
// contful_fields 一起写库。因此这里用字段表补上类型判定，计数仍复用 mediaAssetCountsOf
// （与 mediaDeltas 同一口径，不另写一份统计逻辑）。
func newValuesMediaDeltas(fields []model.Field, values []model.EntryValue) map[uuid.UUID]int {
	if len(values) == 0 {
		return nil
	}

	fieldTypeByID := make(map[uuid.UUID]string, len(fields))
	for _, f := range fields {
		fieldTypeByID[f.ID] = f.FieldType
	}

	var out map[uuid.UUID]int
	for _, ev := range values {
		if fieldTypeByID[ev.FieldID] != "media" {
			continue // 未登记的字段类型绝不进记账路径（共享知识第 17 条）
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

// mediaDeltaDiff 计算 used_count 差值 = after − before（Update 用）。
//
// 结果为 0 的键直接剔除（值未变 → 不产生 UPDATE）；全为 0 返回 nil。
func mediaDeltaDiff(before, after map[uuid.UUID]int) map[uuid.UUID]int {
	if len(before) == 0 && len(after) == 0 {
		return nil
	}

	out := make(map[uuid.UUID]int, len(before)+len(after))
	for id, n := range after {
		out[id] += n
	}
	for id, n := range before {
		out[id] -= n
	}
	for id, n := range out {
		if n == 0 {
			delete(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// negatedDeltas 取负（Delete / BatchDelete 用：条目消失 → 引用计数全部扣减）。
// 全为 0 返回 nil（AdjustUsedCounts 对空 map 直接跳过）。
func negatedDeltas(counts map[uuid.UUID]int) map[uuid.UUID]int {
	if len(counts) == 0 {
		return nil
	}

	out := make(map[uuid.UUID]int, len(counts))
	for id, n := range counts {
		if n != 0 {
			out[id] = -n
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
