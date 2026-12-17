// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"time"

	"github.com/google/uuid"
)

// ============ API Token DTO ============

// APITokenCreate 创建 API Token 请求
type APITokenCreate struct {
	Name        string     `json:"name" binding:"required,min=1,max=100"`
	Description string     `json:"description" binding:"max=500"`
	ExpiresTime *time.Time `json:"expires_time"`
	// Scopes 权限范围（v1.9）。nil/未传 → 创建为 ["read"]（最小权限默认）；
	// 空数组 → 400；含未知值 → 400（见 model.NormalizeScopes）。
	Scopes []string `json:"scopes"`
}

// APITokenUpdate 更新 API Token 请求
type APITokenUpdate struct {
	Name        *string    `json:"name" binding:"max=100"`
	Description *string    `json:"description" binding:"max=500"`
	ExpiresTime *time.Time `json:"expires_time"`
	Status      *string    `json:"status"`
	// Scopes 权限范围（v1.9）。nil/未传 → 保持原值不动；空数组 → 400；未知值 → 400。
	Scopes *[]string `json:"scopes"`
}

// APITokenResponse API Token 响应
type APITokenResponse struct {
	ID           uuid.UUID   `json:"id"`
	SiteID       uuid.UUID   `json:"site_id"`
	Name         string      `json:"name"`
	Description  string      `json:"description,omitempty"`
	TokenPrefix  string      `json:"token_prefix"`
	ExpiresTime  *time.Time  `json:"expires_time,omitempty"`
	Status       TokenStatus `json:"status"`
	LastUsedTime *time.Time  `json:"last_used_time,omitempty"`
	LastUsedIP   *string     `json:"last_used_ip,omitempty"`
	CreatedBy    *uuid.UUID  `json:"created_by,omitempty"`
	Scopes       []string    `json:"scopes"`
	CreatedTime  time.Time   `json:"created_time"`
	UpdatedTime  time.Time   `json:"updated_time"`
}

// APITokenCreateResponse 创建 Token 响应（包含明文 Token，仅返回一次）
type APITokenCreateResponse struct {
	APITokenResponse
	Token string `json:"token"`
}

// TokenSelfResponse GET /tokens/self 响应（v1.9，arch §8）。
//
// 只回显调用者**自己**这张 Token 的元数据 —— 不含 token 明文 / hash / 加密串，
// 也不含 description 之类的内部备注。消费方：pkg/api.Tokens.Self、MCP 启动自检、
// CLI `contful status`。
type TokenSelfResponse struct {
	ID           uuid.UUID   `json:"id"`
	Name         string      `json:"name"`
	SiteID       uuid.UUID   `json:"site_id"`
	Scopes       []string    `json:"scopes"`
	Status       TokenStatus `json:"status"`
	ExpiresTime  *time.Time  `json:"expires_time"`
	CreatedBy    *uuid.UUID  `json:"created_by"`
	LastUsedTime *time.Time  `json:"last_used_time"`
}

// APITokenListResponse Token 列表响应
type APITokenListResponse struct {
	Items    []APITokenResponse `json:"items"`
	Total    int64              `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
}

// APITokenListFilter Token 列表过滤
type APITokenListFilter struct {
	Status *TokenStatus `json:"status"`
	Name   *string      `json:"name"`
}

// ToResponse 转换为响应 DTO
func (t *APIToken) ToResponse() APITokenResponse {
	return APITokenResponse{
		ID:           t.ID,
		SiteID:       t.SiteID,
		Name:         t.Name,
		Description:  t.Description,
		TokenPrefix:  t.TokenPrefix,
		ExpiresTime:  t.ExpiresTime,
		Status:       t.Status,
		LastUsedTime: t.LastUsedTime,
		LastUsedIP:   t.LastUsedIP,
		CreatedBy:    t.CreatedBy,
		Scopes:       scopesOf(t),
		CreatedTime:  t.CreatedTime,
		UpdatedTime:  t.UpdatedTime,
	}
}

// scopesOf 取响应用的 scope 列表（防御性拷贝，永不为 nil）。
//
// nil（历史行 / 未回填）→ 回落 ["read"]，与 contful_tokens.scopes 的列默认值一致；
// 显式空数组 → 原样返回 []string{}：那是**真实状态**（该 Token 任何 scope 都没有，
// 所有门禁一律拒绝），回落成 ["read"] 会把「无权限」误报成「可读」。
func scopesOf(t *APIToken) []string {
	if t == nil || t.Scopes == nil {
		return []string{ScopeRead}
	}
	out := make([]string, 0, len(t.Scopes))
	out = append(out, t.Scopes...)
	return out
}
