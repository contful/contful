// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/contful/contful/cli/internal/config"
	"github.com/contful/contful/pkg/api"
)

// fakeAdmin 用 httptest 起的假 admin 服务端（只实现 CLI 用到的端点）。
//
// 语义逐条对齐 admin 的真实行为，尤其是两条最容易写错的：
//   - PUT /content/entries/:id 的 values 是**全量替换**（R-6）；
//   - 列表接口不预载 values（只有带 populate 才预载），所以 pull 必须逐个 GET。
type fakeAdmin struct {
	mu       sync.Mutex
	siteID   string
	scopes   []string
	schemas  map[string]*api.Schema
	entries  map[string]*api.Entry
	schemaID int
	fieldSeq int
	entrySeq int
	requests []fakeRequest

	// failStatus 非 0 时所有请求都返回该错误（验证退出码映射）
	failStatus int
	failMsg    string

	// enforceSite 为 true 时校验 X-Site-ID：缺失走「token 站点回填」，
	// 与 f.siteID 不一致 → 403 site mismatch（对齐 admin 侧 TokenOrJWT，arch §5.4）。
	// 默认 false：其余用例不关心站点校验，避免影响既有断言。
	enforceSite bool

	// 登录链路
	cryptoMode    string
	pubKeyPEM     string
	privKey       *rsa.PrivateKey
	password      string
	mfaCode       string
	mfaToken      string
	lastLoginBody map[string]any
	lastUpload    fakeUpload
}

// fakeUpload 记录一次资产上传的表单字段（断言 pkg/api 的字段名对齐）。
type fakeUpload struct {
	Filename string
	Size     int
	FolderID string
	Alt      string
	Title    string
}

// fakeRequest 一次被记录的请求。
type fakeRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// newFakeAdmin 建假服务端 + 种子数据：schema `article`（含 media/relation/password 字段）与一个条目。
func newFakeAdmin(t *testing.T) *fakeAdmin {
	t.Helper()
	pubPEM, priv := rsaKeyPair(t)
	f := &fakeAdmin{
		siteID:     "site-1",
		scopes:     []string{"read", "write_draft"},
		schemas:    map[string]*api.Schema{},
		entries:    map[string]*api.Entry{},
		cryptoMode: "rsa",
		pubKeyPEM:  pubPEM,
		privKey:    priv,
		password:   "Passw0rd!",
		mfaCode:    "123456",
	}
	f.seed()
	return f
}

// seed 种子数据。
func (f *fakeAdmin) seed() {
	f.schemas["schema-article"] = &api.Schema{
		ID:                "schema-article",
		SiteID:            f.siteID,
		Name:              "文章",
		Slug:              "article",
		Description:       "博客文章",
		Kind:              "collection",
		IsActive:          true,
		SortOrder:         1,
		VersioningEnabled: true,
		Fields: []api.Field{
			{ID: "field-1", SchemaID: "schema-article", Name: "title", Label: "标题", FieldType: "text", SortOrder: 1},
			{ID: "field-2", SchemaID: "schema-article", Name: "body", Label: "正文", FieldType: "rich_text", SortOrder: 2},
			{ID: "field-3", SchemaID: "schema-article", Name: "cover", Label: "封面", FieldType: "media", SortOrder: 3,
				Config: map[string]any{"media": map[string]any{"asset_types": []any{"image"}, "multiple": true}}},
			{ID: "field-4", SchemaID: "schema-article", Name: "author", Label: "作者", FieldType: "relation", SortOrder: 4},
			{ID: "field-5", SchemaID: "schema-article", Name: "secret", Label: "口令", FieldType: "password", SortOrder: 5},
		},
	}
	f.fieldSeq = 5
	f.schemaID = 1
	f.entrySeq = 1
	f.entries["entry-1"] = &api.Entry{
		ID:          "entry-1",
		SchemaID:    "schema-article",
		SiteID:      f.siteID,
		Locale:      "zh-CN",
		Status:      "draft",
		Version:     1,
		SEOTitle:    "原标题",
		SEOKeywords: []string{"contful"},
		CreatedTime: "2026-01-15T10:30:00Z",
		UpdatedTime: "2026-05-20T14:22:00Z",
		Values: map[string]any{
			"title":  "标题",
			"body":   "正文\n第二行\n",
			"cover":  map[string]any{"asset_ids": []any{"asset-1", "asset-2"}},
			"author": map[string]any{"refs": []any{map[string]any{"schema": "author", "id": "entry-9"}}},
			"secret": "s3cret",
		},
	}
}

// ---------------------------------------------------------------------------
// 路由
// ---------------------------------------------------------------------------

// ServeHTTP 路由分发（admin 前缀固定 /admin/api/v1，基地址推导由 pkg/api 负责）。
func (f *fakeAdmin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// multipart 请求不能预先读 body（否则 handler 里的 ParseMultipartForm 拿不到）
	var body map[string]any
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "multipart/") {
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
	}

	f.mu.Lock()
	f.requests = append(f.requests, fakeRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
	failStatus, failMsg := f.failStatus, f.failMsg
	enforceSite, siteID := f.enforceSite, f.siteID
	f.mu.Unlock()
	if failStatus != 0 {
		writeErr(w, failStatus, failMsg)
		return
	}
	// 站点绑定校验（arch §5.4）：X-Site-ID 缺省 = 回填 token 站点；与 token 站点不一致 → 403
	if enforceSite {
		if got := r.Header.Get("X-Site-ID"); got != "" && !strings.EqualFold(got, siteID) {
			writeErr(w, http.StatusForbidden, "site mismatch: this token is bound to site "+siteID)
			return
		}
	}

	path := strings.TrimPrefix(r.URL.Path, "/admin/api/v1")
	segments := strings.Split(strings.Trim(path, "/"), "/")
	if len(segments) == 0 || segments[0] == "" {
		writeErr(w, http.StatusNotFound, "unknown path "+path)
		return
	}

	switch segments[0] {
	case "tokens":
		if len(segments) == 2 && segments[1] == "self" {
			f.handleTokenSelf(w)
			return
		}
	case "auth":
		switch {
		case len(segments) == 3 && segments[1] == "public" && segments[2] == "key":
			f.handlePublicKey(w)
			return
		case len(segments) == 2 && segments[1] == "login":
			f.handleLogin(w, body)
			return
		case len(segments) == 3 && segments[1] == "mfa" && segments[2] == "verify":
			f.handleMFAVerify(w, body)
			return
		}
	case "content":
		switch {
		case len(segments) == 2 && segments[1] == "schemas":
			switch r.Method {
			case http.MethodGet:
				f.handleSchemaList(w, r)
			case http.MethodPost:
				f.handleSchemaCreate(w, body)
			default:
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			}
			return
		case len(segments) == 3 && segments[1] == "schemas":
			f.handleSchemaItem(w, r, segments[2], body)
			return
		case len(segments) == 4 && segments[1] == "schemas" && segments[3] == "fields":
			if r.Method == http.MethodPost {
				f.handleFieldCreate(w, segments[2], body)
				return
			}
		case len(segments) == 5 && segments[1] == "schemas" && segments[3] == "fields":
			f.handleFieldItem(w, r, segments[2], segments[4], body)
			return
		case len(segments) == 2 && segments[1] == "entries":
			switch r.Method {
			case http.MethodGet:
				f.handleEntryList(w, r)
			case http.MethodPost:
				f.handleEntryCreate(w, body)
			default:
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			}
			return
		case len(segments) == 3 && segments[1] == "entries":
			f.handleEntryItem(w, r, segments[2], body)
			return
		case len(segments) == 4 && segments[1] == "entries":
			if segments[3] == "versions" {
				f.handleEntryVersions(w, segments[2])
				return
			}
			f.handleEntryAction(w, segments[2], segments[3])
			return
		}
	case "assets":
		switch {
		case len(segments) == 1:
			if r.Method == http.MethodGet {
				f.handleAssetList(w, r)
				return
			}
			if r.Method == http.MethodPost {
				f.handleAssetUpload(w, r)
				return
			}
		case len(segments) == 2:
			if r.Method == http.MethodGet {
				f.handleAssetGet(w, segments[1])
				return
			}
		}
	}
	writeErr(w, http.StatusNotFound, "unknown path "+path)
}

// ---------------------------------------------------------------------------
// handlers
// ---------------------------------------------------------------------------

func (f *fakeAdmin) handleTokenSelf(w http.ResponseWriter) {
	f.mu.Lock()
	defer f.mu.Unlock()
	writeData(w, http.StatusOK, api.TokenSelf{
		ID:     "token-1",
		Name:   "test-token",
		SiteID: f.siteID,
		Scopes: f.scopes,
		Status: "active",
	})
}

func (f *fakeAdmin) handleSchemaList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	page, size := queryInt(r, "page", 1), queryInt(r, "page_size", 20)
	ids := make([]string, 0, len(f.schemas))
	for id := range f.schemas {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	items := make([]api.Schema, 0, len(ids))
	for _, id := range ids {
		clone := *f.schemas[id]
		clone.Fields = nil // 真实 admin 的列表不带宽表
		items = append(items, clone)
	}
	writeData(w, http.StatusOK, pageOf(slicePage(items, page, size), len(items), page, size))
}

func (f *fakeAdmin) handleSchemaCreate(w http.ResponseWriter, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.schemaID++
	id := fmt.Sprintf("schema-%d", f.schemaID)
	schema := &api.Schema{
		ID:                id,
		SiteID:            f.siteID,
		Name:              stringField(body, "name"),
		Slug:              stringField(body, "slug"),
		Description:       stringField(body, "description"),
		Kind:              stringField(body, "kind"),
		VersioningEnabled: boolField(body, "versioning_enabled"),
		IsActive:          true,
		SortOrder:         intField(body, "sort_order"),
	}
	if v, ok := body["draft_autosave_interval"]; ok {
		if n, ok := v.(float64); ok {
			interval := int(n)
			schema.DraftAutosaveInterval = &interval
		}
	}
	f.schemas[id] = schema
	writeData(w, http.StatusCreated, schema)
}

func (f *fakeAdmin) handleSchemaItem(w http.ResponseWriter, r *http.Request, id string, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	schema, ok := f.schemas[id]
	if !ok {
		writeErr(w, http.StatusNotFound, "schema not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeData(w, http.StatusOK, schema)
	case http.MethodPut:
		applySchemaPatch(schema, body)
		writeData(w, http.StatusOK, schema)
	case http.MethodDelete:
		delete(f.schemas, id)
		writeData(w, http.StatusOK, map[string]any{"deleted": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (f *fakeAdmin) handleFieldCreate(w http.ResponseWriter, schemaID string, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	schema, ok := f.schemas[schemaID]
	if !ok {
		writeErr(w, http.StatusNotFound, "schema not found")
		return
	}
	f.fieldSeq++
	field := api.Field{
		ID:          fmt.Sprintf("field-%d", f.fieldSeq),
		SchemaID:    schemaID,
		Name:        stringField(body, "name"),
		Label:       stringField(body, "label"),
		Description: stringField(body, "description"),
		FieldType:   stringField(body, "field_type"),
		SortOrder:   intField(body, "sort_order"),
	}
	// 与 PUT 同一套 JSONB 语义（null → `{}`、对象 → 原样、非对象 → 400）：
	// 创建时 admin 的 FieldCreate.Config 也是 JSONB，非对象同样是解码 400。
	bad := ""
	if !applyJSONBColumn(body, "config", &field.Config, &bad) ||
		!applyJSONBColumn(body, "validation", &field.Validation, &bad) ||
		!applyJSONBColumn(body, "display", &field.Display, &bad) {
		f.fieldSeq-- // 请求被拒，序号回退（与真服务端「没创建成功」一致）
		writeErr(w, http.StatusBadRequest, bad+" must be a JSON object or null")
		return
	}
	if v, ok := body["default_value"]; ok {
		field.DefaultValue = v
	}
	if v, ok := body["conditional_display"]; ok {
		field.ConditionalDisplay = v
	}
	schema.Fields = append(schema.Fields, field)
	writeData(w, http.StatusCreated, field)
}

func (f *fakeAdmin) handleFieldItem(w http.ResponseWriter, r *http.Request, schemaID, fieldID string, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	schema, ok := f.schemas[schemaID]
	if !ok {
		writeErr(w, http.StatusNotFound, "schema not found")
		return
	}
	index := -1
	for i := range schema.Fields {
		if schema.Fields[i].ID == fieldID {
			index = i
			break
		}
	}
	if index < 0 {
		writeErr(w, http.StatusNotFound, "field not found")
		return
	}
	switch r.Method {
	case http.MethodPut:
		field := &schema.Fields[index]
		if v, ok := body["name"]; ok {
			field.Name = stringField(body, "name")
			_ = v
		}
		if _, ok := body["label"]; ok {
			field.Label = stringField(body, "label")
		}
		if _, ok := body["description"]; ok {
			field.Description = stringField(body, "description")
		}
		if _, ok := body["field_type"]; ok {
			field.FieldType = stringField(body, "field_type")
		}
		if _, ok := body["sort_order"]; ok {
			field.SortOrder = intField(body, "sort_order")
		}
		// 与 admin/service/schema.go 的 UpdateField 一致（v1.9.3 / 方案 B）：
		// config / validation / display 是 `Optional[JSONB]` —— `null` = 清空 = 落
		// **空对象 `{}`**（三列 JSONB NOT NULL，落不了 NULL），键缺省 = 不改。
		// 非对象值（字符串 / 数组 …）真服务端会在解码时 400，这里也一样 ——
		// 假服务端不许比真服务端「更能干」（否则会把 CLI 侧的坏请求掩盖成静默降级）。
		bad := ""
		if !applyJSONBColumn(body, "config", &field.Config, &bad) ||
			!applyJSONBColumn(body, "validation", &field.Validation, &bad) ||
			!applyJSONBColumn(body, "display", &field.Display, &bad) {
			writeErr(w, http.StatusBadRequest, bad+" must be a JSON object or null")
			return
		}
		// default_value / conditional_display 是可空列：`null` = 清空 = 落 NULL。
		if v, ok := body["default_value"]; ok {
			field.DefaultValue = v // nil 即清空
		}
		if v, ok := body["conditional_display"]; ok {
			field.ConditionalDisplay = v // nil 即清空
		}
		writeData(w, http.StatusOK, field)
	case http.MethodDelete:
		schema.Fields = append(schema.Fields[:index], schema.Fields[index+1:]...)
		writeData(w, http.StatusOK, map[string]any{"deleted": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// entryWithoutValues 模拟 admin 的 POST/PUT 响应：**values 恒为空**。
//
// 根因（admin 源码坐标，2026-12）：
//   - service/entry.go:116（Create）/ :291（Update）都是 `entry.Values = values`，
//     而 parseAndValidateValues（:717-721）只设 FieldID、**不设 Field 关联**；
//   - model/entry_dto.go:161 的 `if v.Field != nil` 才收值 → resp.Values 落成空
//     map，被 `json:"values,omitempty"` 省略。
//
// 只有 GET（GetByIDWithValues → Preload("Field")）才带 values。
// 假服务端必须同样「GET 有 / POST·PUT 没有」——否则「CLI 拿 POST/PUT 响应去回写
// 本地文件 → fields 整段写空」这个真实缺陷在测试里根本看不见。
func entryWithoutValues(entry *api.Entry) api.Entry {
	if entry == nil {
		return api.Entry{}
	}
	clone := *entry
	clone.Values = nil
	return clone
}

func (f *fakeAdmin) handleEntryList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	page, size := queryInt(r, "page", 1), queryInt(r, "page_size", 20)
	query := r.URL.Query()

	var items []api.Entry
	ids := make([]string, 0, len(f.entries))
	for id := range f.entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		entry := f.entries[id]
		if want := query.Get("schema_id"); want != "" && entry.SchemaID != want {
			continue
		}
		if want := query.Get("locale"); want != "" && entry.Locale != want {
			continue
		}
		if want := query.Get("status"); want != "" && entry.Status != want {
			continue
		}
		clone := *entry
		clone.Values = nil // 真实 admin：不传 populate 不预载 values
		if schema, ok := f.schemas[entry.SchemaID]; ok {
			summary := *schema
			summary.Fields = nil
			clone.Schema = &summary
		}
		items = append(items, clone)
	}
	writeData(w, http.StatusOK, pageOf(slicePage(items, page, size), len(items), page, size))
}

func (f *fakeAdmin) handleEntryCreate(w http.ResponseWriter, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	schemaID := stringField(body, "schema_id")
	if _, ok := f.schemas[schemaID]; !ok {
		writeErr(w, http.StatusBadRequest, "schema not found")
		return
	}
	f.entrySeq++
	id := fmt.Sprintf("entry-%d", f.entrySeq)
	locale := stringField(body, "locale")
	if locale == "" {
		locale = "zh-CN"
	}
	entry := &api.Entry{
		ID:             id,
		SchemaID:       schemaID,
		SiteID:         f.siteID,
		Locale:         locale,
		Status:         "draft",
		Version:        1,
		Values:         mapField(body, "values"),
		SEOTitle:       stringField(body, "seo_title"),
		SEODescription: stringField(body, "seo_description"),
		SortWeight:     intField(body, "sort_weight"),
		CreatedTime:    "2026-06-01T00:00:00Z",
		UpdatedTime:    "2026-06-01T00:00:00Z",
	}
	if raw, ok := body["seo_keywords"].([]any); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok {
				entry.SEOKeywords = append(entry.SEOKeywords, s)
			}
		}
	}
	f.entries[id] = entry
	writeData(w, http.StatusCreated, entryWithoutValues(entry))
}

func (f *fakeAdmin) handleEntryItem(w http.ResponseWriter, r *http.Request, id string, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.entries[id]
	if !ok {
		writeErr(w, http.StatusNotFound, "entry not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeData(w, http.StatusOK, entry)
	case http.MethodPut:
		// values 是**全量替换**（与 admin/internal/service/entry.go 一致）。
		//
		// v1.9.1 ⑤：`"values": {}`（非 nil 空 map）现在是**合法且有意义**的请求 ——
		// 清空该条目的全部字段值；键缺失 / null 才是「不动字段值」。
		contentChanged := false
		if raw, present := body["values"]; present {
			if asMap, ok := raw.(map[string]any); ok {
				// 与 admin/service/entry.go 一致：value == nil → cleared → **不产生
				// entry_values 行**，所以响应里这个 key 也就不存在（不是留一个 null）。
				entry.Values = make(map[string]any, len(asMap))
				for k, v := range asMap {
					if v == nil {
						continue
					}
					entry.Values[k] = v
				}
				contentChanged = true
			}
		}
		if _, ok := body["locale"]; ok {
			if v := stringField(body, "locale"); v != entry.Locale {
				entry.Locale = v
				contentChanged = true
			}
		}
		// 状态流转（与 admin 的 prepareEntryUpdate 同口径）：只有「进入 published」由发布副作用 +1，
		// 其余状态流转（draft<->archived、取消发布）不动 version。
		publishedByStatusTransition := false
		if _, ok := body["status"]; ok {
			next := stringField(body, "status")
			if next != entry.Status {
				if next == "published" {
					entry.Version++
					publishedByStatusTransition = true
				}
				entry.Status = next
			}
		}
		if _, ok := body["seo_title"]; ok {
			if v := stringField(body, "seo_title"); v != entry.SEOTitle {
				entry.SEOTitle = v
				contentChanged = true
			}
		}
		if _, ok := body["seo_description"]; ok {
			if v := stringField(body, "seo_description"); v != entry.SEODescription {
				entry.SEODescription = v
				contentChanged = true
			}
		}
		if raw, ok := body["seo_keywords"].([]any); ok {
			next := make([]string, 0, len(raw))
			for _, item := range raw {
				if s, ok := item.(string); ok {
					next = append(next, s)
				}
			}
			if !equalStringSlice(next, entry.SEOKeywords) {
				entry.SEOKeywords = next
				contentChanged = true
			}
		}
		if _, ok := body["sort_weight"]; ok {
			if v := intField(body, "sort_weight"); v != entry.SortWeight {
				entry.SortWeight = v
				contentChanged = true
			}
		}
		// v1.9.1 ④：内容真的变了才 version++（admin 的 applyEntryContentFields 口径）。
		// 与真 admin 完全一致：同一请求里「进入 published + 改内容」**只 +1** ——
		// 发布副作用（上面那段）已经加过，这里不能再加（admin 的 publishedByStatusTransition）。
		// 注：CLI 的 `entry update` 不发 status（发布走 POST /:id/publish），所以 CLI 侧
		// 当前走不到这条组合 —— 但假服务端必须照抄真 admin 的口径，
		// 否则将来 CLI 支持「一次 PUT 改内容 + 发布」时假象会掩盖一个真 bug
		// （见 entry_test.go::TestFakeAdminPublishPlusContentBumpsVersionOnce 的奇偶守卫）。
		if contentChanged && !publishedByStatusTransition {
			entry.Version++
		}
		entry.UpdatedTime = "2026-06-02T00:00:00Z"
		writeData(w, http.StatusOK, entryWithoutValues(entry))
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleEntryVersions GET /content/entries/:id/versions。
func (f *fakeAdmin) handleEntryVersions(w http.ResponseWriter, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.entries[id]; !ok {
		writeErr(w, http.StatusNotFound, "entry not found")
		return
	}
	writeData(w, http.StatusOK, []api.EntryVersion{
		{ID: "v-2", EntryID: id, Version: 2, CreatedTime: "2026-06-02T00:00:00Z", ChangeSummary: "改标题"},
		{ID: "v-1", EntryID: id, Version: 1, CreatedTime: "2026-06-01T00:00:00Z"},
	})
}

func (f *fakeAdmin) handleEntryAction(w http.ResponseWriter, id, action string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.entries[id]
	if !ok {
		writeErr(w, http.StatusNotFound, "entry not found")
		return
	}
	switch action {
	case "publish":
		entry.Status = "published"
		entry.Version++
		entry.PublishedTime = "2026-06-03T00:00:00Z"
	case "unpublish":
		entry.Status = "draft"
		entry.Version++
	default:
		writeErr(w, http.StatusNotFound, "unknown action "+action)
		return
	}
	writeData(w, http.StatusOK, entry)
}

func (f *fakeAdmin) handleAssetList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	page, size := queryInt(r, "page", 1), queryInt(r, "page_size", 20)
	items := []api.Asset{
		{ID: "asset-1", Name: "cover.png", Type: "image", Size: 1024, URL: "/uploads/cover.png", UsedCount: 1},
		{ID: "asset-2", Name: "logo.svg", Type: "image", Size: 512, URL: "/uploads/logo.svg"},
	}
	if want := r.URL.Query().Get("type"); want != "" {
		filtered := items[:0]
		for _, item := range items {
			if item.Type == want {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	writeData(w, http.StatusOK, pageOf(slicePage(items, page, size), len(items), page, size))
}

func (f *fakeAdmin) handleAssetGet(w http.ResponseWriter, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != "asset-1" {
		writeErr(w, http.StatusNotFound, "asset not found")
		return
	}
	writeData(w, http.StatusOK, api.Asset{ID: "asset-1", Name: "cover.png", Type: "image", Size: 1024, URL: "/uploads/cover.png"})
}

// handleAssetUpload 校验 multipart 的三个字段名与 pkg/api 的发送端一致。
func (f *fakeAdmin) handleAssetUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid multipart form")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "file is required")
		return
	}
	defer func() { _ = file.Close() }()
	content, _ := io.ReadAll(file)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastUpload = fakeUpload{
		Filename: header.Filename,
		Size:     len(content),
		FolderID: r.FormValue("folder_id"),
		Alt:      r.FormValue("alt"),
		Title:    r.FormValue("title"),
	}
	writeData(w, http.StatusCreated, api.Asset{
		ID: "asset-uploaded", Name: header.Filename, Type: "image",
		Size: int64(len(content)), URL: "/uploads/" + header.Filename,
		FolderID: r.FormValue("folder_id"), Alt: r.FormValue("alt"), Title: r.FormValue("title"),
	})
}

func (f *fakeAdmin) handlePublicKey(w http.ResponseWriter) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := map[string]any{
		"public_key":  f.pubKeyPEM,
		"crypto_mode": f.cryptoMode,
		"token_id":    "tid-1",
		"token":       "rt-1",
	}
	if f.cryptoMode == "sm" {
		data["public_key"] = ""
		data["sm2_public_key_hex"] = "04abcd"
	}
	writeData(w, http.StatusOK, data)
}

func (f *fakeAdmin) handleLogin(w http.ResponseWriter, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLoginBody = body

	encrypted := stringField(body, "encrypted_password")
	if encrypted == "" {
		writeErr(w, http.StatusBadRequest, "password is required")
		return
	}
	plain, err := decryptLoginPassword(f.privKey, encrypted)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed to decrypt password")
		return
	}
	// 明文形态 password@@rsa_token（admin/internal/handler/auth.go:142-149）
	parts := strings.SplitN(plain, "@@", 2)
	if len(parts) != 2 || parts[1] != stringField(body, "rsa_token") {
		writeErr(w, http.StatusBadRequest, "token mismatch")
		return
	}
	if parts[0] != f.password {
		writeErr(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	if f.mfaToken != "" {
		writeData(w, http.StatusOK, map[string]any{"mfa_required": true, "mfa_token": f.mfaToken})
		return
	}
	writeData(w, http.StatusOK, map[string]any{
		"access_token":  "jwt-access-token",
		"refresh_token": "jwt-refresh-token",
		"user":          map[string]any{"id": "user-1", "email": stringField(body, "email")},
	})
}

func (f *fakeAdmin) handleMFAVerify(w http.ResponseWriter, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if stringField(body, "mfa_token") != f.mfaToken {
		writeErr(w, http.StatusUnauthorized, "MFA token is invalid or expired")
		return
	}
	if stringField(body, "totp_code") != f.mfaCode {
		writeErr(w, http.StatusUnauthorized, "invalid TOTP code")
		return
	}
	writeData(w, http.StatusOK, map[string]any{
		"access_token":  "jwt-access-token",
		"refresh_token": "jwt-refresh-token",
	})
}

// ---------------------------------------------------------------------------
// 记录 / 断言辅助
// ---------------------------------------------------------------------------

// requestsOf 取某方法 + 路径前缀的请求。
func (f *fakeAdmin) requestsOf(method, prefix string) []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeRequest
	for _, req := range f.requests {
		if req.Method == method && strings.HasPrefix(req.Path, prefix) {
			out = append(out, req)
		}
	}
	return out
}

// requestsOfExact 取某方法 + **完整路径** 的请求（前缀重名时用，如 /schemas vs /schemas/:id/fields）。
func (f *fakeAdmin) requestsOfExact(method, path string) []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeRequest
	for _, req := range f.requests {
		if req.Method == method && req.Path == path {
			out = append(out, req)
		}
	}
	return out
}

// totalRequests 请求总数。
func (f *fakeAdmin) totalRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// setFail 让后续请求返回指定错误。
func (f *fakeAdmin) setFail(status int, msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failStatus = status
	f.failMsg = msg
}

// clearFail 取消错误注入。
func (f *fakeAdmin) clearFail() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failStatus = 0
	f.failMsg = ""
}

// entryOf 取某个条目的当前状态（断言用副本）。
func (f *fakeAdmin) entryOf(id string) api.Entry {
	f.mu.Lock()
	defer f.mu.Unlock()
	if entry, ok := f.entries[id]; ok {
		return *entry
	}
	return api.Entry{}
}

// schemaOf 取某个模型的当前状态（断言用副本）。
func (f *fakeAdmin) schemaOf(id string) api.Schema {
	f.mu.Lock()
	defer f.mu.Unlock()
	if schema, ok := f.schemas[id]; ok {
		return *schema
	}
	return api.Schema{}
}

// ---------------------------------------------------------------------------
// 通用辅助
// ---------------------------------------------------------------------------

// writeData 成功信封（pkg/api 只看 data；code/msg 只为贴近真实响应形状）。
func writeData(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": status, "msg": "ok", "data": data})
}

// writeErr 错误信封（msg 原样透出 —— 与 admin 的 gin.H{"code","msg"} 同构）。
func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": status, "msg": msg})
}

// pageOf 构造分页响应。
func pageOf(items any, total, page, size int) map[string]any {
	return map[string]any{"items": items, "total": total, "page": page, "page_size": size}
}

// slicePage 切片分页（与 admin 的 page/page_size 语义一致）。
func slicePage[T any](items []T, page, size int) []T {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	start := (page - 1) * size
	if start >= len(items) {
		return []T{}
	}
	end := start + size
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

// queryInt 取 query 里的整数。
func queryInt(r *http.Request, key string, def int) int {
	if raw := r.URL.Query().Get(key); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			return n
		}
	}
	return def
}

// stringField 取 map 里的字符串。
func stringField(body map[string]any, key string) string {
	if v, ok := body[key].(string); ok {
		return v
	}
	return ""
}

// intField 取 map 里的整数（JSON 解出来是 float64）。
func intField(body map[string]any, key string) int {
	if v, ok := body[key].(float64); ok {
		return int(v)
	}
	return 0
}

// boolField 取 map 里的布尔。
func boolField(body map[string]any, key string) bool {
	if v, ok := body[key].(bool); ok {
		return v
	}
	return false
}

// mapField 取 map 里的嵌套对象。
func mapField(body map[string]any, key string) map[string]any {
	if v, ok := body[key].(map[string]any); ok {
		return v
	}
	return nil
}

// applySchemaPatch 按 PUT 语义打补丁（只改请求里出现的键）。
func applySchemaPatch(schema *api.Schema, body map[string]any) {
	if _, ok := body["name"]; ok {
		schema.Name = stringField(body, "name")
	}
	if _, ok := body["slug"]; ok {
		schema.Slug = stringField(body, "slug")
	}
	if _, ok := body["description"]; ok {
		schema.Description = stringField(body, "description")
	}
	if _, ok := body["kind"]; ok {
		schema.Kind = stringField(body, "kind")
	}
	if _, ok := body["versioning_enabled"]; ok {
		schema.VersioningEnabled = boolField(body, "versioning_enabled")
	}
	if _, ok := body["is_active"]; ok {
		schema.IsActive = boolField(body, "is_active")
	}
	if _, ok := body["sort_order"]; ok {
		schema.SortOrder = intField(body, "sort_order")
	}
	// admin 的 ContentSchemaUpdate.DraftAutosaveInterval 是 `Optional[int]`（v1.9.3）：
	// 键缺省 = 不改、`null` = 清空（落 NULL）、有值 = 改值。必须逐字对齐真服务端，
	// 否则假服务端会比真服务端"更能干"，掩盖 CLI 侧的非收敛（重复 PUT）。
	if v, ok := body["draft_autosave_interval"]; ok {
		if v == nil {
			schema.DraftAutosaveInterval = nil // 清空
		} else if n, ok := v.(float64); ok {
			interval := int(n)
			schema.DraftAutosaveInterval = &interval
		}
	}
}

// applyJSONBColumn 把 PUT 请求体里一个 JSONB 列的值翻成落库形态（对齐 admin 的
// `Optional[JSONB]`）：
//
//	键缺省   → 不改（返回 true，目标不动）
//	null     → 清空 → **空对象**（config / validation / display 是 JSONB NOT NULL）
//	对象     → 覆盖
//	其它形态 → 失败，**报 400**（真服务端在 Optional 的 UnmarshalJSON 就失败了：
//	           `invalid value: expected an object, got a string`）—— 不能静默降级成 `{}`，
//	           否则假服务端比真服务端「更能干」，会把 CLI 侧的坏请求掩盖过去。
//
// 失败时把列名写进 bad 并返回 false（调用方据此回 400 并 return）。
func applyJSONBColumn(body map[string]any, key string, target *map[string]any, bad *string) bool {
	v, ok := body[key]
	if !ok {
		return true
	}
	if v == nil {
		*target = map[string]any{} // 清空 → 空对象（NOT NULL 列落不了 NULL）
		return true
	}
	m, isObject := v.(map[string]any)
	if !isObject {
		*bad = key
		return false
	}
	*target = m
	return true
}

// newTestServer 起 httptest server。
func newTestServer(t *testing.T, f *fakeAdmin) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv
}

// runCLI 用 execute() 跑一条命令，返回 (退出码, stdout, stderr)。
func runCLI(t *testing.T, srv *httptest.Server, configPath string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut strings.Builder
	code := execute(args, func(a *appCtx) {
		a.env = config.Env{} // 屏蔽测试机上的 CONTFUL_* 环境变量
		a.configPath = configPath
		a.out = &out
		a.errOut = &errOut
		a.in = strings.NewReader("")
		if srv != nil {
			a.flags.BaseURL = srv.URL
			a.flags.Token = testToken // ctf_test_abcdefgh（>8 字符，便于断言脱敏）
		}
	})
	return code, out.String(), errOut.String()
}

// rsaKeyPair 生成测试用 RSA 密钥对。
func rsaKeyPair(t *testing.T) (pubPEM string, priv *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), key
}

// decryptLoginPassword 用私钥解密 CLI 发来的 encrypted_password。
func decryptLoginPassword(priv *rsa.PrivateKey, cipherB64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(cipherB64)
	if err != nil {
		return "", err
	}
	plain, err := rsa.DecryptPKCS1v15(rand.Reader, priv, raw)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
