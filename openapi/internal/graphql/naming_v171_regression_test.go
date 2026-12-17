// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"fmt"
	"strings"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
	"github.com/graphql-go/graphql"
)

// 本文件是 v1.7.1 Bug 2（schema slug 含 '-' 让整个站点 GraphQL schema 构建失败）的
// 执行级回归断言，重点在 naming_test.go 没有覆盖的几件事：
//
//  1. **零回归**：admin 合法 slug（^[a-z][a-z0-9-]*$ 且不含 '-'）的字段名/类型名
//     必须与修复前逐字节一致（字段 = slug，类型 = toPascalCase(slug)）；
//  2. **确定性**：同一批 slug 两次构建必须得到同一套名字（schema 有缓存，名字不能抖）；
//  3. **规模撞名**：一堆互相撞名的 slug 也不能产生重复名/死循环；
//  4. **字段名合法化路径不改行为**：合法字段名仍然用默认 Resolver（Resolve == nil）。

// TestNameDerivationAlwaysProducesValidIdentifiers 前置条件守卫：
// toGraphQLFieldName / toGraphQLTypeName 的输出**必须**合法。
//
// 为什么要单独锁这条：gqlNameAllocator.allocateFieldName / allocateTypeName 里
// `if !isValidGraphQLName(x) { continue }` 的"兜底"是**死循环**（候选名只会越来越长，
// 非法字符不会消失）而不是优雅降级。当前两个推导函数保证输出合法，所以那段代码不可达；
// 一旦有人改坏了推导逻辑，症状会是"整站 GraphQL 构建卡死"而不是报错。
// 这条断言就是那个不变量的哨兵。
func TestNameDerivationAlwaysProducesValidIdentifiers(t *testing.T) {
	corpus := []string{
		"", "-", "--", "---", "_", "__", "__schema", "__typename",
		"itest-article", "Itest-Article", "123", "1-article", "0", "-1",
		"a.b", "a b", "a\tb", "a+b", "a/b", "a:b", "a@b", "a~b", "a=b",
		"文章", "文章-slug", "a文章b", "日本語",
		"a--b", "a__b", "a_-_b", "-a-", "_a_", "a-", "-a",
		"A", "a", strings.Repeat("a-b", 50), strings.Repeat("-", 100),
	}
	for _, in := range corpus {
		field := toGraphQLFieldName(in)
		if !isValidGraphQLName(field) {
			t.Errorf("toGraphQLFieldName(%q) = %q 不是合法标识符（会让 allocator 死循环）", in, field)
		}
		typeName := toGraphQLTypeName(field)
		if !isValidGraphQLName(typeName) {
			t.Errorf("toGraphQLTypeName(%q) = %q 不是合法标识符（会让 allocator 死循环）", field, typeName)
		}
	}
}

// TestAllocateKeepsLegacyNamesForLegalSlugs 零回归：不含 '-' 的合法 slug，命名与修复前一致。
//
// 修复前：queryFields[cs.Slug] + buildContentType 里 Name: toPascalCase(cs.Slug)。
// 这里逐个比对，任何"顺手改名"都会红。
//
// 语料**不含**与内置类型撞名的 slug（site / asset / page-info …）—— 那一类见
// TestAllocateAvoidsBuiltinTypeCollisions（它们的类型名会被去重，属预期行为）。
func TestAllocateKeepsLegacyNamesForLegalSlugs(t *testing.T) {
	slugs := []string{"article", "itestarticle", "blog", "page", "product", "post", "a"}

	for _, slug := range slugs {
		alloc := newGQLNameAllocator()
		names := alloc.Allocate(slug)

		if names.FieldName != slug {
			t.Errorf("slug %q 的字段名 = %q, want 原样 %q（零回归）", slug, names.FieldName, slug)
		}
		if want := toPascalCase(slug); names.TypeName != want {
			t.Errorf("slug %q 的类型名 = %q, want 修复前口径 %q", slug, names.TypeName, want)
		}
		fields := names.queryFieldNames()
		wantFields := [3]string{slug, slug + "BySlug", slug + "ById"}
		if fields != wantFields {
			t.Errorf("slug %q 的 query 字段名 = %v, want %v", slug, fields, wantFields)
		}
	}
}

// TestAllocateIsDeterministic 同一批 slug、同一顺序 → 两次分配结果完全相同
//
// Schema 按 siteID 缓存；名字一旦抖动，客户端上一秒能查的字段下一秒就没了。
func TestAllocateIsDeterministic(t *testing.T) {
	slugs := []string{"a-b", "a_b", "itest-article", "itest_article", "page-info", "query"}

	run := func() []schemaGraphQLNames {
		alloc := newGQLNameAllocator()
		out := make([]schemaGraphQLNames, 0, len(slugs))
		for _, s := range slugs {
			out = append(out, alloc.Allocate(s))
		}
		return out
	}

	first, second := run(), run()
	for i := range first {
		if first[i] != second[i] {
			t.Errorf("第 %d 个 slug (%q) 两次分配不一致: %+v vs %+v", i, slugs[i], first[i], second[i])
		}
	}
}

// TestAllocateAvoidsBuiltinTypeCollisions 与内置类型撞名的 slug：类型名必须被去重，
// 否则 graphql.NewSchema 会报 `Schema must contain unique named types but contains multiple types named X`。
//
// ⚠️ 已知副作用（记录，非阻塞）：slug = "site" 的站点，类型名会从 v1.7.0 的 `Site` 变成 `Site2`。
// 原因：分配器预置了 SiteType 的名字，而 SiteType 目前**并未被任何 schema 引用**
// （types.go 定义，BuildQuery 里没挂），因此这里其实是"保守多留了一个名字"。
// 影响面仅为 introspection / inline fragment（字段名 `site` 不变，查询语义不变）。
func TestAllocateAvoidsBuiltinTypeCollisions(t *testing.T) {
	builtins := []string{
		"Query",
		PageInfoType.Name(),
		ContentSchemaInfoType.Name(),
		AssetType.Name(),
		RelationRefType.Name(),
		SiteType.Name(),
	}

	for _, slug := range []string{"site", "asset", "page-info", "relation-ref", "content-schema-info", "query"} {
		alloc := newGQLNameAllocator()
		names := alloc.Allocate(slug)

		for _, b := range builtins {
			if names.TypeName == b {
				t.Errorf("slug %q 的类型名 %q 与内置类型撞名（NewSchema 会直接失败）", slug, names.TypeName)
			}
		}
		if names.TypeName+"Connection" == "Query" {
			t.Errorf("slug %q 的 Connection 类型名非法", slug)
		}
		if !isValidGraphQLName(names.FieldName) || !isValidGraphQLName(names.TypeName) {
			t.Errorf("slug %q 分配出非法标识符: %+v", slug, names)
		}
	}

	// 具体到 "site"：字段名保持不变（查询不受影响），只有类型名带后缀
	if got := newGQLNameAllocator().Allocate("site"); got.FieldName != "site" {
		t.Errorf("slug \"site\" 的字段名 = %q, want 原样 site", got.FieldName)
	}
}

// TestAllocateStressCollidingSlugs 一批互相撞名的 slug（都折叠成 aB / AB）：
// 名字必须全部唯一、全部合法，且分配过程会终止（不死循环）。
func TestAllocateStressCollidingSlugs(t *testing.T) {
	// 这些 slug 经 camelFromSlug 后全部 → "aB"（类型名全部 → "AB"）
	slugs := []string{
		"a-b", "a--b", "a-b-", "a--b--", "a.b", "a b", "a+b", "a/b",
		"a:b", "a@b", "a~b", "a=b",
	}

	alloc := newGQLNameAllocator()
	fieldNames := make(map[string]string, len(slugs)*3)
	typeNames := make(map[string]string, len(slugs)*2)
	connectionNames := make(map[string]string, len(slugs))

	for _, slug := range slugs {
		names := alloc.Allocate(slug)

		if !isValidGraphQLName(names.FieldName) {
			t.Errorf("slug %q 的字段名 %q 非法", slug, names.FieldName)
		}
		if !isValidGraphQLName(names.TypeName) {
			t.Errorf("slug %q 的类型名 %q 非法", slug, names.TypeName)
		}

		// 三个 query 字段名在整个站点内唯一
		for _, f := range names.queryFieldNames() {
			if !isValidGraphQLName(f) {
				t.Errorf("slug %q 的 query 字段名 %q 非法", slug, f)
			}
			if prev, dup := fieldNames[f]; dup {
				t.Errorf("query 字段名 %q 被 %q 与 %q 同时占用", f, prev, slug)
			}
			fieldNames[f] = slug
		}

		// 类型名与 Connection 类型名唯一
		if prev, dup := typeNames[names.TypeName]; dup {
			t.Errorf("类型名 %q 被 %q 与 %q 同时占用", names.TypeName, prev, slug)
		}
		typeNames[names.TypeName] = slug

		conn := names.connectionTypeName()
		if prev, dup := connectionNames[conn]; dup {
			t.Errorf("Connection 类型名 %q 被 %q 与 %q 同时占用", conn, prev, slug)
		}
		connectionNames[conn] = slug
	}

	if got, want := len(fieldNames), len(slugs)*3; got != want {
		t.Errorf("分配到的 query 字段名数量 = %d, want %d", got, want)
	}
}

// TestBuildSchemaWithCollidingSlugsIsValid 撞名 slug 全量组装成 schema 后仍能 NewSchema，
// 且分配出来的每个字段都真的注册上了。
func TestBuildSchemaWithCollidingSlugsIsValid(t *testing.T) {
	builder := &SchemaBuilder{}
	alloc := newGQLNameAllocator()

	slugs := []string{"a-b", "a_b", "a--b", "itest-article", "itest_article", "page-info", "query"}
	queryFields := graphql.Fields{
		"_schemas": &graphql.Field{Type: graphql.NewList(ContentSchemaInfoType)},
	}
	allocated := make([]schemaGraphQLNames, 0, len(slugs))

	for _, slug := range slugs {
		names := alloc.Allocate(slug)
		allocated = append(allocated, names)

		contentType := builder.buildContentTypeNamed(names.TypeName, []repository.Field{
			{Name: "title", FieldType: "text"},
			{Name: "author", FieldType: "relation"},
		})
		connection := builder.buildConnectionType(contentType.Name(), contentType)
		fieldNames := names.queryFieldNames()

		queryFields[fieldNames[0]] = builder.buildListField(uuid.New(), slug, connection)
		queryFields[fieldNames[1]] = &graphql.Field{Type: contentType}
		queryFields[fieldNames[2]] = &graphql.Field{Type: contentType}
	}

	query := graphql.NewObject(graphql.ObjectConfig{Name: "Query", Fields: queryFields})
	schema, err := graphql.NewSchema(graphql.SchemaConfig{Query: query})
	if err != nil {
		t.Fatalf("撞名 slug 组装成 schema 失败: %v", err)
	}

	fields := schema.QueryType().Fields()
	for i, names := range allocated {
		for _, f := range names.queryFieldNames() {
			if _, ok := fields[f]; !ok {
				t.Errorf("slug %q 的字段 %q 未注册到 Query 上", slugs[i], f)
			}
		}
	}
	// 内置字段不能被动态命名挤掉
	if _, ok := fields["_schemas"]; !ok {
		t.Error("内置字段 _schemas 丢失")
	}
}

// TestAllocateNeverEmitsReservedPrefix "__" 前缀保留给内省，动态名不得占用
func TestAllocateNeverEmitsReservedPrefix(t *testing.T) {
	for _, slug := range []string{"__schema", "__typename", "__", "__foo-bar", "-__-"} {
		alloc := newGQLNameAllocator()
		names := alloc.Allocate(slug)
		if len(names.FieldName) >= 2 && names.FieldName[:2] == "__" {
			t.Errorf("slug %q 的字段名 %q 使用了内省保留前缀 __", slug, names.FieldName)
		}
		if len(names.TypeName) >= 2 && names.TypeName[:2] == "__" {
			t.Errorf("slug %q 的类型名 %q 使用了内省保留前缀 __", slug, names.TypeName)
		}
	}
}

// TestAllocateDigitLeadingSlug 以数字开头的历史数据也不能产出非法标识符
func TestAllocateDigitLeadingSlug(t *testing.T) {
	for _, slug := range []string{"123-article", "1", "9-lives"} {
		alloc := newGQLNameAllocator()
		names := alloc.Allocate(slug)
		if !isValidGraphQLName(names.FieldName) {
			t.Errorf("slug %q 的字段名 %q 非法（数字开头未处理）", slug, names.FieldName)
		}
		if !isValidGraphQLName(names.TypeName) {
			t.Errorf("slug %q 的类型名 %q 非法（数字开头未处理）", slug, names.TypeName)
		}
	}
}

// TestPlainFieldNamesKeepDefaultResolver 合法字段名路径**行为不变**：
// 不注册 Resolver（Resolve == nil），沿用 graphql-go 的默认 map 取值。
//
// 这条锁的是"只对坏字段名动手术"的边界 —— 一旦有人给所有字段都套上自定义 Resolver，
// 会让既有查询多一层间接寻址（且日后改默认取值语义时踩坑）。
func TestPlainFieldNamesKeepDefaultResolver(t *testing.T) {
	builder := &SchemaBuilder{}
	contentType := builder.buildContentTypeNamed("Article", []repository.Field{
		{Name: "title", FieldType: "text"},
		{Name: "count", FieldType: "number"},
		{Name: "author", FieldType: "relation"},
	})

	fields := contentType.Fields()
	for _, name := range []string{"title", "count", "author"} {
		f, ok := fields[name]
		if !ok {
			t.Fatalf("合法字段 %q 丢失", name)
		}
		if f.Resolve != nil {
			t.Errorf("合法字段 %q 不应注册自定义 Resolver（行为应与 v1.7.0 一致）", name)
		}
	}
}

// TestSanitizedFieldNamesCollapseKnownLimitation 记录既有局限（非 v1.7.1 阻塞项）：
// 两个非法字段名折叠成同一个合法名时，只会留下一个（后者覆盖前者）。
//
// 为什么不算阻塞：admin 的字段名校验是 ^[a-zA-Z][a-zA-Z0-9_]*$，**创建不出**非法字段名，
// 这条路径只对历史/导入数据有意义；且此处的目标是"别让整站 schema 崩"，已达成。
// 本断言把"静默折叠"这一现状固定下来：如果以后做了字段级去重，这条会红，提醒同步改文档。
func TestSanitizedFieldNamesCollapseKnownLimitation(t *testing.T) {
	builder := &SchemaBuilder{}
	contentType := builder.buildContentTypeNamed("Article", []repository.Field{
		{Name: "sub-title", FieldType: "text"},
		{Name: "sub--title", FieldType: "text"}, // 与 sub-title 折叠成同一个 subTitle
		{Name: "title", FieldType: "text"},
	})

	fields := contentType.Fields()
	if _, ok := fields["subTitle"]; !ok {
		t.Fatal("折叠后的字段 subTitle 应存在")
	}
	if _, ok := fields["title"]; !ok {
		t.Error("合法字段 title 不应受影响")
	}
	if got := len(fields); got != 11 { // 9 个内置字段 + subTitle + title
		t.Errorf("字段总数 = %d, want 11（两个非法名折叠成 1 个；若去重已实现，请更新本断言）", got)
	}
}

// TestBuildListFieldPassesOriginalSlugToResolver 数据查询必须用**原始 slug**，
// 不能用合法化后的 GraphQL 字段名。
//
// 断言方式：把分配器给 "itest-article" 的字段名（itestArticle）与原始 slug 摆在一起，
// 确认二者不同 —— 并且 buildListField 的签名只接受原始 slug（编译期即约束），
// 这里再显式固定一次调用点语义：字段注册名 = names.FieldName，数据查询 slug = cs.Slug。
func TestBuildListFieldPassesOriginalSlugToResolver(t *testing.T) {
	builder := &SchemaBuilder{}
	names := newGQLNameAllocator().Allocate("itest-article")

	if names.FieldName == "itest-article" {
		t.Fatalf("前提不成立：带 '-' 的 slug 不应保留为字段名")
	}
	if names.FieldName != "itestArticle" && names.FieldName != "itestArticle_2" {
		t.Fatalf("kebab slug 字段名 = %q, want itestArticle", names.FieldName)
	}

	contentType := builder.buildContentTypeNamed(names.TypeName, nil)
	connection := builder.buildConnectionType(contentType.Name(), contentType)

	// 传的是原始 slug（DB 里的 contful_schemas.slug），不是 names.FieldName
	field := builder.buildListField(uuid.New(), "itest-article", connection)
	if field == nil || field.Resolve == nil {
		t.Fatal("列表字段或其 Resolve 缺失")
	}
	if field.Type.String() != fmt.Sprintf("%s!", connection.Name()) {
		t.Errorf("列表字段类型 = %q, want %q!", field.Type.String(), connection.Name())
	}

	// Query 上注册的键必须是合法字段名（否则 NewSchema 会因 '-' 整体失败）
	query := graphql.NewObject(graphql.ObjectConfig{
		Name:   "Query",
		Fields: graphql.Fields{names.FieldName: field},
	})
	if _, err := graphql.NewSchema(graphql.SchemaConfig{Query: query}); err != nil {
		t.Fatalf("以原始 slug 作键会让 NewSchema 失败；字段注册名必须是 names.FieldName: %v", err)
	}
}
