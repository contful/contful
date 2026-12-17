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

// errAssetRepoNotConfigured asset 仓储未注入（装配缺陷，不是用户输入问题 → 500）。
//
// 用哨兵而不用裸 fmt.Errorf：单测能脱离 DB 断言「media 分派真的走到了解析这一步」
// （media_populate_test.go 用 errors.Is 判定），而不是靠字符串匹配。
var errAssetRepoNotConfigured = errors.New("asset repository not configured")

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

// ResolveAssetRefs 批量解析 asset id → 摘要（media 字段的 1 跳展开，v1.8.0）。
//
// 与 ResolveEntryRefs 对称，是 media 读侧解析的**唯一实现点**，约束逐条对应：
//   - SQL 由 assetRepo.GetByIDsAndSite 提供，**必须**带 site_id = ? 与
//     deleted_time IS NULL（R-1/F15-评审）→ 跨站 / 软删 / 不存在的 id 静默不命中；
//   - 只用 1 条 SQL，与 id 数无关（AC5：列表带 populate 的 SQL 增量固定为 +1）；
//   - 未命中的 id 不报错也不出现在结果里（跨站 = 静默未命中，不泄露存在性）。
//
// 调用方须自己保证 ids 非空：**ids 为空时本函数不发起任何 SQL**（也不返回错误），
// 这是「不传 populate / 无 media 引用时 SQL 条数不变」的回归基线（AC5 / R2）。
// PopulateRelations 已在其上游判空，这里的判空是纵深防线。
//
// ResolveOptions 两个字段对 asset 无语义，本次传零值并保持 _ = opts：
//   - RequirePublished：asset 无 status 列；
//   - Locale：contful_assets 无 locale 列（评审 §H③）。
//
// 两者都是 P1 的接入点，届时只改这里，分派表与组装逻辑不动。
func (s *EntryService) ResolveAssetRefs(
	ctx context.Context,
	siteID uuid.UUID,
	ids []uuid.UUID,
	opts ResolveOptions,
) (map[uuid.UUID]model.AssetSummaryItem, error) {
	_ = opts

	if len(ids) == 0 {
		return nil, nil // 无 asset 引用 → 0 SQL
	}
	if s == nil || s.assetRepo == nil {
		// 装配缺陷：不 panic（读侧崩掉整个列表页比 500 更糟），返回可指认的错误
		return nil, errAssetRepoNotConfigured
	}

	assets, err := s.assetRepo.GetByIDsAndSite(ctx, siteID, ids)
	if err != nil {
		return nil, err
	}

	out := make(map[uuid.UUID]model.AssetSummaryItem, len(assets))
	for _, a := range assets {
		out[a.ID] = model.AssetSummaryOf(a)
	}
	return out, nil
}

// resolveAssetItems 把某个 (entry, field) 的 asset id 序列装成摘要数组。
//
// 纯函数（不碰 DB），与 resolveFieldItems 同构，是 media"输出顺序"契约的唯一实现点：
//   - 顺序 = asset_ids 写入顺序（**不能**用列表 SQL 的 updated_time / created_time 顺序）；
//   - 同一 field 内同一 asset id 只出现一次（重复 id 保留第一次出现的位置）；
//   - 解析不到（跨站 / 软删 / 不存在）的 id 静默跳过。
//
// 返回 nil 表示该 field 没有任何可展示的资源（调用方据此**不写**该 field 键，
// 保持 `_resolved` 的 omitempty 契约与「不写空键」约定，R-5）。
// 前端据 `populateRequested` 判据降级为占位（AC4 / F28），不依赖空数组。
func resolveAssetItems(ids []uuid.UUID, byID map[uuid.UUID]model.AssetSummaryItem) []model.AssetSummaryItem {
	if len(ids) == 0 || len(byID) == 0 {
		return nil
	}

	items := make([]model.AssetSummaryItem, 0, len(ids))
	seen := make(map[uuid.UUID]bool, len(ids))

	for _, id := range ids {
		if seen[id] {
			continue // 同 field 内重复 id → 只保留第一次出现的位置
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

// PopulateRelations 展开 populate 类字段引用（relation + media，v1.8.0），返回摘要。
//
// 返回 map[entryID]map[fieldName]interface{}：值按字段类型异构，**但恒为数组**
// （共享知识第 18 条：media 与 relation 共用 `_resolved` 命名空间）：
//   - relation → []model.EntryOptionItem（状态未变，R-3 零回归）；
//   - media    → []model.AssetSummaryItem（P0 单选也是 1 元素数组）。
//
// 没有任何可解析引用时返回 (nil, nil)（调用方据此不写 `_resolved` 键）。
//
// 展开哪一类由分派表 populateKindOf(field_type) 决定（D1：不新增 PopulateMedia 兄弟函数）：
// **返回 "" 的字段类型必须 continue** —— 未登记类型绝不进展开路径，否则 text 字段里合法
// 出现的 UUID 也会被当引用去查库（共享知识第 17 条）。
//
// 关键约定：
//   - **站点隔离**：relation 走 ResolveEntryRefs、media 走 ResolveAssetRefs，
//     两者 SQL 都带 site_id + deleted_time IS NULL，跨站 / 软删 ref 静默跳过；
//   - **保序**：输出顺序 = 落库写入顺序（SQL 的排序不能直接切片）；
//   - **去重**：同一 field 内同一 id 只出现一次（保留第一次出现的位置）；
//   - **不写空键**：某 field 解析不到任何对象时，结果里**不出现该 field 键**；
//   - **SQL 条数与 id 数无关**：每类最多 1 次 DB 往返，且**该路无引用时 0 SQL**
//     （不传 populate / 纯 relation 页面的 media 路恒为 0 SQL，AC5 / R2 基线）；
//   - **上限合并计数**：len(allRefIDs)+len(allAssetIDs) > 200 一律 400（不放松 DoS 上限）。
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

	// ① 收集：per (entry, field) 的 ref / asset 序列（保留落库写入顺序）
	//
	// fieldKinds 记录每个 key 的展开类别（同一 field 名在不同 schema 下可能是不同类型），
	// ④ 组装时按它分派到 resolveFieldItems / resolveAssetItems。
	type entryFieldKey struct {
		entryID string
		field   string
	}
	fieldRefs := make(map[entryFieldKey][]refTarget)
	allRefIDs := make(map[uuid.UUID]bool)
	fieldAssets := make(map[entryFieldKey][]uuid.UUID)
	allAssetIDs := make(map[uuid.UUID]bool)
	fieldKinds := make(map[entryFieldKey]string)

	for _, entry := range entries {
		if entry == nil {
			continue
		}
		entryIDStr := entry.ID.String()
		for _, ev := range entry.Values {
			if ev.Field == nil {
				continue
			}
			// D1 / 共享知识第 17 条：分派表决定展开类别，"" 必须 continue
			kind := populateKindOf(ev.Field.FieldType)
			if kind == "" {
				continue
			}
			fieldName := ev.Field.Name
			if !populateSet[fieldName] {
				continue
			}

			key := entryFieldKey{entryID: entryIDStr, field: fieldName}

			switch kind {
			case "media":
				ids := mediaAssetIDsOf(ev.Value)
				if len(ids) == 0 {
					continue // 空值 / 脏形态 → 该 field 不产生引用（不发起解析）
				}
				fieldAssets[key] = append(fieldAssets[key], ids...)
				fieldKinds[key] = kind
				for _, id := range ids {
					allAssetIDs[id] = true // 去重后计数（与实际 IN 列表长度一致）
				}
			default: // "relation"
				refs := relationRefsOf(ev.Value)
				if len(refs) == 0 {
					continue
				}
				fieldRefs[key] = append(fieldRefs[key], refs...)
				fieldKinds[key] = kind
				for _, rt := range refs {
					if id, err := uuid.Parse(rt.ID); err == nil {
						allRefIDs[id] = true
					}
				}
			}
		}
	}

	// relation 与 media **合并计数**：上限是整请求的 DoS 护栏，不按类别各给一份配额
	total := len(allRefIDs) + len(allAssetIDs)
	if total == 0 {
		return nil, nil
	}

	// ② 上限保护（去重后计数，与实际 IN 列表长度一致；文案与 v1.7.0 完全一致）
	if total > maxPopulateRefs {
		return nil, fmt.Errorf("%w: max %d, got %d", ErrPopulateTooManyRefs, maxPopulateRefs, total)
	}

	// ③ 批量解析：每路最多一次 DB 往返；该路无引用时**一次都不发**
	var refByID map[uuid.UUID]model.EntryOptionItem
	if len(allRefIDs) > 0 {
		refIDs := make([]uuid.UUID, 0, len(allRefIDs))
		for id := range allRefIDs {
			refIDs = append(refIDs, id)
		}
		resolved, err := s.ResolveEntryRefs(ctx, siteID, refIDs, ResolveOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to resolve referenced entries: %w", err)
		}
		refByID = resolved
	}

	var assetByID map[uuid.UUID]model.AssetSummaryItem
	if len(allAssetIDs) > 0 {
		assetIDs := make([]uuid.UUID, 0, len(allAssetIDs))
		for id := range allAssetIDs {
			assetIDs = append(assetIDs, id)
		}
		resolved, err := s.ResolveAssetRefs(ctx, siteID, assetIDs, ResolveOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to resolve referenced assets: %w", err)
		}
		assetByID = resolved
	}

	// ④ 组装：per entry × per field，按 kind 分派，保序 + 同 field 内去重
	result := make(map[string]map[string]interface{})
	for key, kind := range fieldKinds {
		var value interface{}
		if kind == "media" {
			items := resolveAssetItems(fieldAssets[key], assetByID)
			if len(items) == 0 {
				continue // 不写空键（asset 全被删 / 跨站 → 该 field 键不出现）
			}
			value = items
		} else {
			items := resolveFieldItems(fieldRefs[key], refByID)
			if len(items) == 0 {
				continue // 不写空键
			}
			value = items
		}
		if result[key.entryID] == nil {
			result[key.entryID] = make(map[string]interface{})
		}
		result[key.entryID][key.field] = value
	}

	// ⑤ 空结果统一返回 nil，保证调用方可用 len()==0 判定
	if len(result) == 0 {
		return nil, nil
	}

	return result, nil
}
