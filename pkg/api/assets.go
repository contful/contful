// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// AssetsService 媒体库（/assets）。
//
// 权限边界（arch §3.1）：列表/详情 → read；上传/更新 → write_draft；删除 → delete。
type AssetsService struct {
	client *Client
}

// ListAssetsQuery 资源列表查询参数（对齐 admin handler/asset.go 的 List）。
type ListAssetsQuery struct {
	// FolderID 按文件夹过滤。
	FolderID string
	// Type 资源类型（image / video / audio / document / other）。
	Type string
	// Extension 扩展名过滤（不带点）。
	Extension string
	// Tag 标签过滤。
	Tag string
	// Keyword 名称关键字。
	Keyword string
	// IDs 按 ID 批量回查（服务端语义：给了 ids 就忽略其它过滤条件）。
	//
	// 批量回查时**不要**顺手填 Page/PageSize —— 留零值才会让服务端取满整批；
	// 显式填了 page_size 就完全按它来（可能截断，见 query() 的说明）。
	IDs []string
	// Page / PageSize 同 entries（1..100）。零值 = 未表达分页意图。
	Page     int
	PageSize int
}

// query 把查询结构转成 url.Values。
//
// ⚠️ ids 模式与分页的交互（admin/internal/handler/asset.go:228-238）：
// 服务端只在「请求**没有显式带 page_size**」时才把 page_size 抬到 len(ids)（取满整批）。
// 一旦带了 page_size 就完全按它来。所以「给了 ids 但调用方没表达任何分页意图」时
// **绝不能**注入 page_size=20 —— 否则 31 个 id 只回 20 条，服务端注释称之为「静默丢数据」。
// 分页意图 = 调用方显式设置了 Page 或 PageSize（任一非零）。
func (q ListAssetsQuery) query() url.Values {
	values := url.Values{}
	ids := joinCSV(q.IDs)

	pagingIntent := q.Page > 0 || q.PageSize > 0
	if ids == "" || pagingIntent {
		for key, val := range pageQuery(q.Page, q.PageSize) {
			values[key] = val
		}
	}

	if q.FolderID != "" {
		values.Set("folder_id", q.FolderID)
	}
	if q.Type != "" {
		values.Set("type", q.Type)
	}
	if q.Extension != "" {
		values.Set("extension", q.Extension)
	}
	if q.Tag != "" {
		values.Set("tag", q.Tag)
	}
	if q.Keyword != "" {
		values.Set("keyword", q.Keyword)
	}
	if ids != "" {
		values.Set("ids", ids)
	}
	return values
}

// List GET /admin/api/v1/assets（需要 read scope）。
func (s *AssetsService) List(ctx context.Context, q ListAssetsQuery) (*Page[Asset], error) {
	rawURL := withQuery(s.client.adminURL("/assets"), q.query())
	var out Page[Asset]
	if err := s.client.get(ctx, rawURL, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get GET /admin/api/v1/assets/:id（需要 read scope）。
func (s *AssetsService) Get(ctx context.Context, id string) (*Asset, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: assets.Get requires an asset id")
	}
	var out Asset
	if err := s.client.get(ctx, s.client.adminURL("/assets/"+id), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update PUT /admin/api/v1/assets/:id（需要 write_draft scope，部分更新）。
func (s *AssetsService) Update(ctx context.Context, id string, req *AssetUpdate) (*Asset, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("api: assets.Update requires an asset id")
	}
	if req == nil {
		return nil, errors.New("api: assets.Update requires a request")
	}
	var out Asset
	if err := s.client.put(ctx, s.client.adminURL("/assets/"+id), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete DELETE /admin/api/v1/assets/:id（需要 delete scope）。
//
// 被内容引用时服务端 409，data.blocked 给出引用方
// → 用 (*ApiError).IsConflict() + Blocked() 取详情。
func (s *AssetsService) Delete(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("api: assets.Delete requires an asset id")
	}
	return s.client.delete(ctx, s.client.adminURL("/assets/"+id), nil, nil)
}

// Upload POST /admin/api/v1/assets（multipart/form-data，需要 write_draft scope）。
//
// 形态（arch §11 类图签名）：Upload(ctx, path, folderID, alt, title) (*Asset, error)。
//
//	path     —— 本机文件绝对路径（MCP v1.9 仅 stdio 本地，见 arch U6）
//	folderID —— 目标文件夹 ID，空串 = 根目录
//	alt/title—— 图片替代文本 / 标题，可空
//
// 文件不存在 / 不可读 → **本地报错，不发请求**（arch U6）。
// 返回的是服务端资产响应（上传后即可拿到 url 与 id）。
func (s *AssetsService) Upload(ctx context.Context, path, folderID, alt, title string) (*Asset, error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return nil, errors.New("api: assets.Upload requires a file path")
	}
	file, err := os.Open(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("api: open %s: %w", cleanPath, err)
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("api: stat %s: %w", cleanPath, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("api: %s is a directory, not a file", cleanPath)
	}
	return s.UploadReader(ctx, filepath.Base(cleanPath), file, folderID, alt, title)
}

// UploadReader POST /admin/api/v1/assets 的流式入口（内容来自 r，不落盘）。
//
// 与 admin handler 的表单字段名逐字对齐：file / folder_id / alt / title。
// 内存里组 multipart（v1.9 只做本地上传场景，单文件通常 < 数十 MB）。
func (s *AssetsService) UploadReader(ctx context.Context, filename string, r io.Reader, folderID, alt, title string) (*Asset, error) {
	if strings.TrimSpace(filename) == "" {
		return nil, errors.New("api: assets.UploadReader requires a filename")
	}
	if r == nil {
		return nil, errors.New("api: assets.UploadReader requires a body reader")
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	part, err := writer.CreateFormFile("file", filepath.Base(filename))
	if err != nil {
		return nil, fmt.Errorf("api: build multipart file part: %w", err)
	}
	if _, err := io.Copy(part, r); err != nil {
		return nil, fmt.Errorf("api: write multipart file part: %w", err)
	}
	if folderID = strings.TrimSpace(folderID); folderID != "" {
		if err := writer.WriteField("folder_id", folderID); err != nil {
			return nil, fmt.Errorf("api: write folder_id field: %w", err)
		}
	}
	if alt != "" {
		if err := writer.WriteField("alt", alt); err != nil {
			return nil, fmt.Errorf("api: write alt field: %w", err)
		}
	}
	if title != "" {
		if err := writer.WriteField("title", title); err != nil {
			return nil, fmt.Errorf("api: write title field: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("api: close multipart writer: %w", err)
	}

	data, err := s.client.doRequest(ctx, http.MethodPost, s.client.adminURL("/assets"), &buf, writer.FormDataContentType())
	if err != nil {
		return nil, err
	}
	if trimmed := strings.TrimSpace(string(data)); trimmed == "" || trimmed == "null" {
		return nil, errors.New("api: assets.Upload returned an empty payload")
	}
	var out Asset
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("api: decode upload response: %w", err)
	}
	return &out, nil
}

// Folders GET /admin/api/v1/assets/folders（需要 read scope）。
func (s *AssetsService) Folders(ctx context.Context, page, size int) (*Page[Folder], error) {
	rawURL := withQuery(s.client.adminURL("/assets/folders"), pageQuery(page, size))
	var out Page[Folder]
	if err := s.client.get(ctx, rawURL, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
