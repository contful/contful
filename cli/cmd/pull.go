// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/output"
	"github.com/contful/contful/cli/internal/yamlfs"
	"github.com/contful/contful/pkg/api"
)

// 同步目录结构（PRD §8.4）：
//
//	content/
//	├── .contful.yaml            # 同步配置（site_id / schemas / conflict_strategy）
//	└── entry/<schema-slug>/<entry-uuid>.md
const (
	// DefaultContentDir pull/push 的默认内容目录。
	DefaultContentDir = "content"
	// syncConfigName 同步配置文件名。
	syncConfigName = ".contful.yaml"
)

// schemaResolver 带缓存的 schema 解析（pull/push 会反复用同一个 slug）。
type schemaResolver struct {
	client *api.Client
	cache  map[string]*api.Schema
}

// newSchemaResolver 构造解析器。
func newSchemaResolver(client *api.Client) *schemaResolver {
	return &schemaResolver{client: client, cache: map[string]*api.Schema{}}
}

// Resolve 解析 <id|slug> → 完整 schema（含 fields），带缓存。
func (r *schemaResolver) Resolve(ctx context.Context, ref string) (*api.Schema, error) {
	key := strings.TrimSpace(ref)
	if key == "" {
		return nil, output.UsageErrorf("schema 引用不能为空")
	}
	if cached, ok := r.cache[key]; ok {
		return cached, nil
	}
	schema, err := resolveSchema(ctx, r.client, key)
	if err != nil {
		return nil, err
	}
	r.cache[key] = schema
	if schema.Slug != "" {
		r.cache[schema.Slug] = schema
	}
	if schema.ID != "" {
		r.cache[schema.ID] = schema
	}
	return schema, nil
}

// syncConfig .contful.yaml 的内容（PRD §8.4）。
type syncConfig struct {
	Version   string           `yaml:"version"`
	SiteID    string           `yaml:"site_id,omitempty"`
	Schemas   []syncConfigItem `yaml:"schemas"`
	Conflict  string           `yaml:"conflict_strategy"`
	Generator string           `yaml:"generator,omitempty"`
}

// syncConfigItem 单个模型的同步配置。
type syncConfigItem struct {
	Slug         string   `yaml:"slug"`
	Locale       string   `yaml:"locale,omitempty"`
	StatusFilter []string `yaml:"status_filter,omitempty"`
}

// pullOptions pull 的选项。
type pullOptions struct {
	all    bool
	outDir string
	locale string
	status string
}

// pullResult pull 的输出。
type pullResult struct {
	Dir     string   `json:"dir"`
	Schemas []string `json:"schemas"`
	Entries int      `json:"entries"`
	Files   []string `json:"files"`
}

// Tabular 实现 output.Tabular。
func (r pullResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Files))
	for _, f := range r.Files {
		rows = append(rows, []string{f})
	}
	return []string{"FILE"}, rows
}

// newPullCmd contful pull <schema|--all>（P1，PRD §8.2）。
func newPullCmd(a *appCtx) *cobra.Command {
	opts := &pullOptions{outDir: DefaultContentDir}
	cmd := &cobra.Command{
		Use:   "pull [schema]",
		Short: "把条目拉成本地 Markdown+frontmatter（Git 工作流）",
		Long: "每个条目一个文件：<out>/entry/<schema-slug>/<entry-uuid>.md（文件名用 UUID，改标题不会产生 git rename 噪声）。\n" +
			"media 值写成裸数组、relation 写成引用列表；password 字段只写占位符 ***。",
		Args: rangeArgs(0, 1),
		RunE: func(c *cobra.Command, args []string) error {
			return runPull(a.context(c), a, args, opts)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&opts.all, "all", false, "拉取全部内容模型")
	f.StringVarP(&opts.outDir, "output-dir", "o", DefaultContentDir, "输出目录")
	f.StringVar(&opts.locale, "locale", "", "只拉某个语言")
	f.StringVar(&opts.status, "status", "", "只拉某个状态（draft|published|archived）")
	return cmd
}

// runPull 执行拉取。
func runPull(ctx context.Context, a *appCtx, args []string, opts *pullOptions) error {
	if !opts.all && len(args) == 0 {
		return output.UsageErrorf("需要指定 schema（id 或 slug），或用 --all")
	}
	if opts.all && len(args) > 0 {
		return output.UsageErrorf("--all 与 <schema> 不能同时给")
	}
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	resolver := newSchemaResolver(client)

	var schemas []*api.Schema
	if opts.all {
		all, err := client.Schemas.ListAll(ctx)
		if err != nil {
			return err
		}
		for i := range all {
			full, err := client.Schemas.Get(ctx, all[i].ID)
			if err != nil {
				return err
			}
			schemas = append(schemas, full)
		}
		sort.Slice(schemas, func(i, j int) bool { return schemas[i].Slug < schemas[j].Slug })
	} else {
		schema, err := resolver.Resolve(ctx, args[0])
		if err != nil {
			return err
		}
		schemas = append(schemas, schema)
	}
	if len(schemas) == 0 {
		return fmt.Errorf("没有可拉取的内容模型")
	}

	result := pullResult{Dir: opts.outDir}
	syncCfg := syncConfig{Version: "1", Conflict: "remote_wins", Generator: "contful " + Version}

	for _, schema := range schemas {
		entries, err := listAllEntries(ctx, client, schema.ID, opts.locale, opts.status)
		if err != nil {
			return err
		}
		result.Schemas = append(result.Schemas, schema.Slug)
		syncCfg.Schemas = append(syncCfg.Schemas, syncConfigItem{
			Slug:   schema.Slug,
			Locale: opts.locale,
		})
		dir := filepath.Join(opts.outDir, "entry", schema.Slug)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
		for _, item := range entries {
			// 列表接口不预载 values（除非带 populate），逐个取详情
			entry, err := client.Entries.Get(ctx, item.ID, nil)
			if err != nil {
				return err
			}
			payload, err := yamlfs.EncodeEntry(entry, schema)
			if err != nil {
				return err
			}
			path := filepath.Join(dir, entry.ID+".md")
			if err := os.WriteFile(path, payload, 0o644); err != nil {
				return fmt.Errorf("write %s: %w", path, err)
			}
			result.Files = append(result.Files, path)
			result.Entries++
		}
	}
	sort.Strings(result.Files)

	// 落同步配置（记录这次拉了哪些模型 / 语言 / 冲突策略）
	syncCfg.SiteID = pulledSiteID(ctx, a, client)
	if err := writeSyncConfig(filepath.Join(opts.outDir, syncConfigName), &syncCfg); err != nil {
		return err
	}
	return a.render(result)
}

// listAllEntries 翻页取某个模型的全部条目（page_size=100）。
func listAllEntries(ctx context.Context, client *api.Client, schemaID, locale, status string) ([]api.Entry, error) {
	const pageSize = 100
	var all []api.Entry
	for page := 1; page <= 1000; page++ {
		res, err := client.Entries.List(ctx, api.ListEntriesQuery{
			SchemaID: schemaID,
			Locale:   locale,
			Status:   status,
			Page:     page,
			PageSize: pageSize,
		})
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

// pulledSiteID 取本次同步的 site_id：token 绑定站点 > 配置的 site_id。
//
// token 站点要先调一次 /tokens/self 才知道（顺带让 --site 冲突的本地拦截生效），
// 失败就算了 —— site_id 只是同步元数据，不该让它阻塞 pull。
func pulledSiteID(ctx context.Context, a *appCtx, client *api.Client) string {
	if client != nil {
		site := client.TokenSiteID()
		if site == "" {
			_, _ = client.TokenInfo(ctx)
			site = client.TokenSiteID()
		}
		if site != "" {
			return site
		}
	}
	if cred, err := a.credential(); err == nil {
		return cred.SiteID
	}
	return ""
}

// writeSyncConfig 写 .contful.yaml。
func writeSyncConfig(path string, cfg *syncConfig) error {
	var payload []byte
	payload, err := yamlfs.MarshalYAML(cfg)
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	body := "# 由 `contful pull` 生成的同步配置；`contful push` 据此知道要同步哪些模型。\n" + string(payload)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
