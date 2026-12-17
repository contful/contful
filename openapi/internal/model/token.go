// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"github.com/google/uuid"
)

// TokenContext Token 验证通过后存入 Context 的信息
type TokenContext struct {
	TokenID uuid.UUID `json:"token_id"`
	SiteID  uuid.UUID `json:"site_id"`
	Name    string    `json:"name"`
	// Scopes 权限范围（v1.9）：read / write_draft / publish / delete / schema_write。
	// 由 token 校验那一次查询顺带取出（0 新增 SQL），判定全部在内存里做。
	Scopes    []string `json:"scopes"`
	ExpiresAt *int64   `json:"expires_at,omitempty"`
}

// Context keys
const (
	TokenContextKey = "api_token"
)
