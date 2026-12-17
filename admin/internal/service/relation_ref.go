// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// maxPopulateRefs 单请求内被解析的 ref 总数上限（超限 400，不静默截断）。
//
// 计的是**去重后的 ref id 数**，与实际下发给 SQL 的 IN 列表长度一致：
// 同一 id 被 20 个条目引用只算 1 个（列表页 20 条 × 5 ref 只算 5）。
const maxPopulateRefs = 200

// ErrPopulateTooManyRefs 单请求 ref 总数超限（handler 映射 400）
var ErrPopulateTooManyRefs = errors.New("too many refs to resolve")

// ResolveOptions 引用解析的可见性/本地化开关。
//
// v1.7.0 三处调用一律传零值（admin 需要看到 draft；locale 不做过滤）。
// 这两个字段是刻意留下的"零成本接入点"：
//   - RequirePublished：OpenAPI / GraphQL 侧置 true；审核流程引入新状态时只改这一处判定
//   - Locale：locale fallback 落地时填值，届时只改 SQL 一行，populate 侧零返工
//
// ⚠️ 在开关被真正接入 SQL 之前，**不得**在此处凭字段值做过滤——过滤必须落在
// GetEntryOptionsByIDs 的 WHERE 里，否则 admin/OpenAPI 两侧可见性语义会分叉。
type ResolveOptions struct {
	RequirePublished bool
	Locale           string
}

// refTarget relation 值里的单个引用
type refTarget struct {
	Schema string
	ID     string
}

// relationRefsOf 从 entry_values.value 里提取引用列表。
//
// 落库形态（admin 写入时对象原样平铺，见 parseAndValidateValues）：
//
//	{"refs":[{"schema":"…","id":"…"}]}
//
// 同时兼容带壳形态（JSON 字符串落库、历史/手工数据）：
//
//	{"value":{"refs":[…]}}
//	{"value":"{\"refs\":[…]}"}
//
// 形态不符（无 refs / 非数组 / 元素非对象 / 缺 schema 或缺 id / 非法 JSON）一律跳过，不报错。
// 返回顺序与 refs 数组一致（调用方依赖该顺序保序，不能用 options SQL 的 updated_time DESC）。
func relationRefsOf(value model.JSONB) []refTarget {
	if len(value) == 0 {
		return nil
	}

	refsRaw, ok := value["refs"]
	if !ok {
		// 兼容 {"value": …} 带壳形态
		inner, hasInner := value["value"]
		if !hasInner {
			return nil
		}
		switch v := inner.(type) {
		case map[string]interface{}:
			refsRaw, ok = v["refs"]
		case model.JSONB:
			refsRaw, ok = v["refs"]
		case string:
			// JSON 字符串落库：解析失败即视为形态不符，静默跳过
			var parsed map[string]interface{}
			if err := json.Unmarshal([]byte(v), &parsed); err == nil {
				refsRaw, ok = parsed["refs"]
			}
		}
		if !ok {
			return nil
		}
	}

	refs, ok := refsRaw.([]interface{})
	if !ok {
		return nil
	}

	out := make([]refTarget, 0, len(refs))
	for _, raw := range refs {
		ref, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		schema, _ := ref["schema"].(string)
		id, _ := ref["id"].(string)
		if schema == "" || id == "" {
			continue
		}
		out = append(out, refTarget{Schema: schema, ID: id})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ResolveEntryRefs 批量解析 ref → 摘要（沿用 EntryOptionItem 契约）。
//
// 唯一实现约束：SQL 由 GetEntryOptionsByIDs 提供，必须同时带 e.site_id = ? 与
// e.deleted_time IS NULL，因此**跨站 ref 与软删条目都不在结果里**；未命中的 id 静默跳过。
// 只用 1 条 SQL，与 ref 数无关。
//
// 注意：GetEntryOptionsByIDs 返回 updated_time DESC，调用方若需按 refs 顺序输出，
// 必须用本函数返回的 map 按 refs 顺序取值重排（见 PopulateRelations）。
func (s *EntryService) ResolveEntryRefs(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID, opts ResolveOptions) (map[uuid.UUID]model.EntryOptionItem, error) {
	// v1.7.0：RequirePublished / Locale 均为零值，可见性判定完全由 SQL 承担（见 ResolveOptions 注释）
	_ = opts

	items, err := s.entryRepo.GetEntryOptionsByIDs(ctx, siteID, ids)
	if err != nil {
		return nil, err
	}

	out := make(map[uuid.UUID]model.EntryOptionItem, len(items))
	for _, it := range items {
		out[it.ID] = it
	}
	return out, nil
}

// resolveFieldItems 把某个 (entry, field) 的 ref 序列装成摘要数组。
//
// 纯函数（不碰 DB），是"输出顺序"这条契约的唯一实现点：
//   - 顺序 = refs 写入顺序（**不能**用 options SQL 返回的 updated_time DESC 顺序）；
//   - 同一 field 内同一 ref id 只出现一次（重复 ref 只保留第一次出现的位置）；
//   - 非法 UUID、解析不到（跨站 / 软删 / 不存在）的 ref 静默跳过。
//
// 返回 nil 表示该 field 没有任何可展示的引用（调用方据此不写该 field 键）。
func resolveFieldItems(refs []refTarget, byID map[uuid.UUID]model.EntryOptionItem) []model.EntryOptionItem {
	if len(refs) == 0 || len(byID) == 0 {
		return nil
	}

	items := make([]model.EntryOptionItem, 0, len(refs))
	seen := make(map[uuid.UUID]bool, len(refs))

	for _, rt := range refs {
		id, err := uuid.Parse(rt.ID)
		if err != nil {
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true

		item, ok := byID[id]
		if !ok {
			continue // 跨站 / 软删 / 不存在 → 静默跳过
		}
		items = append(items, item)
	}

	if len(items) == 0 {
		return nil
	}
	return items
}

// PopulateRelations 展开 relation 字段引用，返回被引用条目的摘要。
//
// 返回 map[entryID]map[fieldName][]model.EntryOptionItem（装箱成 interface{}）；
// 没有任何可解析引用时返回 (nil, nil)。
//
// 关键约定：
//   - **站点隔离**：解析走 ResolveEntryRefs（带 site_id + deleted_time IS NULL），
//     跨站 / 软删 ref 静默跳过（不报错、不出现在结果里）；
//   - **保序**：输出顺序 = refs 写入顺序（options SQL 是 updated_time DESC，不能直接切片）；
//   - **去重**：同一 field 内同一 ref id 只出现一次；
//   - **不写空键**：某 field 解析不到任何条目时，结果里**不出现该 field 键**；
//   - **SQL 条数与 ref 数无关**：整个请求只 1 次 DB 往返（全部 ref 一次 IN 查询）。
func (s *EntryService) PopulateRelations(
	ctx context.Context,
	siteID uuid.UUID,
	entries []*model.Entry,
	populateFields []string,
) (map[string]map[string]interface{}, error) {
	if len(entries) == 0 || len(populateFields) == 0 {
		return nil, nil
	}

	// 构建需要 populate 的字段集合
	populateSet := make(map[string]bool, len(populateFields))
	for _, f := range populateFields {
		if f == "" {
			continue
		}
		populateSet[f] = true
	}
	if len(populateSet) == 0 {
		return nil, nil
	}

	// ① 收集：per (entry, field) 的 ref 序列（保留 refs 顺序）
	type entryFieldKey struct {
		entryID string
		field   string
	}
	fieldRefs := make(map[entryFieldKey][]refTarget)
	allRefIDs := make(map[uuid.UUID]bool)

	for _, entry := range entries {
		if entry == nil {
			continue
		}
		entryIDStr := entry.ID.String()
		for _, ev := range entry.Values {
			if ev.Field == nil {
				continue
			}
			if ev.Field.FieldType != "relation" {
				continue
			}
			fieldName := ev.Field.Name
			if !populateSet[fieldName] {
				continue
			}

			refs := relationRefsOf(ev.Value)
			if len(refs) == 0 {
				continue
			}

			key := entryFieldKey{entryID: entryIDStr, field: fieldName}
			fieldRefs[key] = append(fieldRefs[key], refs...)

			for _, rt := range refs {
				if id, err := uuid.Parse(rt.ID); err == nil {
					allRefIDs[id] = true
				}
			}
		}
	}

	if len(allRefIDs) == 0 {
		return nil, nil
	}

	// ② 上限保护（去重后计数，与实际 IN 列表长度一致）
	if len(allRefIDs) > maxPopulateRefs {
		return nil, fmt.Errorf("%w: max %d, got %d", ErrPopulateTooManyRefs, maxPopulateRefs, len(allRefIDs))
	}

	// ③ 批量解析：整个请求唯一一次 DB 往返
	refIDs := make([]uuid.UUID, 0, len(allRefIDs))
	for id := range allRefIDs {
		refIDs = append(refIDs, id)
	}

	byID, err := s.ResolveEntryRefs(ctx, siteID, refIDs, ResolveOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to resolve referenced entries: %w", err)
	}

	// ④ 组装：per entry × per field，按 refs 顺序输出 + 同 field 内去重
	result := make(map[string]map[string]interface{})
	for key, refs := range fieldRefs {
		items := resolveFieldItems(refs, byID)
		if len(items) == 0 {
			continue // 不写空键
		}
		if result[key.entryID] == nil {
			result[key.entryID] = make(map[string]interface{})
		}
		result[key.entryID][key.field] = items
	}

	// ⑤ 空结果统一返回 nil，保证调用方可用 len()==0 判定
	if len(result) == 0 {
		return nil, nil
	}

	return result, nil
}
