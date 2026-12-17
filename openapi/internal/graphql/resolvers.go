// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/contful/contful/openapi/internal/service"
	"github.com/google/uuid"
)

// Resolver GraphQL 查询解析器
type Resolver struct {
	entryRepo  *repository.EntryRepository
	schemaRepo *repository.ContentSchemaRepository
	fieldRepo  *repository.FieldRepository
}

// NewResolver 创建 Resolver
func NewResolver(
	entryRepo *repository.EntryRepository,
	schemaRepo *repository.ContentSchemaRepository,
	fieldRepo *repository.FieldRepository,
) *Resolver {
	return &Resolver{
		entryRepo:  entryRepo,
		schemaRepo: schemaRepo,
		fieldRepo:  fieldRepo,
	}
}

// contentSchemasResolver 列出所有可用 Content Schema
func (r *Resolver) contentSchemasResolver(ctx context.Context, siteID uuid.UUID) ([]*repository.ContentSchema, error) {
	return r.schemaRepo.ListBySiteID(ctx, siteID)
}

// entryListResolver 分页查询条目列表
//
// orderBy 接受 GraphQL 风格（"createdAt_DESC"，即参数的 DefaultValue）与 SQL 风格
// （"created_time DESC"，老客户端的既有用法），统一由 normalizeOrderBy 收敛到
// contful_entries 的列名白名单后再交给 repository（v1.7.1 修复：
// 此前 DefaultValue 被原样拼进 ORDER BY → `column "createdat_desc" does not exist`）。
func (r *Resolver) entryListResolver(
	c context.Context,
	siteID uuid.UUID,
	schemaSlug string,
	first int,
	after string,
	status string,
	orderBy string,
) ([]map[string]interface{}, error) {
	if first <= 0 || first > 100 {
		first = 20
	}

	// 查找 Content Schema
	cs, err := r.schemaRepo.FindBySlug(c, siteID, schemaSlug)
	if err != nil {
		return nil, fmt.Errorf("content schema '%s' not found", schemaSlug)
	}

	// 获取 Fields
	fields, err := r.fieldRepo.ListByContentSchemaID(c, cs.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load fields: %w", err)
	}

	// 构建查询条件
	var filterStatus string
	switch status {
	case "published":
		filterStatus = "published"
	case "draft":
		filterStatus = "draft"
	default:
		filterStatus = "" // all
	}

	// 查询条目（orderBy 先过白名单，绝不把原始输入拼进 ORDER BY）
	entries, err := r.entryRepo.List(c, siteID, cs.ID, &repository.GraphQLFilter{
		Status: filterStatus,
		Order:  normalizeOrderBy(orderBy),
		Limit:  first,
		After:  after,
	})
	if err != nil {
		return nil, fmt.Errorf("query entries failed: %w", err)
	}

	// 整页一次批量解析被引用条目摘要（无 ref → 0 SQL，不逐字段 N+1）
	refs, err := r.collectRefSummaries(c, siteID, entries, fields)
	if err != nil {
		return nil, err
	}

	// 转换为 GraphQL 结果
	result := make([]map[string]interface{}, 0, len(entries))
	for i := range entries {
		result = append(result, r.entryToMap(&entries[i], fields, refs))
	}
	return result, nil
}

// singleEntryResolver 按 slug 查询单条
func (r *Resolver) singleEntryResolver(c context.Context, siteID uuid.UUID, schemaSlug string, slug string) (map[string]interface{}, error) {
	cs, err := r.schemaRepo.FindBySlug(c, siteID, schemaSlug)
	if err != nil {
		return nil, fmt.Errorf("content schema '%s' not found", schemaSlug)
	}

	fields, err := r.fieldRepo.ListByContentSchemaID(c, cs.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load fields: %w", err)
	}

	entry, err := r.entryRepo.FindBySlug(c, siteID, cs.ID, slug)
	if err != nil {
		return nil, fmt.Errorf("entry not found")
	}

	// 单条与列表走同一套批量摘要解析（入口唯一）
	refs, err := r.collectRefSummaries(c, siteID, []repository.Entry{*entry}, fields)
	if err != nil {
		return nil, err
	}

	return r.entryToMap(entry, fields, refs), nil
}

// singleEntryByIDResolver 按 ID 查询单条
func (r *Resolver) singleEntryByIDResolver(c context.Context, siteID uuid.UUID, schemaSlug string, id string) (map[string]interface{}, error) {
	cs, err := r.schemaRepo.FindBySlug(c, siteID, schemaSlug)
	if err != nil {
		return nil, fmt.Errorf("content schema '%s' not found", schemaSlug)
	}

	fields, err := r.fieldRepo.ListByContentSchemaID(c, cs.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load fields: %w", err)
	}

	entryID, err := uuid.Parse(id)
	if err != nil {
		return nil, fmt.Errorf("invalid entry id")
	}

	entry, err := r.entryRepo.FindByID(c, entryID)
	if err != nil {
		return nil, fmt.Errorf("entry not found")
	}

	// 验证 entry 属于当前 site 和 schema
	if entry.SiteID != siteID || entry.ContentSchemaID != cs.ID {
		return nil, fmt.Errorf("entry not found")
	}

	// 单条与列表走同一套批量摘要解析（入口唯一）
	refs, err := r.collectRefSummaries(c, siteID, []repository.Entry{*entry}, fields)
	if err != nil {
		return nil, err
	}

	return r.entryToMap(entry, fields, refs), nil
}

// collectRefSummaries 收集整页所有 relation 字段的 ref → 一次批量解析（1 SQL，无 ref 时 0 SQL）。
//
//   - 与 REST populate 共用**同一处**可见性判定（repository.ResolveEntryRefs 内拼
//     `status = 'published'`，共享知识第 3 条），不引入第二条 SQL；
//   - ids 去重：整页多条条目指向同一目标只解析一次；
//   - 目标数 > service.MaxPopulateRefs → 直接报错（GraphQL 会把它放进响应的 errors 数组），
//     与 REST 的 400 口径一致，不静默截断（§4.2）；
//   - 注意：GraphQL 没有 ?populate 开关，整页的 relation 字段都会被解析（已知代价，§12-U9）。
func (r *Resolver) collectRefSummaries(ctx context.Context, siteID uuid.UUID, entries []repository.Entry, fields []repository.Field) (map[uuid.UUID]repository.RefSummary, error) {
	// 该 schema 没有任何 relation 字段 → 0 SQL（无 relation 的 schema 查询 SQL 条数不变）
	relationFields := make(map[string]struct{}, 4)
	for i := range fields {
		if fields[i].FieldType == "relation" && fields[i].Name != "" {
			relationFields[fields[i].Name] = struct{}{}
		}
	}
	if len(relationFields) == 0 || len(entries) == 0 {
		return nil, nil
	}

	ids := make([]uuid.UUID, 0, 8)
	seen := make(map[uuid.UUID]struct{}, 8)
	for i := range entries {
		for _, v := range entries[i].Values {
			if _, isRelation := relationFields[v.Field.Name]; !isRelation {
				continue
			}
			for _, ref := range service.ExtractRefs(v.Value) {
				id, err := uuid.Parse(ref.ID)
				if err != nil {
					continue // ref 里的 id 不是 UUID（脏数据 / 旧数据）→ 跳过
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil // 整页没有任何 ref → 不发 SQL
	}
	if len(ids) > service.MaxPopulateRefs {
		return nil, fmt.Errorf("too many refs to resolve: max %d, got %d", service.MaxPopulateRefs, len(ids))
	}

	rows, err := r.entryRepo.ResolveEntryRefs(ctx, siteID, ids, true)
	if err != nil {
		return nil, fmt.Errorf("resolve relations failed: %w", err)
	}

	summaries := make(map[uuid.UUID]repository.RefSummary, len(rows))
	for _, row := range rows {
		summaries[row.ID] = row
	}
	return summaries, nil
}

// entryToMap 将 Entry 转换为 GraphQL 可返回的 map。
//
// refs 是整页批量解析出来的被引用条目摘要（id → 摘要）；relation 字段从它取值，
// 拿不到就 []（可空类型，绝不返回半残对象）。
func (r *Resolver) entryToMap(entry *repository.Entry, fields []repository.Field, refs map[uuid.UUID]repository.RefSummary) map[string]interface{} {
	// 构建 fieldName → EntryValue 映射
	valueMap := make(map[string]*repository.EntryValue)
	for i := range entry.Values {
		valueMap[entry.Values[i].Field.Name] = &entry.Values[i]
	}

	result := map[string]interface{}{
		"_id":             entry.ID.String(),
		"_status":         entry.Status,
		"_createdTime":    entry.CreatedTime,
		"_updatedTime":    entry.UpdatedTime,
		"_publishedTime":  entry.PublishedTime,
		"_seoTitle":       entry.SeoTitle,
		"_seoDescription": entry.SeoDescription,
		"_version":        entry.Version,
	}

	// 从 Values 中提取 slug（如果存在 slug 字段）
	// 落库格式（admin 写入）：纯字符串被包成 {"value": "..."}，对象原样存 JSON；
	// 旧格式为 {"text": "..."}，这里保留兼容分支。
	for _, v := range entry.Values {
		if v.Field.Name == "slug" {
			if s, ok := v.Value["value"].(string); ok {
				result["_slug"] = s
			} else if s, ok := v.Value["text"].(string); ok {
				result["_slug"] = s
			}
			break
		}
	}

	// 解析每个自定义字段
	for _, f := range fields {
		v, ok := valueMap[f.Name]
		if !ok {
			result[f.Name] = nil
			continue
		}
		result[f.Name] = extractFieldValue(v, f.FieldType, refs)
	}

	return result
}

// extractFieldValue 从 EntryValue 中提取字段值
//
// refs 是整页批量解析出来的引用摘要（relation 字段用），其他字段忽略它。
func extractFieldValue(v *repository.EntryValue, fieldType string, refs map[uuid.UUID]repository.RefSummary) interface{} {
	if v == nil || v.Value == nil {
		return nil
	}

	switch fieldType {
	case "text", "textarea", "rich_text", "slug":
		if t, ok := v.Value["text"]; ok {
			return t
		}
	case "number":
		if n, ok := v.Value["number"]; ok {
			switch val := n.(type) {
			case float64:
				if val == float64(int64(val)) {
					return int64(val)
				}
				return val
			default:
				return n
			}
		}
	case "boolean":
		if b, ok := v.Value["boolean"]; ok {
			return b
		}
	case "datetime":
		if t, ok := v.Value["datetime"]; ok {
			if s, ok := t.(string); ok {
				if parsed, err := time.Parse(time.RFC3339, s); err == nil {
					return parsed
				}
				return s
			}
		}
	case "media":
		if id, ok := v.Value["media_id"]; ok {
			return map[string]interface{}{"id": id}
		}
		if url, ok := v.Value["url"]; ok {
			return map[string]interface{}{"url": url}
		}
	case "relation":
		// v1.7.0：relation 从孤零零的 relation_id 键改为读 refs 载荷（整页批量摘要），
		// 返回 [RelationRef]。拿不到摘要（跨站 / draft / 软删 / 不存在）静默跳过。
		out := make([]map[string]interface{}, 0, 2)
		for _, ref := range service.ExtractRefs(v.Value) {
			id, err := uuid.Parse(ref.ID)
			if err != nil {
				continue
			}
			s, ok := refs[id]
			if !ok {
				continue
			}
			out = append(out, map[string]interface{}{
				"id":         s.ID.String(),
				"schemaSlug": s.SchemaSlug, // 值是内容模型 slug（不是 refs 载荷里的 schema UUID）
				"title":      s.Title,
				"slug":       s.Slug,
			})
		}
		return out
	case "color":
		if c, ok := v.Value["color"]; ok {
			return c
		}
	case "json":
		if raw, ok := v.Value["json"]; ok {
			return raw
		}
	default:
		// 返回整个 value map
		return v.Value
	}
	return nil
}

// encodeCursor 创建分页 cursor（base64 编码 entry ID）
func encodeCursor(entryID uuid.UUID) string {
	return base64.StdEncoding.EncodeToString([]byte(entryID.String()))
}

// decodeCursor 解码分页 cursor
func decodeCursor(cursor string) (uuid.UUID, error) {
	data, err := base64.StdEncoding.DecodeString(cursor)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid cursor")
	}
	return uuid.Parse(string(data))
}

// jsonMarshal helper
func jsonMarshal(v interface{}) string {
	b, _ := json.Marshal(v)
	return string(b)
}
