// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// ============ API Token DTO ============

// ErrInvalidExpiresInDays expires_in_days 为负数（→ 400，见 ResolveExpiresTime）。
//
// 负天数没有「合理的第二种解释」：写 -1 的调用方多半想表达「立刻失效」或「已过期」，
// 静默当成永久是完全相反的语义（安全上更糟）—— 宁可 400 让调用方改参数。
var ErrInvalidExpiresInDays = errors.New("invalid expires_in_days: must be >= 0 (0 = never expires)")

// ResolveExpiresTime 把 expires_in_days / expires_time 归一到最终的 expires_time。
//
// v1.9.1 修复 ①：Console 的「30/90/180/365 天 / 永久」下拉一直发的是 expires_in_days，
// 而 admin 此前只认 expires_time —— 该字段被 gin 静默忽略，于是「选 30 天实际签发永久」。
// 有效期的唯一归一点放在 model（创建 / 更新共用），handler 不参与计算。
//
// 参数 current 是「更新前的值」（Create 传 nil，表示原本就是永久）。
//
// 规则（按优先级）：
//
//	expiresInDays < 0        → ErrInvalidExpiresInDays（→ 400）。即使同时给了 expires_time
//	                           也拒绝：入参本身畸形，静默忽略会让调用方以为生效了。
//	expiresTime != nil       → 以它为准（**绝对值优先**：它比「N 天」精确，两者同时给时
//	                           days 只是冗余信息，取 days 会让客户端明写的时刻被取整/漂移）。
//	expiresInDays == nil     → 保持 current 不动（Create 时 current 为 nil → 永久）。
//	*expiresInDays == 0      → nil（永久：显式清除有效期；更新时也用它「切成永久」）。
//	*expiresInDays > 0       → now(UTC) + N 天。
//
// 返回值可能是 nil（永久），由调用方写入 token.ExpiresTime。
func ResolveExpiresTime(now time.Time, current *time.Time, expiresInDays *int, expiresTime *time.Time) (*time.Time, error) {
	if expiresInDays != nil && *expiresInDays < 0 {
		return nil, ErrInvalidExpiresInDays
	}
	if expiresTime != nil {
		return expiresTime, nil
	}
	if expiresInDays == nil {
		return current, nil
	}
	if *expiresInDays == 0 {
		return nil, nil
	}
	// 按「日」加、在 UTC 上算：避免夏令时导致的「+30 天 = 29 天 23 小时」，
	// 也保证测试断言 (expires - now) 恰好等于 N*24h。
	expires := now.UTC().AddDate(0, 0, *expiresInDays)
	return &expires, nil
}

// APITokenCreate 创建 API Token 请求
type APITokenCreate struct {
	Name        string     `json:"name" binding:"required,min=1,max=100"`
	Description string     `json:"description" binding:"max=500"`
	ExpiresTime *time.Time `json:"expires_time"`
	// ExpiresInDays 相对有效期（天，v1.9.1）。nil / 0 → 永久；> 0 → now + N 天；
	// < 0 → 400；与 expires_time 同时给时以 expires_time 为准（见 ResolveExpiresTime）。
	ExpiresInDays *int `json:"expires_in_days"`
	// Scopes 权限范围（v1.9）。nil/未传 → 创建为 ["read"]（最小权限默认）；
	// 空数组 → 400；含未知值 → 400（见 model.NormalizeScopes）。
	Scopes []string `json:"scopes"`
}

// APITokenUpdate 更新 API Token 请求
type APITokenUpdate struct {
	Name        *string    `json:"name" binding:"max=100"`
	Description *string    `json:"description" binding:"max=500"`
	ExpiresTime *time.Time `json:"expires_time"`
	// ExpiresInDays 相对有效期（天，v1.9.1）。
	// nil → 不动有效期；0 → 清空（切成永久）；> 0 → now + N 天重新计算；< 0 → 400。
	ExpiresInDays *int   `json:"expires_in_days"`
	Status        *string `json:"status"`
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
