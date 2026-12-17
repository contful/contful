// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/contful/contful/pkg/api"
)

// 本文件覆盖 15 个工具的 handler 语义（PRD §7.3 的 12 条）。
// 可见性/裁剪矩阵在 registry_test.go，stdio 端到端在 server_test.go，缓存语义在 schema_cache_test.go。

// articleSchemaID 假服务端里 article 模型的 UUID。
const articleSchemaID = "22222222-2222-4222-8222-222222222222"

// publishedEntryID 假服务端种子条目（已发布、有 cover + summary 两个字段）。
const publishedEntryID = "88888888-8888-4888-8888-888888888888"

// seedEntry 在假服务端塞一条条目。
func seedEntry(t *testing.T, f *fakeAdmin, id, status string, values map[string]any) {
	t.Helper()
	f.mu.Lock()
	f.entries[id] = &api.Entry{
		ID: id, SchemaID: articleSchemaID, SiteID: f.siteID, Locale: "zh-CN",
		Status: status, Version: 1, Values: values,
	}
	f.mu.Unlock()
}

// ---------------------------------------------------------------------------
// 组 A — Read
// ---------------------------------------------------------------------------

func TestListSchemasPrimesCache(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "list_schemas", map[string]any{"page": 1, "page_size": 10})
	if err != nil {
		t.Fatalf("list_schemas: %v", err)
	}
	page, ok := out.(*api.Page[api.Schema])
	if !ok {
		t.Fatalf("list_schemas returned %T, want *api.Page[api.Schema]", out)
	}
	if len(page.Items) != 1 || page.Items[0].Slug != "article" {
		t.Fatalf("unexpected schemas: %+v", page.Items)
	}
	// 缓存已被回填（list_schemas 顺手 Prime）：再来一次 slug 解析不该再打 /content/schemas
	before := f.countMethod("GET", "/content/schemas")
	if _, err := s.cache.Resolve(context.Background(), "article"); err != nil {
		t.Fatalf("cache resolve after list_schemas: %v", err)
	}
	if after := f.countMethod("GET", "/content/schemas"); after != before {
		t.Fatalf("cache was not primed by list_schemas: %d → %d requests", before, after)
	}
}

func TestListSchemasRejectsBadPaging(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})
	_, err := callTool(t, s, "list_schemas", map[string]any{"page_size": 500})
	if err == nil || !strings.Contains(err.Error(), `"page_size" must be between 1 and 100`) {
		t.Fatalf("want page_size validation error, got %v", err)
	}
}

func TestGetSchemaBySlugAndIncludeFields(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "get_schema", map[string]any{"schema": "article"})
	if err != nil {
		t.Fatalf("get_schema by slug: %v", err)
	}
	schema := out.(*api.Schema)
	if schema.ID != articleSchemaID || len(schema.Fields) != 4 {
		t.Fatalf("unexpected schema: id=%s fields=%d", schema.ID, len(schema.Fields))
	}

	out, err = callTool(t, s, "get_schema", map[string]any{"schema": articleSchemaID, "include_fields": false})
	if err != nil {
		t.Fatalf("get_schema by uuid: %v", err)
	}
	if fields := out.(*api.Schema).Fields; fields != nil {
		t.Fatalf("include_fields=false still returned %d fields", len(fields))
	}
}

// PRD §7.3 第 7 条：未命中的 schema 必须报 `unknown schema: <v>`，不能静默当 UUID 发请求。
func TestGetSchemaUnknownRef(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	cases := []string{"nope", "99999999-9999-4999-8999-999999999999"}
	for _, ref := range cases {
		_, err := callTool(t, s, "get_schema", map[string]any{"schema": ref})
		if err == nil {
			t.Fatalf("schema=%s: want error, got nil", ref)
		}
		if !errors.Is(err, ErrUnknownSchema) {
			t.Fatalf("schema=%s: want ErrUnknownSchema, got %v", ref, err)
		}
		if !strings.HasPrefix(err.Error(), "unknown schema: "+ref) {
			t.Fatalf("schema=%s: unexpected message %q", ref, err.Error())
		}
		// 未命中时不该再多打一次 GET /content/schemas/<ref>（避免把 slug 当 id 请求）
		if n := f.countMethod("GET", "/content/schemas/"+ref); n != 0 {
			t.Fatalf("schema=%s: leaked %d requests to /content/schemas/<ref>", ref, n)
		}
	}
}

func TestListEntriesFiltersAndPopulate(t *testing.T) {
	f := newFakeAdmin(t)
	seedEntry(t, f, publishedEntryID, "published", map[string]any{"title": "hello"})
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "list_entries", map[string]any{
		"schema": "article", "status": "published", "populate": []any{"cover"},
	})
	if err != nil {
		t.Fatalf("list_entries: %v", err)
	}
	page := out.(*api.Page[api.Entry])
	if page.Total != 1 {
		t.Fatalf("total=%d, want 1", page.Total)
	}
	reqs := f.requestsFor("/content/entries")
	if len(reqs) == 0 || !strings.Contains(reqs[0].Query, "schema_id="+articleSchemaID) {
		t.Fatalf("schema slug was not resolved to its UUID: %q", reqs[0].Query)
	}
	if !strings.Contains(reqs[0].Query, "populate=cover") {
		t.Fatalf("populate was not forwarded: %q", reqs[0].Query)
	}
}

// PRD §7.3 第 6 条：populate 上限 5 个 + 1 跳，都在客户端先拦（省往返）。
func TestPopulateClientSideLimits(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	_, err := callTool(t, s, "get_entry", map[string]any{
		"entry_id": publishedEntryID,
		"populate": []any{"a", "b", "c", "d", "e", "f"},
	})
	if err == nil || !strings.Contains(err.Error(), "at most 5 field names per request (got 6)") {
		t.Fatalf("want populate cap error, got %v", err)
	}

	_, err = callTool(t, s, "get_entry", map[string]any{
		"entry_id": publishedEntryID,
		"populate": []any{"author.name"},
	})
	if err == nil || !strings.Contains(err.Error(), "only 1 hop is supported") {
		t.Fatalf("want 1-hop error, got %v", err)
	}
	// 两条都不该发出请求
	if n := f.countMethod("GET", "/content/entries/"+publishedEntryID); n != 0 {
		t.Fatalf("populate validation should not hit the server, got %d requests", n)
	}
}

// PRD §7.3 第 5 条：_resolved 的键可能根本不出现。
func TestGetEntryPopulateResolved(t *testing.T) {
	f := newFakeAdmin(t)
	seedEntry(t, f, publishedEntryID, "published", map[string]any{"title": "hello"})
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "get_entry", map[string]any{
		"entry_id": publishedEntryID, "populate": []any{"cover", "summary"},
	})
	if err != nil {
		t.Fatalf("get_entry: %v", err)
	}
	entry := out.(*api.Entry)
	if _, ok := entry.Resolved["cover"]; !ok {
		t.Fatalf("expected _resolved.cover, got %+v", entry.Resolved)
	}
	if _, ok := entry.Resolved["summary"]; ok {
		t.Fatalf("_resolved.summary must be absent when the asset is gone, got %+v", entry.Resolved)
	}
}

func TestGetEntryVersionsAndGetAsset(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "get_entry_versions", map[string]any{"entry_id": publishedEntryID})
	if err != nil {
		t.Fatalf("get_entry_versions: %v", err)
	}
	if versions := out.([]api.EntryVersion); len(versions) != 1 {
		t.Fatalf("want 1 version, got %d", len(versions))
	}

	// get_asset：不存在的 asset → 404 映射成可读文案
	_, err = callTool(t, s, "get_asset", map[string]any{"asset_id": "00000000-0000-4000-8000-000000000000"})
	if err == nil || !strings.Contains(toolError(err), "Not found (HTTP 404") {
		t.Fatalf("want mapped 404, got %v", err)
	}
}

func TestListAssetsIDsCap(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	ids := make([]any, 0, MaxAssetIDs+1)
	for i := 0; i <= MaxAssetIDs; i++ {
		ids = append(ids, "00000000-0000-4000-8000-0000000000"+strings.Repeat("0", 0)+string(rune('a'+i%26)))
	}
	_, err := callTool(t, s, "list_assets", map[string]any{"ids": ids})
	if err == nil || !strings.Contains(err.Error(), "at most 100 asset IDs") {
		t.Fatalf("want ids cap error, got %v", err)
	}
	if n := f.countMethod("GET", "/assets"); n != 0 {
		t.Fatalf("ids cap must be enforced locally, got %d requests", n)
	}
}

func TestEntryIDMustBeUUID(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})
	_, err := callTool(t, s, "get_entry", map[string]any{"entry_id": "not-a-uuid"})
	if err == nil || !strings.Contains(err.Error(), `"entry_id" must be a UUID`) {
		t.Fatalf("want uuid validation error, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// 组 B — Write(draft)
// ---------------------------------------------------------------------------

// create_entry：恒为草稿 + 返回值来自**写后 re-GET**（admin 的 POST 响应 values 恒空）。
func TestCreateEntryAlwaysDraftAndReGets(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "create_entry", map[string]any{
		"schema": "article",
		"values": map[string]any{
			"title": "新条目",
			"cover": map[string]any{"asset_ids": []any{"66666666-6666-4666-8666-666666666666"}},
		},
		"seo_title": "SEO",
	})
	if err != nil {
		t.Fatalf("create_entry: %v", err)
	}
	result, ok := out.(*entryWriteResult)
	if !ok {
		t.Fatalf("create_entry returned %T, want *entryWriteResult", out)
	}
	if result.Status != "draft" {
		t.Fatalf("status=%q, want draft", result.Status)
	}
	if _, ok := result.Values["title"]; !ok {
		t.Fatalf("values were not re-fetched after create: %+v", result.Values)
	}
	// 证据：POST 之后确实有一次 GET /content/entries/<id>
	if n := f.countMethod("GET", "/content/entries/"+result.ID); n != 1 {
		t.Fatalf("want exactly 1 follow-up GET, got %d", n)
	}
	// schema 传的是 slug，落到请求体里必须是 UUID
	creates := f.requestsFor("/content/entries")
	for _, r := range creates {
		if r.Method == "POST" && r.Body["schema_id"] != articleSchemaID {
			t.Fatalf("schema_id=%v, want %s", r.Body["schema_id"], articleSchemaID)
		}
	}
}

// AC24：media 写入错误的 400 文案必须原样透出（LLM 靠它自我修正）。
func TestCreateEntryMediaErrorPassThrough(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	_, err := callTool(t, s, "create_entry", map[string]any{
		"schema": "article",
		"values": map[string]any{
			"cover": map[string]any{"asset_ids": []any{"99999999-9999-4999-8999-999999999999"}},
		},
	})
	if err == nil {
		t.Fatal("want error, got nil")
	}
	msg := toolError(err)
	if !strings.Contains(msg, "field cover: asset 99999999-9999-4999-8999-999999999999 not found in this site") {
		t.Fatalf("400 msg was not passed through verbatim: %q", msg)
	}
}

// AC22：update_entry 只传 title，服务端收到的 values 必须仍含 cover/body/summary（read-modify-write）。
func TestUpdateEntryMergesAndKeepsOtherFields(t *testing.T) {
	f := newFakeAdmin(t)
	seedEntry(t, f, publishedEntryID, "draft", map[string]any{
		"title":   "旧标题",
		"body":    "正文",
		"summary": "摘要",
		"cover":   map[string]any{"asset_ids": []any{"66666666-6666-4666-8666-666666666666"}},
	})
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "update_entry", map[string]any{
		"entry_id": publishedEntryID,
		"values":   map[string]any{"title": "新标题"},
	})
	if err != nil {
		t.Fatalf("update_entry: %v", err)
	}
	// ① 抓包证据：PUT 的 values 是合并后的全量
	if f.lastValues["title"] != "新标题" {
		t.Fatalf("title not updated: %+v", f.lastValues)
	}
	for _, field := range []string{"body", "summary", "cover"} {
		if _, ok := f.lastValues[field]; !ok {
			t.Fatalf("PUT lost the untouched field %q: %+v", field, f.lastValues)
		}
	}
	// ② 返回值来自 re-GET（PUT 响应 values 为空）
	result := out.(*entryWriteResult)
	if result.Values["title"] != "新标题" {
		t.Fatalf("returned values are not the fresh ones: %+v", result.Values)
	}
	if result.Status != "draft" {
		t.Fatalf("status changed to %q — update_entry must not touch status", result.Status)
	}
}

// AC23：values:{summary:null} → 该字段从合并结果里删掉（等价于发 null）。
func TestUpdateEntryNullClearsField(t *testing.T) {
	f := newFakeAdmin(t)
	seedEntry(t, f, publishedEntryID, "draft", map[string]any{
		"title": "T", "summary": "要清掉的",
	})
	s := newTestServer(t, f, Options{})

	if _, err := callTool(t, s, "update_entry", map[string]any{
		"entry_id": publishedEntryID,
		"values":   map[string]any{"summary": nil},
	}); err != nil {
		t.Fatalf("update_entry clear: %v", err)
	}
	if _, ok := f.lastValues["summary"]; ok {
		t.Fatalf("summary was not cleared: %+v", f.lastValues)
	}
	if f.lastValues["title"] != "T" {
		t.Fatalf("title was lost while clearing summary: %+v", f.lastValues)
	}
}

// PRD §7.3 第 2 条：工具**没有** status 参数；传了要显式报错（静默忽略会让 LLM 以为状态改了）。
func TestUpdateEntryRejectsStatusArgument(t *testing.T) {
	f := newFakeAdmin(t)
	seedEntry(t, f, publishedEntryID, "published", map[string]any{"title": "T"})
	s := newTestServer(t, f, Options{})

	_, err := callTool(t, s, "update_entry", map[string]any{
		"entry_id": publishedEntryID,
		"values":   map[string]any{"title": "T2"},
		"status":   "draft",
	})
	if err == nil || !strings.Contains(err.Error(), `has no "status" argument`) {
		t.Fatalf("want status rejection, got %v", err)
	}
	if n := f.countMethod("PUT", "/content/entries/"+publishedEntryID); n != 0 {
		t.Fatalf("status rejection must not send a PUT, got %d", n)
	}
}

// 清空「最后一个字段」在 API 语义上不可表达（admin: `if len(req.Values) > 0`）—— 要有备注提示。
func TestUpdateEntryClearingLastFieldWorks(t *testing.T) {
	f := newFakeAdmin(t)
	seedEntry(t, f, publishedEntryID, "draft", map[string]any{"title": "唯一的字段"})
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "update_entry", map[string]any{
		"entry_id": publishedEntryID,
		"values":   map[string]any{"title": nil},
	})
	if err != nil {
		t.Fatalf("update_entry: %v", err)
	}
	result := out.(*entryWriteResult)
	// v1.9.1 ⑤：清空「最后一个字段」现在是可表达的（PUT values:{} → 清空全部字段值），
	// 不再需要一句「做不到」的 _notes。
	for _, note := range result.Notes {
		if strings.Contains(note, "clearing the last remaining field") {
			t.Fatalf("仍报告「清不掉最后一个字段」的旧限制：%+v", result.Notes)
		}
	}
	// 服务端侧：字段值确实被清空（不是留着旧值）
	if got := f.entry(publishedEntryID); len(got.Values) != 0 {
		t.Fatalf("字段值未被清空：%+v", got.Values)
	}
	// 落库后的 values 是空的，且这次内容变更让 version +1（v1.9.1 ④）
	if len(result.Entry.Values) != 0 {
		t.Fatalf("re-GET 回来的 values 应已清空：%+v", result.Entry.Values)
	}
	if result.Entry.Version != 2 {
		t.Fatalf("version = %d, want 2（内容变更 +1）", result.Entry.Version)
	}
}

func TestUploadAssetValidatesPathLocally(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	// 相对路径
	_, err := callTool(t, s, "upload_asset", map[string]any{"file_path": "cover.png"})
	if err == nil || !strings.Contains(err.Error(), "must be an absolute path") {
		t.Fatalf("want absolute-path error, got %v", err)
	}
	// 不存在
	_, err = callTool(t, s, "upload_asset", map[string]any{"file_path": "/tmp/does-not-exist-contful.png"})
	if err == nil || !strings.Contains(err.Error(), "file not found") {
		t.Fatalf("want file-not-found error, got %v", err)
	}
	// 目录
	_, err = callTool(t, s, "upload_asset", map[string]any{"file_path": os.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("want directory error, got %v", err)
	}
	// 三条都必须在本地报错、不发请求（arch U6）
	if n := f.countMethod("POST", "/assets"); n != 0 {
		t.Fatalf("upload path validation must not hit the server, got %d requests", n)
	}
}

func TestUploadAssetMultipart(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	path := filepath.Join(t.TempDir(), "cover.png")
	if err := os.WriteFile(path, []byte("fakepng-bytes"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	out, err := callTool(t, s, "upload_asset", map[string]any{
		"file_path": path, "folder_id": "55555555-5555-4555-8555-555555555555", "alt": "封面", "title": "封面图",
	})
	if err != nil {
		t.Fatalf("upload_asset: %v", err)
	}
	asset := out.(*api.Asset)
	if asset.URL == "" || asset.ID == "" {
		t.Fatalf("unexpected asset: %+v", asset)
	}
	if f.lastUpload.Filename != "cover.png" || f.lastUpload.Size != int64(len("fakepng-bytes")) {
		t.Fatalf("unexpected upload: %+v", f.lastUpload)
	}
	if f.lastUpload.Alt != "封面" || f.lastUpload.Title != "封面图" ||
		f.lastUpload.FolderID != "55555555-5555-4555-8555-555555555555" {
		t.Fatalf("form fields lost: %+v", f.lastUpload)
	}
}

func TestUpdateAssetFieldsAndFolderRoot(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	// 先上传一个（拿到 asset id）
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	created, err := callTool(t, s, "upload_asset", map[string]any{"file_path": path})
	if err != nil {
		t.Fatalf("upload_asset: %v", err)
	}
	assetID := created.(*api.Asset).ID

	out, err := callTool(t, s, "update_asset", map[string]any{
		"asset_id": assetID, "alt": "新 alt", "title": "新标题", "folder_id": "",
	})
	if err != nil {
		t.Fatalf("update_asset: %v", err)
	}
	if got := out.(*api.Asset).Alt; got != "新 alt" {
		t.Fatalf("alt=%q, want 新 alt", got)
	}

	// 一个字段都不传 → 显式报错
	_, err = callTool(t, s, "update_asset", map[string]any{"asset_id": assetID})
	if err == nil || !strings.Contains(err.Error(), "nothing to update") {
		t.Fatalf("want nothing-to-update error, got %v", err)
	}
}

func TestListAssetFolders(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "list_asset_folders", map[string]any{})
	if err != nil {
		t.Fatalf("list_asset_folders: %v", err)
	}
	folders := out.([]api.Folder)
	if len(folders) != 1 || folders[0].Slug != "covers" {
		t.Fatalf("unexpected folders: %+v", folders)
	}
}

// ---------------------------------------------------------------------------
// 组 C — Publish
// ---------------------------------------------------------------------------

func TestPublishUnpublishAndBatch(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes("read", "write_draft", "publish")
	seedEntry(t, f, publishedEntryID, "draft", map[string]any{"title": "T"})
	s := newTestServer(t, f, Options{EnablePublish: true})

	out, err := callTool(t, s, "publish_entry", map[string]any{
		"entry_id": publishedEntryID, "change_summary": "上线",
	})
	if err != nil {
		t.Fatalf("publish_entry: %v", err)
	}
	if entry := out.(*api.Entry); entry.Status != "published" {
		t.Fatalf("status=%q, want published", entry.Status)
	}

	out, err = callTool(t, s, "unpublish_entry", map[string]any{"entry_id": publishedEntryID})
	if err != nil {
		t.Fatalf("unpublish_entry: %v", err)
	}
	if entry := out.(*api.Entry); entry.Status != "draft" {
		t.Fatalf("status=%q, want draft", entry.Status)
	}

	out, err = callTool(t, s, "batch_publish", map[string]any{"entry_ids": []any{publishedEntryID}})
	if err != nil {
		t.Fatalf("batch_publish: %v", err)
	}
	result := out.(*BatchPublishResult)
	if result.SuccessCount != 1 {
		t.Fatalf("success_count=%d, want 1", result.SuccessCount)
	}

	// 非法 UUID 要在本地被拦下
	_, err = callTool(t, s, "batch_publish", map[string]any{"entry_ids": []any{"nope"}})
	if err == nil || !strings.Contains(err.Error(), "invalid UUID") {
		t.Fatalf("want uuid error, got %v", err)
	}
	if n := f.countMethod("POST", "/content/entries/batch-publish"); n != 1 {
		t.Fatalf("bad uuid should not reach the server, got %d requests", n)
	}
}

// AC10/AC21 的 handler 层证据：token 没有 publish scope 时，服务端 403 被翻成可操作文案。
func TestPublishWithoutScopeMapsToActionableError(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes("read", "write_draft")
	seedEntry(t, f, publishedEntryID, "draft", map[string]any{"title": "T"})
	s := newTestServer(t, f, Options{EnablePublish: true})

	_, err := callTool(t, s, "publish_entry", map[string]any{"entry_id": publishedEntryID})
	if err == nil {
		t.Fatal("want 403, got nil")
	}
	msg := toolError(err)
	want := "Permission denied: this token lacks the 'publish' scope. Ask the user to re-issue the token with publish scope, or draft-only."
	if !strings.Contains(msg, want) {
		t.Fatalf("message = %q, want it to contain %q", msg, want)
	}
	if entry := f.entry(publishedEntryID); entry.Status != "draft" {
		t.Fatalf("entry was published despite the 403: %q", entry.Status)
	}
}

// ---------------------------------------------------------------------------
// 错误映射（PRD §7.3 第 12 条 / §6.6）
// ---------------------------------------------------------------------------

func TestToolErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "missing scope (admin)",
			err:  &api.ApiError{Status: 403, Code: 403, Msg: "token lacks required scope: publish (required by entry:publish)"},
			want: "Permission denied: this token lacks the 'publish' scope.",
		},
		{
			name: "missing scope (openapi style)",
			err:  &api.ApiError{Status: 403, Code: 40301, Msg: "token lacks required scope: write_draft"},
			want: "Permission denied: this token lacks the 'write_draft' scope.",
		},
		{
			name: "401 token invalid",
			err:  &api.ApiError{Status: 401, Code: 401, Msg: "invalid token"},
			want: "Authentication failed (HTTP 401 invalid token)",
		},
		{
			name: "400 field validation",
			err:  &api.ApiError{Status: 400, Code: 400, Msg: "field cover: asset x not found in this site"},
			want: "field cover: asset x not found in this site",
		},
		{
			name: "404",
			err:  &api.ApiError{Status: 404, Code: 404, Msg: "entry not found"},
			want: "Not found (HTTP 404 entry not found)",
		},
		{
			name: "429",
			err:  &api.ApiError{Status: 429, Code: 429, Msg: "rate limit exceeded"},
			want: "Back off",
		},
		{
			name: "500",
			err:  &api.ApiError{Status: 500, Code: 500, Msg: "boom"},
			want: "Server error (HTTP 500 boom)",
		},
		{
			name: "site conflict",
			err:  &api.SiteConflictError{Site: "site-b", TokenSite: "site-a"},
			want: "site mismatch: --site site-b does not match",
		},
		{
			name: "unknown schema passthrough",
			err:  ErrUnknownSchema,
			want: "unknown schema",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolError(tc.err)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("toolError() = %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

// 409 要把 blocked[] 明细带上（服务端只给 asset_id/name/used_count）。
func TestToolErrorConflictDetail(t *testing.T) {
	err := &api.ApiError{
		Status: 409, Code: 409, Msg: "资源正被 2 处内容引用，无法删除",
		Data: []byte(`{"blocked":[{"asset_id":"a1","name":"cover.png","used_count":2}]}`),
	}
	got := toolError(err)
	if !strings.Contains(got, "Conflict (HTTP 409 资源正被 2 处内容引用，无法删除)") ||
		!strings.Contains(got, "cover.png (a1, used 2)") {
		t.Fatalf("unexpected 409 message: %q", got)
	}
}
