// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"fmt"
	"strings"
)

// 本文件负责 GraphQL 标识符的合法化与唯一化（v1.7.1 修复）。
//
// 背景：content schema 的 slug 允许 kebab-case（admin 侧校验 `^[a-z][a-z0-9-]*$`），
// 但 GraphQL 的**类型名与 query 字段名**必须匹配 /^[_a-zA-Z][_a-zA-Z0-9]*$/（不允许 '-'），
// 且在同一份 schema 内**全局唯一**。直接拿 slug 当字段名/派生类型名会让
// graphql.NewSchema 抛 `Names must match /^[_a-zA-Z][_a-zA-Z0-9]*$/ but "itest-articleBySlug" does not.`
// —— 一个带 '-' 的 slug 会让**整个站点**的 GraphQL schema 构建失败。
//
// 约定：
//   - 已经合法的 slug 原样使用（零回归，如 `itestarticle` / `my_schema`）；
//   - 不合法的 slug 按分隔符折叠成 camelCase（`itest-article` → `itestArticle`）；
//   - 类型名 = 字段名的 PascalCase（与既有 toPascalCase 契约一致：`ItestArticle`）；
//   - 撞名（`a-b` 与 `a_b` 都会派生 `AB`）时由 gqlNameAllocator 追加 `_2` / `_3` 去重。

const (
	// defaultGraphQLFieldName slug 完全无法产出标识符时的兜底 query 字段名
	defaultGraphQLFieldName = "schema"
	// defaultGraphQLTypeName slug 完全无法产出标识符时的兜底类型名
	defaultGraphQLTypeName = "Schema"
)

// isValidGraphQLName 判断 s 是否为合法的 GraphQL 标识符（类型名 / 字段名共用同一规则）。
//
// 规则：^[_a-zA-Z][_a-zA-Z0-9]*$；另排除 `__` 前缀（GraphQL 保留给内省 `__schema` / `__type`）。
func isValidGraphQLName(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "__") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLetter {
				return false
			}
			continue
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

// camelFromSlug 把 slug 折叠成 camelCase：以非字母数字字符（'-'、'_'、'.' …）为分词边界，
// 首字符小写，后续词首大写，其余非法字符直接丢弃（`itest-article` → `itestArticle`）。
func camelFromSlug(slug string) string {
	var b strings.Builder
	b.Grow(len(slug))
	upperNext := false
	for i := 0; i < len(slug); i++ {
		c := slug[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isLetter && !isDigit {
			upperNext = true
			continue
		}
		if isLetter {
			switch {
			case b.Len() == 0: // 首字符：小写
				if c >= 'A' && c <= 'Z' {
					c += 32
				}
			case upperNext:
				if c >= 'a' && c <= 'z' {
					c -= 32
				}
			}
		}
		b.WriteByte(c)
		upperNext = false
	}
	return b.String()
}

// toGraphQLFieldName 把 content schema slug 转为合法的 GraphQL query 字段名。
//
//   - slug 已合法 → 原样返回（向后兼容：`itestarticle` 仍是 `itestarticle`）；
//   - slug 含 '-' 等非法字符 → camelCase（`itest-article` → `itestArticle`）；
//   - 结果以数字开头（admin 校验不允许，但历史/企业版数据可能有）→ 前置 '_'。
func toGraphQLFieldName(slug string) string {
	if isValidGraphQLName(slug) {
		return slug
	}
	name := camelFromSlug(slug)
	if name == "" {
		return defaultGraphQLFieldName
	}
	if name[0] >= '0' && name[0] <= '9' {
		name = "_" + name
	}
	return name
}

// toGraphQLTypeName 把 query 字段名转为 GraphQL Object Type 名（PascalCase）。
//
// 与既有 toPascalCase 保持一致（`itestArticle` → `ItestArticle`），并保证结果合法：
// 以数字开头时前置 'T'，空串时回落 defaultGraphQLTypeName。
func toGraphQLTypeName(fieldName string) string {
	pascal := toPascalCase(fieldName)
	var b strings.Builder
	b.Grow(len(pascal))
	for i := 0; i < len(pascal); i++ {
		c := pascal[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if isLetter || isDigit || c == '_' {
			b.WriteByte(c)
		}
	}
	out := b.String()
	if out == "" {
		return defaultGraphQLTypeName
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "T" + out
	}
	return out
}

// schemaGraphQLNames 是某个 Content Schema 在 GraphQL 中的合法标识符。
//
// FieldName 用于 query 字段（列表 / BySlug / ById）与 Connection 前缀；
// TypeName 用于 Object Type（Connection 类型 = TypeName + "Connection"）。
// 注意：数据查询仍然用**原始 slug**（DB 的 contful_schemas.slug），两者不可混用。
type schemaGraphQLNames struct {
	FieldName string // 如 itestArticle
	TypeName  string // 如 ItestArticle
}

// queryFieldNames 返回该 Content Schema 的三个 query 字段名（列表 / 按 slug / 按 ID）。
// 注册与撞名检测共用同一处，避免两处规则漂移。
func (n schemaGraphQLNames) queryFieldNames() [3]string {
	return [3]string{n.FieldName, n.FieldName + "BySlug", n.FieldName + "ById"}
}

// connectionTypeName Connection 类型名
func (n schemaGraphQLNames) connectionTypeName() string {
	return n.TypeName + "Connection"
}

// gqlNameAllocator 为一次 Schema 构建分配全局唯一的 query 字段名与类型名。
//
// 去重策略：候选名冲突（字段名 / BySlug / ById / 类型名 / Connection 类型名 任一被占）
// 时追加 `_2`、`_3` …，确定性（调用方按 ListBySiteID 的 created_time ASC 顺序分配）。
type gqlNameAllocator struct {
	usedFields map[string]struct{}
	usedTypes  map[string]struct{}
}

// newGQLNameAllocator 创建分配器，并预置内置字段/类型（动态命名不得占用）。
func newGQLNameAllocator() *gqlNameAllocator {
	a := &gqlNameAllocator{
		usedFields: make(map[string]struct{}, 8),
		usedTypes:  make(map[string]struct{}, 16),
	}
	// 内置 query 字段（BuildQuery 里手工注册）
	a.usedFields["_schemas"] = struct{}{}
	// 内置类型（types.go）+ 根 Query 类型
	for _, name := range []string{
		"Query",
		PageInfoType.Name(),
		ContentSchemaInfoType.Name(),
		AssetType.Name(),
		RelationRefType.Name(),
		SiteType.Name(),
	} {
		a.usedTypes[name] = struct{}{}
	}
	return a
}

// Allocate 为 slug 分配唯一且合法的 GraphQL 标识符（类型名 + query 字段前缀）。
//
// 字段名与类型名在各自的命名空间里独立去重：`a_b` 的字段名仍是 `a_b`（合法且空闲），
// 只有与 `a-b` 撞上的类型名才被改成 `AB2` —— 尽量少改，避免无谓的字段改名。
func (a *gqlNameAllocator) Allocate(slug string) schemaGraphQLNames {
	field := a.allocateFieldName(toGraphQLFieldName(slug))
	return schemaGraphQLNames{
		FieldName: field,
		TypeName:  a.allocateTypeName(toGraphQLTypeName(field)),
	}
}

// allocateFieldName 分配 query 字段前缀，连同派生字段（BySlug / ById）一起占位。
func (a *gqlNameAllocator) allocateFieldName(base string) string {
	for n := 1; ; n++ {
		field := base
		if n > 1 {
			field = fmt.Sprintf("%s_%d", base, n)
		}
		if !isValidGraphQLName(field) {
			continue // 兜底：理论上 base 已合法、加后缀仍合法，这里只是防御
		}
		derived := [3]string{field, field + "BySlug", field + "ById"}
		conflict := false
		for _, f := range derived {
			if _, used := a.usedFields[f]; used {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		for _, f := range derived {
			a.usedFields[f] = struct{}{}
		}
		return field
	}
}

// allocateTypeName 分配 Object Type 名，连同 Connection 类型名一起占位。
func (a *gqlNameAllocator) allocateTypeName(base string) string {
	for n := 1; ; n++ {
		typeName := base
		if n > 1 {
			typeName = fmt.Sprintf("%s%d", base, n)
		}
		if !isValidGraphQLName(typeName) {
			continue // 兜底：同上
		}
		if _, used := a.usedTypes[typeName]; used {
			continue
		}
		if _, used := a.usedTypes[typeName+"Connection"]; used {
			continue
		}
		a.usedTypes[typeName] = struct{}{}
		a.usedTypes[typeName+"Connection"] = struct{}{}
		return typeName
	}
}
