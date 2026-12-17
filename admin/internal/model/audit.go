// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"time"

	"github.com/google/uuid"
)

// AuditLevel 审计日志级别
type AuditLevel string

const (
	AuditLevelDebug AuditLevel = "debug"
	AuditLevelInfo  AuditLevel = "info"
	AuditLevelWarn  AuditLevel = "warn"
	AuditLevelError AuditLevel = "error"
)

// AuditType 审计日志类型
type AuditType string

const (
	AuditTypeAuth    AuditType = "auth"
	AuditTypeContent AuditType = "content"
	AuditTypeMedia   AuditType = "media"
	AuditTypeSetting AuditType = "settings"
	AuditTypeUser    AuditType = "user"
	AuditTypeSystem  AuditType = "system"
)

// AuditLog 审计日志
type AuditLog struct {
	ID            uuid.UUID  `json:"id" gorm:"type:uuid;primary_key;default:gen_random_uuid()"`
	SiteID        *uuid.UUID `json:"site_id" gorm:"type:uuid;index"`
	UserID        *uuid.UUID `json:"user_id" gorm:"type:uuid;index"`
	Action        string     `json:"action" gorm:"type:varchar(100);not null"`
	ResourceType  string     `json:"resource_type" gorm:"type:varchar(100)"`
	ResourceID    *uuid.UUID `json:"resource_id" gorm:"type:uuid"`
	Level         AuditLevel `json:"level" gorm:"type:audit_level;not null;default:'info'"`
	Category      AuditType  `json:"category" gorm:"type:audit_type;not null;index"`
	Details       string     `json:"details" gorm:"type:text"`
	IPAddress     string     `json:"ip_address" gorm:"type:inet"`
	UserAgent     string     `json:"user_agent" gorm:"type:text"`
	CreatedTime   time.Time  `json:"created_time" gorm:"type:timestamptz;not null;default:now()"`
	DataSignature string    `json:"data_signature" gorm:"type:varchar(128);not null;default:''"` // HMAC 防篡改签名

	// ── v1.9 操作主体（D6 / arch §4.2）──
	//
	// ActorType 主体类型：user（人）/ token（API Token）；DB 列 VARCHAR(16) NOT NULL DEFAULT 'user'，
	// 历史行由列默认值语义等价为 user，**无需回填**。
	ActorType ActorType `json:"actor_type" gorm:"type:varchar(16);not null;default:'user'"`
	// ActorID 主体 ID：user→contful_system_users.id / token→contful_tokens.id（历史行为 NULL）。
	ActorID *uuid.UUID `json:"actor_id" gorm:"type:uuid"`
}

func (AuditLog) TableName() string {
	return "contful_audit_logs"
}

// EffectiveActorID 主体 ID：新行取 actor_id，历史行（actor_id IS NULL）回落到 user_id。
//
// 等价于读取侧的 COALESCE(actor_id, user_id)（arch §4.2），但**不写成 SQL**：
// 只在 Go 侧取值，既有查询计划与 repository 一行不动。
//
// 两列都为 NULL（Token 无责任人且非历史行）时返回 nil —— 这是合法状态：
// actor_type='token' 的行主体看 actor_id 即可。
func (a *AuditLog) EffectiveActorID() *uuid.UUID {
	if a == nil {
		return nil
	}
	if a.ActorID != nil {
		id := *a.ActorID
		return &id
	}
	if a.UserID != nil {
		id := *a.UserID
		return &id
	}
	return nil
}

// AuditLogFilter 审计日志筛选条件
type AuditLogFilter struct {
	SiteID       *uuid.UUID
	UserID       *uuid.UUID
	Action       string
	ResourceType string
	Category     AuditType
	Level        AuditLevel
	StartTime    time.Time
	EndTime      time.Time
}

// AuditLogListResponse 审计日志列表响应
type AuditLogListResponse struct {
	Items []AuditLog `json:"items"`
	Total int64      `json:"total"`
	Page  int        `json:"page"`
	PageSize int     `json:"page_size"`
}
