// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package yamlfs

import (
	"strings"
	"testing"

	"github.com/contful/contful/pkg/api"
)

// entrySchema 带 media / relation / password / rich_text 的模型。
func entrySchema() *api.Schema {
	return &api.Schema{
		ID:   "schema-1",
		Slug: "article",
		Name: "文章",
		Kind: "collection",
		Fields: []api.Field{
			{Name: "title", FieldType: "text"},
			{Name: "body", FieldType: "rich_text"},
			{Name: "cover", FieldType: "media", Config: map[string]any{"media": map[string]any{"multiple": true}}},
			{Name: "author", FieldType: "relation"},
			{Name: "featured", FieldType: "boolean"},
			{Name: "count", FieldType: "number"},
			{Name: "secret", FieldType: "password"},
		},
	}
}

// entryValues 服务端形态的 values。
func entryValues() map[string]any {
	return map[string]any{
		"title":    "Contful CLI 使用指南",
		"body":     "正文第一行\n第二行\n",
		"cover":    map[string]any{"asset_ids": []any{"asset-1", "asset-2"}},
		"author":   map[string]any{"refs": []any{map[string]any{"schema": "author", "id": "entry-9"}}},
		"featured": true,
		"count":    float64(3),
		"secret":   "s3cret",
	}
}

// sampleEntry 服务端形态的条目。
func sampleEntry() *api.Entry {
	return &api.Entry{
		ID:          "entry-1",
		SchemaID:    "schema-1",
		SiteID:      "site-1",
		Locale:      "zh-CN",
		Status:      "draft",
		Version:     3,
		SortWeight:  0,
		SEOTitle:    "Contful CLI 使用指南",
		SEOKeywords: []string{"contful", "cli"},
		CreatedTime: "2026-01-15T10:30:00+08:00",
		UpdatedTime: "2026-05-20T14:22:00+08:00",
		Values:      entryValues(),
	}
}

// TestEncodeEntryFileForm 导出的 Markdown 内容形态（PRD §8.4）。
func TestEncodeEntryFileForm(t *testing.T) {
	raw, err := EncodeEntry(sampleEntry(), entrySchema())
	if err != nil {
		t.Fatalf("EncodeEntry: %v", err)
	}
	text := string(raw)

	for _, want := range []string{
		"---\n",
		"contful:\n",
		`  id: entry-1`,
		"  schema: article",
		"  locale: zh-CN",
		"  status: draft",
		"  version: 3",
		"seo:\n",
		"  title: Contful CLI 使用指南",
		"sort_weight: 0",
		"fields:\n",
		// media → 裸数组
		"- asset-1",
		"- asset-2",
		// relation → 引用列表（PRD 写法 schema_id / entry_id）
		"schema_id: author",
		"entry_id: entry-9",
		// Markdown 正文（rich_text 的 body 字段被搬到正文区）
		"正文第一行",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("导出内容缺少 %q：\n%s", want, text)
		}
	}
	// 服务端形态的包装不应出现在文件里
	for _, forbidden := range []string{"asset_ids", "refs:", "s3cret"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("文件里不应出现 %q：\n%s", forbidden, text)
		}
	}
	// password 只写占位符
	if !strings.Contains(text, `secret: "***"`) && !strings.Contains(text, "secret: '***'") && !strings.Contains(text, "secret: ***") {
		t.Fatalf("password 应写占位符：\n%s", text)
	}
	// 正文在 frontmatter 之后
	idx := strings.LastIndex(text, "\n---\n")
	if idx < 0 || !strings.Contains(text[idx:], "正文第一行") {
		t.Fatalf("正文应位于 frontmatter 之后：\n%s", text)
	}
}

// TestEntryRoundTrip 导出 → 解析 → 转回 values，语义必须一致（password 除外）。
func TestEntryRoundTrip(t *testing.T) {
	schema := entrySchema()
	raw, err := EncodeEntry(sampleEntry(), schema)
	if err != nil {
		t.Fatalf("EncodeEntry: %v", err)
	}
	doc, err := DecodeEntry(raw)
	if err != nil {
		t.Fatalf("DecodeEntry: %v", err)
	}
	if doc.Meta.ID != "entry-1" || doc.Meta.Schema != "article" || doc.Meta.Locale != "zh-CN" ||
		doc.Meta.Status != "draft" || doc.Meta.Version != 3 {
		t.Fatalf("frontmatter 元数据丢失：%+v", doc.Meta)
	}
	if doc.SEO == nil || doc.SEO.Title != "Contful CLI 使用指南" || len(doc.SEO.Keywords) != 2 {
		t.Fatalf("seo 段丢失：%+v", doc.SEO)
	}
	if !strings.Contains(doc.Body, "正文第一行") {
		t.Fatalf("正文丢失：%q", doc.Body)
	}

	values, err := doc.ToValues(schema)
	if err != nil {
		t.Fatalf("ToValues: %v", err)
	}
	want := entryValues()
	// password 只回占位符（不覆盖服务端）
	if values["secret"] != PasswordPlaceholder {
		t.Fatalf("password 应为占位符：%#v", values["secret"])
	}
	delete(values, "secret")
	delete(want, "secret")

	if !EqualValues(values, want) {
		t.Fatalf("values 往返不一致：\n got %#v\nwant %#v", values, want)
	}

	// 二次导出字节必须一致（git diff 为空）
	again := &api.Entry{
		ID: doc.Meta.ID, SchemaID: "schema-1", Locale: doc.Meta.Locale, Status: doc.Meta.Status,
		Version: doc.Meta.Version, SortWeight: doc.SortWeight, SEOTitle: doc.SEO.Title,
		SEODescription: doc.SEO.Description, SEOKeywords: doc.SEO.Keywords,
		CreatedTime: doc.Meta.CreatedTime, UpdatedTime: doc.Meta.UpdatedTime,
		Values: map[string]any{
			"title":    want["title"],
			"body":     want["body"],
			"cover":    want["cover"],
			"author":   want["author"],
			"featured": want["featured"],
			"count":    want["count"],
			"secret":   "another-secret",
		},
	}
	raw2, err := EncodeEntry(again, schema)
	if err != nil {
		t.Fatalf("EncodeEntry(2): %v", err)
	}
	if string(raw) != string(raw2) {
		t.Fatalf("二次导出产生了 diff：\n--- 1 ---\n%s\n--- 2 ---\n%s", raw, raw2)
	}
}

// TestEntryValueFormsRoundTrip media 裸数组 ↔ {"asset_ids":[]}、relation 列表 ↔ {"refs":[]}。
func TestEntryValueFormsRoundTrip(t *testing.T) {
	schema := entrySchema()

	// media：裸数组 → asset_ids
	values, err := DecodeValues(map[string]any{"cover": []any{"a", "b"}}, schema)
	if err != nil {
		t.Fatalf("DecodeValues(media): %v", err)
	}
	cover, ok := values["cover"].(map[string]any)
	if !ok {
		t.Fatalf("media 应转成对象：%#v", values["cover"])
	}
	if ids, ok := cover["asset_ids"].([]any); !ok || len(ids) != 2 || ids[0] != "a" {
		t.Fatalf("asset_ids 不符：%#v", cover)
	}

	// media：已是服务端形态 → 原样透传（幂等）
	values, err = DecodeValues(map[string]any{"cover": map[string]any{"asset_ids": []any{"a"}}}, schema)
	if err != nil {
		t.Fatalf("DecodeValues(media 透传): %v", err)
	}
	if ids, _ := values["cover"].(map[string]any)["asset_ids"].([]any); len(ids) != 1 {
		t.Fatalf("服务端形态应原样透传：%#v", values["cover"])
	}

	// relation：引用列表 → refs
	values, err = DecodeValues(map[string]any{
		"author": []any{map[string]any{"schema_id": "author", "entry_id": "e1"}},
	}, schema)
	if err != nil {
		t.Fatalf("DecodeValues(relation): %v", err)
	}
	author, ok := values["author"].(map[string]any)
	if !ok {
		t.Fatalf("relation 应转成对象：%#v", values["author"])
	}
	refs, ok := author["refs"].([]any)
	if !ok || len(refs) != 1 {
		t.Fatalf("refs 不符：%#v", author)
	}
	ref := refs[0].(map[string]any)
	if ref["schema"] != "author" || ref["id"] != "e1" {
		t.Fatalf("ref 键应归一化为 schema/id：%#v", ref)
	}

	// relation：线上形态（schema/id）也能读
	values, err = DecodeValues(map[string]any{
		"author": []any{map[string]any{"schema": "author", "id": "e1"}},
	}, schema)
	if err != nil {
		t.Fatalf("DecodeValues(relation 线上形态): %v", err)
	}
	ref = values["author"].(map[string]any)["refs"].([]any)[0].(map[string]any)
	if ref["schema"] != "author" || ref["id"] != "e1" {
		t.Fatalf("ref 不符：%#v", ref)
	}

	// 非法形态要报错（而不是静默丢数据）
	if _, err := DecodeValues(map[string]any{"cover": "not-a-list"}, schema); err == nil {
		t.Fatal("media 非法形态应报错")
	}
	if _, err := DecodeValues(map[string]any{
		"author": []any{map[string]any{"schema_id": "author"}},
	}, schema); err == nil {
		t.Fatal("relation 缺 id 应报错")
	}
}

// TestDropPasswordPlaceholders push 不覆盖服务端 password。
func TestDropPasswordPlaceholders(t *testing.T) {
	schema := entrySchema()
	patch := map[string]any{
		"title":  "新标题",
		"secret": PasswordPlaceholder,
	}
	out := DropPasswordPlaceholders(patch, schema)
	if _, ok := out["secret"]; ok {
		t.Fatalf("占位符应被剔除：%#v", out)
	}
	if out["title"] != "新标题" {
		t.Fatalf("其它字段应保留：%#v", out)
	}
	// 空串同样不覆盖
	if out := DropPasswordPlaceholders(map[string]any{"secret": ""}, schema); len(out) != 0 {
		t.Fatalf("空 password 应被剔除：%#v", out)
	}
	// 真值才写
	if out := DropPasswordPlaceholders(map[string]any{"secret": "new"}, schema); out["secret"] != "new" {
		t.Fatalf("真值应保留：%#v", out)
	}
}

// TestMergeValues read-modify-write 的合并语义。
func TestMergeValues(t *testing.T) {
	remote := map[string]any{"title": "旧", "body": "正文", "cover": map[string]any{"asset_ids": []any{"a"}}}
	patch := map[string]any{"title": "新"}
	merged := MergeValues(remote, patch)
	if merged["title"] != "新" {
		t.Fatalf("patch 应覆盖：%#v", merged)
	}
	if merged["body"] != "正文" {
		t.Fatalf("未提及的字段应保留（否则全量替换会清掉）：%#v", merged)
	}
	if _, ok := merged["cover"]; !ok {
		t.Fatalf("media 字段应保留：%#v", merged)
	}
	// 显式 nil = 清空该字段
	merged = MergeValues(remote, map[string]any{"body": nil})
	if value, ok := merged["body"]; !ok || value != nil {
		t.Fatalf("显式 nil 应保留键并清空：%#v", merged)
	}
	// 不改入参
	if remote["title"] != "旧" {
		t.Fatalf("MergeValues 不应修改入参：%#v", remote)
	}
}

// TestDecodeEntryPlainYAML 纯 YAML 文件（entry create/update -f）的两种写法。
func TestDecodeEntryPlainYAML(t *testing.T) {
	// 形态 1：裸字段映射
	doc, err := DecodeEntry([]byte("title: 你好\nfeatured: true\n"))
	if err != nil {
		t.Fatalf("DecodeEntry: %v", err)
	}
	if doc.Fields["title"] != "你好" || doc.Fields["featured"] != true {
		t.Fatalf("裸字段映射解析不符：%#v", doc.Fields)
	}

	// 形态 2：带 fields 段的 YAML
	doc, err = DecodeEntry([]byte("contful:\n  locale: zh-CN\nfields:\n  title: 你好\n"))
	if err != nil {
		t.Fatalf("DecodeEntry: %v", err)
	}
	if doc.Meta.Locale != "zh-CN" {
		t.Fatalf("contful 段应被解析：%+v", doc.Meta)
	}
	if doc.Fields["title"] != "你好" {
		t.Fatalf("fields 段解析不符：%#v", doc.Fields)
	}
}

// TestToValuesRequiresBodyField 写了正文但模型没有 body 字段 → 报错（不静默丢数据）。
func TestToValuesRequiresBodyField(t *testing.T) {
	schema := &api.Schema{Slug: "note", Fields: []api.Field{{Name: "title", FieldType: "text"}}}
	doc := &EntryFile{Fields: map[string]any{"title": "x"}, Body: "正文"}
	if _, err := doc.ToValues(schema); err == nil {
		t.Fatal("schema 没有 body 字段时应报错")
	} else if !strings.Contains(err.Error(), "body") {
		t.Fatalf("错误文案应提到 body：%v", err)
	}

	// 同时出现在 fields 与正文 → 也报错
	schema2 := &api.Schema{Slug: "article", Fields: []api.Field{{Name: "body", FieldType: "rich_text"}}}
	doc2 := &EntryFile{Fields: map[string]any{"body": "a"}, Body: "b"}
	if _, err := doc2.ToValues(schema2); err == nil {
		t.Fatal("body 重复定义时应报错")
	}
}

// TestEqualValuesNumberParity 幂等的隐藏前提：同一个值从 YAML 解出来是 int，
// 从服务端 JSON 解出来是 float64 —— 两边必须判等，否则 pull → push 每次都白发一次 PUT。
func TestEqualValuesNumberParity(t *testing.T) {
	fromYAML := map[string]any{"count": 3, "ratio": 0.5, "flag": true, "tags": []any{"a", "b"}}
	fromJSON := map[string]any{"count": float64(3), "ratio": 0.5, "flag": true, "tags": []any{"a", "b"}}
	if !EqualValues(fromYAML, fromJSON) {
		t.Fatalf("int 3 与 float64(3) 应判等（否则 push 不幂等）")
	}
	// 空 / nil 两侧都视为无差异
	if !EqualValues(nil, map[string]any{}) {
		t.Fatal("nil 与空 map 应判等")
	}
	// 真正的差异必须被发现
	if EqualValues(map[string]any{"count": 3}, map[string]any{"count": float64(4)}) {
		t.Fatal("3 与 4 不应判等")
	}
	// 键的有无也是差异（显式 null ≠ 没有这个键）
	if EqualValues(map[string]any{"a": nil}, map[string]any{}) {
		t.Fatal("显式 null 与缺键不应判等")
	}
	// media / relation 的嵌套形态差异必须被发现
	if EqualValues(
		map[string]any{"cover": map[string]any{"asset_ids": []any{"a"}}},
		map[string]any{"cover": map[string]any{"asset_ids": []any{"b"}}},
	) {
		t.Fatal("asset_ids 不同不应判等")
	}
}

// TestEncodeEntryOrphanBodyRoundTrip 孤儿 body 值（schema 已删掉 body 字段、条目里还留着旧值）
// 必须仍能 pull → push 往返。
//
// 契约：**pull 写出来的文件，push 必须能原样回推**。否则删掉一个模型的 body 字段后，
// 该模型下所有带 body 值的条目都会变成"pull 得到、push 报错"，`push --all` 整体失败。
func TestEncodeEntryOrphanBodyRoundTrip(t *testing.T) {
	// schema 里已经没有 body 字段了（例如刚被 `schema import --prune` 删掉）
	schema := &api.Schema{Slug: "article", Fields: []api.Field{{Name: "title", FieldType: "text"}}}
	entry := &api.Entry{
		ID: "entry-1", SchemaID: "schema-1", Status: "draft", Version: 1,
		Values: map[string]any{"title": "T", "body": "遗留正文"},
	}

	payload, err := EncodeEntry(entry, schema)
	if err != nil {
		t.Fatalf("EncodeEntry: %v", err)
	}
	doc, err := DecodeEntry(payload)
	if err != nil {
		t.Fatalf("DecodeEntry: %v", err)
	}
	values, err := doc.ToValues(schema)
	if err != nil {
		t.Fatalf("pull 写出的文件必须能 push 回推，实际报错：%v\n文件内容：\n%s", err, payload)
	}
	if values["body"] != "遗留正文" {
		t.Fatalf("孤儿 body 值不该丢：%#v", values)
	}
	if values["title"] != "T" {
		t.Fatalf("title 不该丢：%#v", values)
	}
}
