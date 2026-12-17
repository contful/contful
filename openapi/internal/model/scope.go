// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

// 权限范围（v1.9）—— openapi 侧副本。
//
// 唯一事实源在 admin/internal/model/scope.go；本文件只保留 openapi 真正需要的
// 最小集合（5 个常量 + HasScope 判定），**不引入 PermissionScope 白名单**
// （白名单只对 admin 的内容域权限串有意义，openapi 没有 RBAC 权限串）。
// 一致性由 scope_parity_test.go 的跨 module 源码校验 + scope_test.go 同表用例守住。
const (
	ScopeRead        = "read"         // 读内容/配置/GraphQL Query
	ScopeWriteDraft  = "write_draft"  // 写草稿（openapi 当前只有 stub 写入口）
	ScopePublish     = "publish"      // 发布
	ScopeDelete      = "delete"       // 删除
	ScopeSchemaWrite = "schema_write" // 改内容模型
)

// ScopeOrder 固定排序（与 admin 侧一致，供测试与响应排序使用）
var ScopeOrder = []string{ScopeRead, ScopeWriteDraft, ScopePublish, ScopeDelete, ScopeSchemaWrite}

// writeScopes 「写类 scope」——含任一个都自动具备 read 能力
var writeScopes = map[string]bool{
	ScopeWriteDraft:  true,
	ScopePublish:     true,
	ScopeDelete:      true,
	ScopeSchemaWrite: true,
}

// IsValidScope 判断单个值是否为已知 scope（精确匹配）
func IsValidScope(value string) bool {
	for _, s := range ScopeOrder {
		if s == value {
			return true
		}
	}
	return false
}

// HasScope 判定 Token 是否具备指定 scope（0 SQL，纯内存）。
//
// 与 admin 侧同语义：写类 scope 蕴含 read —— 持有 write_draft/publish/delete/
// schema_write 任一个的 Token 调 HasScope(ScopeRead) 也返回 true（判定时兜底，
// 防 DB 脏值里只写了写类 scope）。tc 为 nil 时一律 false。
func HasScope(tc *TokenContext, scope string) bool {
	if tc == nil {
		return false
	}
	if scope == ScopeRead {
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

// HasScope 方法形式（与 admin 侧 (*TokenContext).HasScope 同签名，便于阅读）
func (tc *TokenContext) HasScope(scope string) bool {
	return HasScope(tc, scope)
}
