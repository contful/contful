// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/contful/contful/pkg/api"
)

// TestSchemaExportImportRoundTrip schema export → import：无差异时不产生任何写请求。
func TestSchemaExportImportRoundTrip(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	outDir := filepath.Join(t.TempDir(), "schema")

	code, out, errOut := runCLI(t, srv, cfg, "schema", "export", "-o", outDir, "--json")
	if code != 0 {
		t.Fatalf("schema export 应成功：%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "article.yaml") {
		t.Fatalf("export 输出应列出文件：%s", out)
	}

	exported, err := os.ReadFile(filepath.Join(outDir, "article.yaml"))
	if err != nil {
		t.Fatalf("读导出文件：%v", err)
	}
	for _, want := range []string{
		"slug: article", "name: 文章", "kind: collection",
		"field_type: media", "field_type: relation", "asset_types:",
	} {
		if !strings.Contains(string(exported), want) {
			t.Fatalf("导出文件缺少 %q：\n%s", want, exported)
		}
	}

	// 原样导入：全部 noop，一个写请求都不能有
	code, out, errOut = runCLI(t, srv, cfg, "schema", "import", outDir, "--json")
	if code != 0 {
		t.Fatalf("schema import 应成功：%d stderr=%s", code, errOut)
	}
	var result schemaImportResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("import 输出不是 JSON：%v\n%s", err, out)
	}
	if result.Created != 0 || result.Updated != 0 || result.Deleted != 0 {
		t.Fatalf("无差异时不应有变更：%+v", result)
	}
	if result.Unchanged == 0 {
		t.Fatalf("应记录 unchanged 项：%+v", result)
	}
	if posts := f.requestsOfExact("POST", "/admin/api/v1/content/schemas"); len(posts) != 0 {
		t.Fatalf("无差异时不应 POST：%d 次", len(posts))
	}
	if puts := f.requestsOf("PUT", "/admin/api/v1/content/schemas"); len(puts) != 0 {
		t.Fatalf("无差异时不应 PUT：%d 次", len(puts))
	}

	// 改一个字段的 label → 只发字段级 PUT，且只带改动项
	modified := strings.Replace(string(exported), "label: 标题", "label: 新标题", 1)
	if modified == string(exported) {
		t.Fatal("测试用替换没命中，导出内容变了？")
	}
	articlePath := filepath.Join(outDir, "article.yaml")
	if err := os.WriteFile(articlePath, []byte(modified), 0o644); err != nil {
		t.Fatalf("写回文件：%v", err)
	}
	code, out, errOut = runCLI(t, srv, cfg, "schema", "import", outDir, "--json")
	if code != 0 {
		t.Fatalf("schema import（有差异）应成功：%d stderr=%s", code, errOut)
	}
	puts := f.requestsOf("PUT", "/admin/api/v1/content/schemas/schema-article/fields/field-1")
	if len(puts) != 1 {
		t.Fatalf("应发出 1 次字段 PUT，实际 %d 次", len(puts))
	}
	if len(puts[0].Body) != 1 || puts[0].Body["label"] != "新标题" {
		t.Fatalf("字段 patch 应只含 label：%v", puts[0].Body)
	}
	if got := f.schemaOf("schema-article"); got.Fields[0].Label != "新标题" {
		t.Fatalf("服务端 label 未更新：%s", got.Fields[0].Label)
	}
}

// TestSchemaImportCreateAndPrune 新建模型（POST schema + POST fields）与 --prune 删字段。
func TestSchemaImportCreateAndPrune(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	// 新建一个模型
	newSchema := `name: 单页
slug: page
kind: single
versioning_enabled: false
is_active: true
sort_order: 5
fields:
  - name: header
    label: 页头
    field_type: text
    sort_order: 1
`
	dir := t.TempDir()
	path := mustWriteFile(t, dir, "page.yaml", newSchema)

	code, out, errOut := runCLI(t, srv, cfg, "schema", "import", path, "--json")
	if code != 0 {
		t.Fatalf("schema import（新建）应成功：%d stderr=%s", code, errOut)
	}
	var result schemaImportResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("输出不是 JSON：%v", err)
	}
	if result.Created != 2 { // 1 个模型 + 1 个字段
		t.Fatalf("应新建 1 模型 + 1 字段，实际 %d", result.Created)
	}
	if posts := f.requestsOfExact("POST", "/admin/api/v1/content/schemas"); len(posts) != 1 {
		t.Fatalf("应发出 1 次模型 POST，实际 %d", len(posts))
	}

	// --dry-run 不写入
	drySchema := strings.Replace(newSchema, "slug: page", "slug: page2", 1)
	dryPath := mustWriteFile(t, dir, "page2.yaml", drySchema)
	before := f.totalRequests()
	code, out, errOut = runCLI(t, srv, cfg, "schema", "import", dryPath, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("--dry-run 应成功：%d stderr=%s", code, errOut)
	}
	if f.totalRequests() <= before {
		t.Fatalf("--dry-run 仍然要读（列表 / 详情）才能算差异")
	}
	if posts := f.requestsOfExact("POST", "/admin/api/v1/content/schemas"); len(posts) != 1 {
		t.Fatalf("--dry-run 不应再发 POST，实际 %d 次", len(posts))
	}
	if !strings.Contains(out, "create") {
		t.Fatalf("--dry-run 应打印将发生的变更：%s", out)
	}

	// --prune：文件里没有的字段会被删掉（不带 --prune 则保留）
	pruneFile := `name: 文章
slug: article
kind: collection
versioning_enabled: true
is_active: true
sort_order: 1
fields:
  - name: title
    label: 标题
    field_type: text
    sort_order: 1
`
	fullDir := t.TempDir()
	prunePath := mustWriteFile(t, fullDir, "article.yaml", pruneFile)

	code, out, errOut = runCLI(t, srv, cfg, "schema", "import", prunePath, "--json")
	if code != 0 {
		t.Fatalf("import（不 prune）应成功：%d stderr=%s", code, errOut)
	}
	if dels := f.requestsOf("DELETE", "/admin/api/v1/content/schemas/schema-article/fields/"); len(dels) != 0 {
		t.Fatalf("不带 --prune 不应删字段，实际 %d 次", len(dels))
	}
	if !strings.Contains(out, `"action": "keep"`) {
		t.Fatalf("应报告被保留的远端字段：%s", out)
	}

	code, out, errOut = runCLI(t, srv, cfg, "schema", "import", prunePath, "--prune", "--json")
	if code != 0 {
		t.Fatalf("import（prune）应成功：%d stderr=%s", code, errOut)
	}
	dels := f.requestsOf("DELETE", "/admin/api/v1/content/schemas/schema-article/fields/")
	if len(dels) != 4 { // 原来 5 个字段，文件里只留 title
		t.Fatalf("--prune 应删掉 4 个多余字段，实际 %d 次", len(dels))
	}
	if got := f.schemaOf("schema-article"); len(got.Fields) != 1 || got.Fields[0].Name != "title" {
		t.Fatalf("prune 后应只剩 title：%+v", got.Fields)
	}
}

// TestSchemaExportSplitRoundTrip --split 形态：schema.yaml + fields/*.yaml 也能原样导入。
func TestSchemaExportSplitRoundTrip(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	outDir := filepath.Join(t.TempDir(), "schema")

	code, _, errOut := runCLI(t, srv, cfg, "schema", "export", "-o", outDir, "--split")
	if code != 0 {
		t.Fatalf("schema export --split 应成功：%d stderr=%s", code, errOut)
	}
	for _, want := range []string{
		filepath.Join(outDir, "article", "schema.yaml"),
		filepath.Join(outDir, "article", "fields", "title.yaml"),
		filepath.Join(outDir, "article", "fields", "cover.yaml"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Fatalf("split 导出缺少 %s：%v", want, err)
		}
	}

	code, out, errOut := runCLI(t, srv, cfg, "schema", "import", outDir, "--json")
	if code != 0 {
		t.Fatalf("split 形态 import 应成功：%d stderr=%s", code, errOut)
	}
	if puts := f.requestsOf("PUT", "/admin/api/v1/content/schemas"); len(puts) != 0 {
		t.Fatalf("split 往返不应产生写请求，实际 %d 次", len(puts))
	}
	if posts := f.requestsOfExact("POST", "/admin/api/v1/content/schemas"); len(posts) != 0 {
		t.Fatalf("split 往返不应新建模型，实际 %d 次", len(posts))
	}
	_ = out
}

// TestPullPushRoundTrip pull → 改 frontmatter → push → 幂等（无变更不发 PUT）。
func TestPullPushRoundTrip(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")

	// ── pull ──
	code, out, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir, "--json")
	if code != 0 {
		t.Fatalf("pull 应成功：%d stderr=%s", code, errOut)
	}
	entryPath := filepath.Join(dir, "entry", "article", "entry-1.md")
	raw, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("pull 应写出 %s：%v\n%s", entryPath, err, out)
	}
	content := string(raw)

	// 文件形态检查（PRD §8.4）
	for _, want := range []string{
		"contful:", "id: entry-1", "schema: article", "locale: zh-CN", "status: draft", "version: 1",
		"seo:", "title: 原标题", "sort_weight: 0", "fields:",
		"- asset-1", "schema_id: author", "entry_id: entry-9",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("条目文件缺少 %q：\n%s", want, content)
		}
	}
	// password 不导出明文，只写占位符
	if strings.Contains(content, "s3cret") {
		t.Fatalf("password 明文不应被导出：\n%s", content)
	}
	if !strings.Contains(content, "secret:") {
		t.Fatalf("password 字段应写占位符：\n%s", content)
	}

	// 同步配置
	syncRaw, err := os.ReadFile(filepath.Join(dir, ".contful.yaml"))
	if err != nil {
		t.Fatalf("pull 应写出 .contful.yaml：%v", err)
	}
	if !strings.Contains(string(syncRaw), "slug: article") || !strings.Contains(string(syncRaw), "site_id: site-1") {
		t.Fatalf(".contful.yaml 内容不符：\n%s", syncRaw)
	}

	// ── push（无改动）→ 一个写请求都不能有 ──
	code, out, errOut = runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("push（无改动）应成功：%d stderr=%s", code, errOut)
	}
	var pushed pushResult
	if err := json.Unmarshal([]byte(out), &pushed); err != nil {
		t.Fatalf("push 输出不是 JSON：%v\n%s", err, out)
	}
	if pushed.Unchanged != 1 || pushed.Updated != 0 || pushed.Created != 0 || pushed.Failed != 0 {
		t.Fatalf("无改动时应全部 unchanged：%+v", pushed)
	}
	if puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/"); len(puts) != 0 {
		t.Fatalf("无改动不应发 PUT，实际 %d 次", len(puts))
	}
	if posts := f.requestsOf("POST", "/admin/api/v1/content/entries"); len(posts) != 0 {
		t.Fatalf("无改动不应发 POST，实际 %d 次", len(posts))
	}

	// ── 改 frontmatter 里的一个字段 → push → 恰好 1 次 PUT，且 values 是合并结果 ──
	edited := strings.Replace(content, "\n  title: 标题\n", "\n  title: 改后的标题\n", 1)
	if edited == content {
		t.Fatalf("测试用替换没命中：\n%s", content)
	}
	if err := os.WriteFile(entryPath, []byte(edited), 0o644); err != nil {
		t.Fatalf("写回条目文件：%v", err)
	}

	code, out, errOut = runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("push（有改动）应成功：%d stderr=%s", code, errOut)
	}
	puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")
	if len(puts) != 1 {
		t.Fatalf("应发出 1 次 PUT，实际 %d 次", len(puts))
	}
	values := puts[0].Body["values"].(map[string]any)
	if values["title"] != "改后的标题" {
		t.Fatalf("title 未更新：%v", values["title"])
	}
	if values["body"] != "正文\n第二行\n" {
		t.Fatalf("文件里没写的字段值应保持服务端原样：%v", values["body"])
	}
	if cover, ok := values["cover"].(map[string]any); !ok || cover["asset_ids"] == nil {
		t.Fatalf("media 值应保持：%v", values["cover"])
	}
	// password 占位符绝不覆盖服务端值
	if values["secret"] != "s3cret" {
		t.Fatalf("password 占位符覆盖了服务端值：%v", values["secret"])
	}
	if got := f.entryOf("entry-1"); got.Values["secret"] != "s3cret" {
		t.Fatalf("服务端 password 被改写了：%v", got.Values["secret"])
	}

	// ── 再 push 一次 → 幂等（version 已回写，无新 PUT）──
	putsBefore := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1"))
	code, out, errOut = runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("第二次 push 应成功：%d stderr=%s", code, errOut)
	}
	if putsAfter := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")); putsAfter != putsBefore {
		t.Fatalf("第二次 push 不应再发 PUT（幂等），%d → %d", putsBefore, putsAfter)
	}
	rewritten, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("读回条目文件：%v", err)
	}
	// 回写后的文件必须仍是「完整条目形态」：fields 段（含改后的 title）+ 正文区都在
	if !strings.Contains(string(rewritten), "title: 改后的标题") {
		t.Fatalf("回写后 fields.title 丢了（push 回写只写 contful/正文 = 真实缺陷）：\n%s", rewritten)
	}
	if !strings.Contains(string(rewritten), "fields:") {
		t.Fatalf("回写后 fields: 段整段丢失：\n%s", rewritten)
	}
	// v1.9.1 ④：内容更新也会让 version 递增（admin 的 applyEntryContentFields，
	// 假服务端照抄同一口径）→ 改过一次 title 后回写的 version 应为 2，
	// 且必须等于服务端当前值（不是本地凭空编的数字）。
	if got := f.entryOf("entry-1").Version; got != 2 {
		t.Fatalf("服务端 version = %d, want 2（内容更新 +1）", got)
	}
	if !strings.Contains(string(rewritten), "version: 2") {
		t.Fatalf("回写的 version 应取服务端最新值（内容更新后为 2）：\n%s", rewritten)
	}
	if !strings.Contains(string(rewritten), "updated_time:") {
		t.Fatalf("回写应带上服务端的 updated_time：\n%s", rewritten)
	}
}

// TestPushDryRunAndConflict push 的 --dry-run 与 version 冲突（--force 才覆盖）。
func TestPushDryRunAndConflict(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")

	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
		t.Fatalf("pull 应成功：%d %s", code, errOut)
	}
	entryPath := filepath.Join(dir, "entry", "article", "entry-1.md")
	raw, _ := os.ReadFile(entryPath)
	edited := strings.Replace(string(raw), "\n  title: 标题\n", "\n  title: 新标题\n", 1)
	if err := os.WriteFile(entryPath, []byte(edited), 0o644); err != nil {
		t.Fatalf("写回条目文件：%v", err)
	}

	// --dry-run：报 update 但不发 PUT
	code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("push --dry-run 应成功：%d %s", code, errOut)
	}
	if puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/"); len(puts) != 0 {
		t.Fatalf("--dry-run 不应发 PUT，实际 %d 次", len(puts))
	}
	if !strings.Contains(out, `"action": "update"`) {
		t.Fatalf("--dry-run 应报告 update：%s", out)
	}

	// 远端被改（version 变大）→ 文件里的 version 落后 → 拒绝
	f.mu.Lock()
	f.entries["entry-1"].Version = 9
	f.mu.Unlock()

	code, out, errOut = runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code == 0 {
		t.Fatalf("version 冲突应失败（非 0 退出码）")
	}
	if !strings.Contains(out, `"action": "error"`) && !strings.Contains(errOut, "version") {
		t.Fatalf("应报告 version 冲突：out=%s err=%s", out, errOut)
	}
	if !strings.Contains(errOut, "先 `contful pull`") {
		t.Fatalf("冲突提示应引导先 pull：%s", errOut)
	}

	// --force 覆盖
	code, _, errOut = runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--force", "--json")
	if code != 0 {
		t.Fatalf("--force 应成功：%d %s", code, errOut)
	}
	if got := f.entryOf("entry-1"); got.Values["title"] != "新标题" {
		t.Fatalf("--force 后应覆盖：%v", got.Values["title"])
	}
}

// TestPushCreatesNewEntry 文件里没有 contful.id → 新建，并把新 id 回写进文件。
func TestPushCreatesNewEntry(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := t.TempDir()

	newEntry := `---
contful:
  schema: article
  locale: zh-CN
  status: draft
seo:
  title: 新文章
sort_weight: 2
fields:
  title: 新文章
  cover:
    - asset-1
---

正文内容
`
	path := mustWriteFile(t, dir, "new-entry.md", newEntry)

	code, out, errOut := runCLI(t, srv, cfg, "push", path, "--json")
	if code != 0 {
		t.Fatalf("push（新建）应成功：%d stderr=%s", code, errOut)
	}
	posts := f.requestsOf("POST", "/admin/api/v1/content/entries")
	if len(posts) != 1 {
		t.Fatalf("应发出 1 次 POST，实际 %d 次", len(posts))
	}
	body := posts[0].Body
	if body["schema_id"] != "schema-article" {
		t.Fatalf("schema slug 应解析成 id：%v", body["schema_id"])
	}
	values := body["values"].(map[string]any)
	if values["title"] != "新文章" {
		t.Fatalf("title 不符：%v", values["title"])
	}
	if values["body"] != "正文内容\n" {
		t.Fatalf("正文应写进 body 字段：%#v", values["body"])
	}
	if cover, ok := values["cover"].(map[string]any); !ok || cover["asset_ids"] == nil {
		t.Fatalf("media 裸数组应被包装：%v", values["cover"])
	}

	// 新 id 必须回写（否则下次 push 会重复创建）
	rewritten, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读回文件：%v", err)
	}
	if !strings.Contains(string(rewritten), "id: entry-2") {
		t.Fatalf("新建后应把 id 回写进文件：\n%s", rewritten)
	}
	if !strings.Contains(out, "entry-2") {
		t.Fatalf("输出应包含新 id：%s", out)
	}

	// 再 push 一次 → 不再新建
	code, _, errOut = runCLI(t, srv, cfg, "push", path, "--json")
	if code != 0 {
		t.Fatalf("第二次 push 应成功：%d %s", code, errOut)
	}
	if posts := f.requestsOf("POST", "/admin/api/v1/content/entries"); len(posts) != 1 {
		t.Fatalf("第二次 push 不应再新建，实际 POST %d 次", len(posts))
	}
}

// TestPullLocaleFilter pull 的 --locale 过滤与 <schema> 参数形式。
func TestPullLocaleFilter(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")

	code, out, errOut := runCLI(t, srv, cfg, "pull", "article", "--locale", "zh-CN", "-o", dir, "--json")
	if code != 0 {
		t.Fatalf("pull <schema> 应成功：%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "entries") {
		t.Fatalf("pull 输出应含统计：%s", out)
	}
	lists := f.requestsOf("GET", "/admin/api/v1/content/entries")
	if len(lists) == 0 || !strings.Contains(lists[0].Query, "locale=zh-CN") {
		t.Fatalf("--locale 应作为查询参数发出：%+v", lists)
	}
	if !strings.Contains(lists[0].Query, "schema_id=schema-article") {
		t.Fatalf("应按 schema_id 过滤：%q", lists[0].Query)
	}
}

// TestSchemaReexportIsByteIdentical 导出 → 导入 → 再导出，**字节完全一致**（git diff 必须为空）。
//
// 这是 §15.1 E4 对 yamlfs 的硬要求：文件里不带服务端字段（created_time 等）、
// map 键序稳定、config/validation 原样透传不丢精度。任何一处漂移都会在
// `git diff` 里表现为噪声，进而破坏「import 是 schema 唯一写入路径」的工作流。
func TestSchemaReexportIsByteIdentical(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dirA := filepath.Join(t.TempDir(), "schema-a")
	dirB := filepath.Join(t.TempDir(), "schema-b")

	if code, _, errOut := runCLI(t, srv, cfg, "schema", "export", "-o", dirA); code != 0 {
		t.Fatalf("第一次 export 应成功：%d %s", code, errOut)
	}
	first, err := os.ReadFile(filepath.Join(dirA, "article.yaml"))
	if err != nil {
		t.Fatalf("读第一次导出：%v", err)
	}

	// 未做任何修改 → 第二次导出的字节必须与第一次完全相同
	if code, _, errOut := runCLI(t, srv, cfg, "schema", "export", "-o", dirB); code != 0 {
		t.Fatalf("第二次 export 应成功：%d %s", code, errOut)
	}
	second, err := os.ReadFile(filepath.Join(dirB, "article.yaml"))
	if err != nil {
		t.Fatalf("读第二次导出：%v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("两次导出字节不一致：\n--- 第一次 ---\n%s\n--- 第二次 ---\n%s", first, second)
	}

	// 改 label → import 写回服务端 → 再导出：字节应与「改后的文件」完全一致
	modified := strings.Replace(string(first), "label: 标题", "label: 新标题", 1)
	if modified == string(first) {
		t.Fatal("测试用替换没命中，导出内容变了？")
	}
	articlePath := filepath.Join(dirA, "article.yaml")
	if err := os.WriteFile(articlePath, []byte(modified), 0o644); err != nil {
		t.Fatalf("写回文件：%v", err)
	}
	if code, _, errOut := runCLI(t, srv, cfg, "schema", "import", articlePath); code != 0 {
		t.Fatalf("import 应成功：%d %s", code, errOut)
	}

	dirC := filepath.Join(t.TempDir(), "schema-c")
	if code, _, errOut := runCLI(t, srv, cfg, "schema", "export", "-o", dirC); code != 0 {
		t.Fatalf("import 后 export 应成功：%d %s", code, errOut)
	}
	third, err := os.ReadFile(filepath.Join(dirC, "article.yaml"))
	if err != nil {
		t.Fatalf("读第三次导出：%v", err)
	}
	if string(third) != modified {
		t.Fatalf("import → 再导出后字节漂移：\n--- 期望（改后的文件）---\n%s\n--- 实际 ---\n%s", modified, third)
	}
}

// TestPullEmptyValuesIsStable 边界：values 为空的条目不该被写成空文件，
// 且 pull → push 仍然幂等（无变更不发 PUT）。
func TestPullEmptyValuesIsStable(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")

	// 灌一个 values 为空的条目（例如 schema 字段全被删掉 / 新建后从未填过值）
	f.mu.Lock()
	f.entries["entry-empty"] = &api.Entry{
		ID:          "entry-empty",
		SchemaID:    "schema-article",
		SiteID:      f.siteID,
		Locale:      "zh-CN",
		Status:      "draft",
		Version:     1,
		CreatedTime: "2026-01-01T00:00:00Z",
		UpdatedTime: "2026-01-01T00:00:00Z",
	}
	f.mu.Unlock()

	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
		t.Fatalf("pull 应成功：%d %s", code, errOut)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "entry", "article", "entry-empty.md"))
	if err != nil {
		t.Fatalf("空 values 的条目也应被导出成文件：%v", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		t.Fatal("导出文件不该是空文件")
	}
	// 文件必须仍是合法 frontmatter（能被重新解析 + 拿到 id）
	for _, want := range []string{"contful:", "id: entry-empty", "schema: article", "status: draft"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("空 values 的文件缺少 %q：\n%s", want, raw)
		}
	}

	// push 回去：没有差异 → 不发 PUT
	before := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/"))
	code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("push 应成功：%d %s", code, errOut)
	}
	if after := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/")); after != before {
		t.Fatalf("空 values 的条目不该产生 PUT：%d → %d", before, after)
	}
	if !strings.Contains(out, `"unchanged": 2`) {
		t.Fatalf("两个条目都应是 unchanged：%s", out)
	}
}

// TestSchemaImportSiteConflict import 前的站点冲突本地拦截（import 走 rawapi，不走 pkg/api 的检查）。
func TestSchemaImportSiteConflict(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	newSchema := "name: 单页\nslug: page\nkind: single\nfields:\n  - name: header\n    label: 页头\n    field_type: text\n"
	path := mustWriteFile(t, t.TempDir(), "page.yaml", newSchema)

	code, _, errOut := runCLI(t, srv, cfg, "schema", "import", path, "--site", "site-2")
	if code != 1 {
		t.Fatalf("站点冲突应退出码 1，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(errOut, "site mismatch") {
		t.Fatalf("冲突文案不符：%s", errOut)
	}
	// 一次写请求都不能发出去
	if posts := f.requestsOfExact("POST", "/admin/api/v1/content/schemas"); len(posts) != 0 {
		t.Fatalf("站点冲突时不应发 POST，实际 %d 次", len(posts))
	}
	if puts := f.requestsOf("PUT", "/admin/api/v1/content/schemas"); len(puts) != 0 {
		t.Fatalf("站点冲突时不应发 PUT，实际 %d 次", len(puts))
	}
}

// TestSchemaImportClearDiffConverges import 必须**收敛**：同一个文件重复 import，
// 第二次不能产生任何写请求（PRD §8.5 的"仅当字段差异存在时"）。
//
// 边界场景：文件里**删掉**了服务端已有的 draft_autosave_interval / field.config。
//
// v1.9.3（方案 B）起两类清空**都能表达**，统一用 `null`：
//   - `config/validation/display` → 发 `null`，admin 落 `{}`（列 NOT NULL）；
//   - `draft_autosave_interval` → 发 `null`，admin 落 NULL。
//
// 所以第一次 import 必须**真的清掉**这两个值，第二次必须零 PUT。
//
// v1.9.1 的 workaround（`draft_autosave_interval` 清不掉 → 不进 patch、只记 kept）已撤销。
func TestSchemaImportClearDiffConverges(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	interval := 30
	f.mu.Lock()
	f.schemas["schema-article"].DraftAutosaveInterval = &interval
	f.schemas["schema-article"].Fields[2].Config = map[string]any{
		"media": map[string]any{"multiple": true},
	}
	f.mu.Unlock()

	// 文件里刻意不带 draft_autosave_interval，也不带 cover 的 config（= 用户清空）
	doc := `name: 文章
slug: article
kind: collection
versioning_enabled: true
is_active: true
sort_order: 1
fields:
  - name: title
    label: 标题
    field_type: text
    sort_order: 1
  - name: cover
    label: 封面
    field_type: media
    sort_order: 3
`
	path := mustWriteFile(t, t.TempDir(), "article.yaml", doc)

	if code, _, errOut := runCLI(t, srv, cfg, "schema", "import", path, "--json"); code != 0 {
		t.Fatalf("第一次 import 应成功：%d %s", code, errOut)
	}
	putsAfterFirst := len(f.requestsOf("PUT", "/admin/api/v1/content/schemas"))

	// config 必须真的被清空（admin 侧落 `{}`，NOT NULL 列落不了 NULL）
	if got := f.schemaOf("schema-article"); len(got.Fields[2].Config) != 0 {
		t.Fatalf("cover 的 config 应被清空，实际：%v", got.Fields[2].Config)
	}
	// draft_autosave_interval 现在也清得掉（发 null → 落 NULL）
	if got := f.schemaOf("schema-article"); got.DraftAutosaveInterval != nil {
		t.Fatalf("draft_autosave_interval 应被清空成 NULL，实际：%v", *got.DraftAutosaveInterval)
	}
	if puts := f.requestsOfExact("PUT", "/admin/api/v1/content/schemas/schema-article"); len(puts) != 1 {
		t.Fatalf("第一次 import 应只发 1 次 schema PUT（字段级另算），实际 %d 次", len(puts))
	}
	// 那次 PUT 的请求体里，清空必须是 null（不是 0、不是空串）
	putBody := f.requestsOfExact("PUT", "/admin/api/v1/content/schemas/schema-article")[0].Body
	value, present := putBody["draft_autosave_interval"]
	if !present || value != nil {
		t.Fatalf("清空应发 null（present=%v value=%v），实际请求体：%v", present, value, putBody)
	}

	if code, _, errOut := runCLI(t, srv, cfg, "schema", "import", path, "--json"); code != 0 {
		t.Fatalf("第二次 import 应成功：%d %s", code, errOut)
	}
	putsAfterSecond := len(f.requestsOf("PUT", "/admin/api/v1/content/schemas"))
	if putsAfterSecond != putsAfterFirst {
		t.Fatalf("重复 import 不收敛：又发了 %d 次 PUT",
			putsAfterSecond-putsAfterFirst)
	}
}

// TestPushExplicitNullClearsAndConverges push 文件里写显式 null 时：
// ① 必须真的清空（服务端 `cleared := value == nil` → 不落 entry_values 行）；
// ② 再 push 一次必须零 PUT（收敛）。
//
// 服务端清空后远端响应里**不再有这个 key**，而文件里是 `cover: null` —— 二者形态不同，
// 靠「push 成功后把远端形态回写进文件」这一步收敛（否则会每次 push 都发同一个 PUT）。
func TestPushExplicitNullClearsAndConverges(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")

	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
		t.Fatalf("pull 应成功：%d %s", code, errOut)
	}
	entryPath := filepath.Join(dir, "entry", "article", "entry-1.md")
	raw, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("读条目文件：%v", err)
	}
	// 把 cover 整段替换成显式 null（用户手写「清空这个字段」）
	edited := replaceCoverWithNull(t, string(raw))
	if err := os.WriteFile(entryPath, []byte(edited), 0o644); err != nil {
		t.Fatalf("写回条目文件：%v", err)
	}

	code, _, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("push（显式 null）应成功：%d stderr=%s", code, errOut)
	}
	puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")
	if len(puts) != 1 {
		t.Fatalf("应发出 1 次 PUT，实际 %d 次", len(puts))
	}
	if got := f.entryOf("entry-1"); got.Values["cover"] != nil {
		t.Fatalf("显式 null 应清空 cover：%v", got.Values["cover"])
	}
	if got := f.entryOf("entry-1"); got.Values["title"] != "标题" {
		t.Fatalf("未提及的字段应保留：%v", got.Values["title"])
	}

	// 收敛：再 push 一次不能有新的 PUT
	code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("第二次 push 应成功：%d stderr=%s", code, errOut)
	}
	if again := f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1"); len(again) != 1 {
		t.Fatalf("显式 null 清空后不收敛：又发了 %d 次 PUT\n%s", len(again)-1, out)
	}
}

// replaceCoverWithNull 把条目文件里 cover 的 media 列表替换成 `cover: null`。
func replaceCoverWithNull(t *testing.T, content string) string {
	t.Helper()
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	skip := false
	replaced := false
	for _, line := range lines {
		if skip {
			// 列表项（缩进更深）连同一起丢掉
			if strings.HasPrefix(line, "      - ") || strings.HasPrefix(line, "    - ") {
				continue
			}
			skip = false
		}
		if strings.TrimSpace(line) == "cover:" {
			out = append(out, "  cover: null")
			skip = true
			replaced = true
			continue
		}
		out = append(out, line)
	}
	if !replaced {
		t.Fatalf("测试用替换没命中（文件里没有 cover 列表）：\n%s", content)
	}
	return strings.Join(out, "\n")
}

// TestPullPushSurvivesBodyFieldRemoved 端到端：模型删掉 body 字段后，存量条目
// （values 里还有 body）必须仍能 pull → push 往返，且 `push --all` 不失败。
//
// 回归 BUG-1：原来 pull 会把孤儿 body 写进 Markdown 正文区，push 时 ToValues
// 以「schema has no body field」拒绝 → 该模型下所有带 body 值的条目整批失败。
func TestPullPushSurvivesBodyFieldRemoved(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")

	// 模拟「模型删掉了 body 字段、条目的 values 没被清洗」
	f.mu.Lock()
	fields := f.schemas["schema-article"].Fields[:0:0]
	for _, field := range f.schemas["schema-article"].Fields {
		if field.Name != "body" {
			fields = append(fields, field)
		}
	}
	f.schemas["schema-article"].Fields = fields
	f.mu.Unlock()

	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
		t.Fatalf("pull 应成功：%d %s", code, errOut)
	}
	entryPath := filepath.Join(dir, "entry", "article", "entry-1.md")
	raw, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("读条目文件：%v", err)
	}
	// 孤儿 body 必须留在 fields 里（不能搬到正文区 —— 否则 push 会拒绝）
	if !strings.Contains(string(raw), "body:") {
		t.Fatalf("孤儿 body 值应保留在 fields 里：\n%s", raw)
	}

	code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("push --all 不应失败：%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"failed": 0`) {
		t.Fatalf("不应有失败文件：%s", out)
	}
	if puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/"); len(puts) != 0 {
		t.Fatalf("无变更不应发 PUT：%d 次", len(puts))
	}
}

// TestPushWriteBackKeepsFieldsSection push 成功后回写本地文件，**不能丢 fields 段**
// （真实联调缺陷：admin 的 POST/PUT 响应 values 恒为空 → 若拿它当文件来源，
// `fields:` 整段连带正文都会被写空，只有 contful + sort_weight 的壳）。
//
// 验收口径（team-lead 联调要求）：
//   - 回写后的文件与「pull 该条目」得到的文件**逐字节一致**（同一 EncodeEntry 源）；
//   - fields.title 是新值、body 仍在 Markdown 正文区；
//   - 再 push 一次 → unchanged: 1（幂等）。
func TestPushWriteBackKeepsFieldsSection(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")
	verifyDir := filepath.Join(t.TempDir(), "verify")

	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
		t.Fatalf("pull 应成功：%d %s", code, errOut)
	}
	entryPath := filepath.Join(dir, "entry", "article", "entry-1.md")
	raw, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("读条目文件：%v", err)
	}
	edited := strings.Replace(string(raw), "\n  title: 标题\n", "\n  title: 改后的标题\n", 1)
	if edited == string(raw) {
		t.Fatalf("测试用替换没命中：\n%s", raw)
	}
	if err := os.WriteFile(entryPath, []byte(edited), 0o644); err != nil {
		t.Fatalf("写回条目文件：%v", err)
	}

	code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("push 应成功：%d stderr=%s", code, errOut)
	}
	var pushed pushResult
	if err := json.Unmarshal([]byte(out), &pushed); err != nil {
		t.Fatalf("push 输出不是 JSON：%v\n%s", err, out)
	}
	if pushed.Updated != 1 || pushed.Failed != 0 {
		t.Fatalf("应更新 1 条、零失败：%+v", pushed)
	}

	rewritten, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("读回条目文件：%v", err)
	}
	// ① fields 段必须还在，且 title 是新值
	if !strings.Contains(string(rewritten), "\nfields:\n") {
		t.Fatalf("回写后 fields: 段消失：\n%s", rewritten)
	}
	if !strings.Contains(string(rewritten), "title: 改后的标题") {
		t.Fatalf("回写后 fields.title 不是新值：\n%s", rewritten)
	}
	// ② body 仍在 Markdown 正文区（分隔线之后），不是被搬进 fields 或丢掉
	body := rewritten[strings.LastIndex(string(rewritten), "\n---\n"):]
	if !strings.Contains(string(body), "正文") {
		t.Fatalf("回写后正文区丢了：\n%s", rewritten)
	}
	if strings.Contains(string(rewritten), "body:") {
		t.Fatalf("body 应留在正文区而不是 fields：\n%s", rewritten)
	}
	// ③ 与「pull 该条目」的文件逐字节一致
	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", verifyDir); code != 0 {
		t.Fatalf("第二次 pull 应成功：%d %s", code, errOut)
	}
	fresh, err := os.ReadFile(filepath.Join(verifyDir, "entry", "article", "entry-1.md"))
	if err != nil {
		t.Fatalf("读第二次 pull 的文件：%v", err)
	}
	if string(fresh) != string(rewritten) {
		t.Fatalf("push 回写的文件与 pull 得到的文件不一致：\n--- push 回写 ---\n%s\n--- pull ---\n%s",
			rewritten, fresh)
	}

	// ④ 幂等：再 push 一次 → unchanged: 1，零 PUT
	code, out, errOut = runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("第二次 push 应成功：%d stderr=%s", code, errOut)
	}
	var pushed2 pushResult
	if err := json.Unmarshal([]byte(out), &pushed2); err != nil {
		t.Fatalf("第二次 push 输出不是 JSON：%v\n%s", err, out)
	}
	if pushed2.Unchanged != 1 || pushed2.Updated != 0 {
		t.Fatalf("第二次 push 应 unchanged:1：%+v", pushed2)
	}
}

// TestPushWriteBackAfterClearMatchesPull 「清空 + 回写」这条组合路径上的同源校验。
//
// TestPushWriteBackKeepsFieldsSection 走的是「改值」；这里补另一条 patch 形态：
// 文件里写 `cover: null`（清空）→ 服务端清空后响应里**没有**该 key → 回写必须与
// 「重新 pull」逐字节一致，且不能不幂等地把 cover 又变回 null（否则每次 push 都发 PUT）。
// 两种形态共用 writeBackEntry，任何一处走回 POST/PUT 响应都会在这里暴露。
func TestPushWriteBackAfterClearMatchesPull(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")
	verifyDir := filepath.Join(t.TempDir(), "verify")

	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
		t.Fatalf("pull 应成功：%d %s", code, errOut)
	}
	entryPath := filepath.Join(dir, "entry", "article", "entry-1.md")
	raw, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("读条目文件：%v", err)
	}
	// 一次改动里同时含改值（title）与清空（cover: null）两种 patch 形态
	edited := strings.Replace(string(raw), "\n  title: 标题\n", "\n  title: 清空探针\n", 1)
	edited = replaceCoverWithNull(t, edited)
	if err := os.WriteFile(entryPath, []byte(edited), 0o644); err != nil {
		t.Fatalf("写回条目文件：%v", err)
	}

	if code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json"); code != 0 {
		t.Fatalf("push 应成功：%d stderr=%s\n%s", code, errOut, out)
	}
	afterPush, err := os.ReadFile(entryPath)
	if err != nil {
		t.Fatalf("读回条目文件：%v", err)
	}
	if !strings.Contains(string(afterPush), "fields:") {
		t.Fatalf("回写后 fields: 段消失：\n%s", afterPush)
	}
	if !strings.Contains(string(afterPush), "title: 清空探针") {
		t.Fatalf("回写后 fields.title 不是新值：\n%s", afterPush)
	}
	if strings.Contains(string(afterPush), "cover:") {
		t.Fatalf("已清空的 cover 不该被回写成 null/空值：\n%s", afterPush)
	}

	// 与「重新 pull」逐字节一致
	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", verifyDir); code != 0 {
		t.Fatalf("第二次 pull 应成功：%d %s", code, errOut)
	}
	repulled, err := os.ReadFile(filepath.Join(verifyDir, "entry", "article", "entry-1.md"))
	if err != nil {
		t.Fatalf("读重新 pull 的文件：%v", err)
	}
	if string(afterPush) != string(repulled) {
		t.Fatalf("清空+回写后的文件与 pull 不同源：\n--- push 回写 ---\n%s\n--- 重新 pull ---\n%s", afterPush, repulled)
	}

	// 再 push 一次必须幂等（清空形态不能陷入「文件 null vs 远端无 key」的循环）
	before := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/"))
	if code, _, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json"); code != 0 {
		t.Fatalf("第二次 push 应成功：%d %s", code, errOut)
	}
	if after := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/")); after != before {
		t.Fatalf("回写后第二次 push 不幂等：%d → %d 次 PUT", before, after)
	}
}

// TestPushUpdatedTimeConflict push 的并发编辑检测（PRD §8.4「updated_time + version 双向比对」）。
//
// 背景：v1.9.1 之前 version 只在发布/取消发布时递增（内容编辑不动 version），
// 别人在 Console 改同一字段不会动 version → 只比 version 就是 last-write-wins。
// v1.9.1 起内容更新也会 version++，但「只改 status」的写入仍然不动 version ——
// updated_time 这一项必须保留。
// 6 段断言（team-lead 要求 + QA 复核补充）：
//
//	①并发编辑 → 拒绝：退出码 1、failed:1、零 PUT、错误含 updated_time 与两个时间原文
//	②--dry-run 同场景也必须拒绝（检查在 dry-run 提前返回之前，不能静默漏报）
//	③--force 放行 → 写入 → 回写新 updated_time → 再 push unchanged:1 零 PUT（幂等）
//	④文件里 updated_time 是手写文本（非 RFC3339）→ 放行、不假冲突，并在 Detail 留痕
//	⑤拒绝时本地文件字节不变（冲突分支绝不触碰 writeBackEntry）
//	⑥拒绝不中断批量（push --all 一坏一好：好的照常更新，坏的 failed:1，退出码 1）
func TestPushUpdatedTimeConflict(t *testing.T) {
	// 把服务端的 updated_time 拨大 —— 模拟「别人在 Console 改了这条」
	staleRemote := func(f *fakeAdmin, id string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.entries[id].UpdatedTime = "2026-09-09T09:09:09Z"
	}
	// 每个子场景都要重新 pull + 改 title（有真实差异才谈得上「要不要覆盖」）
	setup := func(t *testing.T) (*fakeAdmin, *httptest.Server, string, string, string) {
		t.Helper()
		f := newFakeAdmin(t)
		srv := newTestServer(t, f)
		cfg := filepath.Join(t.TempDir(), "config.yaml")
		dir := filepath.Join(t.TempDir(), "content")
		if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
			t.Fatalf("pull 应成功：%d %s", code, errOut)
		}
		path := filepath.Join(dir, "entry", "article", "entry-1.md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读条目文件：%v", err)
		}
		edited := strings.Replace(string(raw), "\n  title: 标题\n", "\n  title: 本地改的\n", 1)
		if edited == string(raw) {
			t.Fatalf("测试用替换没命中：\n%s", raw)
		}
		if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
			t.Fatalf("写回条目文件：%v", err)
		}
		return f, srv, cfg, dir, path
	}

	// ① 并发编辑 → 拒绝
	t.Run("rejects-stale-updated-time", func(t *testing.T) {
		f, srv, cfg, dir, path := setup(t)
		staleRemote(f, "entry-1")
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read: %v", err)
		}

		code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
		if code != 1 {
			t.Fatalf("updated_time 冲突应退出码 1，实际 %d（out=%s err=%s）", code, out, errOut)
		}
		// 错误文案必须点明判据 + 两个时间原文（用户唯一线索）
		// 文件里的时间来自 pull（种子里 entry-1 的 updated_time = 2026-05-20T14:22:00Z）
		for _, want := range []string{"updated_time", "2026-09-09T09:09:09Z", "2026-05-20T14:22:00Z"} {
			if !strings.Contains(errOut, want) {
				t.Fatalf("错误文案缺 %q：%s", want, errOut)
			}
		}
		if puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/"); len(puts) != 0 {
			t.Fatalf("冲突时不应发 PUT，实际 %d 次", len(puts))
		}
		var result pushResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("push 输出不是 JSON：%v\n%s", err, out)
		}
		if result.Failed != 1 || result.Updated != 0 {
			t.Fatalf("应 failed:1 / updated:0：%+v", result)
		}
		// ⑤ 拒绝时本地文件必须字节不变（不能被服务端形态回写覆盖）
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if string(before) != string(after) {
			t.Fatalf("冲突拒绝时不该改本地文件：\n--- before ---\n%s\n--- after ---\n%s", before, after)
		}
	})

	// ② --dry-run 也必须报冲突（检查在 dry-run 提前返回之前）
	t.Run("dry-run-also-reports", func(t *testing.T) {
		f, srv, cfg, dir, _ := setup(t)
		staleRemote(f, "entry-1")

		code, _, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--dry-run", "--json")
		if code != 1 {
			t.Fatalf("--dry-run 也必须报冲突（退出码 1），实际 %d（err=%s）", code, errOut)
		}
		if !strings.Contains(errOut, "updated_time") {
			t.Fatalf("dry-run 的冲突文案应含 updated_time：%s", errOut)
		}
		if puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/"); len(puts) != 0 {
			t.Fatalf("--dry-run 不应发 PUT，实际 %d 次", len(puts))
		}
	})

	// ③ --force 放行后仍幂等
	t.Run("force-then-idempotent", func(t *testing.T) {
		f, srv, cfg, dir, _ := setup(t)
		staleRemote(f, "entry-1")

		if code, _, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--force", "--json"); code != 0 {
			t.Fatalf("--force 应成功：%d %s", code, errOut)
		}
		if got := f.entryOf("entry-1"); got.Values["title"] != "本地改的" {
			t.Fatalf("--force 应覆盖：%v", got.Values["title"])
		}
		putsBefore := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1"))
		code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
		if code != 0 {
			t.Fatalf("--force 之后的无改动 push 应成功：%d %s", code, errOut)
		}
		if putsAfter := len(f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")); putsAfter != putsBefore {
			t.Fatalf("--force 后应幂等（回写已更新 updated_time），又发了 %d 次 PUT", putsAfter-putsBefore)
		}
		var result pushResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("输出不是 JSON：%v", err)
		}
		if result.Unchanged != 1 {
			t.Fatalf("应 unchanged:1：%+v", result)
		}
	})

	// ④ 文件里 updated_time 非 RFC3339 → 放行 + 留痕
	t.Run("non-rfc3339-skips-check-with-note", func(t *testing.T) {
		f, srv, cfg, dir, path := setup(t)
		staleRemote(f, "entry-1")

		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		handEdited := strings.Replace(string(raw),
			`updated_time: "2026-05-20T14:22:00Z"`, `updated_time: 2026/05/20 14:22`, 1)
		if handEdited == string(raw) {
			t.Fatalf("测试用替换没命中：\n%s", raw)
		}
		if err := os.WriteFile(path, []byte(handEdited), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}

		code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
		if code != 0 {
			t.Fatalf("手写时间文本应放行（不该假冲突）：%d %s", code, errOut)
		}
		var result pushResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("输出不是 JSON：%v\n%s", err, out)
		}
		if result.Updated != 1 || result.Failed != 0 {
			t.Fatalf("应正常更新：%+v", result)
		}
		// 留痕：Detail 里要能看出「为什么没拦住」
		if !strings.Contains(out, "updated_time 非 RFC3339") {
			t.Fatalf("跳过冲突比较时应在 Detail 留痕：%s", out)
		}
		if got := f.entryOf("entry-1"); got.Values["title"] != "本地改的" {
			t.Fatalf("应写入成功：%v", got.Values["title"])
		}
	})

	// ⑥ 一坏一好：好的照常更新，坏的 failed:1，退出码 1
	t.Run("conflict-does-not-abort-batch", func(t *testing.T) {
		f, srv, cfg, dir, _ := setup(t)
		// 再拉一条正常条目（且它没有 updated_time 冲突）
		f.mu.Lock()
		f.entries["entry-2"] = &api.Entry{
			ID: "entry-2", SchemaID: "schema-article", SiteID: f.siteID, Locale: "zh-CN",
			Status: "draft", Version: 1,
			CreatedTime: "2026-01-15T10:30:00Z", UpdatedTime: "2026-06-02T00:00:00Z",
			Values: map[string]any{"title": "第二条"},
		}
		f.mu.Unlock()
		if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
			t.Fatalf("pull 应成功：%d %s", code, errOut)
		}
		// entry-1 本地改 title 但服务端 updated_time 更晚（冲突）；entry-2 正常改 title
		first := filepath.Join(dir, "entry", "article", "entry-1.md")
		second := filepath.Join(dir, "entry", "article", "entry-2.md")
		patchFile := func(path, from, to string) {
			t.Helper()
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			updated := strings.Replace(string(raw), from, to, 1)
			if updated == string(raw) {
				t.Fatalf("替换没命中 %s：\n%s", path, raw)
			}
			if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
				t.Fatalf("write %s: %v", path, err)
			}
		}
		patchFile(first, `title: 标题`, `title: 本地改的`)
		patchFile(second, `title: 第二条`, `title: 第二条也改了`)
		staleRemote(f, "entry-1")

		code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
		if code != 1 {
			t.Fatalf("有一条冲突应退出码 1，实际 %d（out=%s err=%s）", code, out, errOut)
		}
		var result pushResult
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("输出不是 JSON：%v\n%s", err, out)
		}
		if result.Failed != 1 || result.Updated != 1 {
			t.Fatalf("应 failed:1 / updated:1（批量不中断）：%+v", result)
		}
		if got := f.entryOf("entry-2"); got.Values["title"] != "第二条也改了" {
			t.Fatalf("好文件应照常写入：%v", got.Values["title"])
		}
		if got := f.entryOf("entry-1"); got.Values["title"] != "标题" {
			t.Fatalf("冲突的那条不应被覆盖：%v", got.Values["title"])
		}
	})
}

// TestPushUpdatedTimeComparedByInstant 冲突判定必须**按时间值比，不按字符串比**。
//
// 这是「updated_time 纳入冲突检测」最容易回归的一点：文件里的时间同时刻但写法不同
// （`Z` vs `+08:00`、有无小数秒）时，逐字比较会判成「他人改过」→ 用户被假冲突反复
// 要求先 pull，而 pull 完格式又会变回去，永远自愈不了。判定必须走 time.Equal。
func TestPushUpdatedTimeComparedByInstant(t *testing.T) {
	// 文件里换成语义等价、文本不同的写法；服务端仍是 pull 时的值（无人改过）→ 不该冲突
	cases := []struct {
		name string
		line string
	}{
		{name: "同时刻不同时区写法", line: "updated_time: 2026-05-20T22:22:00+08:00"},
		{name: "同时刻带小数秒", line: "updated_time: 2026-05-20T14:22:00.000Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAdmin(t)
			srv := newTestServer(t, f)
			cfg := filepath.Join(t.TempDir(), "config.yaml")
			dir := filepath.Join(t.TempDir(), "content")

			if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
				t.Fatalf("pull 应成功：%d %s", code, errOut)
			}
			path := filepath.Join(dir, "entry", "article", "entry-1.md")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读条目文件：%v", err)
			}
			edited := strings.Replace(string(raw),
				`updated_time: "2026-05-20T14:22:00Z"`, tc.line, 1)
			edited = strings.Replace(edited, "\n  title: 标题\n", "\n  title: 本地改的\n", 1)
			if edited == string(raw) {
				t.Fatalf("测试用替换没命中：\n%s", raw)
			}
			if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
				t.Fatalf("写回条目文件：%v", err)
			}

			code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
			if code != 0 {
				t.Fatalf("同一时刻不该被判成冲突（应按时间值比，不是字符串）：%d %s\n%s",
					code, errOut, out)
			}
			if got := f.entryOf("entry-1"); got.Values["title"] != "本地改的" {
				t.Fatalf("应正常写入：%v", got.Values["title"])
			}
		})
	}
}

// TestPushUpdatedTimeAbsentInFileSkipsCheck 文件里**根本没有** updated_time（手写 md）
// → 跳过该项比较（只按 version），远端很新也不拦，且不留「非 RFC3339」痕迹。
func TestPushUpdatedTimeAbsentInFileSkipsCheck(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	dir := filepath.Join(t.TempDir(), "content")

	if code, _, errOut := runCLI(t, srv, cfg, "pull", "--all", "-o", dir); code != 0 {
		t.Fatalf("pull 应成功：%d %s", code, errOut)
	}
	path := filepath.Join(dir, "entry", "article", "entry-1.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读条目文件：%v", err)
	}
	kept := make([]string, 0, len(strings.Split(string(raw), "\n")))
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "updated_time:") {
			continue // 手工删掉这一行
		}
		kept = append(kept, line)
	}
	edited := strings.Replace(strings.Join(kept, "\n"), "\n  title: 标题\n", "\n  title: 本地改的\n", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatalf("写回条目文件：%v", err)
	}
	// 服务端很新（模拟他人改过），但文件里没有时间可比 → 放行
	f.mu.Lock()
	f.entries["entry-1"].UpdatedTime = "2026-09-09T09:09:09Z"
	f.mu.Unlock()

	code, out, errOut := runCLI(t, srv, cfg, "push", "--all", "-d", dir, "--json")
	if code != 0 {
		t.Fatalf("文件没有 updated_time 时不该被拦：%d %s\n%s", code, errOut, out)
	}
	if strings.Contains(out, "非 RFC3339") {
		t.Fatalf("缺字段不该留「非 RFC3339」痕迹（只有手写非法值才留）：%s", out)
	}
	if got := f.entryOf("entry-1"); got.Values["title"] != "本地改的" {
		t.Fatalf("应正常写入：%v", got.Values["title"])
	}
}
