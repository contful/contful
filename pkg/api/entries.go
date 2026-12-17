// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

// EntriesService 条目（/content/entries）。
//
// 权限边界（arch §3.1）：
//
//	列表 / 详情 / 版本历史  → read
//	创建 / 更新             → write_draft（PUT 跨 published 边界还需 publish）
//	发布 / 取消发布         → publish
type EntriesService struct {
	client *Client
}

// ListEntriesQuery 条目列表查询参数（对齐 admin handler/entry.go 的 List）。
type ListEntriesQuery struct {
	// SchemaID 按模型过滤（对应 query 参数 schema_id）。
	SchemaID string
	// Status draft / published / archived。
	Status string
	// Locale 语言。
	Locale string
	// Keyword 关键字（标题/内容）。
	Keyword string
	// Populate 要展开的关联字段名（拼成逗号串）。服务端硬约束：字段数 ≤5、ref ≤200。
	Populate []string
	// SortField 默认 updated_time；SortOrder 默认 desc。
	SortField string
	SortOrder string
	// Page 从 1 开始；PageSize 1..100（0 → 20）。
	Page     int
	PageSize int
}

// query 把查询结构转成 url.Values（空字段不发，避免污染服务端默认值）。
func (q ListEntriesQuery) query() url.Values {
	values := pageQuery(q.Page, q.PageSize)
	if q.SchemaID != "" {
		values.Set("schema_id", q.SchemaID)
	}
	if q.Status != "" {
		values.Set("status", q.Status)
	}
	if q.Locale != "" {
		values.Set("locale", q.Locale)
	}
	if q.Keyword != "" {
		values.Set("keyword", q.Keyword)
	}
	if populate := joinCSV(q.Populate); populate != "" {
		values.Set("populate", populate)
	}
	if q.SortField != "" {
		values.Set("sort_field", q.SortField)
	}
	if q.SortOrder != "" {
		values.Set("sort_order", q.SortOrder)
	}
	return values
}

// List GET /admin/api/v1/content/entries（需要 read scope）。
func (s *EntriesService) List(ctx context.Context, q ListEntriesQuery) (*Page[Entry], error) {
	rawURL := withQuery(s.client.adminURL("/content/entries"), q.query())
	var out Page[Entry]
	if err := s.client.get(ctx, rawURL, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get GET /admin/api/v1/content/entries/:id（可选 populate，需要 read scope）。
//
// populate 里的字段名非法 / 超过 5 个 → 服务端 400，msg 原样透出（*ApiError）。
func (s *EntriesService) Get(ctx context.Context, id string, populate []string) (*Entry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: entries.Get requires an entry id")
	}
	values := url.Values{}
	if joined := joinCSV(populate); joined != "" {
		values.Set("populate", joined)
	}
	rawURL := withQuery(s.client.adminURL("/content/entries/"+id), values)
	var out Entry
	if err := s.client.get(ctx, rawURL, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Create POST /admin/api/v1/content/entries（需要 write_draft scope）。
//
// 服务端契约：新建条目**必为 draft**（Status 不由客户端指定，走 Publish 才跨边界）。
func (s *EntriesService) Create(ctx context.Context, req *EntryCreate) (*Entry, error) {
	if req == nil {
		return nil, errors.New("api: entries.Create requires a request")
	}
	if strings.TrimSpace(req.SchemaID) == "" {
		return nil, errors.New("api: entries.Create requires schema_id")
	}
	var out Entry
	if err := s.client.post(ctx, s.client.adminURL("/content/entries"), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update PUT /admin/api/v1/content/entries/:id（需要 write_draft scope）。
//
// 注意：把 status 改成 published 属于跨发布边界 → 服务端额外要求 publish scope
// （arch §5.6 canPublish / ErrEntryStatusForbidden → 403 "permission denied: entry:publish"）。
func (s *EntriesService) Update(ctx context.Context, id string, req *EntryUpdate) (*Entry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: entries.Update requires an entry id")
	}
	if req == nil {
		return nil, errors.New("api: entries.Update requires a request")
	}
	var out Entry
	if err := s.client.put(ctx, s.client.adminURL("/content/entries/"+id), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Publish POST /admin/api/v1/content/entries/:id/publish（需要 publish scope）。
//
// summary 为发布说明（可为空串；服务端允许空 body）。
func (s *EntriesService) Publish(ctx context.Context, id, summary string) (*Entry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: entries.Publish requires an entry id")
	}
	payload := map[string]string{"change_summary": summary}
	var out Entry
	if err := s.client.post(ctx, s.client.adminURL("/content/entries/"+id+"/publish"), payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Unpublish POST /admin/api/v1/content/entries/:id/unpublish（需要 publish scope）。
func (s *EntriesService) Unpublish(ctx context.Context, id string) (*Entry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: entries.Unpublish requires an entry id")
	}
	var out Entry
	if err := s.client.post(ctx, s.client.adminURL("/content/entries/"+id+"/unpublish"), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Versions GET /admin/api/v1/content/entries/:id/versions（需要 read scope）。
//
// 返回完整版本行数组（含 values_snapshot）。空历史 → 空切片（服务端返回 []，非 null）。
func (s *EntriesService) Versions(ctx context.Context, id string) ([]EntryVersion, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: entries.Versions requires an entry id")
	}
	var out []EntryVersion
	if err := s.client.get(ctx, s.client.adminURL("/content/entries/"+id+"/versions"), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Delete DELETE /admin/api/v1/content/entries/:id（需要 delete scope）。
//
// 被引用时服务端 409，data.referencing_entries 给出引用方
// → 用 (*ApiError).IsConflict() + ReferencingEntries() 取详情。
func (s *EntriesService) Delete(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("api: entries.Delete requires an entry id")
	}
	return s.client.delete(ctx, s.client.adminURL("/content/entries/"+id), nil, nil)
}
