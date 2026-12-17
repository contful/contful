// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
)

// 本文件是 ?populate= 参数解析、relation 引用提取与"把裸 refs 换成本地摘要"的
// openapi 侧实现（v1.7.0：1 跳）。
//
// admin 与 openapi 是两个独立 Go module，无法共享一份代码（ai/release-arch-v1.7.0.md
// §12-U1），因此约定：**规则、错误文案、上限常量必须与 admin 侧
// internal/handler/populate_param.go 逐条一致**，两端各留一张同表用例守漂移。
//
// 仓库层 SQL（repository.ResolveEntryRefs）是唯一的"按 ID 批量查条目"入口，
// 可见性谓词（status='published'）只在那一处拼（共享知识第 1/3 条）。

const (
	// maxPopulateFields 单请求可点名展开的字段数上限（去重后计数；超限 400 不静默截断）
	maxPopulateFields = 5

	// maxPopulateNameLen 字段名长度上限（与 contful_fields.name 的 varchar(200) 对齐）
	maxPopulateNameLen = 200

	// maxPopulateRefs 单请求内被解析的 ref 总数上限（Q2：超限 400，指出 max 200）
	maxPopulateRefs = 200
)

// MaxPopulateRefs 是 maxPopulateRefs 的导出别名，供 graphql 包复用同一上限
// （GraphQL 侧超限同样报错、不静默截断，见 §4.2）。
const MaxPopulateRefs = maxPopulateRefs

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

// ResolvedAsset media 字段 populate 后的资源摘要（OpenAPI 专用）。
//
// 与 admin 的 model.AssetSummaryItem 有意不同：外部消费者要 url / filename / 尺寸，
// title 兜底空串而非 "Untitled"（与 ResolvedRef 的处理口径一致）。
//
// 契约（共享知识第 18 条）：与 relation 的摘要同属 `fields.<name>` 的位置，
// 但形态是**数组**（P0 单选也是 1 元素数组），asset 已删 / 跨站 / 软删时该字段为 `[]`。
type ResolvedAsset struct {
	ID           uuid.UUID `json:"id"`
	Type         string    `json:"type"`
	Name         string    `json:"name"`
	Filename     string    `json:"filename"`
	URL          string    `json:"url"`
	ThumbnailURL *string   `json:"thumbnail_url,omitempty"`
	MimeType     string    `json:"mime_type"`
	Size         int64     `json:"size"`
	Width        *int      `json:"width,omitempty"`
	Height       *int      `json:"height,omitempty"`
	Alt          string    `json:"alt,omitempty"`
	Title        string    `json:"title,omitempty"`
}

// resolvedAssetOf 把 repository.Asset 投影成对外摘要。
// **唯一投影点**：字段挑选 / filename 取 original_name 的规则只写在这里
// （与 admin 侧 AssetSummaryOf 同构，避免 N 处重复挑字段）。
func resolvedAssetOf(a repository.Asset) ResolvedAsset {
	return ResolvedAsset{
		ID:           a.ID,
		Type:         a.Type,
		Name:         a.Name,
		Filename:     a.OriginalName,
		URL:          a.URL,
		ThumbnailURL: a.ThumbnailURL,
		MimeType:     a.MimeType,
		Size:         a.Size,
		Width:        a.Width,
		Height:       a.Height,
		Alt:          a.Alt,
		Title:        a.Title,
	}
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

// ExtractRefs 是 extractRefs 的导出入口，供 graphql 包（RelationRef 解析）复用。
//
// 落库形态的兼容逻辑（v["refs"] 与 v["value"]["refs"] 两种）**只能有一份实现**（R-6），
// graphql 侧不得再写第二份 refs 解析，因此这里导出复用而不是复制。
func ExtractRefs(v repository.JSONBValue) []RefTarget {
	return extractRefs(v)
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

// populateKindOf 按 field_type 决定 populate 的展开类别；返回 "" = 不展开（调用方必须 continue）。
//
// 铁律（共享知识第 17 条）：未登记的字段类型绝不能进展开路径 —— 否则 text 字段里合法
// 出现的 UUID 也会被当引用去查库，既浪费 SQL 又引入误解析。
//
// 与 admin 侧 internal/service/media_ref.go 的 populateKindOf 逐条一致（v1.8.0 起
// relation 与 media 共用同一个分派表，不再有 isPopulatedRelation 里的硬判）。
func populateKindOf(fieldType string) string {
	switch fieldType {
	case "relation":
		return "relation"
	case "media":
		return "media"
	}
	return ""
}

// extractAssetIDs 从 entry_values.value 里取 media 的 asset id 序列。
//
// 落库形态（写侧只落这一种）：{"asset_ids":["<uuid>", …]}。
// 读侧兼容带壳的历史 / 手工数据，三种形态与 admin 侧 mediaAssetIDsOf **逐条一致**：
//
//  1. {"asset_ids":["a","b"]}              ← 主路径
//  2. {"value":{"asset_ids":["a","b"]}}    ← 带壳对象
//  3. {"value":"{\"asset_ids\":[\"a\"]}"}  ← 带壳 JSON 字符串
//
// 形态不符（无 asset_ids / 非数组 / 非法 JSON / 元素非字符串 / id 非法 UUID）逐项跳过，
// 不报错、不 panic（脏数据不 500）。
// 返回顺序 = asset_ids 写入顺序；不去重不改序（去重在组装期按 field 做）。
// 无有效 id 时返回 nil（调用方据此不发 SQL、不写该 field 键）。
func extractAssetIDs(v repository.JSONBValue) []uuid.UUID {
	if len(v) == 0 {
		return nil
	}

	raw, ok := v["asset_ids"]
	if !ok {
		// 主路径没有 asset_ids 时再看 {"value": …} 外壳（对象 / JSON 字符串两种形态）
		inner := wrappedValueOf(v)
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

// ExtractAssetIDs 是 extractAssetIDs 的导出入口，供 graphql 包（media 字段解析）复用。
//
// 落库形态的兼容逻辑**只能有一份实现**（同 ExtractRefs 的既有做法）：graphql 侧不得
// 再写第二份 asset_ids 解析，否则两端/两层的形态容错会分叉。
func ExtractAssetIDs(v repository.JSONBValue) []uuid.UUID {
	return extractAssetIDs(v)
}

// populateFieldSet 把 populate 名单转成集合（名字白名单与上限已在 ParsePopulate 校验过）。
func populateFieldSet(populate []string) map[string]struct{} {
	wanted := make(map[string]struct{}, len(populate))
	for _, name := range populate {
		if name == "" {
			continue
		}
		wanted[name] = struct{}{}
	}
	return wanted
}

// populateKindOfValue 该字段值是否属于 populate 点名的字段；返回展开类别（"" = 不展开）。
//
// v1.8.0：原先的 isPopulatedRelation 把 `FieldType != "relation"` 硬判在函数里，
// media 加进来后改成分派表（共享知识第 17 条）：
//   - 先看 populateKindOf（未登记类型返回 ""，**必须跳过**）；
//   - 再看字段名是否在 populate 名单里。
//
// 名字合法但该字段既不是 relation 也不是 media（或该条目没有这个字段值）时返回 ""
// → 调用方不写该键（不改响应，§3.1 / AC1）。
func populateKindOfValue(v repository.EntryValue, wanted map[string]struct{}) string {
	if v.Field.Name == "" {
		return ""
	}
	kind := populateKindOf(v.Field.FieldType)
	if kind == "" {
		return ""
	}
	if _, ok := wanted[v.Field.Name]; !ok {
		return ""
	}
	return kind
}

// collectPopulateIDs 从整页 entries 里收集 populate 点名字段的 ID（去重、保序，双路）。
//
//   - 按 populateKindOfValue 分派：relation 收 ref id、media 收 asset id；
//   - 两条路的 id 各自去重（同一个目标在多条条目里出现时只解析一次 → SQL 条数与目标数无关）；
//   - 非 UUID 的脏数据逐项跳过，不报错（U3）；
//   - populate 为空 / 整页无目标 → 两条路都返回 nil，调用方据此**两路都不发 SQL**。
//
// 返回值顺序 = 首次出现的顺序（摘要数组的顺序另由 applyPopulate 按字段内写入顺序重排）。
func collectPopulateIDs(entries []repository.Entry, populate []string) ([]uuid.UUID, []uuid.UUID) {
	if len(populate) == 0 || len(entries) == 0 {
		return nil, nil
	}
	wanted := populateFieldSet(populate)

	entryIDs := make([]uuid.UUID, 0, 8)
	seenEntry := make(map[uuid.UUID]struct{}, 8)
	assetIDs := make([]uuid.UUID, 0, 8)
	seenAsset := make(map[uuid.UUID]struct{}, 8)

	for i := range entries {
		for _, v := range entries[i].Values {
			switch populateKindOfValue(v, wanted) {
			case "relation":
				for _, ref := range extractRefs(v.Value) {
					id, err := uuid.Parse(ref.ID)
					if err != nil {
						continue // ref 的 id 不是 UUID（脏数据 / 旧数据）→ 跳过
					}
					if _, dup := seenEntry[id]; dup {
						continue
					}
					seenEntry[id] = struct{}{}
					entryIDs = append(entryIDs, id)
				}
			case "media":
				for _, id := range extractAssetIDs(v.Value) {
					if _, dup := seenAsset[id]; dup {
						continue
					}
					seenAsset[id] = struct{}{}
					assetIDs = append(assetIDs, id)
				}
			}
		}
	}

	if len(entryIDs) == 0 {
		entryIDs = nil
	}
	if len(assetIDs) == 0 {
		assetIDs = nil
	}
	return entryIDs, assetIDs
}

// resolveForEntries 收集整页目标 → **每路各一次**批量解析（relation 摘要 / media 资源）。
//
//   - 两路都为空 → (nil, nil, nil)，**两路都不发 SQL**（R2：不传 populate 的 SQL 条数不变）；
//   - 只有其中一路非空 → 只发那一路的 1 条 SQL（另一路 0 SQL）；
//   - 去重后**合并计数** > maxPopulateRefs → ErrPopulateTooManyRefs
//     （main.go 映射 400；合并计数，不放松 DoS 上限，共享知识第 17 条）；
//   - relation 走 ResolveEntryRefs（带 `status='published'`），media 走 ResolveAssets
//     （带 `site_id` + `deleted_time IS NULL`）—— 隔离谓词只在 repository 的各唯一入口拼；
//   - 跨站 / draft / 软删 / 不存在的目标不会出现在返回的 map 里（R7②）。
func (s *EntryService) resolveForEntries(ctx context.Context, siteID uuid.UUID, entries []repository.Entry, populate []string) (map[uuid.UUID]ResolvedRef, map[uuid.UUID]ResolvedAsset, error) {
	entryIDs, assetIDs := collectPopulateIDs(entries, populate)
	total := len(entryIDs) + len(assetIDs)
	if total == 0 {
		return nil, nil, nil
	}
	if total > maxPopulateRefs {
		return nil, nil, fmt.Errorf("%w: max %d, got %d", ErrPopulateTooManyRefs, maxPopulateRefs, total)
	}

	var summaries map[uuid.UUID]ResolvedRef
	if len(entryIDs) > 0 {
		rows, err := s.entryRepo.ResolveEntryRefs(ctx, siteID, entryIDs, true)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve relation refs failed: %w", err)
		}
		summaries = make(map[uuid.UUID]ResolvedRef, len(rows))
		for _, row := range rows {
			summaries[row.ID] = ResolvedRef{
				ID:         row.ID,
				SchemaSlug: row.SchemaSlug,
				Title:      row.Title,
				Slug:       row.Slug,
			}
		}
	}

	var assets map[uuid.UUID]ResolvedAsset
	if len(assetIDs) > 0 {
		rows, err := s.assetRepo.ResolveAssets(ctx, siteID, assetIDs)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve media assets failed: %w", err)
		}
		assets = make(map[uuid.UUID]ResolvedAsset, len(rows))
		for _, row := range rows {
			assets[row.ID] = resolvedAssetOf(row)
		}
	}

	return summaries, assets, nil
}

// buildResolvedRefs 把一组 ref 目标换成摘要数组（解析不到就静默跳过）。
//
// 返回值**恒为非 nil 切片**：无 ref / 全部解析失败都编码成 `[]`，不是 `null`，
// 这是 AC5「响应里不出现裸 refs 数组」的保证。顺序 = refs 写入顺序（共享知识第 7 条）。
func buildResolvedRefs(targets []RefTarget, summaries map[uuid.UUID]ResolvedRef) []ResolvedRef {
	out := make([]ResolvedRef, 0, len(targets))
	for _, ref := range targets {
		id, err := uuid.Parse(ref.ID)
		if err != nil {
			continue
		}
		summary, ok := summaries[id]
		if !ok {
			continue // 跨站 / draft / 软删 / 不存在 → 静默跳过
		}
		out = append(out, summary)
	}
	return out
}

// buildResolvedAssets 把一组 asset id 换成摘要数组（解析不到就静默跳过）。
//
// 与 buildResolvedRefs 同构，规则逐条对齐：
//   - 返回值**恒为非 nil 切片**：无 id / 全部解析失败都编码成 `[]`，不是 `null`
//     （AC5 的 media 等价形态：asset 已被删 → 该字段是 `[]`）；
//   - 顺序 = asset_ids 写入顺序（共享知识第 7 条）；
//   - 同一 field 内重复 id 只保留第一次出现（共享知识第 16/20 条的计数口径）；
//   - 跨站 / 软删 / 不存在的 id 静默跳过。
func buildResolvedAssets(ids []uuid.UUID, assets map[uuid.UUID]ResolvedAsset) []ResolvedAsset {
	out := make([]ResolvedAsset, 0, len(ids))
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue // 同字段内重复 id 只保留第一次
		}
		seen[id] = struct{}{}
		asset, ok := assets[id]
		if !ok {
			continue // 跨站 / 软删 / 不存在 → 静默跳过
		}
		out = append(out, asset)
	}
	return out
}

// applyPopulate 把 populate 点名的字段**就地**改写成摘要数组（relation / media 分派）。
//
// 规则（§3.1 / §7.2）：
//  1. 只动请求里点名的字段；未点名的 relation / media 字段保持原值（AC1 的兼容基础）；
//  2. 点名字段一律变成数组：relation 给 `[ResolvedRef]`、media 给 `[ResolvedAsset]`；
//     无引用 / 全部解析不到 → `[]`（不是 null、不是裸 refs、不是裸 asset_ids）；
//  3. 数组顺序 = 写入顺序（relation 按 refs、media 按 asset_ids），与 SQL 返回顺序无关；
//  4. 解析失败（跨站 / draft / 软删 / 不存在）静默跳过（R7②）；
//  5. 名字合法但该条目没有这个字段值、或该字段类型未登记（populateKindOf 返回 ""）
//     → 不改响应（不写 null）。
//
// items 与 entries 必须按下标一一对应（ListBySlug 的 items[i] 由 entries[i] 扁平化而来）；
// items[i].Fields 是 map，就地改写会让调用方已经拿到的 EntryItem 一并生效。
func applyPopulate(items []EntryItem, entries []repository.Entry, populate []string, summaries map[uuid.UUID]ResolvedRef, assets map[uuid.UUID]ResolvedAsset) {
	if len(populate) == 0 || len(items) == 0 {
		return
	}
	wanted := populateFieldSet(populate)

	for i := range items {
		if i >= len(entries) {
			break
		}
		fields := items[i].Fields
		if fields == nil {
			continue
		}
		for _, v := range entries[i].Values {
			switch populateKindOfValue(v, wanted) {
			case "relation":
				fields[v.Field.Name] = buildResolvedRefs(extractRefs(v.Value), summaries)
			case "media":
				fields[v.Field.Name] = buildResolvedAssets(extractAssetIDs(v.Value), assets)
			}
		}
	}
}
