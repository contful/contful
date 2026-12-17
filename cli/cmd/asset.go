// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/output"
	"github.com/contful/contful/pkg/api"
)

// newAssetCmd contful asset list|get|upload（PRD §8.2）。
func newAssetCmd(a *appCtx) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "asset",
		Short: "媒体资源的上传与查看",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return c.Help()
		},
	}
	cmd.AddCommand(
		newAssetListCmd(a),
		newAssetGetCmd(a),
		newAssetUploadCmd(a),
	)
	return cmd
}

// ----------------------------------------------------------------------------
// asset list
// ----------------------------------------------------------------------------

// assetListOptions asset list 的选项。
type assetListOptions struct {
	assetType string
	folder    string
	keyword   string
	page      int
	pageSize  int
}

// assetListResult asset list 的输出。
type assetListResult struct {
	Items    []api.Asset `json:"items"`
	Total    int64       `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

// Tabular 实现 output.Tabular。
func (r assetListResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Items))
	for _, a := range r.Items {
		rows = append(rows, []string{
			a.ID,
			a.Name,
			a.Type,
			fmt.Sprintf("%d", a.Size),
			fmt.Sprintf("%d", a.UsedCount),
			a.URL,
		})
	}
	return []string{"ID", "NAME", "TYPE", "SIZE", "USED", "URL"}, rows
}

func newAssetListCmd(a *appCtx) *cobra.Command {
	opts := &assetListOptions{page: 1, pageSize: 20}
	cmd := &cobra.Command{
		Use:   "list",
		Short: "列出媒体资源",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runAssetList(a.context(c), a, opts)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.assetType, "type", "", "资源类型（image|video|audio|document|other）")
	f.StringVar(&opts.folder, "folder", "", "文件夹 ID")
	f.StringVar(&opts.keyword, "keyword", "", "名称关键字")
	f.IntVar(&opts.page, "page", 1, "页码（从 1 开始）")
	f.IntVar(&opts.pageSize, "page_size", 20, "每页条数（1..100）")
	return cmd
}

// runAssetList 列出资源。
func runAssetList(ctx context.Context, a *appCtx, opts *assetListOptions) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	page, err := client.Assets.List(ctx, api.ListAssetsQuery{
		Type:     opts.assetType,
		FolderID: opts.folder,
		Keyword:  opts.keyword,
		Page:     opts.page,
		PageSize: opts.pageSize,
	})
	if err != nil {
		return err
	}
	return a.render(assetListResult{
		Items:    page.Items,
		Total:    page.Total,
		Page:     page.Page,
		PageSize: page.PageSize,
	})
}

// ----------------------------------------------------------------------------
// asset get
// ----------------------------------------------------------------------------

// assetGetResult asset get 的输出。
type assetGetResult struct {
	api.Asset
}

// Tabular 实现 output.Tabular。
func (r assetGetResult) Tabular() ([]string, [][]string) {
	rows := [][]string{
		{"id", r.ID},
		{"name", r.Name},
		{"type", r.Type},
		{"mime", r.MimeType},
		{"size", fmt.Sprintf("%d", r.Size)},
		{"url", r.URL},
		{"alt", r.Alt},
		{"title", r.Title},
		{"used_count", fmt.Sprintf("%d", r.UsedCount)},
		{"folder_id", r.FolderID},
		{"created_time", r.CreatedTime},
	}
	return []string{"ITEM", "VALUE"}, rows
}

func newAssetGetCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "查看单个媒体资源",
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runAssetGet(a.context(c), a, args[0])
		},
	}
}

// runAssetGet 取单个资源。
func runAssetGet(ctx context.Context, a *appCtx, id string) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	asset, err := client.Assets.Get(ctx, id)
	if err != nil {
		return err
	}
	return a.render(assetGetResult{Asset: *asset})
}

// ----------------------------------------------------------------------------
// asset upload
// ----------------------------------------------------------------------------

// assetUploadOptions asset upload 的选项。
type assetUploadOptions struct {
	folder string
	alt    string
	title  string
}

func newAssetUploadCmd(a *appCtx) *cobra.Command {
	opts := &assetUploadOptions{}
	cmd := &cobra.Command{
		Use:   "upload <file>",
		Short: "上传媒体文件（multipart：file / folder_id / alt / title）",
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runAssetUpload(a.context(c), a, args[0], opts)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.folder, "folder", "", "目标文件夹 ID（留空 = 根目录）")
	f.StringVar(&opts.alt, "alt", "", "替代文本 alt")
	f.StringVar(&opts.title, "title", "", "标题")
	return cmd
}

// runAssetUpload 上传文件。
func runAssetUpload(ctx context.Context, a *appCtx, path string, opts *assetUploadOptions) error {
	if strings.TrimSpace(path) == "" {
		return output.UsageErrorf("缺少待上传的文件路径")
	}
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	asset, err := client.Assets.Upload(ctx, path, opts.folder, opts.alt, opts.title)
	if err != nil {
		return err
	}
	return a.render(assetGetResult{Asset: *asset})
}
