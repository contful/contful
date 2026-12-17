// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mustWriteFile 写临时文件（测试用）。
func mustWriteFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// TestEntryUpdateMergeReadModifyWrite --merge 默认开：PUT 的 values 必须是「远端 + 文件」的合并结果。
func TestEntryUpdateMergeReadModifyWrite(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	patch := mustWriteFile(t, t.TempDir(), "patch.yaml", "title: 改后的标题\n")

	code, out, errOut := runCLI(t, srv, cfg, "entry", "update", "entry-1", "-f", patch, "--json")
	if code != 0 {
		t.Fatalf("entry update 应成功：%d stderr=%s", code, errOut)
	}

	puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")
	if len(puts) != 1 {
		t.Fatalf("应发出 1 次 PUT，实际 %d 次", len(puts))
	}
	values, ok := puts[0].Body["values"].(map[string]any)
	if !ok {
		t.Fatalf("PUT body 缺 values：%v", puts[0].Body)
	}
	// 全量替换的 values 里，文件没提到的字段必须还在（R-6：否则会被清掉）
	if values["title"] != "改后的标题" {
		t.Fatalf("title 未更新：%v", values["title"])
	}
	if values["body"] != "正文\n第二行\n" {
		t.Fatalf("body 被清掉了（read-modify-write 失效）：%v", values["body"])
	}
	if cover, ok := values["cover"].(map[string]any); !ok || cover["asset_ids"] == nil {
		t.Fatalf("media 字段被清掉了：%v", values["cover"])
	}
	if author, ok := values["author"].(map[string]any); !ok || author["refs"] == nil {
		t.Fatalf("relation 字段被清掉了：%v", values["author"])
	}
	if values["secret"] != "s3cret" {
		t.Fatalf("password 字段不应被改写：%v", values["secret"])
	}

	// 输出（json 模式）里是更新后的 data
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("输出不是 JSON：%v", err)
	}
	if payload["id"] != "entry-1" {
		t.Fatalf("输出应是被更新的条目：%v", payload["id"])
	}
}

// TestEntryUpdateMergeExplicitNullClears --merge 下**显式 null 必须清空**该字段
// （"patch 里出现的 key 一律覆盖，含 nil"），未提及的字段依旧保留。
//
// 这是 read-modify-write 与 full-replace 的分界：把 `cover: null` 当成
// 「文件没写」会让清空操作静默失效；把它当成「清空」才是 MCP/CLI 的既定语义。
func TestEntryUpdateMergeExplicitNullClears(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	patch := mustWriteFile(t, t.TempDir(), "patch.yaml", "title: 清了封面\ncover: null\n")

	code, _, errOut := runCLI(t, srv, cfg, "entry", "update", "entry-1", "-f", patch, "--json")
	if code != 0 {
		t.Fatalf("entry update 应成功：%d stderr=%s", code, errOut)
	}
	puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")
	if len(puts) != 1 {
		t.Fatalf("显式 null 应触发 1 次 PUT，实际 %d 次", len(puts))
	}
	values, ok := puts[0].Body["values"].(map[string]any)
	if !ok {
		t.Fatalf("PUT body 缺 values：%v", puts[0].Body)
	}
	cover, present := values["cover"]
	if !present {
		t.Fatalf("cover 键应保留在 values 里（值可以是 null）：%v", values)
	}
	if cover != nil {
		t.Fatalf("显式 null 应清空 cover，实际 %v", cover)
	}
	// 未提及的字段仍然保留（merge 的另一半语义）
	if values["body"] != "正文\n第二行\n" {
		t.Fatalf("未提及的 body 应保留：%v", values["body"])
	}
	if values["secret"] != "s3cret" {
		t.Fatalf("未提及的 password 应保留：%v", values["secret"])
	}
	if got := f.entryOf("entry-1"); got.Values["cover"] != nil {
		t.Fatalf("服务端 cover 应被清空：%v", got.Values["cover"])
	}
}

// TestEntryUpdateMergeNullPasswordNotCleared --merge 下 password 字段写占位符/空值
// 都不能清空服务端值（PRD §8.4：pull 不导出明文，push 不覆盖）。
func TestEntryUpdateMergeNullPasswordNotCleared(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	patch := mustWriteFile(t, t.TempDir(), "patch.yaml", "title: 只改标题\nsecret: \"***\"\n")

	if code, _, errOut := runCLI(t, srv, cfg, "entry", "update", "entry-1", "-f", patch); code != 0 {
		t.Fatalf("entry update 应成功：%d %s", code, errOut)
	}
	if got := f.entryOf("entry-1"); got.Values["secret"] != "s3cret" {
		t.Fatalf("password 占位符覆盖了服务端值：%v", got.Values["secret"])
	}
}

// TestEntryUpdateReplace --replace 关掉合并：values 只含文件里的字段（危险但显式）。
func TestEntryUpdateReplace(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	patch := mustWriteFile(t, t.TempDir(), "patch.yaml", "title: 只留这个\n")

	code, _, errOut := runCLI(t, srv, cfg, "entry", "update", "entry-1", "-f", patch, "--replace")
	if code != 0 {
		t.Fatalf("entry update --replace 应成功：%d stderr=%s", code, errOut)
	}
	puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")
	if len(puts) != 1 {
		t.Fatalf("应发出 1 次 PUT，实际 %d 次", len(puts))
	}
	values := puts[0].Body["values"].(map[string]any)
	if len(values) != 1 || values["title"] != "只留这个" {
		t.Fatalf("--replace 应只发文件里的字段：%v", values)
	}
	// 服务端确实被替换成了只剩 title
	if got := f.entryOf("entry-1"); len(got.Values) != 1 {
		t.Fatalf("服务端应已被全量替换：%v", got.Values)
	}
}

// TestEntryUpdateReplaceEmptyClearsAllValues v1.9.1 ⑤：--replace 传「空字段」= 清空全部字段值。
//
// 此前 admin 的 PUT 是 `if len(req.Values) > 0` 才写值 → `values:{}` 是 no-op，
// 「清空最后一个字段」在 API 层不可表达；同时 pkg/api 的 EntryUpdate.Values 带
// omitempty 会把空 map 整个键吞掉。两处都修好之后，这条链路才真正能用。
func TestEntryUpdateReplaceEmptyClearsAllValues(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	patch := mustWriteFile(t, t.TempDir(), "empty.yaml", "{}\n") // 没有任何字段值

	code, _, errOut := runCLI(t, srv, cfg, "entry", "update", "entry-1", "-f", patch, "--replace", "--json")
	if code != 0 {
		t.Fatalf("entry update --replace（空字段）应成功：%d stderr=%s", code, errOut)
	}
	puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/entry-1")
	if len(puts) != 1 {
		t.Fatalf("应发出 1 次 PUT，实际 %d 次", len(puts))
	}
	raw, present := puts[0].Body["values"]
	if !present {
		t.Fatalf("PUT body 必须带 values 键（哪怕空）：%v", puts[0].Body)
	}
	if values, ok := raw.(map[string]any); !ok || len(values) != 0 {
		t.Fatalf("values 应是空对象 {}，实际 %v", raw)
	}
	// 服务端字段值确实被清空（fake 与真 admin 同口径：values:{} → 清空全部）
	if got := f.entryOf("entry-1"); len(got.Values) != 0 {
		t.Fatalf("服务端字段值应被清空：%v", got.Values)
	}
}

// TestFakeAdminPublishPlusContentBumpsVersionOnce 假服务端口径奇偶守卫（v1.9.1 ④）。
//
// 与真 admin 一致：同一个 PUT 里「进入 published + 改内容」只能 +1 —— 发布副作用已经
// 加过一次（admin 的 prepareEntryUpdate 用 publishedByStatusTransition 抑制第二次）。
// CLI 的 `entry update` 不发 status（发布走 POST /:id/publish），所以这条组合在 CLI
// 侧当前走不到；但假服务端必须照抄真 admin 的口径，否则将来 CLI 支持「一次 PUT
// 改内容 + 发布」时，假象会把 +2 这个真 bug 藏起来。
func TestFakeAdminPublishPlusContentBumpsVersionOnce(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)

	body := strings.NewReader(`{"status":"published","values":{"title":"新标题"},"seo_title":"新 SEO"}`)
	req, err := http.NewRequest(http.MethodPut, srv.URL+"/admin/api/v1/content/entries/entry-1", body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	got := f.entryOf("entry-1")
	if got.Status != "published" {
		t.Fatalf("status = %q, want published", got.Status)
	}
	if got.Values["title"] != "新标题" || got.SEOTitle != "新 SEO" {
		t.Fatalf("内容未写入：values=%v seo_title=%q", got.Values["title"], got.SEOTitle)
	}
	if got.Version != 2 {
		t.Fatalf("version = %d, want 2（发布 +1，内容变更不再重复加）", got.Version)
	}
}

// TestEntryUpdateNoChange 与远端一致时不发 PUT（幂等）。
func TestEntryUpdateNoChange(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	patch := mustWriteFile(t, t.TempDir(), "patch.yaml", "title: 标题\n") // 与远端相同

	code, out, errOut := runCLI(t, srv, cfg, "entry", "update", "entry-1", "-f", patch, "--json")
	if code != 0 {
		t.Fatalf("无变更不应报错：%d stderr=%s", code, errOut)
	}
	if puts := f.requestsOf("PUT", "/admin/api/v1/content/entries/"); len(puts) != 0 {
		t.Fatalf("无变更不应发 PUT，实际 %d 次", len(puts))
	}
	if !strings.Contains(out, `"changed": false`) {
		t.Fatalf("json 模式应给出 changed=false：%s", out)
	}
}

// TestEntryCreateWithSlugAndValueForms create：schema 支持 slug，media/relation 形态互转。
func TestEntryCreateWithSlugAndValueForms(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	doc := `contful:
  schema: article
  locale: zh-CN
seo:
  title: 新文章
  keywords: [a, b]
fields:
  title: 新文章
  cover: [asset-9]
  author:
    - schema_id: author
      entry_id: entry-9
`
	path := mustWriteFile(t, t.TempDir(), "draft.yaml", doc)

	code, out, errOut := runCLI(t, srv, cfg, "entry", "create", "-f", path, "--json")
	if code != 0 {
		t.Fatalf("entry create 应成功：%d stderr=%s", code, errOut)
	}
	posts := f.requestsOf("POST", "/admin/api/v1/content/entries")
	if len(posts) != 1 {
		t.Fatalf("应发出 1 次 POST，实际 %d 次", len(posts))
	}
	body := posts[0].Body
	if body["schema_id"] != "schema-article" {
		t.Fatalf("slug 应被解析成 schema id：%v", body["schema_id"])
	}
	if body["locale"] != "zh-CN" {
		t.Fatalf("locale 不符：%v", body["locale"])
	}
	if body["seo_title"] != "新文章" {
		t.Fatalf("seo.title 应映射到 seo_title：%v", body["seo_title"])
	}
	values := body["values"].(map[string]any)
	cover, ok := values["cover"].(map[string]any)
	if !ok {
		t.Fatalf("media 裸数组应包装成对象：%v", values["cover"])
	}
	if ids, ok := cover["asset_ids"].([]any); !ok || len(ids) != 1 || ids[0] != "asset-9" {
		t.Fatalf("asset_ids 不符：%v", cover)
	}
	author, ok := values["author"].(map[string]any)
	if !ok {
		t.Fatalf("relation 列表应包装成对象：%v", values["author"])
	}
	refs := author["refs"].([]any)
	ref := refs[0].(map[string]any)
	if ref["schema"] != "author" || ref["id"] != "entry-9" {
		t.Fatalf("refs 键应为 schema/id：%v", ref)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("输出不是 JSON：%v", err)
	}
	if payload["status"] != "draft" {
		t.Fatalf("新建条目应为 draft：%v", payload["status"])
	}
}

// TestEntryCreateBareYAML 最简形态：不带 frontmatter、字段直接写在顶层；schema 走 --schema。
func TestEntryCreateBareYAML(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	path := mustWriteFile(t, t.TempDir(), "draft.yaml", "title: 最简写法\n")

	code, _, errOut := runCLI(t, srv, cfg, "entry", "create", "--schema", "article", "-f", path)
	if code != 0 {
		t.Fatalf("entry create 应成功：%d stderr=%s", code, errOut)
	}
	posts := f.requestsOf("POST", "/admin/api/v1/content/entries")
	if len(posts) != 1 {
		t.Fatalf("应发出 1 次 POST，实际 %d 次", len(posts))
	}
	values := posts[0].Body["values"].(map[string]any)
	if values["title"] != "最简写法" {
		t.Fatalf("裸字段映射应被当作 values：%v", values)
	}

	// 缺 -f → 用法错误（退出码 2）
	if code, _, _ := runCLI(t, srv, cfg, "entry", "create", "--schema", "article"); code != 2 {
		t.Fatalf("缺 -f 应退出码 2，实际 %d", code)
	}
}

// TestEntryListGetPublish 列表 / 详情 / 发布 / 取消发布 / 版本历史。
func TestEntryListGetPublish(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "entry", "list", "--schema", "article", "--json")
	if code != 0 {
		t.Fatalf("entry list 应成功：%d stderr=%s", code, errOut)
	}
	var list map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("输出不是 JSON：%v", err)
	}
	items, ok := list["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("列表应有 1 条：%v", list["items"])
	}
	if list["total"].(float64) != 1 {
		t.Fatalf("total 不符：%v", list["total"])
	}
	// --schema 用 slug 时，过滤参数必须被换成 schema id
	lists := f.requestsOf("GET", "/admin/api/v1/content/entries")
	if len(lists) != 1 || !strings.Contains(requestsQuery(t, f, 0), "schema_id=schema-article") {
		t.Fatalf("schema slug 应被解析成 id 后作为 schema_id 发出")
	}

	// table 模式有表头
	code, out, _ = runCLI(t, srv, cfg, "entry", "get", "entry-1")
	if code != 0 || !strings.Contains(out, "values") {
		t.Fatalf("entry get table 输出不符：%d\n%s", code, out)
	}

	// publish / unpublish / versions
	if code, _, errOut = runCLI(t, srv, cfg, "entry", "publish", "entry-1", "--change-summary", "首发"); code != 0 {
		t.Fatalf("entry publish 应成功：%d %s", code, errOut)
	}
	if got := f.entryOf("entry-1"); got.Status != "published" {
		t.Fatalf("发布后状态应为 published：%s", got.Status)
	}
	if code, _, errOut = runCLI(t, srv, cfg, "entry", "unpublish", "entry-1"); code != 0 {
		t.Fatalf("entry unpublish 应成功：%d %s", code, errOut)
	}
	if got := f.entryOf("entry-1"); got.Status != "draft" {
		t.Fatalf("取消发布后应为 draft：%s", got.Status)
	}
	code, out, errOut = runCLI(t, srv, cfg, "entry", "versions", "entry-1", "--json")
	if code != 0 {
		t.Fatalf("entry versions 应成功：%d %s", code, errOut)
	}
	if !strings.Contains(out, "改标题") {
		t.Fatalf("版本历史输出不符：%s", out)
	}
}

// TestAssetCommands asset list / get / upload。
func TestAssetCommands(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, out, errOut := runCLI(t, srv, cfg, "asset", "list", "--type", "image", "--json")
	if code != 0 {
		t.Fatalf("asset list 应成功：%d %s", code, errOut)
	}
	if !strings.Contains(out, "cover.png") || !strings.Contains(out, "logo.svg") {
		t.Fatalf("asset list 输出不符：%s", out)
	}

	code, out, _ = runCLI(t, srv, cfg, "asset", "get", "asset-1", "--json")
	if code != 0 || !strings.Contains(out, `/uploads/cover.png`) {
		t.Fatalf("asset get 输出不符：%d\n%s", code, out)
	}
	if code, _, _ := runCLI(t, srv, cfg, "asset", "get", "asset-404"); code != 1 {
		t.Fatalf("不存在的 asset 应退出码 1，实际 %d", code)
	}

	// upload：multipart 字段名要与 admin handler 对齐（file/folder_id/alt/title）
	uploadFile := mustWriteFile(t, t.TempDir(), "pic.png", "fake-png-bytes")
	code, out, errOut = runCLI(t, srv, cfg, "asset", "upload", uploadFile,
		"--folder", "folder-1", "--alt", "替代文本", "--title", "标题", "--json")
	if code != 0 {
		t.Fatalf("asset upload 应成功：%d %s", code, errOut)
	}
	if f.lastUpload.Filename != "pic.png" || f.lastUpload.FolderID != "folder-1" ||
		f.lastUpload.Alt != "替代文本" || f.lastUpload.Title != "标题" {
		t.Fatalf("multipart 字段不符：%+v", f.lastUpload)
	}
	if f.lastUpload.Size != len("fake-png-bytes") {
		t.Fatalf("上传内容大小不符：%d", f.lastUpload.Size)
	}
	if !strings.Contains(out, "asset-uploaded") {
		t.Fatalf("upload 输出不符：%s", out)
	}
}

// requestsQuery 取第 n 个请求的 query 串（用 URL 记录不到时退化为空）。
func requestsQuery(t *testing.T, f *fakeAdmin, _ int) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, req := range f.requests {
		if strings.HasPrefix(req.Path, "/admin/api/v1/content/entries") {
			return req.Query
		}
	}
	return ""
}

// TestEntryListPopulateAppend --populate 多次传参是追加（pflag stringSlice 约定），不是覆盖。
func TestEntryListPopulateAppend(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	code, _, errOut := runCLI(t, srv, cfg, "entry", "list", "--schema", "article",
		"--populate", "author", "--populate", "cover,tags")
	if code != 0 {
		t.Fatalf("entry list 应成功：%d %s", code, errOut)
	}
	lists := f.requestsOf("GET", "/admin/api/v1/content/entries")
	if len(lists) != 1 {
		t.Fatalf("应发出 1 次列表请求，实际 %d 次", len(lists))
	}
	if got := lists[0].Query; !strings.Contains(got, "populate=author%2Ccover%2Ctags") {
		t.Fatalf("--populate 应追加而不是覆盖：%q", got)
	}
}

// TestEntryCreateUpdateOutputHasValues admin 的 POST/PUT 响应里 values 恒为空
// （service 的 `entry.Values = values` 不设 Field 关联 → ToResponse() 收不到值），
// 所以 `entry create` / `entry update` 的输出必须再用 GET 补一次，否则 --json 里
// values 是空对象，看着像没写进去。
func TestEntryCreateUpdateOutputHasValues(t *testing.T) {
	f := newFakeAdmin(t)
	srv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	draft := mustWriteFile(t, t.TempDir(), "draft.yaml", "contful:\n  schema: article\nfields:\n  title: 新建的\n")
	code, out, errOut := runCLI(t, srv, cfg, "entry", "create", "-f", draft, "--json")
	if code != 0 {
		t.Fatalf("entry create 应成功：%d stderr=%s", code, errOut)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("输出不是 JSON：%v\n%s", err, out)
	}
	values, ok := created["values"].(map[string]any)
	if !ok || values["title"] != "新建的" {
		t.Fatalf("create 输出应带上 values（靠 reGetEntry 补全）：%v", created["values"])
	}

	id, _ := created["id"].(string)
	patch := mustWriteFile(t, t.TempDir(), "patch.yaml", "title: 改过的新建\n")
	code, out, errOut = runCLI(t, srv, cfg, "entry", "update", id, "-f", patch, "--json")
	if code != 0 {
		t.Fatalf("entry update 应成功：%d stderr=%s", code, errOut)
	}
	var updated map[string]any
	if err := json.Unmarshal([]byte(out), &updated); err != nil {
		t.Fatalf("输出不是 JSON：%v\n%s", err, out)
	}
	values, ok = updated["values"].(map[string]any)
	if !ok || values["title"] != "改过的新建" {
		t.Fatalf("update 输出应带上 values：%v", updated["values"])
	}
}
