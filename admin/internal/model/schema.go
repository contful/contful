// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ContentSchemaKind 内容模型类型
type ContentSchemaKind string

const (
	ContentSchemaKindCollection ContentSchemaKind = "collection" // 集合类型（多条目）
	ContentSchemaKindSingle    ContentSchemaKind = "single"      // 单条类型
)

// ContentSchema 内容模型
type ContentSchema struct {
	ID                   uuid.UUID        `json:"id" gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	SiteID               uuid.UUID        `json:"site_id" gorm:"type:uuid;not null;index"`
	Name                 string           `json:"name" gorm:"size:200;not null"`
	Slug                 string           `json:"slug" gorm:"size:100;not null;index"`
	Description          string           `json:"description" gorm:"type:text"`
	Kind                 ContentSchemaKind  `json:"kind" gorm:"type:schema_kind;not null;default:'collection'"`
	VersioningEnabled    bool             `json:"versioning_enabled" gorm:"default:false"`
	DraftAutosaveInterval *int            `json:"draft_autosave_interval" gorm:"default:null"`
	IsActive             bool             `json:"is_active" gorm:"default:true"`
	SortOrder            int              `json:"sort_order" gorm:"default:0"`
	DataSignature       string           `json:"-" gorm:"type:varchar(256);not null;default:''"` // 防篡改签名（HMAC-SHA256 hex）
	CreatedBy            *uuid.UUID       `json:"created_by" gorm:"type:uuid"`
	CreatedTime            time.Time        `json:"created_time" gorm:"autoCreateTime"`
	UpdatedTime            time.Time        `json:"updated_time" gorm:"autoUpdateTime"`
	DeletedAt              gorm.DeletedAt    `json:"deleted_time" gorm:"column:deleted_time;index"`

	// 关联
	Fields []Field `json:"fields,omitempty" gorm:"foreignKey:schema_id;references:ID"`
}

// TableName 表名
func (ContentSchema) TableName() string {
	return "contful_schemas"
}

// Field 字段定义
type Field struct {
	ID                  uuid.UUID  `json:"id" gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	ContentSchemaID       uuid.UUID  `json:"schema_id" gorm:"column:schema_id;type:uuid;not null;index"`
	Name                string     `json:"name" gorm:"size:100;not null"`
	Label               string     `json:"label" gorm:"size:200;not null"`
	Description         string     `json:"description" gorm:"type:text"`
	FieldType           string     `json:"field_type" gorm:"type:field_type;not null"`
	Config              JSONB      `json:"config" gorm:"type:jsonb;default:'{}'"`
	Validation          JSONB      `json:"validation" gorm:"type:jsonb;default:'{}'"`
	Display             JSONB      `json:"display" gorm:"type:jsonb;default:'{}'"`
	DefaultValue        *JSONB     `json:"default_value" gorm:"type:jsonb"`
	SortOrder           int        `json:"sort_order" gorm:"default:0"`
	ConditionalDisplay  *JSONB      `json:"conditional_display" gorm:"type:jsonb"`
	CreatedTime           time.Time  `json:"created_time" gorm:"autoCreateTime"`
	UpdatedTime           time.Time  `json:"updated_time" gorm:"autoUpdateTime"`
	DeletedAt              gorm.DeletedAt `json:"deleted_time" gorm:"column:deleted_time;index"`
}

// TableName 表名
func (Field) TableName() string {
	return "contful_fields"
}

// AllowedFieldTypes 字段类型白名单（**唯一事实源**，v1.8.0 起不含 password）。
//
// 与 model/schema_dto.go 的 `binding:"oneof=…"` 逐条一致（**含顺序**）——
// 由 schema_fieldtype_test.go 的反射断言守住漂移（共享知识第 23 条）。
//
// v1.8.0 移除 password：存量 password 字段**只读可用**（白名单只在 create/update 生效，
// 读路径不拦）；前端 FIELD_TYPES 无该项 → 落 fallback 文本输入。
// DB 枚举 field_type **不动**（PostgreSQL 删枚举值需重建 type，本期零 DDL）。
var AllowedFieldTypes = []string{
	"text",      // 单行文本
	"rich_text", // 富文本
	"number",    // 数字
	"boolean",   // 布尔值
	"date",      // 日期
	"datetime",  // 日期时间
	"email",     // 邮箱
	"url",       // URL（网页链接 / 媒体文件地址 / 图片 URL）
	"json",      // JSON
	"enum",      // 枚举
	"relation",  // 关联
	"media",     // 媒体（v1.8.0 起 P0 单选闭环）
}

// IsAllowedFieldType 判定字段类型是否在白名单内。
//
// create / update 两处的服务层纵深防线（DTO 的 oneof 是主闸门，这里防种子数据 /
// 企业版 / 直调服务层绕过 —— F19）。
func IsAllowedFieldType(fieldType string) bool {
	for _, allowed := range AllowedFieldTypes {
		if allowed == fieldType {
			return true
		}
	}
	return false
}
