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

// 本文件是 schema slug 含 '-' 导致 GraphQL schema 构建失败（v1.7.1 Bug 2）的纯函数断言。
//
// 复现：slug = "itest-article" → 旧的 query 字段名是 `itest-article` / `itest-articleBySlug`
// / `itest-articleById`，graphql.NewSchema 直接报
// `Names must match /^[_a-zA-Z][_a-zA-Z0-9]*$/ but "itest-articleBySlug" does not.`
// → **整个站点**的 GraphQL 全部不可用（不只是那一个模型）。
//
// 锁住四件事：
//  1. 合法 slug 的字段名/类型名**不变**（零回归：`itestarticle` 仍是 `itestarticle`）；
//  2. kebab-case slug 转成合法标识符（`itest-article` → `itestArticle` / `ItestArticle`）；
//  3. 两个不同 slug 撞名时被去重（`a-b` 与 `a_b` 都派生 `AB`）；
//  4. 真·schema 组装（列表 + BySlug + ById + 内置 _schemas）能通过 graphql.NewSchema。

// TestIsValidGraphQLName 标识符规则
func TestIsValidGraphQLName(t *testing.T) {
	valid := []string{"article", "_id", "itestArticle", "ItestArticle", "_a1", "A"}
	for _, s := range valid {
		if !isValidGraphQLName(s) {
			t.Errorf("isValidGraphQLName(%q) = false, want true", s)
		}
	}
	invalid := []string{"", "itest-article", "itest-articleBySlug", "1article", "a.b", "a b",
		"__schema", "__typename", "文章"}
	for _, s := range invalid {
		if isValidGraphQLName(s) {
			t.Errorf("isValidGraphQLName(%q) = true, want false", s)
		}
	}
}

// TestToGraphQLFieldName 合法 slug 原样保留，kebab-case 折叠成 camelCase
func TestToGraphQLFieldName(t *testing.T) {
	cases := []struct {
		slug string
		want string
	}{
		// 零回归：已合法的 slug 不动
		{"article", "article"},
		{"itestarticle", "itestarticle"},
		{"my_schema", "my_schema"},
		// 含 '-' → camelCase
		{"itest-article", "itestArticle"},
		{"blog-post", "blogPost"},
		{"a-b-c", "aBC"},
		{"a--b", "aB"},
		// 兜底：以数字开头 / 全非法字符
		{"1-article", "_1Article"},
		{"---", defaultGraphQLFieldName},
		{"", defaultGraphQLFieldName},
	}
	for _, c := range cases {
		got := toGraphQLFieldName(c.slug)
		if got != c.want {
			t.Errorf("toGraphQLFieldName(%q) = %q, want %q", c.slug, got, c.want)
		}
		if !isValidGraphQLName(got) {
			t.Errorf("toGraphQLFieldName(%q) = %q 不是合法 GraphQL 标识符", c.slug, got)
		}
	}
}

// TestToGraphQLTypeName 类型名与既有 toPascalCase 契约一致
func TestToGraphQLTypeName(t *testing.T) {
	cases := []struct {
		field string
		want  string
	}{
		{"article", "Article"},
		{"itestarticle", "Itestarticle"}, // 与修复前 toPascalCase(slug) 一致
		{"itestArticle", "ItestArticle"},
		{"itest-article", "ItestArticle"}, // 修复前 toPascalCase("itest-article")
		{"my_schema", "MySchema"},
		{"itest_article_2", "ItestArticle2"}, // 去重后缀
		{"_1Article", "T1Article"},           // PascalCase 后以数字开头 → 前置 T
		{"", defaultGraphQLTypeName},
	}
	for _, c := range cases {
		got := toGraphQLTypeName(c.field)
		if got != c.want {
			t.Errorf("toGraphQLTypeName(%q) = %q, want %q", c.field, got, c.want)
		}
		if !isValidGraphQLName(got) {
			t.Errorf("toGraphQLTypeName(%q) = %q 不是合法 GraphQL 标识符", c.field, got)
		}
	}
}

// TestAllocateKebabSlug kebab-case slug 得到合法且一致的字段名/类型名
func TestAllocateKebabSlug(t *testing.T) {
	alloc := newGQLNameAllocator()
	names := alloc.Allocate("itest-article")

	if names.FieldName != "itestArticle" {
		t.Errorf("FieldName = %q, want %q", names.FieldName, "itestArticle")
	}
	if names.TypeName != "ItestArticle" {
		t.Errorf("TypeName = %q, want %q", names.TypeName, "ItestArticle")
	}

	fields := names.queryFieldNames()
	want := [3]string{"itestArticle", "itestArticleBySlug", "itestArticleById"}
	if fields != want {
		t.Errorf("queryFieldNames() = %v, want %v", fields, want)
	}
	for _, f := range fields {
		if !isValidGraphQLName(f) {
			t.Errorf("query 字段名 %q 非法", f)
		}
	}
}

// TestAllocateDeduplicatesCollidingSlugs a-b 与 a_b 都会派生类型名 AB → 必须去重
func TestAllocateDeduplicatesCollidingSlugs(t *testing.T) {
	alloc := newGQLNameAllocator()
	first := alloc.Allocate("a-b")
	second := alloc.Allocate("a_b")

	if first.FieldName == second.FieldName {
		t.Errorf("字段名撞名: %q", first.FieldName)
	}
	if first.TypeName == second.TypeName {
		t.Errorf("类型名撞名: %q", first.TypeName)
	}
	if second.FieldName != "a_b" {
		t.Errorf("合法 slug 应原样保留字段名, got %q", second.FieldName)
	}
	// 字段名不动，只有撞上的类型名加后缀（最小改动面）

	if second.TypeName != "AB2" {
		t.Errorf("撞名的类型名应带后缀, got %q want %q", second.TypeName, "AB2")
	}
	// 三个 query 字段名两两不重叠
	seen := map[string]string{}
	for slug, n := range map[string]schemaGraphQLNames{"a-b": first, "a_b": second} {
		for _, f := range n.queryFieldNames() {
			if prev, dup := seen[f]; dup {
				t.Errorf("query 字段名 %q 被 %s 与 %s 同时占用", f, prev, slug)
			}
			seen[f] = slug
		}
	}
}

// TestAllocateReservesBuiltins 内置字段/类型不可占用（_schemas / Query / PageInfo …）
func TestAllocateReservesBuiltins(t *testing.T) {
	alloc := newGQLNameAllocator()

	// 内置 query 字段 _schemas
	if got := alloc.Allocate("_schemas"); got.FieldName == "_schemas" {
		t.Errorf("_schemas 是内置字段，不应被分配出去: %+v", got)
	}
	// 内置类型 PageInfo
	if got := alloc.Allocate("page-info"); strings.HasPrefix(got.TypeName, "PageInfo") &&
		got.TypeName == "PageInfo" {
		t.Errorf("PageInfo 是内置类型，不应被占用: %+v", got)
	}
	// 内置类型 Query：slug "query" 的字段名可以叫 query，但类型名不能叫 Query
	if got := alloc.Allocate("query"); got.TypeName == "Query" {
		t.Errorf("Query 是根类型，不应被动态类型占用: %+v", got)
	}
	// 类型名不得与内置对象类型重名（PageInfo / Asset / RelationRef / ContentSchemaInfo / Site）
	used := map[string]struct{}{}
	for _, name := range []string{"page-info", "asset", "relation-ref", "content-schema-info", "site"} {
		n := alloc.Allocate(name)
		if _, dup := used[n.TypeName]; dup {
			t.Errorf("类型名重复: %q", n.TypeName)
		}
		used[n.TypeName] = struct{}{}
		for _, builtin := range []string{PageInfoType.Name(), AssetType.Name(), RelationRefType.Name(),
			ContentSchemaInfoType.Name(), SiteType.Name(), "Query"} {
			if n.TypeName == builtin {
				t.Errorf("slug %q 的类型名 %q 与内置类型冲突", name, n.TypeName)
			}
		}
	}
}

// TestAllocateReservesDerivedFieldNames <field>BySlug / <field>ById 也会占位
func TestAllocateReservesDerivedFieldNames(t *testing.T) {
	alloc := newGQLNameAllocator()
	article := alloc.Allocate("article")
	conflict := alloc.Allocate("article-by-slug") // 字段名会派生成 articleBySlug（已被占用）

	if conflict.FieldName == "articleBySlug" {
		t.Errorf("articleBySlug 已被 article 的 BySlug 字段占用: %+v", conflict)
	}
	if conflict.FieldName == article.FieldName {
		t.Errorf("字段名不应与 article 相同: %+v", conflict)
	}
	for _, f := range conflict.queryFieldNames() {
		for _, occupied := range article.queryFieldNames() {
			if f == occupied {
				t.Errorf("query 字段名 %q 冲突（%+v vs %+v）", f, article, conflict)
			}
		}
	}
}

// TestAllocateReservesConnectionTypeName Connection 类型名也要唯一
func TestAllocateReservesConnectionTypeName(t *testing.T) {
	alloc := newGQLNameAllocator()
	a := alloc.Allocate("a")            // 类型 A，Connection AConnection
	b := alloc.Allocate("a-connection") // 类型 AConnection → 与 a 的 Connection 撞名
	if b.TypeName == a.connectionTypeName() {
		t.Errorf("类型名 %q 与 Connection 类型名冲突", b.TypeName)
	}
	if b.connectionTypeName() == a.TypeName {
		t.Errorf("Connection 类型名 %q 与已有类型冲突", b.connectionTypeName())
	}
}

// TestBuildSchemaWithKebabSlugSlugs 真·schema 组装：带 '-' 的 slug 也能构建成功
//
// 这是 Bug 2 的端到端断言（不连 DB）：
// 复刻 addContentSchemaQuery 的产物（列表 / BySlug / ById + 内置 _schemas）交给
// graphql.NewSchema —— 修复前此调用会以 `Names must match ...` 失败。
func TestBuildSchemaWithKebabSlugSlugs(t *testing.T) {
	builder := &SchemaBuilder{}
	alloc := newGQLNameAllocator()

	slugs := []string{"itest-article", "blog-post", "itest_article"} // itest_article 与 itest-article 派生同一类型名 ItestArticle → 去重
	queryFields := graphql.Fields{
		"_schemas": &graphql.Field{Type: graphql.NewList(ContentSchemaInfoType)},
	}

	for _, slug := range slugs {
		names := alloc.Allocate(slug)
		fields := []repository.Field{
			{Name: "title", FieldType: "text"},
			{Name: "author", FieldType: "relation"},
		}
		contentType := builder.buildContentTypeNamed(names.TypeName, fields)
		connection := builder.buildConnectionType(contentType.Name(), contentType)
		fieldNames := names.queryFieldNames()

		queryFields[fieldNames[0]] = builder.buildListField(uuid.New(), slug, connection)
		queryFields[fieldNames[1]] = &graphql.Field{Type: contentType}
		queryFields[fieldNames[2]] = &graphql.Field{Type: contentType}
	}

	query := graphql.NewObject(graphql.ObjectConfig{Name: "Query", Fields: queryFields})
	schema, err := graphql.NewSchema(graphql.SchemaConfig{Query: query})
	if err != nil {
		t.Fatalf("含 '-' 的 slug 仍无法构建 schema: %v", err)
	}

	// 每个 slug 都能在 Query 上找到三个字段（说明分配器产出的是实际注册名）
	for _, f := range []string{"itestArticle", "itestArticleBySlug", "itestArticleById",
		"blogPost", "blogPostBySlug", "blogPostById", "itest_article"} {
		if _, ok := schema.QueryType().Fields()[f]; !ok {
			t.Errorf("Query 上缺少字段 %q", f)
		}
	}
}

// TestBuildContentTypeSanitizesIllegalFieldNames 字段名含 '-' 不让整站 schema 崩
func TestBuildContentTypeSanitizesIllegalFieldNames(t *testing.T) {
	builder := &SchemaBuilder{}
	names := newGQLNameAllocator().Allocate("article")
	contentType := builder.buildContentTypeNamed(names.TypeName, []repository.Field{
		{Name: "title", FieldType: "text"},
		{Name: "sub-title", FieldType: "text"}, // 非法标识符
	})

	fields := contentType.Fields()
	if _, ok := fields["title"]; !ok {
		t.Error("合法字段 title 丢失")
	}
	subTitle, ok := fields["subTitle"]
	if !ok {
		t.Fatal("非法字段名 sub-title 未被合法化为 subTitle")
	}
	if subTitle.Resolve == nil {
		t.Error("合法化后的字段需要 Resolve 才能按原始 key 取值")
	}

	// 用原始 key 取值（entryToMap 产出的 map 以字段原名为 key）
	got, err := subTitle.Resolve(graphql.ResolveParams{
		Source: map[string]interface{}{"sub-title": "hello"},
	})
	if err != nil {
		t.Fatalf("Resolve 出错: %v", err)
	}
	if got != "hello" {
		t.Errorf("Resolve 取值 = %v, want %q", got, "hello")
	}

	// 整张 schema 仍能构建（修复前 bad field name 会让 NewSchema 报错）
	query := graphql.NewObject(graphql.ObjectConfig{
		Name:   "Query",
		Fields: graphql.Fields{"article": &graphql.Field{Type: contentType}},
	})
	if _, err := graphql.NewSchema(graphql.SchemaConfig{Query: query}); err != nil {
		t.Fatalf("含非法字段名的 object type 无法入 schema: %v", err)
	}
}

// TestBuildContentTypeSkipsEmptyFieldName 空字段名直接跳过（否则 schema 必崩）
func TestBuildContentTypeSkipsEmptyFieldName(t *testing.T) {
	builder := &SchemaBuilder{}
	contentType := builder.buildContentTypeNamed("Article", []repository.Field{
		{Name: "", FieldType: "text"},
		{Name: "title", FieldType: "text"},
	})
	if _, ok := contentType.Fields()[""]; ok {
		t.Error("空字段名不应被注册")
	}
	if _, ok := contentType.Fields()["title"]; !ok {
		t.Error("合法字段 title 丢失")
	}
}
