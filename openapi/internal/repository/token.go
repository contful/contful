// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// StringArray PostgreSQL JSONB []string 类型（openapi 侧自带实现）。
//
// 为什么不用 gorm.io/datatypes：openapi 没有这个依赖，v1.9 不新增第三方依赖；
// 该实现与 admin/internal/model/token.go 里的 StringArray 同构，
// 保证同一列在两端读写行为一致。
type StringArray []string

// Scan 实现 sql.Scanner
func (s *StringArray) Scan(value interface{}) error {
	if value == nil {
		*s = nil
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		// 某些驱动（或 jsonb 的 text 形式）会返回 string
		if str, okStr := value.(string); okStr {
			bytes = []byte(str)
		} else {
			return errors.New("type assertion to []byte failed")
		}
	}
	return json.Unmarshal(bytes, s)
}

// Value 实现 driver.Valuer
func (s StringArray) Value() (driver.Value, error) {
	if s == nil {
		return "[]", nil
	}
	return json.Marshal(s)
}

// APITokenRepository Token 数据访问层
type APITokenRepository struct {
	db *gorm.DB
}

func NewAPITokenRepository(db *gorm.DB) *APITokenRepository {
	return &APITokenRepository{db: db}
}

func (r *APITokenRepository) FindByHash(ctx context.Context, tokenHash string) (*APIToken, error) {
	var token APIToken
	err := r.db.WithContext(ctx).
		Where("token_hash = ?", tokenHash).
		Where("status = ?", TokenStatusActive).
		Where("deleted_time IS NULL").
		First(&token).Error
	if err != nil {
		return nil, err
	}
	return &token, nil
}

func (r *APITokenRepository) UpdateLastUsedTime(ctx context.Context, tokenID uuid.UUID) error {
	now := time.Now()
	return r.db.WithContext(ctx).
		Model(&APIToken{}).
		Where("id = ?", tokenID).
		Update("last_used_time", &now).Error
}

const TokenStatusActive = "active"

// APIToken 对应 DB contful_tokens 表
type APIToken struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	SiteID       uuid.UUID  `gorm:"type:uuid;not null;index"`
	Name         string     `gorm:"size:200;not null"`
	Description  string     `gorm:"type:text"`
	TokenPrefix  string     `gorm:"size:20;not null;index"`
	TokenHash    string     `gorm:"size:64;not null;uniqueIndex"`
	ExpiresTime  *time.Time `gorm:"column:expires_time;type:timestamptz"`
	Status       string     `gorm:"type:token_status;not null;default:'active'"`
	LastUsedTime *time.Time `gorm:"column:last_used_time;type:timestamptz"`
	CreatedTime  time.Time  `gorm:"column:created_time;autoCreateTime"`
	UpdatedTime  time.Time  `gorm:"column:updated_time;autoUpdateTime"`
	DeletedTime  *time.Time `gorm:"column:deleted_time;type:timestamptz"`
	// Scopes 权限范围（v1.9）。DB 默认 '["read"]'，存量行由列默认值即完成回填。
	Scopes StringArray `gorm:"type:jsonb;not null;default:'[\"read\"]'"`
}

func (APIToken) TableName() string {
	return "contful_tokens"
}
