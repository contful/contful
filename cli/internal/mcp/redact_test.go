// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/contful/contful/pkg/api"
)

// entryJSON 把条目序列化成 JSON 文本（断言「明文有没有出现在返回载荷里」）。
func entryJSON(t *testing.T, entry *api.Entry) string {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("marshal entry: %v", err)
	}
	return string(raw)
}

// 本文件是 v1.9.1 ③（MCP password 字段脱敏）的判据测试。
//
// 背景：MCP 的读工具原样返回 entry 的 values，`field_type=password` 的明文会直接
// 进 LLM 上下文。修法：按 schema 的 field_type 判断，把 password 字段的值换成 "***"；
// 默认开启，CONTFUL_MCP_REDACT_PASSWORD=0 才关；拿不到 schema 时**不脱敏**并留痕。

// secretSchemaID 带 password 字段的模型 UUID（测试专用）。
const secretSchemaID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

// secretEntryID 该模型下的一条条目。
const secretEntryID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

// seedPasswordSchema 往假服务端塞一个「含 password 字段」的模型 + 一条带明文口令的条目。
func seedPasswordSchema(t *testing.T, f *fakeAdmin) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.schemas = append(f.schemas, api.Schema{
		ID:   secretSchemaID,
		Slug: "secret_doc",
		Name: "SecretDoc",
		Kind: "collection",
		Fields: []api.Field{
			{Name: "title", FieldType: "text"},
			{Name: "api_secret", FieldType: "password"},
			{Name: "backup_secret", FieldType: "password"},
		},
	})
	f.entries[secretEntryID] = &api.Entry{
		ID: secretEntryID, SchemaID: secretSchemaID, SiteID: f.siteID, Locale: "zh-CN",
		Status: "draft", Version: 1,
		Values: map[string]any{
			"title":         "公开标题",
			"api_secret":    "s3cret-plaintext",
			"backup_secret": "another-s3cret",
		},
	}
}

// TestGetEntryRedactsPasswordField get_entry：password → "***"，其余字段原样。
func TestGetEntryRedactsPasswordField(t *testing.T) {
	f := newFakeAdmin(t)
	seedPasswordSchema(t, f)
	s := newTestServer(t, f, Options{}) // 默认开启脱敏（零值 = 开启）

	out, err := callTool(t, s, "get_entry", map[string]any{"entry_id": secretEntryID})
	if err != nil {
		t.Fatalf("get_entry: %v", err)
	}
	entry := out.(*api.Entry)

	if entry.Values["api_secret"] != RedactedValue {
		t.Errorf("api_secret = %v, want %q", entry.Values["api_secret"], RedactedValue)
	}
	if entry.Values["backup_secret"] != RedactedValue {
		t.Errorf("backup_secret = %v, want %q", entry.Values["backup_secret"], RedactedValue)
	}
	if entry.Values["title"] != "公开标题" {
		t.Errorf("非 password 字段被改坏了：title = %v", entry.Values["title"])
	}
	// 明文绝不能出现在返回载荷里（整条 entry 序列化后也不该出现）
	if strings.Contains(entryJSON(t, entry), "s3cret") {
		t.Errorf("返回里仍有 password 明文：%s", entryJSON(t, entry))
	}
}

// TestListEntriesRedactsPasswordField list_entries：每一条都要脱敏。
func TestListEntriesRedactsPasswordField(t *testing.T) {
	f := newFakeAdmin(t)
	seedPasswordSchema(t, f)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "list_entries", map[string]any{"schema": "secret_doc"})
	if err != nil {
		t.Fatalf("list_entries: %v", err)
	}
	page := out.(*api.Page[api.Entry])
	if len(page.Items) != 1 {
		t.Fatalf("want 1 entry, got %d", len(page.Items))
	}
	values := page.Items[0].Values
	if values["api_secret"] != RedactedValue || values["backup_secret"] != RedactedValue {
		t.Fatalf("password 字段未脱敏：%+v", values)
	}
	if values["title"] != "公开标题" {
		t.Fatalf("非 password 字段被改坏了：%+v", values)
	}
}

// TestUpdateEntryRedactsPasswordField 写工具的返回（re-GET 后的 values）同样要脱敏。
func TestUpdateEntryRedactsPasswordField(t *testing.T) {
	f := newFakeAdmin(t)
	seedPasswordSchema(t, f)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "update_entry", map[string]any{
		"entry_id": secretEntryID,
		"values":   map[string]any{"title": "改过的标题"},
	})
	if err != nil {
		t.Fatalf("update_entry: %v", err)
	}
	result := out.(*entryWriteResult)
	if result.Entry.Values["api_secret"] != RedactedValue {
		t.Errorf("update_entry 返回的 password 未脱敏：%v", result.Entry.Values["api_secret"])
	}
	if result.Entry.Values["title"] != "改过的标题" {
		t.Errorf("title = %v, want 改过的标题", result.Entry.Values["title"])
	}
	// 服务端侧存的仍是明文（脱敏只发生在返回给 LLM 的那一层）
	if got := f.entry(secretEntryID); got.Values["api_secret"] != "s3cret-plaintext" {
		t.Errorf("服务端存的 password 被改写了：%v", got.Values["api_secret"])
	}
}

// TestCreateEntryRedactsPasswordField create_entry 的返回也要脱敏。
func TestCreateEntryRedactsPasswordField(t *testing.T) {
	f := newFakeAdmin(t)
	seedPasswordSchema(t, f)
	s := newTestServer(t, f, Options{})

	out, err := callTool(t, s, "create_entry", map[string]any{
		"schema": "secret_doc",
		"values": map[string]any{
			"title":      "新建",
			"api_secret": "brand-new-s3cret",
		},
	})
	if err != nil {
		t.Fatalf("create_entry: %v", err)
	}
	result := out.(*entryWriteResult)
	if result.Entry.Values["api_secret"] != RedactedValue {
		t.Errorf("create_entry 返回的 password 未脱敏：%v", result.Entry.Values["api_secret"])
	}
	if result.Entry.Values["title"] != "新建" {
		t.Errorf("title = %v, want 新建", result.Entry.Values["title"])
	}
}

// TestPasswordRedactionCanBeDisabled CONTFUL_MCP_REDACT_PASSWORD=0（Options 开关）时原样返回。
func TestPasswordRedactionCanBeDisabled(t *testing.T) {
	f := newFakeAdmin(t)
	seedPasswordSchema(t, f)
	s := newTestServer(t, f, Options{DisablePasswordRedaction: true})

	out, err := callTool(t, s, "get_entry", map[string]any{"entry_id": secretEntryID})
	if err != nil {
		t.Fatalf("get_entry: %v", err)
	}
	entry := out.(*api.Entry)
	if entry.Values["api_secret"] != "s3cret-plaintext" {
		t.Fatalf("开关关闭时不应脱敏，实际 api_secret = %v", entry.Values["api_secret"])
	}
}

// TestPasswordRedactionSkipsWhenSchemaUnavailable 拿不到 schema → 不脱敏（保留数据）+ 留痕。
//
// 策略说明：宁可把值给出去并明说「这次没脱敏」，也不静默把 password 抹成 "***"
// （那会让 LLM 以为口令被清空了，进而发起一次真实的覆盖写）。
func TestPasswordRedactionSkipsWhenSchemaUnavailable(t *testing.T) {
	f := newFakeAdmin(t)
	// 条目的 schema_id 指向一个服务端不存在的模型 → GET /content/schemas/:id 404
	const orphanEntryID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	const orphanSchemaID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	f.mu.Lock()
	f.entries[orphanEntryID] = &api.Entry{
		ID: orphanEntryID, SchemaID: orphanSchemaID, SiteID: f.siteID, Locale: "zh-CN",
		Status: "draft", Version: 1,
		Values: map[string]any{"api_secret": "still-plaintext"},
	}
	f.mu.Unlock()
	s := newTestServer(t, f, Options{})

	t.Run("get_entry: 值原样返回（不静默抹掉）", func(t *testing.T) {
		out, err := callTool(t, s, "get_entry", map[string]any{"entry_id": orphanEntryID})
		if err != nil {
			t.Fatalf("get_entry: %v", err)
		}
		entry := out.(*api.Entry)
		if entry.Values["api_secret"] != "still-plaintext" {
			t.Fatalf("schema 不可得时应原样返回，实际 %v", entry.Values["api_secret"])
		}
	})

	t.Run("update_entry: 返回里带 _notes 说明未脱敏", func(t *testing.T) {
		out, err := callTool(t, s, "update_entry", map[string]any{
			"entry_id": orphanEntryID,
			"values":   map[string]any{"api_secret": "rotated"},
		})
		if err != nil {
			t.Fatalf("update_entry: %v", err)
		}
		result := out.(*entryWriteResult)
		found := false
		for _, note := range result.Notes {
			if strings.Contains(note, "were NOT redacted") {
				found = true
			}
		}
		if !found {
			t.Fatalf("未脱敏时必须留痕，实际 _notes = %+v", result.Notes)
		}
	})
}

// TestPasswordRedactionWarnsOnStderrWithoutSchema schema 不可得时必须在 stderr 留一行 WARNING。
//
// 读工具（get_entry / list_entries）的返回类型是 pkg/api 的 *Entry / *Page，挂不上 _notes，
// 所以这类「这次没脱敏」的告知**只能**走 stderr —— 漏了它，用户就彻底无法察觉明文已外泄。
// 判据：stderr 出现 WARNING、说明未脱敏、并指明是哪条条目。
func TestPasswordRedactionWarnsOnStderrWithoutSchema(t *testing.T) {
	f := newFakeAdmin(t)
	const orphanEntryID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	const orphanSchemaID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	f.mu.Lock()
	f.entries[orphanEntryID] = &api.Entry{
		ID: orphanEntryID, SchemaID: orphanSchemaID, SiteID: f.siteID, Locale: "zh-CN",
		Status: "draft", Version: 1,
		Values: map[string]any{"api_secret": "leak-me"},
	}
	f.mu.Unlock()

	var stderr bytes.Buffer
	s := newTestServer(t, f, Options{Err: &stderr})

	if _, err := callTool(t, s, "get_entry", map[string]any{"entry_id": orphanEntryID}); err != nil {
		t.Fatalf("get_entry: %v", err)
	}

	warn := stderr.String()
	if !strings.Contains(warn, "WARNING") {
		t.Fatalf("schema 不可得时未在 stderr 留 WARNING：%q", warn)
	}
	if !strings.Contains(warn, "NOT redacted") {
		t.Fatalf("WARNING 未说明「本次未脱敏」：%q", warn)
	}
	if !strings.Contains(warn, orphanEntryID) {
		t.Fatalf("WARNING 未指明是哪条条目：%q", warn)
	}
}

// TestPasswordRedactorCachesFieldNames 字段名按 schema 缓存（不缓存就是每次读多一次 GET）。
func TestPasswordRedactorCachesFieldNames(t *testing.T) {
	calls := 0
	r := newPasswordRedactor(func(_ context.Context, schemaID string) ([]api.Field, error) {
		calls++
		return []api.Field{
			{Name: "title", FieldType: "text"},
			{Name: "api_secret", FieldType: "password"},
		}, nil
	}, time.Minute)

	for i := 0; i < 3; i++ {
		names, err := r.PasswordFieldNames(context.Background(), "schema-1")
		if err != nil {
			t.Fatalf("PasswordFieldNames: %v", err)
		}
		if len(names) != 1 || names[0] != "api_secret" {
			t.Fatalf("names = %v, want [api_secret]", names)
		}
	}
	if calls != 1 {
		t.Fatalf("loader 调用次数 = %d, want 1（同一 schema 必须命中缓存）", calls)
	}
}

// TestPasswordRedactorNoPasswordFieldsIsNotAnError 模型没有 password 字段是常态，不算错误。
func TestPasswordRedactorNoPasswordFieldsIsNotError(t *testing.T) {
	r := newPasswordRedactor(func(_ context.Context, _ string) ([]api.Field, error) {
		return []api.Field{{Name: "title", FieldType: "text"}}, nil
	}, time.Minute)

	values := map[string]any{"title": "原样"}
	redacted, err := r.RedactValues(context.Background(), "schema-1", values)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if redacted != 0 {
		t.Fatalf("redacted = %d, want 0", redacted)
	}
	if values["title"] != "原样" {
		t.Fatalf("values 被改坏了：%v", values)
	}
}
