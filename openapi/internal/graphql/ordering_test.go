// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"strings"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
	"github.com/graphql-go/graphql"
)

// 本文件是 GraphQL orderBy 默认值修复（v1.7.1 Bug 1）的纯函数断言（不连 DB）。
//
// 锁住三件事：
//  1. query 参数的 DefaultValue（"createdAt_DESC"）必须能归一化成**真实列**，
//     否则任何不传 orderBy 的列表查询都会 `column "createdat_desc" does not exist`；
//  2. 老客户端传 "created_time DESC" 的用法继续有效（向后兼容）；
//  3. 未识别字段一律不进 SQL（否则此前 orderBy 就是原样拼接 = 注入面）。

// TestNormalizeOrderByDefaultArgIsRealColumn 默认值必须落到 contful_entries 的真实列
func TestNormalizeOrderByDefaultArgIsRealColumn(t *testing.T) {
	got := normalizeOrderBy(defaultOrderByArg) // "createdAt_DESC"
	if got != defaultOrderBySQL {
		t.Fatalf("normalizeOrderBy(%q) = %q, want %q", defaultOrderByArg, got, defaultOrderBySQL)
	}
	if strings.Contains(strings.ToLower(got), "createdat_") {
		t.Errorf("归一化结果仍含 GraphQL 风格字段名: %q", got)
	}
}

// TestNormalizeOrderByGraphQLStyle GraphQL 枚举风格（字段与方向粘在一个 token 里）
func TestNormalizeOrderByGraphQLStyle(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"createdAt_DESC", "created_time DESC"},
		{"createdAt_ASC", "created_time ASC"},
		{"createdat_desc", "created_time DESC"},
		{"updatedAt_DESC", "updated_time DESC"},
		{"updatedat_asc", "updated_time ASC"},
		{"publishedAt_DESC", "published_time DESC"},
		{"publishedTime_ASC", "published_time ASC"},
		{"status_ASC", "status ASC"},
		{"id_DESC", "id DESC"},
		{"_id_DESC", "id DESC"},
		{"version_DESC", "version DESC"},
		{"seoTitle_ASC", "seo_title ASC"},
		{"seoDescription_DESC", "seo_description DESC"},
	}
	for _, c := range cases {
		if got := normalizeOrderBy(c.raw); got != c.want {
			t.Errorf("normalizeOrderBy(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

// TestNormalizeOrderBySQLStyleCompatible 老客户端传 SQL 风格：必须继续有效（兼容性）
func TestNormalizeOrderBySQLStyleCompatible(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"created_time DESC", "created_time DESC"},
		{"created_time ASC", "created_time ASC"},
		{"updated_time DESC", "updated_time DESC"},
		{"published_time DESC", "published_time DESC"},
		{"created_time", "created_time ASC"}, // 不写方向 = ASC
	}
	for _, c := range cases {
		if got := normalizeOrderBy(c.raw); got != c.want {
			t.Errorf("normalizeOrderBy(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

// TestNormalizeOrderByMultipleColumns 逗号分隔多列排序
func TestNormalizeOrderByMultipleColumns(t *testing.T) {
	got := normalizeOrderBy("created_time ASC, updated_time DESC")
	if want := "created_time ASC, updated_time DESC"; got != want {
		t.Errorf("normalizeOrderBy 多列 = %q, want %q", got, want)
	}

	// GraphQL 风格同样支持多列
	got = normalizeOrderBy("createdAt_DESC, updatedAt_ASC")
	if want := "created_time DESC, updated_time ASC"; got != want {
		t.Errorf("normalizeOrderBy 多列(GraphQL 风格) = %q, want %q", got, want)
	}
}

// TestNormalizeOrderByUnknownFallsBackToDefault 未识别的输入 → 回落默认，不报错也不进 SQL
func TestNormalizeOrderByUnknownFallsBackToDefault(t *testing.T) {
	for _, raw := range []string{
		"",
		"   ",
		"bogus",
		"title DESC", // 自定义字段值在 contful_entry_values（行转列），不能直接 ORDER BY
		"created_time SIDEWAYS",
		"nonexistent_column ASC",
		",,,",
	} {
		if got := normalizeOrderBy(raw); got != defaultOrderBySQL {
			t.Errorf("normalizeOrderBy(%q) = %q, want 默认 %q", raw, got, defaultOrderBySQL)
		}
	}
}

// TestNormalizeOrderByIsInjectionSafe 输出只由白名单列名 + ASC/DESC 组成
func TestNormalizeOrderByIsInjectionSafe(t *testing.T) {
	inputs := []string{
		"created_time DESC; DROP TABLE contful_entries",
		"created_time DESC) -- ",
		"1; DELETE FROM contful_entries",
		"(SELECT pg_sleep(10))",
		"created_time' OR '1'='1",
		"createdAt_DESC, (SELECT 1)",
	}
	allowed := map[string]struct{}{
		"id": {}, "status": {}, "version": {},
		"created_time": {}, "updated_time": {}, "published_time": {},
		"seo_title": {}, "seo_description": {},
		"ASC": {}, "DESC": {},
	}
	for _, raw := range inputs {
		got := normalizeOrderBy(raw)
		for _, clause := range strings.Split(got, ", ") {
			tokens := strings.Fields(clause)
			if len(tokens) != 2 {
				t.Errorf("normalizeOrderBy(%q) 产出非法子句 %q", raw, clause)
				continue
			}
			for _, tok := range tokens {
				if _, ok := allowed[tok]; !ok {
					t.Errorf("normalizeOrderBy(%q) 产出非白名单 token %q（子句 %q）", raw, tok, clause)
				}
			}
		}
		if strings.Contains(got, ";") || strings.Contains(got, "--") {
			t.Errorf("normalizeOrderBy(%q) 产出含注入字符: %q", raw, got)
		}
	}
}

// TestListFieldOrderByDefaultIsNormalized 列表字段的 orderBy 默认值必须能被归一化成真实列
//
// 这是 Bug 1 的直接回归点：DefaultValue 是客户端可见的 GraphQL 风格值，
// 一旦它无法用白名单映射成列名，不传 orderBy 的查询就会 SQL 报错。
func TestListFieldOrderByDefaultIsNormalized(t *testing.T) {
	builder := &SchemaBuilder{}
	names := newGQLNameAllocator().Allocate("article")
	contentType := builder.buildContentTypeNamed(names.TypeName, []repository.Field{
		{Name: "title", FieldType: "text"},
	})
	connection := builder.buildConnectionType(contentType.Name(), contentType)

	field := builder.buildListField(uuid.New(), "article", connection)

	arg, ok := field.Args["orderBy"]
	if !ok {
		t.Fatal("列表字段缺少 orderBy 参数")
	}
	raw, ok := arg.DefaultValue.(string)
	if !ok {
		t.Fatalf("orderBy 默认值类型 = %T, want string", arg.DefaultValue)
	}
	if got, want := normalizeOrderBy(raw), defaultOrderBySQL; got != want {
		t.Fatalf("orderBy 默认值 %q 归一化 = %q, want 真实列 %q", raw, got, want)
	}

	// 默认值本身必须是合法 int/String 参数，且类型仍是 String（契约不变）
	if arg.Type.String() != "String" {
		t.Errorf("orderBy 参数类型 = %q, want String（不得改成枚举，避免 breaking）", arg.Type.String())
	}
}

// TestBuildListFieldKeepsOtherArgs 顺带锁住其余参数默认值没被改坏
func TestBuildListFieldKeepsOtherArgs(t *testing.T) {
	builder := &SchemaBuilder{}
	names := newGQLNameAllocator().Allocate("article")
	contentType := builder.buildContentTypeNamed(names.TypeName, nil)
	connection := builder.buildConnectionType(contentType.Name(), contentType)

	field := builder.buildListField(uuid.New(), "article", connection)

	expect := map[string]interface{}{
		"first":  20,
		"status": "published",
		"limit":  20,
	}
	for name, want := range expect {
		arg, ok := field.Args[name]
		if !ok {
			t.Errorf("列表字段缺少参数 %q", name)
			continue
		}
		if arg.DefaultValue != want {
			t.Errorf("参数 %q 默认值 = %v, want %v", name, arg.DefaultValue, want)
		}
	}
	if _, ok := field.Args["after"]; !ok {
		t.Error("列表字段缺少参数 after")
	}
	if field.Type.String() != names.connectionTypeName()+"!" {
		t.Errorf("列表字段类型 = %q, want %q", field.Type.String(), names.connectionTypeName()+"!")
	}
}

// TestListFieldIsValidGraphQLField orderBy 参数所在的字段整体能进 schema
func TestListFieldIsValidGraphQLField(t *testing.T) {
	builder := &SchemaBuilder{}
	names := newGQLNameAllocator().Allocate("itest-article")
	contentType := builder.buildContentTypeNamed(names.TypeName, nil)
	connection := builder.buildConnectionType(contentType.Name(), contentType)

	query := graphql.NewObject(graphql.ObjectConfig{
		Name: "Query",
		Fields: graphql.Fields{
			names.FieldName: builder.buildListField(uuid.New(), "itest-article", connection),
		},
	})
	if _, err := graphql.NewSchema(graphql.SchemaConfig{Query: query}); err != nil {
		t.Fatalf("列表字段无法进入 schema: %v", err)
	}
}
