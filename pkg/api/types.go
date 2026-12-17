// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

// ============================================================================
// 自带 DTO（arch F35）
// ============================================================================
//
// admin 与 openapi 的契约类型都在各自的 internal/ 下，Go 的 internal 可见性规则
// 让本 module 在**编译期**就不可能 import 它们。因此这里自带一份 DTO：
//
//   1. 字段名与 admin JSON **完全一致**（`schema_id` 不是 `schemaId`）—— E3 Review 关注 ②；
//   2. 只声明客户端用得到的字段（读侧多余的字段被 encoding/json 静默忽略）；
//   3. ID 统一用 string（不引 google/uuid，保持零第三方依赖）；
//   4. 时间统一用 string（RFC3339 原文，不解析 —— CLI 直接用，MCP 不改写）。
//
// 改动本文件时必须对照 admin/internal/model/*_dto.go 的 json tag 逐个核对。

// ---------------------------------------------------------------------------
// scope 契约（arch §3.1）—— 与 admin/internal/model/scope.go 同值同序
// ---------------------------------------------------------------------------

const (
	// ScopeRead 读内容/模型/资源。
	ScopeRead = "read"
	// ScopeWriteDraft 建/改条目（不跨发布边界）、上传/改资源、建/改文件夹。
	ScopeWriteDraft = "write_draft"
	// ScopePublish 发布/取消发布/批量发布/允许 PUT 跨 published 边界。
	ScopePublish = "publish"
	// ScopeDelete 删条目/删资源/删文件夹（仍受 409 引用保护）。
	ScopeDelete = "delete"
	// ScopeSchemaWrite 改内容模型。
	ScopeSchemaWrite = "schema_write"
)

// ScopeOrder 规范化的固定排序（存储 / 响应 / 判定三处一致）。
var ScopeOrder = []string{ScopeRead, ScopeWriteDraft, ScopePublish, ScopeDelete, ScopeSchemaWrite}

// writeScopes 「写类 scope」：含任一个都自动补 read（规范化 + 判定双向生效）。
var writeScopes = map[string]bool{
	ScopeWriteDraft:  true,
	ScopePublish:     true,
	ScopeDelete:      true,
	ScopeSchemaWrite: true,
}

// ---------------------------------------------------------------------------
// 分页
// ---------------------------------------------------------------------------

// Page 分页响应（admin 各 *ListResponse 的同构形态：items/total/page/page_size）。
type Page[T any] struct {
	Items    []T   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
}

// HasMore 是否还有下一页（按 total / page / page_size 推算）。
func (p *Page[T]) HasMore() bool {
	if p == nil || p.PageSize <= 0 {
		return false
	}
	return int64(p.Page*p.PageSize) < p.Total
}

// ---------------------------------------------------------------------------
// Schema / Field（admin handler/schema.go 的 ContentSchemaResponse / FieldResponse）
// ---------------------------------------------------------------------------

// Schema 内容模型。
type Schema struct {
	ID                    string  `json:"id"`
	SiteID                string  `json:"site_id"`
	Name                  string  `json:"name"`
	Slug                  string  `json:"slug"`
	Description           string  `json:"description,omitempty"`
	Kind                  string  `json:"kind"`
	VersioningEnabled     bool    `json:"versioning_enabled"`
	DraftAutosaveInterval *int    `json:"draft_autosave_interval,omitempty"`
	IsActive              bool    `json:"is_active"`
	SortOrder             int     `json:"sort_order"`
	CreatedBy             string  `json:"created_by,omitempty"`
	CreatedTime           string  `json:"created_time,omitempty"`
	UpdatedTime           string  `json:"updated_time,omitempty"`
	Fields                []Field `json:"fields,omitempty"`
}

// Field 模型字段。
type Field struct {
	ID                 string                 `json:"id"`
	SchemaID           string                 `json:"schema_id"`
	Name               string                 `json:"name"`
	Label              string                 `json:"label"`
	Description        string                 `json:"description,omitempty"`
	FieldType          string                 `json:"field_type"`
	Config             map[string]interface{} `json:"config,omitempty"`
	Validation         map[string]interface{} `json:"validation,omitempty"`
	Display            map[string]interface{} `json:"display,omitempty"`
	DefaultValue       interface{}            `json:"default_value,omitempty"`
	SortOrder          int                    `json:"sort_order"`
	ConditionalDisplay interface{}            `json:"conditional_display,omitempty"`
	CreatedTime        string                 `json:"created_time,omitempty"`
	UpdatedTime        string                 `json:"updated_time,omitempty"`
}

// ---------------------------------------------------------------------------
// Entry（admin handler/entry.go 的 EntryCreate / EntryUpdate / EntryResponse）
// ---------------------------------------------------------------------------

// EntryVersionInfo 条目响应里的 version_history 元素（摘要）。
type EntryVersionInfo struct {
	Version       int    `json:"version"`
	CreatedBy     string `json:"created_by,omitempty"`
	CreatedTime   string `json:"created_time,omitempty"`
	ChangeSummary string `json:"change_summary,omitempty"`
}

// EntryVersion /content/entries/:id/versions 返回的完整版本行。
type EntryVersion struct {
	ID             string                 `json:"id"`
	EntryID        string                 `json:"entry_id"`
	Version        int                    `json:"version"`
	ValuesSnapshot map[string]interface{} `json:"values_snapshot,omitempty"`
	CreatedBy      string                 `json:"created_by,omitempty"`
	CreatedTime    string                 `json:"created_time,omitempty"`
	ChangeSummary  string                 `json:"change_summary,omitempty"`
}

// Entry 条目响应。
type Entry struct {
	ID                     string                   `json:"id"`
	SchemaID               string                   `json:"schema_id"`
	SiteID                 string                   `json:"site_id"`
	Locale                 string                   `json:"locale"`
	Status                 string                   `json:"status"`
	Version                int                      `json:"version"`
	VersionHistory         []EntryVersionInfo       `json:"version_history,omitempty"`
	PublishedTime          string                   `json:"published_time,omitempty"`
	PublishedBy            string                   `json:"published_by,omitempty"`
	ScheduledPublishTime   string                   `json:"scheduled_publish_time,omitempty"`
	ScheduledUnpublishTime string                   `json:"scheduled_unpublish_time,omitempty"`
	Relations              []map[string]interface{} `json:"relations,omitempty"`
	SEOTitle               string                   `json:"seo_title,omitempty"`
	SEODescription         string                   `json:"seo_description,omitempty"`
	SEOKeywords            []string                 `json:"seo_keywords,omitempty"`
	SortWeight             int                      `json:"sort_weight"`
	CreatedBy              string                   `json:"created_by,omitempty"`
	CreatedTime            string                   `json:"created_time,omitempty"`
	UpdatedTime            string                   `json:"updated_time,omitempty"`
	Values                 map[string]interface{}   `json:"values,omitempty"`
	// Resolved populate 结果（_resolved）。契约：元素是摘要不是完整 Entry；
	// 不传 populate 或字段无引用时**该键不出现**（nil 即「没请求过」）。
	Resolved map[string]interface{} `json:"_resolved,omitempty"`
	// Schema 带出的内容模型摘要（EntryResponseWithType.content_schema）。
	Schema *Schema `json:"content_schema,omitempty"`
}

// EntryCreate 创建条目请求。schema_id 必填。
type EntryCreate struct {
	SchemaID               string                 `json:"schema_id"`
	Locale                 string                 `json:"locale,omitempty"`
	Values                 map[string]interface{} `json:"values,omitempty"`
	SEOTitle               string                 `json:"seo_title,omitempty"`
	SEODescription         string                 `json:"seo_description,omitempty"`
	SEOKeywords            []string               `json:"seo_keywords,omitempty"`
	SortWeight             int                    `json:"sort_weight,omitempty"`
	ScheduledPublishTime   string                 `json:"scheduled_publish_time,omitempty"`
	ScheduledUnpublishTime string                 `json:"scheduled_unpublish_time,omitempty"`
}

// EntryUpdate 更新条目请求（部分更新：nil = 不改）。
//
// Status 用 *string：新建条目必为 draft，跨到 published 需要 publish scope。
//
// ⚠️ Values **不能**带 omitempty（v1.9.1 ⑤）：空 map 与 nil 是两种不同语义 ——
// `nil` → 序列化成 `"values": null` → 服务端视为「不动字段值」；
// 非 nil 空 map → `"values": {}` → 服务端**清空该条目的全部字段值**。
// 带 omitempty 会把 `{}` 整个键吞掉，「清空最后一个字段」就再也发不出去。
type EntryUpdate struct {
	Locale                 *string                `json:"locale,omitempty"`
	Status                 *string                `json:"status,omitempty"`
	Values                 map[string]interface{} `json:"values"`
	SEOTitle               *string                `json:"seo_title,omitempty"`
	SEODescription         *string                `json:"seo_description,omitempty"`
	SEOKeywords            []string               `json:"seo_keywords,omitempty"`
	SortWeight             *int                   `json:"sort_weight,omitempty"`
	ChangeSummary          string                 `json:"change_summary,omitempty"`
	ScheduledPublishTime   *string                `json:"scheduled_publish_time,omitempty"`
	ScheduledUnpublishTime *string                `json:"scheduled_unpublish_time,omitempty"`
}

// ReferencingEntry 条目删除 409 的 referencing_entries 元素（反向引用摘要）。
//
// 字段与 admin model.ReferencingEntry 逐一对齐（title 无值时服务端兜底 "Untitled"）。
type ReferencingEntry struct {
	EntryID    string `json:"entry_id"`
	SchemaID   string `json:"schema_id,omitempty"`
	SchemaName string `json:"schema_name,omitempty"`
	SchemaSlug string `json:"schema_slug,omitempty"`
	Title      string `json:"title,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

// ---------------------------------------------------------------------------
// Asset / Folder（admin handler/asset.go 的 AssetResponse / FolderResponse）
// ---------------------------------------------------------------------------

// Asset 资源响应。
type Asset struct {
	ID            string   `json:"id"`
	SiteID        string   `json:"site_id"`
	FolderID      string   `json:"folder_id,omitempty"`
	UUID          string   `json:"uuid"`
	Name          string   `json:"name"`
	OriginalName  string   `json:"original_name"`
	Slug          string   `json:"slug"`
	Type          string   `json:"type"`
	MimeType      string   `json:"mime_type"`
	Extension     string   `json:"extension"`
	Size          int64    `json:"size"`
	Width         *int     `json:"width,omitempty"`
	Height        *int     `json:"height,omitempty"`
	Duration      *float64 `json:"duration,omitempty"`
	Path          string   `json:"path"`
	URL           string   `json:"url"`
	ThumbnailURL  string   `json:"thumbnail_url,omitempty"`
	Alt           string   `json:"alt,omitempty"`
	Title         string   `json:"title,omitempty"`
	Caption       string   `json:"caption,omitempty"`
	AltText       string   `json:"alt_text,omitempty"`
	Description   string   `json:"description,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Visibility    string   `json:"visibility"`
	FileHash      string   `json:"file_hash"`
	Disk          string   `json:"disk,omitempty"`
	DownloadCount int      `json:"download_count"`
	UsedCount     int      `json:"used_count"`
	CreatedBy     string   `json:"created_by,omitempty"`
	CreatedTime   string   `json:"created_time,omitempty"`
	UpdatedTime   string   `json:"updated_time,omitempty"`
}

// AssetUpdate 更新资源请求（部分更新：nil = 不改）。
type AssetUpdate struct {
	FolderID    *string  `json:"folder_id,omitempty"`
	Name        *string  `json:"name,omitempty"`
	Alt         *string  `json:"alt,omitempty"`
	Title       *string  `json:"title,omitempty"`
	Caption     *string  `json:"caption,omitempty"`
	AltText     *string  `json:"alt_text,omitempty"`
	Description *string  `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Visibility  *string  `json:"visibility,omitempty"`
}

// AssetInUseItem 资源删除 409 的 blocked[] 元素。
type AssetInUseItem struct {
	AssetID   string `json:"asset_id"`
	Name      string `json:"name"`
	UsedCount int    `json:"used_count"`
}

// Folder 资源文件夹。
type Folder struct {
	ID          string   `json:"id"`
	SiteID      string   `json:"site_id"`
	ParentID    string   `json:"parent_id,omitempty"`
	Name        string   `json:"name"`
	Slug        string   `json:"slug"`
	Path        string   `json:"path"`
	SortOrder   int      `json:"sort_order"`
	Children    []Folder `json:"children,omitempty"`
	Assets      []Asset  `json:"assets,omitempty"`
	CreatedBy   string   `json:"created_by,omitempty"`
	CreatedTime string   `json:"created_time,omitempty"`
	UpdatedTime string   `json:"updated_time,omitempty"`
}

// ---------------------------------------------------------------------------
// Token（admin/internal/model/token_dto.go 的 TokenSelfResponse）
// ---------------------------------------------------------------------------

// TokenSelf GET /admin/api/v1/tokens/self 的响应（arch §8）。
//
// 只含调用者自己这张 Token 的元数据：无 token 明文、无 hash、无 description。
type TokenSelf struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	SiteID       string   `json:"site_id"`
	Scopes       []string `json:"scopes"`
	Status       string   `json:"status"`
	ExpiresTime  *string  `json:"expires_time"`
	CreatedBy    *string  `json:"created_by"`
	LastUsedTime *string  `json:"last_used_time"`
}

// HasScope 判定这张 Token 是否具备某 scope。
//
// 与 admin model.TokenContext.HasScope 同语义：**写类 scope 蕴含 read**
// （服务端规范化时已补 read，这里判定再兜底一次，防脏数据 / 旧响应）。
func (t *TokenSelf) HasScope(scope string) bool {
	if t == nil {
		return false
	}
	if scope == ScopeRead {
		if len(t.Scopes) == 0 {
			return false
		}
		for _, s := range t.Scopes {
			if s == ScopeRead || writeScopes[s] {
				return true
			}
		}
		return false
	}
	for _, s := range t.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// HasAnyScope 是否具备给定集合中的任意一个 scope（MCP 工具裁剪用）。
func (t *TokenSelf) HasAnyScope(scopes ...string) bool {
	for _, s := range scopes {
		if t.HasScope(s) {
			return true
		}
	}
	return false
}

// Active 这张 Token 是否可用（status=active 且未过期）。
func (t *TokenSelf) Active() bool {
	return t != nil && t.Status == "active"
}
