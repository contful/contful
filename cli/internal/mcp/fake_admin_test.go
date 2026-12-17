// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/contful/contful/pkg/api"
)

// fakeAdmin 用 httptest 起的假 admin 服务端，只实现 MCP 工具会用到的端点。
//
// 语义刻意对齐 admin 的真实行为，三条最容易写错的都照做了：
//
//  1. **按 scope 判 403**（文案与 admin §3.4 一致：「token lacks required scope: <s> (required by <perm>)」），
//     所以「只读 token 硬调 create_entry」这条链路能真跑出 403；
//  2. **POST/PUT 响应里 values 恒为空、只有 GET 才有**（admin service/entry.go 的
//     parseAndValidateValues 不设 Field 关联 → ToResponse 的 `if v.Field != nil` 收不到值）。
//     这条不照做，update_entry 的 re-GET 就测不出来（E4 的假服务端就栽在这里）；
//  3. **PUT 的 values 是全量替换**（不是合并）—— so 只传一个字段的 PUT 会把别的字段清掉。
type fakeAdmin struct {
	mu     sync.Mutex
	server *httptest.Server

	siteID string
	token  string
	scopes []string

	// selfStatus 非 0 时 /tokens/self 返回该状态码（启动自检失败路径）。
	selfStatus int
	selfMsg    string

	schemas  []api.Schema
	entries  map[string]*api.Entry
	assets   map[string]*api.Asset
	folders  []api.Folder
	entrySeq int

	// requests 记录收到的请求（AC22 的 read-modify-write 证据）。
	requests []fakeRequest
	// lastValues PUT/POST 收到的 values 原文（断言合并结果）。
	lastValues map[string]any
	// lastUpload 最近一次 multipart 上传的表单字段。
	lastUpload fakeUpload
}

// fakeRequest 一条被记录的请求。
type fakeRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// fakeUpload 一次 multipart 上传的表单字段。
type fakeUpload struct {
	Filename string
	Size     int64
	FolderID string
	Alt      string
	Title    string
}

// newFakeAdmin 起假服务端并种子数据：site A、schema `article`（含 media 字段 cover）、一条已发布条目。
func newFakeAdmin(t *testing.T) *fakeAdmin {
	t.Helper()
	f := &fakeAdmin{
		siteID:  "11111111-1111-4111-8111-111111111111",
		token:   "ctf_fakefakefakefakefake",
		scopes:  []string{"read", "write_draft"},
		entries: map[string]*api.Entry{},
		assets:  map[string]*api.Asset{},
		schemas: []api.Schema{{
			ID:   "22222222-2222-4222-8222-222222222222",
			Slug: "article",
			Name: "Article",
			Kind: "collection",
			Fields: []api.Field{
				{Name: "title", FieldType: "text"},
				{Name: "body", FieldType: "richtext"},
				{Name: "cover", FieldType: "media"},
				{Name: "summary", FieldType: "text"},
			},
		}},
		folders: []api.Folder{{
			ID:   "55555555-5555-4555-8555-555555555555",
			Name: "covers",
			Slug: "covers",
			Path: "/covers",
		}},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

// URL 假服务端根地址。
func (f *fakeAdmin) URL() string { return f.server.URL }

// setScopes 改这张 token 的 scopes（模拟服务端权威值）。
func (f *fakeAdmin) setScopes(scopes ...string) {
	f.mu.Lock()
	f.scopes = scopes
	f.mu.Unlock()
}

// hasScope 与 admin 同语义：写类 scope 蕴含 read。
func (f *fakeAdmin) hasScope(scope string) bool {
	for _, s := range f.scopes {
		if s == scope {
			return true
		}
		if scope == api.ScopeRead && s != api.ScopeRead {
			return true
		}
	}
	return false
}

// requestsFor 取某个路径集合的请求记录（断言「有没有发请求」用）。
func (f *fakeAdmin) requestsFor(path string) []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeRequest, 0, len(f.requests))
	for _, r := range f.requests {
		if r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// countMethod 统计某方法+路径的请求次数。
func (f *fakeAdmin) countMethod(method, path string) int {
	n := 0
	for _, r := range f.requestsFor(path) {
		if r.Method == method {
			n++
		}
	}
	return n
}

// entry 取当前条目快照。
func (f *fakeAdmin) entry(id string) *api.Entry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.entries[id]
}

// handle 路由分发（静态路径优先，顺序与 admin main.go 的注册一致）。
func (f *fakeAdmin) handle(w http.ResponseWriter, r *http.Request) {
	if got := r.Header.Get("Authorization"); got != "Bearer "+f.token {
		f.fail(w, http.StatusUnauthorized, 401, "invalid token")
		return
	}
	f.record(r)

	const base = "/admin/api/v1"
	path := strings.TrimPrefix(r.URL.Path, base)

	switch {
	case path == "/tokens/self" && r.Method == http.MethodGet:
		f.handleSelf(w, r)
	case path == "/content/schemas" && r.Method == http.MethodGet:
		if !f.allow(w, api.ScopeRead, "schema:read") {
			return
		}
		f.handleSchemaList(w, r)
	case strings.HasPrefix(path, "/content/schemas/") && r.Method == http.MethodGet:
		if !f.allow(w, api.ScopeRead, "schema:read") {
			return
		}
		f.handleSchemaGet(w, strings.TrimPrefix(path, "/content/schemas/"))
	case path == "/content/entries/batch-publish" && r.Method == http.MethodPost:
		if !f.allow(w, api.ScopePublish, "entry:publish") {
			return
		}
		f.ok(w, BatchPublishResult{SuccessCount: 1, FailedCount: 0})
	case path == "/content/entries" && r.Method == http.MethodGet:
		if !f.allow(w, api.ScopeRead, "entry:read") {
			return
		}
		f.handleEntryList(w, r)
	case path == "/content/entries" && r.Method == http.MethodPost:
		if !f.allow(w, api.ScopeWriteDraft, "entry:write") {
			return
		}
		f.handleEntryCreate(w, r)
	case strings.HasPrefix(path, "/content/entries/") && r.Method == http.MethodGet &&
		strings.HasSuffix(path, "/versions"):
		if !f.allow(w, api.ScopeRead, "entry:read") {
			return
		}
		f.ok(w, []api.EntryVersion{{Version: 1, ChangeSummary: "init"}})
	case strings.HasPrefix(path, "/content/entries/") && r.Method == http.MethodPost &&
		strings.HasSuffix(path, "/publish"):
		if !f.allow(w, api.ScopePublish, "entry:publish") {
			return
		}
		f.handlePublish(w, strings.TrimSuffix(strings.TrimPrefix(path, "/content/entries/"), "/publish"), true)
	case strings.HasPrefix(path, "/content/entries/") && r.Method == http.MethodPost &&
		strings.HasSuffix(path, "/unpublish"):
		if !f.allow(w, api.ScopePublish, "entry:publish") {
			return
		}
		f.handlePublish(w, strings.TrimSuffix(strings.TrimPrefix(path, "/content/entries/"), "/unpublish"), false)
	case strings.HasPrefix(path, "/content/entries/") && r.Method == http.MethodGet:
		if !f.allow(w, api.ScopeRead, "entry:read") {
			return
		}
		f.handleEntryGet(w, r, strings.TrimPrefix(path, "/content/entries/"))
	case strings.HasPrefix(path, "/content/entries/") && r.Method == http.MethodPut:
		if !f.allow(w, api.ScopeWriteDraft, "entry:write") {
			return
		}
		f.handleEntryUpdate(w, r, strings.TrimPrefix(path, "/content/entries/"))
	case path == "/assets/folders/tree" && r.Method == http.MethodGet:
		if !f.allow(w, api.ScopeRead, "asset:read") {
			return
		}
		f.ok(w, f.folders)
	case path == "/assets" && r.Method == http.MethodGet:
		if !f.allow(w, api.ScopeRead, "asset:read") {
			return
		}
		f.handleAssetList(w, r)
	case path == "/assets" && r.Method == http.MethodPost:
		if !f.allow(w, api.ScopeWriteDraft, "asset:write") {
			return
		}
		f.handleAssetUpload(w, r)
	case strings.HasPrefix(path, "/assets/") && r.Method == http.MethodGet:
		if !f.allow(w, api.ScopeRead, "asset:read") {
			return
		}
		f.handleAssetGet(w, strings.TrimPrefix(path, "/assets/"))
	case strings.HasPrefix(path, "/assets/") && r.Method == http.MethodPut:
		if !f.allow(w, api.ScopeWriteDraft, "asset:write") {
			return
		}
		f.handleAssetUpdate(w, r, strings.TrimPrefix(path, "/assets/"))
	default:
		f.fail(w, http.StatusNotFound, 404, "route not found: "+r.Method+" "+path)
	}
}

// record 记录请求（body 解析成 map，便于断言）。
//
// 注意：读了 body 必须原样放回去，否则后面的 handler 会读到 EOF
// （假服务端自己把自己饿死了，报出来的是 400 EOF 而不是工具层错误）。
func (f *fakeAdmin) record(r *http.Request) {
	entry := fakeRequest{Method: r.Method, Path: strings.TrimPrefix(r.URL.Path, "/admin/api/v1"), Query: r.URL.RawQuery}
	if r.Body != nil && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err == nil {
			entry.Body = body
		}
	}
	f.mu.Lock()
	f.requests = append(f.requests, entry)
	f.mu.Unlock()
}

// allow scope 门禁：不够就 403（文案对齐 admin RequirePermission 的 token 分支）。
func (f *fakeAdmin) allow(w http.ResponseWriter, scope, perm string) bool {
	if f.hasScope(scope) {
		return true
	}
	f.fail(w, http.StatusForbidden, 403,
		fmt.Sprintf("token lacks required scope: %s (required by %s)", scope, perm))
	return false
}

func (f *fakeAdmin) ok(w http.ResponseWriter, data any) {
	writeEnvelope(w, http.StatusOK, 200, "success", data)
}

func (f *fakeAdmin) created(w http.ResponseWriter, data any) {
	writeEnvelope(w, http.StatusCreated, 200, "success", data)
}

func (f *fakeAdmin) fail(w http.ResponseWriter, status, code int, msg string) {
	writeEnvelope(w, status, code, msg, nil)
}

func writeEnvelope(w http.ResponseWriter, status, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	payload := map[string]any{"code": code, "msg": msg}
	if data != nil {
		payload["data"] = data
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// --- 各端点实现 -------------------------------------------------------------

func (f *fakeAdmin) handleSelf(w http.ResponseWriter, _ *http.Request) {
	if f.selfStatus != 0 {
		f.fail(w, f.selfStatus, f.selfStatus, f.selfMsg)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ok(w, api.TokenSelf{
		ID:     "33333333-3333-4333-8333-333333333333",
		Name:   "mcp-agent",
		SiteID: f.siteID,
		Scopes: append([]string(nil), f.scopes...),
		Status: "active",
	})
}

func (f *fakeAdmin) handleSchemaList(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	f.mu.Lock()
	items := make([]api.Schema, len(f.schemas))
	copy(items, f.schemas)
	f.mu.Unlock()
	start := (page - 1) * size
	if start > len(items) {
		start = len(items)
	}
	end := start + size
	if end > len(items) {
		end = len(items)
	}
	f.ok(w, api.Page[api.Schema]{Items: items[start:end], Total: int64(len(items)), Page: page, PageSize: size})
}

func (f *fakeAdmin) handleSchemaGet(w http.ResponseWriter, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.schemas {
		if f.schemas[i].ID == id {
			f.ok(w, f.schemas[i])
			return
		}
	}
	f.fail(w, http.StatusNotFound, 404, "schema not found: "+id)
}

func (f *fakeAdmin) handleEntryList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	f.mu.Lock()
	items := make([]api.Entry, 0, len(f.entries))
	for _, entry := range f.entries {
		if schemaID := query.Get("schema_id"); schemaID != "" && entry.SchemaID != schemaID {
			continue
		}
		if status := query.Get("status"); status != "" && entry.Status != status {
			continue
		}
		items = append(items, *entry)
	}
	total := int64(len(items))
	f.mu.Unlock()
	f.ok(w, api.Page[api.Entry]{Items: items, Total: total, Page: 1, PageSize: 20})
}

func (f *fakeAdmin) handleEntryCreate(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.fail(w, http.StatusBadRequest, 400, err.Error())
		return
	}
	schemaID, _ := body["schema_id"].(string)
	values, _ := body["values"].(map[string]any)
	if err := f.validateValues(values); err != nil {
		f.fail(w, http.StatusBadRequest, 400, err.Error())
		return
	}

	f.mu.Lock()
	f.entrySeq++
	id := fmt.Sprintf("44444444-4444-4444-8444-%012d", f.entrySeq)
	entry := &api.Entry{
		ID: id, SchemaID: schemaID, SiteID: f.siteID, Locale: "zh-CN",
		Status: "draft", Version: 1, Values: values,
	}
	f.entries[id] = entry
	f.lastValues = values
	f.mu.Unlock()

	// ⚠️ 照抄 admin：POST 响应里 values 为空（只有 GET 带 values）
	f.created(w, stripValues(entry))
}

func (f *fakeAdmin) handleEntryGet(w http.ResponseWriter, r *http.Request, id string) {
	f.mu.Lock()
	entry, ok := f.entries[id]
	f.mu.Unlock()
	if !ok {
		f.fail(w, http.StatusNotFound, 404, "entry not found: "+id)
		return
	}
	copyEntry := *entry
	if populate := r.URL.Query().Get("populate"); populate != "" {
		copyEntry.Resolved = map[string]any{}
		for _, field := range strings.Split(populate, ",") {
			switch field {
			case "cover":
				copyEntry.Resolved["cover"] = []map[string]any{{
					"id":  "66666666-6666-4666-8666-666666666666",
					"url": "https://cdn.example.com/cover.png", "width": 1200, "height": 800, "alt": "cover",
				}}
			case "summary":
				// 故意不给：asset 已删 / 跨站时该 key 不出现（PRD §7.3 第 5 条）
			}
		}
		if len(copyEntry.Resolved) == 0 {
			copyEntry.Resolved = nil
		}
	}
	f.ok(w, copyEntry)
}

// handleEntryUpdate 复刻 admin 的 PUT：values 全量替换（不合并）。
func (f *fakeAdmin) handleEntryUpdate(w http.ResponseWriter, r *http.Request, id string) {
	body := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.fail(w, http.StatusBadRequest, 400, err.Error())
		return
	}
	if status, ok := body["status"].(string); ok && status != "" {
		// admin 的跨发布边界判定（canPublish）：假服务端只认「publish scope 才能改 status」
		if !f.hasScope(api.ScopePublish) {
			f.fail(w, http.StatusForbidden, 403, "entry status transition requires entry:publish permission")
			return
		}
	}
	values, hasValues := body["values"].(map[string]any)
	if hasValues {
		if err := f.validateValues(values); err != nil {
			f.fail(w, http.StatusBadRequest, 400, err.Error())
			return
		}
	}

	f.mu.Lock()
	entry, ok := f.entries[id]
	if !ok {
		f.mu.Unlock()
		f.fail(w, http.StatusNotFound, 404, "entry not found: "+id)
		return
	}
	contentChanged := false
	if hasValues {
		// 全量替换：null 值 = 清空该字段（不落行）。**空 map 现在是合法请求**
		// （v1.9.1 ⑤：`"values": {}` = 清空该条目的全部字段值；此前被 admin 的
		// `if len(req.Values) > 0` 吞掉，所以「清空最后一个字段」不可表达）。
		cleaned := make(map[string]any, len(values))
		for k, v := range values {
			if v == nil {
				continue
			}
			cleaned[k] = v
		}
		entry.Values = cleaned
		f.lastValues = cleaned
		contentChanged = true
	}
	if title, ok := body["seo_title"].(string); ok {
		if title != entry.SEOTitle {
			entry.SEOTitle = title
			contentChanged = true
		}
	}
	// v1.9.1 ④：内容真的变了就 version++（照抄 admin 的 applyEntryContentFields 口径）
	if contentChanged {
		entry.Version++
	}
	copyEntry := *entry
	f.mu.Unlock()

	// ⚠️ 照抄 admin：PUT 响应里 values 为空
	f.ok(w, stripValues(&copyEntry))
}

func (f *fakeAdmin) handlePublish(w http.ResponseWriter, id string, publish bool) {
	f.mu.Lock()
	entry, ok := f.entries[id]
	if !ok {
		f.mu.Unlock()
		f.fail(w, http.StatusNotFound, 404, "entry not found: "+id)
		return
	}
	if publish {
		entry.Status = "published"
	} else {
		entry.Status = "draft"
	}
	entry.Version++
	copyEntry := *entry
	f.mu.Unlock()
	f.ok(w, copyEntry)
}

func (f *fakeAdmin) handleAssetList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	f.mu.Lock()
	items := make([]api.Asset, 0, len(f.assets))
	for _, asset := range f.assets {
		if assetType := query.Get("type"); assetType != "" && asset.Type != assetType {
			continue
		}
		items = append(items, *asset)
	}
	total := int64(len(items))
	f.mu.Unlock()
	f.ok(w, api.Page[api.Asset]{Items: items, Total: total, Page: 1, PageSize: 20})
}

func (f *fakeAdmin) handleAssetUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		f.fail(w, http.StatusBadRequest, 400, err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		f.fail(w, http.StatusBadRequest, 400, "file is required")
		return
	}
	defer func() { _ = file.Close() }()
	raw, _ := io.ReadAll(file)

	f.mu.Lock()
	f.lastUpload = fakeUpload{
		Filename: header.Filename, Size: int64(len(raw)),
		FolderID: r.FormValue("folder_id"), Alt: r.FormValue("alt"), Title: r.FormValue("title"),
	}
	asset := &api.Asset{
		ID: "77777777-7777-4777-8777-777777777777", SiteID: f.siteID,
		Name: header.Filename, OriginalName: header.Filename, Type: "image",
		MimeType: "image/png", Size: int64(len(raw)), URL: "https://cdn.example.com/" + header.Filename,
		FolderID: r.FormValue("folder_id"), Alt: r.FormValue("alt"), Title: r.FormValue("title"),
	}
	f.assets[asset.ID] = asset
	f.mu.Unlock()
	f.created(w, asset)
}

func (f *fakeAdmin) handleAssetGet(w http.ResponseWriter, id string) {
	f.mu.Lock()
	asset, ok := f.assets[id]
	f.mu.Unlock()
	if !ok {
		f.fail(w, http.StatusNotFound, 404, "asset not found: "+id)
		return
	}
	f.ok(w, asset)
}

func (f *fakeAdmin) handleAssetUpdate(w http.ResponseWriter, r *http.Request, id string) {
	body := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.fail(w, http.StatusBadRequest, 400, err.Error())
		return
	}
	f.mu.Lock()
	asset, ok := f.assets[id]
	if !ok {
		f.mu.Unlock()
		f.fail(w, http.StatusNotFound, 404, "asset not found: "+id)
		return
	}
	if alt, ok := body["alt"].(string); ok {
		asset.Alt = alt
	}
	if title, ok := body["title"].(string); ok {
		asset.Title = title
	}
	copyAsset := *asset
	f.mu.Unlock()
	f.ok(w, copyAsset)
}

// validateValues 校验 media 字段的写入形态（复刻 admin v1.8.0 的 `field <name>: <原因>` 文案）。
func (f *fakeAdmin) validateValues(values map[string]any) error {
	for name, value := range values {
		if value == nil {
			continue // null = 清空
		}
		if name != "cover" {
			continue
		}
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("field cover: media value must be an object {\"asset_ids\":[...]}")
		}
		ids, ok := object["asset_ids"].([]any)
		if !ok || len(ids) == 0 {
			return fmt.Errorf("field cover: asset_ids is required")
		}
		first, _ := ids[0].(string)
		if first == "99999999-9999-4999-8999-999999999999" {
			return fmt.Errorf("field cover: asset %s not found in this site", first)
		}
	}
	return nil
}

// stripValues 返回 values 为空的副本（照抄 admin 的 POST/PUT 响应缺陷）。
func stripValues(entry *api.Entry) *api.Entry {
	copyEntry := *entry
	copyEntry.Values = nil
	return &copyEntry
}

// newTestServer 用假服务端起一个 MCP Server（不 Run，测试直接调 Startup / 方法）。
func newTestServer(t *testing.T, fake *fakeAdmin, opts Options) *Server {
	t.Helper()
	client := api.New(api.Options{BaseURL: fake.URL(), Token: fake.token})
	opts.Token = fake.token
	if opts.Err == nil {
		opts.Err = io.Discard
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	if opts.In == nil {
		opts.In = strings.NewReader("")
	}
	return NewServer(client, opts)
}

// callTool 直接调一个工具的 handler（绕开 stdio，便于断言返回载荷）。
func callTool(t *testing.T, s *Server, name string, args map[string]any) (any, error) {
	t.Helper()
	if s.reg == nil {
		if _, err := s.Startup(context.Background()); err != nil {
			t.Fatalf("Startup: %v", err)
		}
	}
	for _, def := range s.reg.Defs() {
		if def.Tool.Name != name {
			continue
		}
		return def.Run(context.Background(), NewArgs(args))
	}
	t.Fatalf("tool %q is not registered", name)
	return nil, nil
}
