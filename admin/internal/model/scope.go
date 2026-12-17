// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
)

// 权限范围（v1.9）。本文件是全后端 scope 语义的唯一定义处；
// openapi 侧有一份同名同语义的副本（openapi/internal/model/scope.go），
// 一致性由 scope_parity_test.go 的跨 module 源码校验 + 双端同表用例守住。
//
// 契约要点（ai/release-arch-v1.9.0.md §3）：
//  1. 枚举固定 5 值，不设 admin / super 之类的"万能 scope"；
//  2. 写类 scope（write_draft / publish / delete / schema_write）蕴含 read，
//     规范化与判定两处都做（判定处兜底，防 DB 脏值）；
//  3. PermissionScope 是「admin 权限串 → scope」的**静态白名单**：
//     不在表内的权限串，API Token 永远不可访问（默认拒绝）。
const (
	ScopeRead        = "read"         // 读内容/模型/资源
	ScopeWriteDraft  = "write_draft"  // 建/改条目、上传/改资源、建/改文件夹
	ScopePublish     = "publish"      // 发布/取消发布/批量发布/允许 PUT 跨 published 边界
	ScopeDelete      = "delete"       // 删条目/删资源/删文件夹
	ScopeSchemaWrite = "schema_write" // 改内容模型
)

// ScopeOrder 规范化的固定排序（存储 / 响应 / 判定三处一致）
var ScopeOrder = []string{ScopeRead, ScopeWriteDraft, ScopePublish, ScopeDelete, ScopeSchemaWrite}

// writeScopes 「写类 scope」——含任一个都自动补 read（规范化 + 判定双向生效）
var writeScopes = map[string]bool{
	ScopeWriteDraft:  true,
	ScopePublish:     true,
	ScopeDelete:      true,
	ScopeSchemaWrite: true,
}

// PermissionScope admin 权限串 → scope 白名单（唯一事实源）。
//
// 语义：**不在表内的权限串，Token 永远不可访问**（403 token cannot access <perm>）。
// 这条表是静态的，不随 admin 新增路由自动放开 —— 新增内容域路由若用了表外的
// 权限串，scope_whitelist_test.go 会在 CI 里 fail。
//
// 内容域 10 个权限串 = admin/main.go 全部内容域路由的权限串全集。
var PermissionScope = map[string]string{
	"schema:read":   ScopeRead,
	"entry:read":    ScopeRead,
	"asset:read":    ScopeRead,
	"entry:write":   ScopeWriteDraft,
	"asset:write":   ScopeWriteDraft,
	"entry:publish": ScopePublish,
	"entry:delete":  ScopeDelete,
	"asset:delete":  ScopeDelete,
	"schema:write":  ScopeSchemaWrite,
	"schema:delete": ScopeSchemaWrite,
}

// 拒绝原因（AllowsPermission 的第二个返回值，见 middleware.RequirePermission 的 token 分支）
const (
	DenyReasonCannotAccess = "cannot_access" // 权限串不在白名单内：任何 scope 组合都不放行
	DenyReasonLacksScope   = "lacks_scope"   // 权限串在白名单内，但 Token 缺少所需 scope
)

// UnknownScopeError 未知 scope（→ 400）。Error() 固定文案 "unknown scope: <值>"。
type UnknownScopeError struct {
	Value string
}

// Error 实现 error 接口（文案定稿，见 arch §3.4）
func (e *UnknownScopeError) Error() string {
	return "unknown scope: " + e.Value
}

// ErrEmptyScopes 空 scope 集合（→ 400）。
// 文案定稿：scopes must not be empty (use ["read"] for a read-only token)
var ErrEmptyScopes = errors.New(`scopes must not be empty (use ["read"] for a read-only token)`)

// IsScopeError 判断 err（含被 %w 包装的情况）是否属于「scope 入参非法」类错误。
// 上层 handler 用它把这类错误映射成 400，而不是 500。
func IsScopeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrEmptyScopes) {
		return true
	}
	var unknown *UnknownScopeError
	return errors.As(err, &unknown)
}

// IsValidScope 判断单个值是否为已知 scope（精确匹配，不做 trim / 大小写折叠）
func IsValidScope(value string) bool {
	for _, s := range ScopeOrder {
		if s == value {
			return true
		}
	}
	return false
}

// NormalizeScopes 规范化入参 scope 集合。
//
// 规则（arch §3.2）：
//
//	nil        → (nil, nil)：调用方按「创建取默认只读 / 更新不动」处理
//	[]         → (nil, ErrEmptyScopes)：上层映射 400
//	含未知值   → (nil, *UnknownScopeError)：整请求失败，不静默丢弃
//	含写类     → 自动补 read
//	去重 + 按 ScopeOrder 排序
//
// 不修改入参切片（调用方的切片保持原样）。
func NormalizeScopes(in []string) ([]string, error) {
	if in == nil {
		return nil, nil
	}
	if len(in) == 0 {
		return nil, ErrEmptyScopes
	}

	seen := make(map[string]bool, len(in)+1)
	for _, v := range in {
		if !IsValidScope(v) {
			return nil, &UnknownScopeError{Value: v}
		}
		seen[v] = true
		// 写类 scope 蕴含 read
		if writeScopes[v] {
			seen[ScopeRead] = true
		}
	}

	out := make([]string, 0, len(seen))
	for _, s := range ScopeOrder {
		if seen[s] {
			out = append(out, s)
		}
	}
	// 理论上走不到（in 里每个值都在 ScopeOrder 内），保险起见保持稳定输出
	if len(out) == 0 {
		return nil, ErrEmptyScopes
	}
	return out, nil
}

// ScopeForPermission 查白名单。ok=false → Token 永远不可访问该权限串。
func ScopeForPermission(perm string) (scope string, ok bool) {
	scope, ok = PermissionScope[perm]
	return scope, ok
}

// TokenContext Token 鉴权通过后的上下文（admin 侧）。
// 与 openapi/internal/model.TokenContext 同名同语义，多 CreatedBy（责任人）。
type TokenContext struct {
	TokenID   uuid.UUID
	SiteID    uuid.UUID
	Name      string
	Scopes    []string
	CreatedBy *uuid.UUID // 责任人（token.created_by，可空）
	ExpiresAt *time.Time
}

// TokenContextKey gin 上下文键（与 openapi/internal/model/token.go 同名，便于认知一致）
const TokenContextKey = "api_token"

// Token 鉴权错误哨兵（**必须定义在 model**：middleware 不能 import service，
// 而 service/audit.go 要 import middleware —— 见 arch §7 依赖方向）
var (
	ErrTokenAuthInvalid = errors.New("invalid token")
	ErrTokenAuthExpired = errors.New("token expired")
)

// HasScope 判定（0 SQL，纯内存）。写类 scope 蕴含 read（判定时兜底，防 DB 脏值）。
// 接收者为 nil 时一律 false（未鉴权不可能持有 scope）。
func (tc *TokenContext) HasScope(scope string) bool {
	if tc == nil {
		return false
	}
	if scope == ScopeRead {
		// 含任一写类 scope 即视为可读
		for _, s := range tc.Scopes {
			if s == ScopeRead || writeScopes[s] {
				return true
			}
		}
		return false
	}
	for _, s := range tc.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// AllowsPermission 组合判定：
//
//	scope, ok := ScopeForPermission(perm); !ok → (不可访问, deny 原因 "cannot_access")
//	!tc.HasScope(scope)                        → (不可访问, deny 原因 "lacks_scope", 需说明 scope)
//
// 三个返回值依次为：是否放行、拒绝原因（放行时为空串）、所需 scope（白名单外时为空串）。
func (tc *TokenContext) AllowsPermission(perm string) (ok bool, deniedBy string, needScope string) {
	scope, found := ScopeForPermission(perm)
	if !found {
		return false, DenyReasonCannotAccess, ""
	}
	if !tc.HasScope(scope) {
		return false, DenyReasonLacksScope, scope
	}
	return true, "", ""
}

// SortedScopeKeys 返回 PermissionScope 的全部权限串键（升序）。
// 供静态守卫测试与文档/响应输出使用，避免各处再排序一次。
func SortedScopeKeys() []string {
	keys := make([]string, 0, len(PermissionScope))
	for k := range PermissionScope {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
