// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/graphql-go/graphql"
)

// 本文件是 GraphQL RelationRef 的类型层静态断言（纯函数，不连 DB / 不跑 resolver）。
//
// 锁住三件事：
//  1. relation 字段的 GraphQL 类型是 [RelationRef]（此前是 String 且值恒为 null —— v1.7.0 的 breaking）；
//  2. RelationRef 的字段名是 id / schemaSlug / title / slug（U3：`schemaSlug` 才是内容模型 slug）；
//  3. 全字段可空（不 NewNonNull）+ 含 relation 字段的 schema 能真的构建起来（类型不自引用，R-6）。

// TestMapFieldTypeRelationIsListOfRelationRef relation → [RelationRef]
func TestMapFieldTypeRelationIsListOfRelationRef(t *testing.T) {
	got := mapFieldType("relation")
	list, ok := got.(*graphql.List)
	if !ok {
		t.Fatalf("mapFieldType(\"relation\") 类型 = %T, want *graphql.List", got)
	}
	if list.OfType != RelationRefType {
		t.Errorf("mapFieldType(\"relation\") 的元素类型 = %v, want RelationRef", list.OfType)
	}
	if name := list.String(); name != "[RelationRef]" {
		t.Errorf("mapFieldType(\"relation\") = %q, want %q", name, "[RelationRef]")
	}
}

// TestRelationRefTypeFieldsAreNullable 字段集固定、全可空（拿不到就 null / []，不让整个查询报错）
func TestRelationRefTypeFieldsAreNullable(t *testing.T) {
	fields := RelationRefType.Fields()
	want := []string{"id", "schemaSlug", "title", "slug"}

	if len(fields) != len(want) {
		t.Errorf("RelationRef 有 %d 个字段, want %d（%v）", len(fields), len(want), want)
	}
	for _, name := range want {
		f, ok := fields[name]
		if !ok {
			t.Errorf("RelationRef 缺少字段 %q", name)
			continue
		}
		if _, isNonNull := f.Type.(*graphql.NonNull); isNonNull {
			t.Errorf("RelationRef.%s 不应是 NonNull（共享知识第 9 条：populate 类字段一律可空）", name)
		}
	}
}

// TestBuildContentTypeWithRelationField 含 relation 字段的 content type 能建出 [RelationRef] 并能入 schema
func TestBuildContentTypeWithRelationField(t *testing.T) {
	builder := &SchemaBuilder{} // 只用到 buildContentType，不需要 repository
	cs := &repository.ContentSchema{Name: "Article", Slug: "article"}
	fields := []repository.Field{
		{Name: "title", FieldType: "text"},
		{Name: "author", FieldType: "relation"},
	}

	contentType := builder.buildContentType(cs, fields)

	authorField, ok := contentType.Fields()["author"]
	if !ok {
		t.Fatal("content type 缺少 author 字段")
	}
	if got := authorField.Type.String(); got != "[RelationRef]" {
		t.Errorf("author 字段类型 = %q, want %q", got, "[RelationRef]")
	}
	// 非 relation 字段仍是标量（不误伤）
	if got := contentType.Fields()["title"].Type.String(); got != "String" {
		t.Errorf("title 字段类型 = %q, want %q", got, "String")
	}

	// 整张 schema 必须能构建（RelationRef 是合法 Output Type、不与动态类型互相引用）
	if _, err := graphql.NewSchema(graphql.SchemaConfig{
		Query: graphql.NewObject(graphql.ObjectConfig{
			Name: "Query",
			Fields: graphql.Fields{
				"article": &graphql.Field{Type: contentType},
			},
		}),
	}); err != nil {
		t.Fatalf("含 relation 字段的 GraphQL schema 构建失败: %v", err)
	}
}
