// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/contful/contful/openapi/internal/repository"
	"github.com/google/uuid"
	"github.com/graphql-go/graphql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// 本文件是 v1.7.1 Bug 1（GraphQL orderBy 默认值被当 SQL 列名）的**执行级**回归断言。
//
// 与 ordering_test.go 的区别：那里断言的是纯函数 normalizeOrderBy 的返回值，
// 这里用 gorm 的 DryRun 模式真跑一遍 repository.EntryRepository.List，
// 把**最终拼进 SQL 的 ORDER BY 子句**抓下来断言 —— 也就是说，
// 如果哪天有人把 entryListResolver 里的 normalizeOrderBy 摘掉，
// 这个文件会立刻变红（见 TestEntryListSQLNegativeControlRawArgIsBogusColumn）。
//
// 不连 DB：DryRun + DisableAutomaticPing，DSN 指向一个不存在的端口。

// capturedQuery 一条 DryRun 期间构建出来的 SQL 及其绑定参数
type capturedQuery struct {
	sql  string
	vars []interface{}
}

// orderBySQLCapture 是一个 SQL 捕获器：DryRun 下 gorm 不执行 SQL，
// 但 query 回调照跑，此时 Statement.SQL / Vars 已构建完成。
type orderBySQLCapture struct {
	last    string
	queries []capturedQuery
}

// newDryRunDB 构造一个"永不连接"的 gorm DB（DryRun + 关掉自动 ping，DSN 指向不存在的端口）
func newDryRunDB(t *testing.T) (*gorm.DB, *orderBySQLCapture) {
	t.Helper()

	db, err := gorm.Open(
		postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 dbname=qa_dryrun"}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("打开 DryRun DB 失败: %v", err)
	}

	cap := &orderBySQLCapture{}
	if err := db.Callback().Query().After("gorm:query").Register("qa:v171:capture_orderby", func(tx *gorm.DB) {
		sql := tx.Statement.SQL.String()
		cap.last = sql
		cap.queries = append(cap.queries, capturedQuery{sql: sql, vars: tx.Statement.Vars})
	}); err != nil {
		t.Fatalf("注册 SQL 捕获回调失败: %v", err)
	}

	return db, cap
}

// find 返回 SQL 里包含 marker 的第一条已构建语句
func (c *orderBySQLCapture) find(marker string) (capturedQuery, bool) {
	for _, q := range c.queries {
		if strings.Contains(q.sql, marker) {
			return q, true
		}
	}
	return capturedQuery{}, false
}

// newDryRunEntryRepo 构造"永不连接"的 gorm DB + EntryRepository
func newDryRunEntryRepo(t *testing.T) (*repository.EntryRepository, *orderBySQLCapture) {
	t.Helper()

	db, cap := newDryRunDB(t)
	return repository.NewEntryRepository(db), cap
}

// listSQLWithOrder 用给定的 orderBy（按 entryListResolver 的口径归一化后）跑一遍 List，返回生成的 SQL
func listSQLWithOrder(t *testing.T, orderBy string) string {
	t.Helper()

	repo, cap := newDryRunEntryRepo(t)
	cap.last = ""

	entries, err := repo.List(context.Background(), uuid.New(), uuid.New(), &repository.GraphQLFilter{
		Status: "published",
		Order:  normalizeOrderBy(orderBy), // 与 resolvers.go:87 完全一致的归一化点
		Limit:  20,
	})
	if err != nil {
		t.Fatalf("DryRun List 不应报错（orderBy=%q）: %v", orderBy, err)
	}
	if len(entries) != 0 {
		t.Errorf("DryRun 不应返回数据，实得 %d 条", len(entries))
	}
	if cap.last == "" {
		t.Fatal("未捕获到 SQL（DryRun 回调未生效）")
	}
	return cap.last
}

// orderByClause 从完整 SQL 里截出 ORDER BY 之后的子句（去掉 LIMIT 部分）
func orderByClause(t *testing.T, sql string) string {
	t.Helper()

	const marker = "ORDER BY "
	idx := strings.Index(sql, marker)
	if idx < 0 {
		t.Fatalf("SQL 中没有 ORDER BY: %s", sql)
	}
	clause := sql[idx+len(marker):]
	if limit := strings.Index(clause, " LIMIT"); limit >= 0 {
		clause = clause[:limit]
	}
	return strings.TrimSpace(clause)
}

// TestEntryListSQLDefaultOrderByIsRealColumn 核心回归：不传 orderBy（默认值 createdAt_DESC）时
// 生成的 SQL 必须是 `ORDER BY created_time DESC`，绝不能出现 createdat_desc。
//
// 修复前的实际 SQL：`ORDER BY createdAt_DESC` → Postgres 折叠成 createdat_desc
// → `ERROR: column "createdat_desc" does not exist (SQLSTATE 42703)`。
func TestEntryListSQLDefaultOrderByIsRealColumn(t *testing.T) {
	sql := listSQLWithOrder(t, defaultOrderByArg) // "createdAt_DESC"，即 query 参数的 DefaultValue

	if got, want := orderByClause(t, sql), "created_time DESC"; got != want {
		t.Errorf("ORDER BY 子句 = %q, want %q\n完整 SQL: %s", got, want, sql)
	}
	if lower := strings.ToLower(sql); strings.Contains(lower, "createdat") {
		t.Errorf("SQL 里仍出现 GraphQL 风格列名: %s", sql)
	}
}

// TestEntryListSQLCompatSQLStyle 老客户端传 SQL 风格必须原样可用（向后兼容）
func TestEntryListSQLCompatSQLStyle(t *testing.T) {
	cases := map[string]string{
		"created_time DESC":         "created_time DESC",
		"created_time ASC":          "created_time ASC",
		"updated_time DESC":         "updated_time DESC",
		"published_time DESC":       "published_time DESC",
		"created_time ASC, id DESC": "created_time ASC, id DESC",
	}
	for raw, want := range cases {
		sql := listSQLWithOrder(t, raw)
		if got := orderByClause(t, sql); got != want {
			t.Errorf("orderBy=%q → ORDER BY %q, want %q", raw, got, want)
		}
	}
}

// TestEntryListSQLUnknownOrderByFallsBack 未识别字段（自定义字段值在 contful_entry_values，
// 无法直接 ORDER BY）→ 回落默认排序，不报错、不进 SQL
func TestEntryListSQLUnknownOrderByFallsBack(t *testing.T) {
	for _, raw := range []string{"", "bogus", "title DESC", "created_time SIDEWAYS", "created_at_DESC"} {
		sql := listSQLWithOrder(t, raw)
		if got := orderByClause(t, sql); got != defaultOrderBySQL {
			t.Errorf("orderBy=%q → ORDER BY %q, want 回落 %q", raw, got, defaultOrderBySQL)
		}
	}
}

// TestEntryListSQLInjectionAttemptsAreNeutralized 注入尝试：最终 SQL 的 ORDER BY 子句
// 只能由白名单列名 + ASC/DESC 组成（这是 v1.7.1 顺带收掉的注入面）
func TestEntryListSQLInjectionAttemptsAreNeutralized(t *testing.T) {
	allowed := map[string]struct{}{
		"id": {}, "status": {}, "version": {},
		"created_time": {}, "updated_time": {}, "published_time": {},
		"seo_title": {}, "seo_description": {},
		"ASC": {}, "DESC": {},
	}
	inputs := []string{
		"created_time DESC; DROP TABLE contful_entries",
		"createdAt_DESC; DELETE FROM contful_entries",
		"created_time;DROP TABLE x",
		"1; DELETE FROM contful_entries",
		"(SELECT pg_sleep(10))",
		"created_time' OR '1'='1",
		"createdAt_DESC, (SELECT 1)",
		"created_time DESC) -- ",
		"created_time DESC UNION SELECT 1",
		"created_time\nDESC\n; DROP TABLE x",
	}

	for _, raw := range inputs {
		sql := listSQLWithOrder(t, raw)
		clause := orderByClause(t, sql)

		// ORDER BY 子句的 token 必须全部落在白名单内
		for _, part := range strings.Split(clause, ", ") {
			tokens := strings.Fields(part)
			if len(tokens) != 2 {
				t.Errorf("orderBy=%q 产出非法子句 %q（完整 SQL: %s）", raw, part, sql)
				continue
			}
			for _, tok := range tokens {
				if _, ok := allowed[tok]; !ok {
					t.Errorf("orderBy=%q 产出非白名单 token %q（完整 SQL: %s）", raw, tok, sql)
				}
			}
		}

		// 注入载荷不得出现在 ORDER BY 子句里，也不得改变语句结构
		for _, bad := range []string{";", "--", "DROP", "DELETE", "UNION", "pg_sleep", "SELECT", "'"} {
			if strings.Contains(strings.ToUpper(clause), bad) {
				t.Errorf("orderBy=%q 的 ORDER BY 子句残留注入载荷 %q: %q", raw, bad, clause)
			}
		}
		// 整条语句仍必须是单条 SELECT（分号数 = 0）
		if n := strings.Count(sql, ";"); n != 0 {
			t.Errorf("orderBy=%q 的 SQL 含 %d 个分号: %s", raw, n, sql)
		}
	}
}

// TestListFieldResolverUsesOriginalSlug 数据查询必须用**原始 slug**（DB 的 contful_schemas.slug），
// 不能用合法化后的 GraphQL 字段名。
//
// 断言方式：拿真实字段的 Resolve 走一遍（后端是 DryRun DB），把整条链路发出的 SQL 全抓下来，
// 找 `contful_schemas` 那条查询的绑定参数 —— 它必须是 "itest-article" 而不是 "itestArticle"。
// 若有人把 schema_builder.go 里的 `slug := cs.Slug` 改成 names.FieldName，这里立刻红。
//
// 顺带这条也是 Bug 1 的**端到端**断言：Resolve 只带默认参数时，
// 落到 contful_entries 的 ORDER BY 必须是 created_time DESC。
func TestListFieldResolverUsesOriginalSlug(t *testing.T) {
	builder := &SchemaBuilder{}
	alloc := newGQLNameAllocator()
	names := alloc.Allocate("itest-article")
	if names.FieldName == "itest-article" {
		t.Fatal("前提不成立：带 '-' 的 slug 不应保留为字段名")
	}

	db, cap := newDryRunDB(t)
	builder.resolver = NewResolver(
		repository.NewEntryRepository(db),
		repository.NewContentSchemaRepository(db),
		repository.NewFieldRepository(db),
		repository.NewAssetRepository(db),
	)

	contentType := builder.buildContentTypeNamed(names.TypeName, nil)
	connection := builder.buildConnectionType(contentType.Name(), contentType)
	field := builder.buildListField(uuid.New(), "itest-article", connection)

	// 直接执行 Resolve（只带 DefaultValue，模拟"客户端不传任何参数"）
	if _, err := field.Resolve(graphql.ResolveParams{
		Context: context.Background(),
		Args:    map[string]interface{}{"orderBy": defaultOrderByArg},
	}); err != nil {
		t.Fatalf("DryRun 下 Resolve 不应报错: %v", err)
	}

	// 1) schema 查找用的是原始 slug
	schemaQuery, ok := cap.find("contful_schemas")
	if !ok {
		t.Fatalf("未捕获到 contful_schemas 查询（已捕获 %d 条）", len(cap.queries))
	}
	var sawOriginal, sawRenamed bool
	for _, v := range schemaQuery.vars {
		if s, ok := v.(string); ok {
			if s == "itest-article" {
				sawOriginal = true
			}
			if s == names.FieldName {
				sawRenamed = true
			}
		}
	}
	if !sawOriginal {
		t.Errorf("contful_schemas 查询未使用原始 slug %q；绑定参数 = %v，SQL = %s",
			"itest-article", schemaQuery.vars, schemaQuery.sql)
	}
	if sawRenamed {
		t.Errorf("contful_schemas 查询用了 GraphQL 字段名 %q（应传原始 slug）", names.FieldName)
	}

	// 2) 条目查询的 ORDER BY 来自默认值归一化，必须是真实列
	entryQuery, ok := cap.find("contful_entries")
	if !ok {
		t.Fatalf("未捕获到 contful_entries 查询（已捕获 %d 条）", len(cap.queries))
	}
	if got, want := orderByClause(t, entryQuery.sql), "created_time DESC"; got != want {
		t.Errorf("端到端 ORDER BY 子句 = %q, want %q\n完整 SQL: %s", got, want, entryQuery.sql)
	}
}

// TestEntryListSQLNegativeControlRawArgIsBogusColumn 阴性对照（不修就该红）：
// 把默认值 "createdAt_DESC" **不归一化**直接交给 repository，SQL 里就会出现那个不存在的列。
//
// 这条断言的作用是证明上面几条测试真的"咬得住" —— 它锁定
// entryListResolver 的 normalizeOrderBy 调用点（resolvers.go）是必需的一环。
func TestEntryListSQLNegativeControlRawArgIsBogusColumn(t *testing.T) {
	repo, cap := newDryRunEntryRepo(t)
	cap.last = ""

	if _, err := repo.List(context.Background(), uuid.New(), uuid.New(), &repository.GraphQLFilter{
		Limit: 20,
		Order: defaultOrderByArg, // 故意不归一化
	}); err != nil {
		t.Fatalf("DryRun List 不应报错: %v", err)
	}

	if clause := orderByClause(t, cap.last); clause != defaultOrderByArg {
		t.Fatalf("阴性对照失效：未归一化的 Order 应原样进 SQL，实得 %q", clause)
	}
	if strings.Contains(cap.last, "created_time") {
		t.Errorf("阴性对照失效：未归一化的 Order 竟被改写成真实列: %s", cap.last)
	}
}
