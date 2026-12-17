// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"time"

	"github.com/google/uuid"
)

// ============ ContentSchema DTO ============

// ContentSchemaCreate 创建内容模型请求
type ContentSchemaCreate struct {
	Name                 string          `json:"name" binding:"required,min=1,max=200"`
	Slug                 string          `json:"slug" binding:"required,min=1,max=100"`
	Description          string          `json:"description"`
	Kind                 ContentSchemaKind `json:"kind" binding:"required,oneof=collection single"`
	VersioningEnabled    bool            `json:"versioning_enabled"`
	DraftAutosaveInterval *int           `json:"draft_autosave_interval"`
	SortOrder            int             `json:"sort_order"`
}

// ContentSchemaUpdate 更新内容模型请求
//
// v1.9.3（方案 B）：`DraftAutosaveInterval` 是 `Optional[int]` —— 它必须能表达
// 「不改 / 清空成 NULL / 改成 n」三态（`0` 是合法值，不是清空；清空只能用 null）。
// 其余字段保持 `*T`：字符串的「清空」用 `""` 就能表达，bool / int 的列在 DB 里
// 是 NOT NULL，没有 null 语义，`if req.X != nil` 够用（逐字段判定见 v1.9.3 交付说明）。
type ContentSchemaUpdate struct {
	Name                  *string            `json:"name" binding:"omitempty,min=1,max=200"`
	Slug                  *string            `json:"slug" binding:"omitempty,min=1,max=100"`
	Description           *string            `json:"description"`
	Kind                  *ContentSchemaKind `json:"kind" binding:"omitempty,oneof=collection single"`
	VersioningEnabled     *bool              `json:"versioning_enabled"`
	DraftAutosaveInterval Optional[int]      `json:"draft_autosave_interval"`
	IsActive              *bool              `json:"is_active"`
	SortOrder             *int               `json:"sort_order"`
}

// ContentSchemaResponse 内容模型响应
type ContentSchemaResponse struct {
	ID                   uuid.UUID             `json:"id"`
	SiteID               uuid.UUID             `json:"site_id"`
	Name                 string                `json:"name"`
	Slug                 string                `json:"slug"`
	Description          string                `json:"description"`
	Kind                 ContentSchemaKind       `json:"kind"`
	VersioningEnabled    bool                  `json:"versioning_enabled"`
	DraftAutosaveInterval *int                 `json:"draft_autosave_interval"`
	IsActive             bool                  `json:"is_active"`
	SortOrder            int                   `json:"sort_order"`
	CreatedBy            *uuid.UUID            `json:"created_by"`
	CreatedTime            time.Time             `json:"created_time"`
	UpdatedTime            time.Time             `json:"updated_time"`
	Fields               []FieldResponse       `json:"fields,omitempty"`
}

// ContentSchemaListResponse 内容模型列表响应
type ContentSchemaListResponse struct {
	Items      []ContentSchemaResponse `json:"items"`
	Total      int64                 `json:"total"`
	Page       int                   `json:"page"`
	PageSize   int                   `json:"page_size"`
}

// ToResponse 转换为响应
func (ct *ContentSchema) ToResponse() ContentSchemaResponse {
	resp := ContentSchemaResponse{
		ID:                   ct.ID,
		SiteID:               ct.SiteID,
		Name:                 ct.Name,
		Slug:                 ct.Slug,
		Description:          ct.Description,
		Kind:                 ct.Kind,
		VersioningEnabled:    ct.VersioningEnabled,
		DraftAutosaveInterval: ct.DraftAutosaveInterval,
		IsActive:             ct.IsActive,
		SortOrder:            ct.SortOrder,
		CreatedBy:            ct.CreatedBy,
		CreatedTime:            ct.CreatedTime,
		UpdatedTime:            ct.UpdatedTime,
	}

	// 转换字段
	if len(ct.Fields) > 0 {
		resp.Fields = make([]FieldResponse, len(ct.Fields))
		for i, f := range ct.Fields {
			resp.Fields[i] = f.ToResponse()
		}
	}

	return resp
}

// ============ Field DTO ============

// FieldCreate 创建字段请求
type FieldCreate struct {
	Name               string   `json:"name" binding:"required,min=1,max=100"`
	Label              string   `json:"label" binding:"required,min=1,max=200"`
	Description        string   `json:"description"`
	FieldType          string   `json:"field_type" binding:"required,oneof=text rich_text number boolean date datetime email url json enum relation media"`
	Config             JSONB    `json:"config"`
	Validation         JSONB    `json:"validation"`
	Display            JSONB    `json:"display"`
	DefaultValue       *JSONB   `json:"default_value"`
	SortOrder          int      `json:"sort_order"`
	ConditionalDisplay *JSONB   `json:"conditional_display"`
}

// FieldUpdate 更新字段请求
//
// v1.9.3（方案 B）：「清空」在 `*JSONB` 上是不可表达的（null 与缺省都解成 nil），
// 所以 5 个 JSONB 字段全部换成 `Optional[JSONB]`：
//
//	config / validation / display   → 清空 = 落空对象 `{}`（三列是 JSONB NOT NULL DEFAULT '{}'）
//	default_value / conditional_display → 清空 = 落 NULL（两列可空）
//
// 其余 `*T` 不动：name / label / description 的「清空」用 `""`、field_type 必须非空、
// sort_order 是 NOT NULL 的 int（`0` 就是 0，没有 null 语义）。
type FieldUpdate struct {
	Name               *string         `json:"name" binding:"omitempty,min=1,max=100"`
	Label              *string         `json:"label" binding:"omitempty,min=1,max=200"`
	Description        *string         `json:"description"`
	FieldType          *string         `json:"field_type" binding:"omitempty,oneof=text rich_text number boolean date datetime email url json enum relation media"`
	Config             Optional[JSONB] `json:"config"`
	Validation         Optional[JSONB] `json:"validation"`
	Display            Optional[JSONB] `json:"display"`
	DefaultValue       Optional[JSONB] `json:"default_value"`
	SortOrder          *int            `json:"sort_order"`
	ConditionalDisplay Optional[JSONB] `json:"conditional_display"`
}

// FieldResponse 字段响应
type FieldResponse struct {
	ID                 uuid.UUID              `json:"id"`
	ContentSchemaID      uuid.UUID              `json:"schema_id"`
	Name               string                 `json:"name"`
	Label              string                 `json:"label"`
	Description        string                 `json:"description"`
	FieldType          string                 `json:"field_type"`
	Config             map[string]interface{} `json:"config"`
	Validation         map[string]interface{} `json:"validation"`
	Display            map[string]interface{} `json:"display"`
	DefaultValue       interface{}            `json:"default_value,omitempty"`
	SortOrder          int                    `json:"sort_order"`
	ConditionalDisplay interface{}            `json:"conditional_display,omitempty"`
	CreatedTime          time.Time              `json:"created_time"`
	UpdatedTime          time.Time              `json:"updated_time"`
}

// ToResponse 转换为响应
func (f *Field) ToResponse() FieldResponse {
	resp := FieldResponse{
		ID:            f.ID,
		ContentSchemaID: f.ContentSchemaID,
		Name:          f.Name,
		Label:         f.Label,
		Description:   f.Description,
		FieldType:     f.FieldType,
		SortOrder:     f.SortOrder,
		CreatedTime:     f.CreatedTime,
		UpdatedTime:     f.UpdatedTime,
	}

	if f.Config != nil {
		resp.Config = f.Config.Map()
	}
	if f.Validation != nil {
		resp.Validation = f.Validation.Map()
	}
	if f.Display != nil {
		resp.Display = f.Display.Map()
	}
	if f.DefaultValue != nil {
		resp.DefaultValue = f.DefaultValue.Interface()
	}
	if f.ConditionalDisplay != nil {
		resp.ConditionalDisplay = f.ConditionalDisplay.Interface()
	}

	return resp
}
