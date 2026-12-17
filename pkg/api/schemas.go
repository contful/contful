// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"context"
	"errors"
	"strings"
)

// ErrSchemaNotFound GetBySlug 扫完整表也没找到（不是 HTTP 404）。
var ErrSchemaNotFound = errors.New("api: schema not found")

// maxSchemaScanPages GetBySlug 翻页硬上限（防「服务端 total 恒 > 实际条数」死循环）。
const maxSchemaScanPages = 50

// SchemasService 内容模型（/content/schemas）。
type SchemasService struct {
	client *Client
}

// List GET /admin/api/v1/content/schemas?page=&page_size=
//
// 需要 read scope（schema:read → read，arch §3.1）。
func (s *SchemasService) List(ctx context.Context, page, size int) (*Page[Schema], error) {
	rawURL := withQuery(s.client.adminURL("/content/schemas"), pageQuery(page, size))
	var out Page[Schema]
	if err := s.client.get(ctx, rawURL, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get GET /admin/api/v1/content/schemas/:id（含 fields）。
func (s *SchemasService) Get(ctx context.Context, id string) (*Schema, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: schemas.Get requires a schema id")
	}
	var out Schema
	if err := s.client.get(ctx, s.client.adminURL("/content/schemas/"+id), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListAll 翻页取全部模型（page_size=100 逐页拉，直到 total 覆盖完）。
//
// 用途：CLI `schema list`、MCP 的 slug→id 缓存刷新（SchemaCache.Refresh）。
func (s *SchemasService) ListAll(ctx context.Context) ([]Schema, error) {
	const pageSize = 100
	all := make([]Schema, 0, pageSize)
	for page := 1; page <= maxSchemaScanPages; page++ {
		res, err := s.List(ctx, page, pageSize)
		if err != nil {
			return nil, err
		}
		if res == nil || len(res.Items) == 0 {
			break
		}
		all = append(all, res.Items...)
		if !res.HasMore() {
			break
		}
	}
	return all, nil
}

// GetBySlug 按 slug 或 id 解析模型（MCP / CLI 的 "ref" 概念）。
//
// 为什么在客户端做：admin 没有 /content/schemas?slug= 过滤（只有 page / page_size），
// 所以只能拉全表后本地匹配。列表很小（站点级，通常 < 50 个），一次 100 条足够。
//
// 找不到 → ErrSchemaNotFound（**不是** *ApiError：这是本地判定，没有 HTTP 状态码）。
func (s *SchemasService) GetBySlug(ctx context.Context, slugOrID string) (*Schema, error) {
	ref := strings.TrimSpace(slugOrID)
	if ref == "" {
		return nil, ErrSchemaNotFound
	}
	schemas, err := s.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	for i := range schemas {
		if schemas[i].Slug == ref || schemas[i].ID == ref {
			found := schemas[i]
			return &found, nil
		}
	}
	return nil, ErrSchemaNotFound
}
