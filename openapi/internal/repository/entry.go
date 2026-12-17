// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// EntryRepository 条目数据访问层（只读）
type EntryRepository struct {
	db *gorm.DB
}

// NewEntryRepository 创建 Entry Repository
func NewEntryRepository(db *gorm.DB) *EntryRepository {
	return &EntryRepository{db: db}
}

// Field 字段定义（最小化，供 EntryValue Preload 用）
type Field struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	Name      string    `gorm:"size:200;not null"`  // 字段标识名（即 slug）
	Label     string    `gorm:"size:200;not null"`  // 显示名称
	FieldType string    `gorm:"column:field_type;size:50;not null"`
}

func (Field) TableName() string {
	return "contful_fields"
}

// JSONBValue JSONB 值类型（可序列化任意 JSON）
type JSONBValue map[string]interface{}

func (j *JSONBValue) Scan(value interface{}) error {
	if value == nil {
		*j = nil
		return nil
	}
	switch v := value.(type) {
	case []byte:
		return json.Unmarshal(v, j)
	case string:
		return json.Unmarshal([]byte(v), j)
	}
	return nil
}

func (j JSONBValue) Value() (interface{}, error) {
	if j == nil {
		return "{}", nil
	}
	b, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// EntryValue 字段值
type EntryValue struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey"`
	EntryID   uuid.UUID  `gorm:"type:uuid;not null;index"`
	FieldID   uuid.UUID  `gorm:"type:uuid;not null;index"`
	Value     JSONBValue `gorm:"type:jsonb;not null"`
	Field     Field      `gorm:"foreignKey:FieldID"`
}

func (EntryValue) TableName() string {
	return "contful_entry_values"
}

// Entry 内容条目
type Entry struct {
	ID            uuid.UUID    `gorm:"type:uuid;primaryKey"`
	ContentSchemaID uuid.UUID `gorm:"column:schema_id;type:uuid;not null;index"`
	SiteID        uuid.UUID    `gorm:"type:uuid;not null;index"`
	Locale        string       `gorm:"size:20;not null;default:'zh-CN'"`
	Status        string       `gorm:"type:entry_status;not null;default:'draft'"`
	Version       int          `gorm:"not null;default:1"`
	SortWeight    int          `gorm:"not null;default:0"`
	SeoTitle      *string      `gorm:"column:seo_title;size:255"`
	SeoDescription *string     `gorm:"column:seo_description;type:text"`
	PublishedTime *time.Time   `gorm:"column:published_time;type:timestamptz"`
	CreatedTime   time.Time    `gorm:"column:created_time;autoCreateTime"`
	UpdatedTime   time.Time    `gorm:"column:updated_time;autoUpdateTime"`
	DeletedTime   *time.Time   `gorm:"column:deleted_time;type:timestamptz"`
	Values        []EntryValue `gorm:"foreignKey:EntryID"`
}

func (Entry) TableName() string {
	return "contful_entries"
}

// EntryListFilter 查询条件
type EntryListFilter struct {
	Locale    string // 语言，可选
	SortField string // 排序字段
	SortOrder string // 排序方向 asc/desc
}

// ListPublished 查询指定内容类型的已发布条目（携带字段值）
func (r *EntryRepository) ListPublished(ctx context.Context, siteID, contentTypeID uuid.UUID, filter EntryListFilter, page, pageSize int) ([]Entry, int64, error) {
	var entries []Entry
	var total int64

	query := r.db.WithContext(ctx).Model(&Entry{}).
		Where("site_id = ?", siteID).
		Where("schema_id = ?", contentTypeID).
		Where("status = ?", "published").
		Where("deleted_time IS NULL")

	if filter.Locale != "" {
		query = query.Where("locale = ?", filter.Locale)
	}

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// 排序
	orderClause := "sort_weight DESC, published_time DESC"
	if filter.SortField != "" {
		validFields := map[string]bool{
			"updated_time":   true,
			"created_time":   true,
			"published_time": true,
			"sort_weight":    true,
		}
		if validFields[filter.SortField] {
			order := "DESC"
			if filter.SortOrder == "asc" {
				order = "ASC"
			}
			orderClause = filter.SortField + " " + order
		}
	}

	offset := (page - 1) * pageSize
	err := query.
		Preload("Values", func(db *gorm.DB) *gorm.DB {
			return db.Preload("Field")
		}).
		Order(orderClause).
		Offset(offset).
		Limit(pageSize).
		Find(&entries).Error
	if err != nil {
		return nil, 0, err
	}

	return entries, total, nil
}

// GetPublishedByID 获取单个已发布条目（携带字段值）
func (r *EntryRepository) GetPublishedByID(ctx context.Context, siteID uuid.UUID, entryID uuid.UUID) (*Entry, error) {
	var entry Entry
	err := r.db.WithContext(ctx).
		Where("id = ?", entryID).
		Where("site_id = ?", siteID).
		Where("status = ?", "published").
		Where("deleted_time IS NULL").
		Preload("Values", func(db *gorm.DB) *gorm.DB {
			return db.Preload("Field")
		}).
		First(&entry).Error
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// List 通用条目列表（GraphQL 用，支持 cursor 分页 + 状态过滤）
func (r *EntryRepository) List(ctx context.Context, siteID, contentTypeID uuid.UUID, filter *GraphQLFilter) ([]Entry, error) {
	var entries []Entry

	query := r.db.WithContext(ctx).Model(&Entry{}).
		Where("site_id = ?", siteID).
		Where("schema_id = ?", contentTypeID).
		Where("deleted_time IS NULL")

	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}

	// cursor 分页（after 是 entry ID）
	if filter.After != "" {
		if afterID, err := uuid.Parse(filter.After); err == nil {
			query = query.Where("id > ?", afterID)
		}
	}

	// 默认按创建时间倒序
	if filter.Order == "" {
		filter.Order = "created_time DESC"
	}

	query = query.Order(filter.Order).
		Preload("Values", func(db *gorm.DB) *gorm.DB {
			return db.Preload("Field")
		}).
		Limit(filter.Limit + 1) // +1 判断是否有下一页

	err := query.Find(&entries).Error
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// FindBySlug 按 slug 值查找条目（从 Values 中读取 slug 字段）
func (r *EntryRepository) FindBySlug(ctx context.Context, siteID, contentTypeID uuid.UUID, slug string) (*Entry, error) {
	// 通过 contful_entry_values 表联查，找到 slug 字段值为 slug 的 entry
	var entryID uuid.UUID
	err := r.db.WithContext(ctx).
		Table("contful_entry_values ev").
		Select("ev.entry_id").
		Joins("JOIN contful_fields f ON f.id = ev.field_id").
		Joins("JOIN contful_entries e ON e.id = ev.entry_id").
		Where("e.site_id = ?", siteID).
		Where("e.schema_id = ?", contentTypeID).
		Where("e.deleted_time IS NULL").
		Where("f.name = ?", "slug").
		Where("(ev.text_value = ? OR ev.value->>'value' = ?)", slug, slug).
		First(&entryID).Error
	if err != nil {
		return nil, err
	}

	var entry Entry
	err = r.db.WithContext(ctx).
		Where("id = ?", entryID).
		Preload("Values", func(db *gorm.DB) *gorm.DB {
			return db.Preload("Field")
		}).
		First(&entry).Error
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// FindByID 按 ID 查找条目（不限状态）
func (r *EntryRepository) FindByID(ctx context.Context, entryID uuid.UUID) (*Entry, error) {
	var entry Entry
	err := r.db.WithContext(ctx).
		Where("id = ?", entryID).
		Where("deleted_time IS NULL").
		Preload("Values", func(db *gorm.DB) *gorm.DB {
			return db.Preload("Field")
		}).
		First(&entry).Error
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// ===========================================================================
// relation 引用摘要解析（v1.7.0 populate 读侧展开，1 跳）
// ===========================================================================

// RefSummary 被引用条目的摘要（REST populate 与 GraphQL RelationRef 共用的唯一数据源）。
//
// 字段语义：
//   - SchemaSlug 是被引用条目的**内容模型 slug**（不是 refs 载荷里的 schema UUID，两者同名不同义）；
//   - Title 取被引用条目的 title 字段、name 兜底，都没有时为空串
//     （admin 侧兜底为 "Untitled" 沿用 options 契约，OpenAPI 侧兜底 ""，见 §3.1）；
//   - Slug 取被引用条目的 slug 字段值，缺失为空串。
type RefSummary struct {
	ID         uuid.UUID
	SchemaID   uuid.UUID
	SchemaSlug string
	Title      string
	Slug       string
}

// refSummarySelectSQL 摘要查询的 SELECT 段。
// 表名一律硬编码 contful_ 前缀（openapi/internal/repository/table_prefix_test.go 是守卫）。
const refSummarySelectSQL = `
	SELECT e.id, e.schema_id, cs.slug AS schema_slug,
	       COALESCE(title_ev.text_value, '') AS title,
	       COALESCE(slug_ev.text_value, '')  AS slug
	FROM contful_entries e
	JOIN contful_schemas cs ON cs.id = e.schema_id`

// refTitleJoinSQL 取被引用条目的标题（title 优先、name 兜底）。
// 语义与 admin 侧的 entryOptionTitleJoinSQL 逐条一致（F8）；两个 Go module 无法共享代码，
// 因此靠"同一份语义 + 静态字符串断言"守漂移（§12-U1）。
const refTitleJoinSQL = `
	LEFT JOIN LATERAL (
		SELECT ev.text_value FROM contful_entry_values ev
		JOIN contful_fields f ON f.id = ev.field_id
		WHERE ev.entry_id = e.id AND f.schema_id = e.schema_id
		  AND f.name IN ('title','name') AND f.field_type = 'text'
		  AND ev.text_value IS NOT NULL AND ev.text_value != ''
		ORDER BY CASE f.name WHEN 'title' THEN 1 WHEN 'name' THEN 2 END
		LIMIT 1
	) title_ev ON true`

// refSlugJoinSQL 取被引用条目的 slug 字段值（OpenAPI 独有需求：摘要要带 slug 供 URL 拼装）。
const refSlugJoinSQL = `
	LEFT JOIN LATERAL (
		SELECT ev.text_value FROM contful_entry_values ev
		JOIN contful_fields f ON f.id = ev.field_id
		WHERE ev.entry_id = e.id AND f.schema_id = e.schema_id
		  AND f.name = 'slug' AND f.field_type = 'text'
		  AND ev.text_value IS NOT NULL AND ev.text_value != ''
		LIMIT 1
	) slug_ev ON true`

// refSummaryWhereSQL 隔离谓词：站点隔离 + 软删过滤（AC7）。
// 两个占位符依次是 ids（由 gorm 展开成 IN (?,?,…)）与 siteID。
const refSummaryWhereSQL = `
	WHERE e.id IN ? AND e.site_id = ? AND e.deleted_time IS NULL`

// refPublishedPredicate 可见性谓词（AC8）。代码内常量，不来自用户输入 → 无注入面。
const refPublishedPredicate = ` AND e.status = 'published'`

// buildRefSummarySQL 拼出摘要查询 SQL。
//
// **可见性判定只在这里做**（共享知识第 3 条）：业务代码不得再散落 status 判断，
// 审核流程/草稿可见性等未来变化只需要改这一处。
// 单独抽成函数是为了让单测能对字符串做静态断言（不连 DB）。
func buildRefSummarySQL(requirePublished bool) string {
	visibility := ""
	if requirePublished {
		visibility = refPublishedPredicate
	}
	return refSummarySelectSQL + refTitleJoinSQL + refSlugJoinSQL + refSummaryWhereSQL + visibility
}

// ResolveEntryRefs 批量解析被引用条目的摘要（1 跳）。
//
//   - site_id + deleted_time IS NULL 强制（AC7）；requirePublished 由调用方决定（AC8）；
//   - 不存在的 id 不报错、也不出现在返回里（R7②）；
//   - 只用 1 条 SQL，与 ids 数量无关（AC3 / AC5）；
//   - 返回顺序是 SQL 的返回顺序，**不要**依赖它 —— 摘要数组的顺序由调用方按 refs 写入顺序重排
//     （共享知识第 7 条）。
func (r *EntryRepository) ResolveEntryRefs(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID, requirePublished bool) ([]RefSummary, error) {
	if len(ids) == 0 {
		return nil, nil // 无 id → 不发 SQL
	}

	sql := buildRefSummarySQL(requirePublished)

	var rows []RefSummary
	if err := r.db.WithContext(ctx).Raw(sql, ids, siteID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// GraphQLFilter GraphQL 查询过滤条件
type GraphQLFilter struct {
	Status string // published/draft/""
	Order  string // 排序子句
	After  string // cursor
	Limit  int    // 每页数量
}
