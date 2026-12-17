// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"time"

	"github.com/google/uuid"
)

// ============ Entry DTO ============

// EntryCreate 创建条目请求
type EntryCreate struct {
	ContentSchemaID  uuid.UUID              `json:"schema_id" binding:"required"`
	Locale         string                 `json:"locale" binding:"omitempty,max=20"`
	Values         map[string]interface{} `json:"values"`
	SEOTitle       string                 `json:"seo_title" binding:"omitempty,max=255"`
	SEODescription string                 `json:"seo_description" binding:"omitempty,max=5000"`
	SEOKeywords    []string               `json:"seo_keywords" binding:"omitempty,max=50,dive,max=100"`
	SortWeight     int                    `json:"sort_weight"`
	ScheduledPublishTime   *time.Time `json:"scheduled_publish_time"`
	ScheduledUnpublishTime *time.Time `json:"scheduled_unpublish_time"`
}

// EntryUpdate 更新条目请求
type EntryUpdate struct {
	Locale         *string                `json:"locale" binding:"omitempty,max=20"`
	// Status 非法值由 binding 的 oneof 拦在 handler 层（400），
	// 避免任意字符串落到 PG 的 entry_status 枚举上变成 500。
	Status         *EntryStatus           `json:"status" binding:"omitempty,oneof=draft published archived"`
	// Values 字段值的**全量替换**。
	//
	// ⚠️ nil 与空 map 是两种不同语义（v1.9.1 ⑤）：
	//   - JSON 里没有 values 键 → nil → **不动**字段值；
	//   - JSON 里 `"values": {}` → 非 nil 的空 map → **清空**该条目的全部字段值。
	// encoding/json 对 `{}` 会分配一个非 nil 的空 map，所以这一区分天然成立
	// （entry_dto_test.go::TestEntryUpdateValuesNilVsEmpty 钉住它）。
	Values         map[string]interface{} `json:"values"`
	SEOTitle       *string                `json:"seo_title" binding:"omitempty,max=255"`
	SEODescription *string                `json:"seo_description" binding:"omitempty,max=5000"`
	SEOKeywords    []string               `json:"seo_keywords" binding:"omitempty,max=50,dive,max=100"`
	SortWeight     *int                   `json:"sort_weight"`
	ChangeSummary  string                 `json:"change_summary" binding:"omitempty,max=500"`
	ScheduledPublishTime   *time.Time `json:"scheduled_publish_time"`
	ScheduledUnpublishTime *time.Time `json:"scheduled_unpublish_time"`
}

// EntryPublish 发布条目请求
type EntryPublish struct {
	ChangeSummary string `json:"change_summary"` // 发布说明
}

// EntryResponse 条目响应
type EntryResponse struct {
	ID             uuid.UUID                `json:"id"`
	ContentSchemaID  uuid.UUID                `json:"schema_id"`
	SiteID         uuid.UUID                `json:"site_id"`
	Locale         string                   `json:"locale"`
	Status         EntryStatus              `json:"status"`
	Version        int                      `json:"version"`
	VersionHistory []EntryVersionInfo       `json:"version_history,omitempty"`
	PublishedTime  *time.Time               `json:"published_time,omitempty"`
	PublishedBy    *uuid.UUID               `json:"published_by,omitempty"`
	ScheduledPublishTime   *time.Time `json:"scheduled_publish_time,omitempty"`
	ScheduledUnpublishTime *time.Time `json:"scheduled_unpublish_time,omitempty"`
	Relations      []map[string]interface{} `json:"relations,omitempty"`
	SEOTitle       string                   `json:"seo_title,omitempty"`
	SEODescription string                   `json:"seo_description,omitempty"`
	SEOKeywords   []string                 `json:"seo_keywords,omitempty"`
	SortWeight     int                      `json:"sort_weight"`
	CreatedBy      *uuid.UUID               `json:"created_by,omitempty"`
	CreatedTime    time.Time                `json:"created_time"`
	UpdatedTime    time.Time                `json:"updated_time"`
	Values         map[string]interface{}   `json:"values,omitempty"`
	// Resolved populate 结果：map[fieldName][]EntryOptionItem
	// 契约：元素是 options 接口同款的摘要（id/schema_id/schema_name/title/updated_at），
	// **不是**完整 EntryResponse（v1.7.0 起收窄）。omitempty 保证不传 populate 时该键不出现。
	Resolved       map[string]interface{}   `json:"_resolved,omitempty"`
	ContentSchema    *ContentSchemaResponse     `json:"content_schema,omitempty"`
}

// EntryVersionInfo 版本信息
type EntryVersionInfo struct {
	Version       int       `json:"version"`
	CreatedBy     *uuid.UUID `json:"created_by,omitempty"`
	CreatedTime     time.Time `json:"created_time"`
	ChangeSummary string    `json:"change_summary,omitempty"`
}

// EntryListResponse 条目列表响应
type EntryListResponse struct {
	Items      []EntryResponseWithType `json:"items"`
	Total      int64                  `json:"total"`
	Page       int                    `json:"page"`
	PageSize   int                    `json:"page_size"`
}

// EntryListFilter 条目列表过滤条件
type EntryListFilter struct {
	ContentSchemaID *uuid.UUID         `json:"schema_id"`
	Status          *EntryStatus       `json:"status"`
	Locale          *string            `json:"locale"`
	Keyword         *string            `json:"keyword"`          // 搜索标题或内容
	SortField       string             `json:"sort_field"`       // 排序字段
	SortOrder       string             `json:"sort_order"`       // 排序方向: asc, desc
	RelationFilters map[string]string  `json:"-"`                // relation 反向过滤: map[field_name]ref_id
	// WithValues 仅当请求带 ?populate= 时置 true：
	// ListBySite 需要 Values(+Field) 才能展开 relation；不加时保持 v1.6.11 的 SQL 数不变。
	// 内部开关，绝不出现在任何对外契约（json:"-"）。
	WithValues bool `json:"-"`
}

// ToResponse 转换为响应
func (e *Entry) ToResponse() EntryResponse {
	resp := EntryResponse{
		ID:             e.ID,
		ContentSchemaID:  e.ContentSchemaID,
		SiteID:         e.SiteID,
		Locale:         e.Locale,
		Status:         e.Status,
		Version:        e.Version,
		PublishedTime:  e.PublishedTime,
		PublishedBy:    e.PublishedBy,
		ScheduledPublishTime:   e.ScheduledPublishTime,
		ScheduledUnpublishTime: e.ScheduledUnpublishTime,
		SEOTitle:       e.SEOTitle,
		SEODescription: e.SEODescription,
		SEOKeywords:    e.SEOKeywords,
		SortWeight:     e.SortWeight,
		CreatedBy:      e.CreatedBy,
		CreatedTime:      e.CreatedTime,
		UpdatedTime:      e.UpdatedTime,
		Values:         make(map[string]interface{}),
	}

	// 解析 version_history (JSONArray)
	if len(e.VersionHistory) > 0 {
		resp.VersionHistory = make([]EntryVersionInfo, 0, len(e.VersionHistory))
		for _, h := range e.VersionHistory {
			if m, ok := h.(map[string]interface{}); ok {
				vi := EntryVersionInfo{}
				if v, ok := m["version"].(float64); ok {
					vi.Version = int(v)
				}
				if v, ok := m["created_time"].(string); ok {
					vi.CreatedTime, _ = time.Parse(time.RFC3339, v)
				}
				if v, ok := m["change_summary"].(string); ok {
					vi.ChangeSummary = v
				}
				resp.VersionHistory = append(resp.VersionHistory, vi)
			}
		}
	}

	// 解析 relations
	if len(e.Relations) > 0 {
		resp.Relations = make([]map[string]interface{}, len(e.Relations))
		for i, r := range e.Relations {
			resp.Relations[i] = r
		}
	}

	// 解析字段值（从 JSONB {"value": X} 包装中提取原始值）
	if len(e.Values) > 0 {
		for _, v := range e.Values {
			if v.Field != nil {
				resp.Values[v.Field.Name] = unwrapEntryValue(v.Value)
			}
		}
	}

	return resp
}

// ToResponseWithType 转换为带内容类型信息的响应
func (e *Entry) ToResponseWithType() EntryResponseWithType {
	resp := EntryResponseWithType{
		EntryResponse: e.ToResponse(),
	}
	// 填充 ContentSchema 信息
	if e.ContentSchema != nil {
		ct := e.ContentSchema.ToResponse()
		resp.ContentSchema = &ct
	}
	return resp
}

// EntryResponseWithType 带内容类型信息的响应
type EntryResponseWithType struct {
	EntryResponse
	ContentSchema *ContentSchemaResponse `json:"content_schema,omitempty"`
}

// ToResponseWithTypeWithContentSchema 转换为带内容类型的响应（手动传入 ContentSchema）
func (e *Entry) ToResponseWithTypeWithContentSchema(ct *ContentSchema) EntryResponseWithType {
	return EntryResponseWithType{
		EntryResponse: e.ToResponse(),
		ContentSchema:   func() *ContentSchemaResponse { r := ct.ToResponse(); return &r }(),
	}
}

// ============ 批量操作请求 ============

// BatchDeleteRequest 批量删除请求
type BatchDeleteRequest struct {
	IDs []uuid.UUID `json:"ids" binding:"required,min=1"`
}

// BatchPublishRequest 批量发布请求
type BatchPublishRequest struct {
	IDs []uuid.UUID `json:"ids" binding:"required,min=1"`
}

// BatchResponse 批量操作响应
type BatchResponse struct {
	SuccessCount int `json:"success_count"`
	FailedCount  int `json:"failed_count"`
	FailedIDs    []uuid.UUID `json:"failed_ids,omitempty"`
}

// unwrapEntryValue 从 JSONB {"value": X} 包装中提取原始值
// EntryOptionItem options 接口返回的单个条目选项
type EntryOptionItem struct {
	ID         uuid.UUID `json:"id"`
	SchemaID   uuid.UUID `json:"schema_id"`
	SchemaName string    `json:"schema_name"`
	Title      string    `json:"title"`
	UpdatedAt  string    `json:"updated_at"`
}

// EntryOptionsResponse options 接口分页响应
type EntryOptionsResponse struct {
	Items    []EntryOptionItem `json:"items"`
	Total    int64             `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

func unwrapEntryValue(v JSONB) interface{} {
	if v == nil {
		return nil
	}
	// 单键 "value" → 解包
	if inner, ok := v["value"]; ok && len(v) == 1 {
		return inner
	}
	// 其他情况直接返回 map（如 media: {url, alt}）
	return v.Interface()
}
