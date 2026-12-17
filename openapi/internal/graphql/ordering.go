// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import "strings"

// 本文件负责 GraphQL `orderBy` 参数的归一化（v1.7.1 修复）。
//
// 背景（Bug）：query 参数的 DefaultValue 此前是 GraphQL 风格的 "createdAt_DESC"，
// 而 schema_builder 直接把它塞给 GORM 的 `.Order()` → `ORDER BY createdat_desc`
// → `ERROR: column "createdat_desc" does not exist (SQLSTATE 42703)`。
// 也就是说**任何不传 orderBy 的列表查询都是 500**（v1.6.11 起就存在）。
//
// 修复：把 orderBy 收敛到一份**列名白名单**：
//   - GraphQL 风格 `createdAt_DESC`（默认值，客户端可见）→ `created_time DESC`；
//   - SQL 风格 `created_time DESC`（已有客户端的合法用法）原样通过（向后兼容）；
//   - 支持逗号分隔的多列排序；
//   - 未命中白名单的字段一律丢弃，若一个子句都不剩则回落默认排序（绝不拼进 SQL）。
//
// 顺带收掉一个历史注入面：此前 orderBy 是原样拼进 ORDER BY 的。

const (
	// defaultOrderByArg orderBy 参数的默认值（GraphQL 风格，写入 introspection，
	// 由 normalizeOrderBy 映射为真实列 —— 见 TestDefaultOrderByArgIsRealColumn）。
	defaultOrderByArg = "createdAt_DESC"
	// defaultOrderBySQL 默认排序（真实列），与 repository.EntryRepository.List 的兜底一致。
	defaultOrderBySQL = "created_time DESC"
	// orderDirectionAsc / orderDirectionDesc 允许的排序方向
	orderDirectionAsc  = "ASC"
	orderDirectionDesc = "DESC"
)

// orderByColumnAliases GraphQL 风格排序字段名 → contful_entries 的真实列名（键为小写）。
//
// 同时收录 snake_case 原列名，保证老客户端 `orderBy: "created_time DESC"` 继续有效。
// 只有 contful_entries 上真实存在的列才允许排序：自定义字段值在 contful_entry_values
// 里（行转列），无法直接 ORDER BY，因此不在白名单内。
var orderByColumnAliases = map[string]string{
	// 时间列
	"createdat":      "created_time",
	"createdtime":    "created_time",
	"created_time":   "created_time",
	"created":        "created_time",
	"updatedat":      "updated_time",
	"updatedtime":    "updated_time",
	"updated_time":   "updated_time",
	"updated":        "updated_time",
	"publishedat":    "published_time",
	"publishedtime":  "published_time",
	"published_time": "published_time",
	"published":      "published_time",
	// 其它列
	"id":              "id",
	"_id":             "id",
	"status":          "status",
	"version":         "version",
	"seotitle":        "seo_title",
	"seo_title":       "seo_title",
	"seodescription":  "seo_description",
	"seo_description": "seo_description",
}

// normalizeOrderBy 把客户端传入的 orderBy 归一化成安全的 SQL ORDER BY 子句。
//
// 输入形态（均可混用，逗号分隔多列）：
//
//	"createdAt_DESC"                 → "created_time DESC"（GraphQL 风格，含默认值）
//	"created_time DESC"              → "created_time DESC"（SQL 风格，向后兼容）
//	"updatedat_asc"                  → "updated_time ASC"
//	"created_time ASC, updated_time DESC" → 原样（两列都在白名单内）
//
// 未识别的字段/方向被丢弃；无任何可用子句时回落 defaultOrderBySQL。
// 永不返回空串，且返回值只由白名单列名 + ASC/DESC 组成（无注入面）。
func normalizeOrderBy(raw string) string {
	clauses := make([]string, 0, 2)
	for _, part := range strings.Split(raw, ",") {
		column, direction, ok := parseOrderClause(part)
		if !ok {
			continue
		}
		clauses = append(clauses, column+" "+direction)
	}
	if len(clauses) == 0 {
		return defaultOrderBySQL
	}
	return strings.Join(clauses, ", ")
}

// parseOrderClause 解析单个排序子句（如 "createdAt_DESC"、"created_time DESC"）。
//
// 返回合并后的真实列名与方向；无法识别时 ok=false。
func parseOrderClause(part string) (column, direction string, ok bool) {
	tokens := strings.Fields(part)
	if len(tokens) == 0 {
		return "", "", false
	}

	name := tokens[0]
	if len(tokens) > 1 {
		direction = strings.ToUpper(tokens[1])
	} else if idx := strings.LastIndex(name, "_"); idx > 0 {
		// GraphQL 枚举风格：字段与方向粘在一个 token 里（createdAt_DESC）
		if suffix := strings.ToUpper(name[idx+1:]); suffix == orderDirectionAsc || suffix == orderDirectionDesc {
			direction = suffix
			name = name[:idx]
		}
	}
	if direction == "" {
		direction = orderDirectionAsc
	}
	if direction != orderDirectionAsc && direction != orderDirectionDesc {
		return "", "", false
	}

	column, ok = orderByColumnAliases[strings.ToLower(name)]
	if !ok {
		return "", "", false
	}
	return column, direction, true
}
