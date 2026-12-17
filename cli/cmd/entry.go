// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/output"
	"github.com/contful/contful/cli/internal/yamlfs"
	"github.com/contful/contful/pkg/api"
)

// newEntryCmd contful entry list|get|create|update|publish|unpublish|versions（PRD §8.2）。
func newEntryCmd(a *appCtx) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "entry",
		Short: "条目的查看 / 创建 / 更新 / 发布",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return c.Help()
		},
	}
	cmd.AddCommand(
		newEntryListCmd(a),
		newEntryGetCmd(a),
		newEntryCreateCmd(a),
		newEntryUpdateCmd(a),
		newEntryPublishCmd(a),
		newEntryUnpublishCmd(a),
		newEntryVersionsCmd(a),
	)
	return cmd
}

// ----------------------------------------------------------------------------
// entry list
// ----------------------------------------------------------------------------

// entryListOptions entry list 的选项。
type entryListOptions struct {
	schema   string
	status   string
	locale   string
	keyword  string
	populate []string
	page     int
	pageSize int
}

// entryListResult entry list 的输出。
type entryListResult struct {
	Items    []api.Entry `json:"items"`
	Total    int64       `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

// Tabular 实现 output.Tabular。
func (r entryListResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Items))
	for _, e := range r.Items {
		rows = append(rows, []string{
			e.ID,
			entrySchemaLabel(&e),
			e.Status,
			e.Locale,
			fmt.Sprintf("%d", e.Version),
			e.UpdatedTime,
		})
	}
	return []string{"ID", "SCHEMA", "STATUS", "LOCALE", "VERSION", "UPDATED"}, rows
}

// entrySchemaLabel 列表里 schema 的展示名（优先 slug，退化为 id）。
func entrySchemaLabel(e *api.Entry) string {
	if e == nil {
		return ""
	}
	if e.Schema != nil && e.Schema.Slug != "" {
		return e.Schema.Slug
	}
	return e.SchemaID
}

func newEntryListCmd(a *appCtx) *cobra.Command {
	opts := &entryListOptions{page: 1, pageSize: 20}
	cmd := &cobra.Command{
		Use:   "list",
		Short: "列出条目",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runEntryList(a.context(c), a, opts)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.schema, "schema", "", "按模型过滤（id 或 slug）")
	f.StringVar(&opts.status, "status", "", "按状态过滤（draft|published|archived）")
	f.StringVar(&opts.locale, "locale", "", "按语言过滤")
	f.StringVar(&opts.keyword, "keyword", "", "关键字")
	f.Var(&csvValue{target: &opts.populate}, "populate", "展开关联字段（逗号分隔，最多 5 个）")
	f.IntVar(&opts.page, "page", 1, "页码（从 1 开始）")
	f.IntVar(&opts.pageSize, "page_size", 20, "每页条数（1..100）")
	return cmd
}

// csvValue 让 --populate a,b 直接落到 []string（实现 pflag.Value）。
type csvValue struct {
	target *[]string
}

// String 实现 pflag.Value。
func (v *csvValue) String() string {
	if v == nil || v.target == nil {
		return ""
	}
	return strings.Join(*v.target, ",")
}

// Set 实现 pflag.Value。
//
// **追加**语义（与 pflag 的 stringSlice 一致）：`--populate a --populate b,c` → [a b c]；
// 覆盖语义会让「分多次传参」的命令脚本静默丢掉前一批。
func (v *csvValue) Set(raw string) error {
	if v.target == nil {
		return fmt.Errorf("csvValue: nil target")
	}
	*v.target = append(*v.target, splitCSV(raw)...)
	return nil
}

// Type 实现 pflag.Value。
func (v *csvValue) Type() string { return "stringSlice" }

// splitCSV 逗号切分并去掉空项与空白。
func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// runEntryList 列出条目。
func runEntryList(ctx context.Context, a *appCtx, opts *entryListOptions) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	query := api.ListEntriesQuery{
		Status:   opts.status,
		Locale:   opts.locale,
		Keyword:  opts.keyword,
		Populate: opts.populate,
		Page:     opts.page,
		PageSize: opts.pageSize,
	}
	if strings.TrimSpace(opts.schema) != "" {
		schema, err := resolveSchema(ctx, client, opts.schema)
		if err != nil {
			return err
		}
		query.SchemaID = schema.ID
	}
	page, err := client.Entries.List(ctx, query)
	if err != nil {
		return err
	}
	return a.render(entryListResult{
		Items:    page.Items,
		Total:    page.Total,
		Page:     page.Page,
		PageSize: page.PageSize,
	})
}

// ----------------------------------------------------------------------------
// entry get
// ----------------------------------------------------------------------------

// entryGetResult entry get 的输出（JSON 形态 = 服务端 data）。
type entryGetResult struct {
	api.Entry
}

// Tabular 实现 output.Tabular。
func (r entryGetResult) Tabular() ([]string, [][]string) {
	rows := [][]string{
		{"id", r.ID},
		{"schema", entrySchemaLabel(&r.Entry)},
		{"status", r.Status},
		{"locale", r.Locale},
		{"version", fmt.Sprintf("%d", r.Version)},
		{"sort_weight", fmt.Sprintf("%d", r.SortWeight)},
		{"seo_title", r.SEOTitle},
		{"updated_time", r.UpdatedTime},
		{"published_time", r.PublishedTime},
	}
	if values, err := json.Marshal(r.Values); err == nil {
		rows = append(rows, []string{"values", string(values)})
	}
	return []string{"ITEM", "VALUE"}, rows
}

func newEntryGetCmd(a *appCtx) *cobra.Command {
	var populate []string
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: "查看某个条目（含 values）",
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runEntryGet(a.context(c), a, args[0], populate)
		},
	}
	cmd.Flags().Var(&csvValue{target: &populate}, "populate", "展开关联字段（逗号分隔，最多 5 个）")
	return cmd
}

// runEntryGet 取单个条目。
func runEntryGet(ctx context.Context, a *appCtx, id string, populate []string) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	entry, err := client.Entries.Get(ctx, id, populate)
	if err != nil {
		return err
	}
	return a.render(entryGetResult{Entry: *entry})
}

// ----------------------------------------------------------------------------
// entry create
// ----------------------------------------------------------------------------

// entryCreateOptions entry create 的选项。
type entryCreateOptions struct {
	schema string
	file   string
}

func newEntryCreateCmd(a *appCtx) *cobra.Command {
	opts := &entryCreateOptions{}
	cmd := &cobra.Command{
		Use:   "create -f <file>",
		Short: "新建条目（新建恒为 draft；要发布用 entry publish）",
		Long: "文件可以是 Markdown+frontmatter（pull 的产物）或纯 YAML：\n" +
			"  fields: {title: \"...\", ...}   或直接写 title: \"...\"。\n" +
			"schema 优先取 --schema，否则取文件 frontmatter 的 contful.schema。",
		Args: exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runEntryCreate(a.context(c), a, opts)
		},
	}
	cmd.Flags().StringVar(&opts.schema, "schema", "", "内容模型（id 或 slug）")
	cmd.Flags().StringVarP(&opts.file, "file", "f", "", "条目文件（YAML / Markdown+frontmatter）")
	return cmd
}

// runEntryCreate 新建条目。
func runEntryCreate(ctx context.Context, a *appCtx, opts *entryCreateOptions) error {
	if err := requireFlag("file", opts.file); err != nil {
		return err
	}
	doc, err := loadEntryDoc(opts.file)
	if err != nil {
		return err
	}
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	schemaRef := firstNonEmptyStr(opts.schema, doc.Meta.Schema)
	if schemaRef == "" {
		return output.UsageErrorf("缺少 --schema（文件 frontmatter 里也没有 contful.schema）")
	}
	schema, err := resolveSchema(ctx, client, schemaRef)
	if err != nil {
		return err
	}
	values, err := doc.ToValues(schema)
	if err != nil {
		return err
	}

	req := &api.EntryCreate{
		SchemaID:   schema.ID,
		Locale:     doc.Meta.Locale,
		Values:     values,
		SortWeight: doc.SortWeight,
	}
	if doc.SEO != nil {
		req.SEOTitle = doc.SEO.Title
		req.SEODescription = doc.SEO.Description
		req.SEOKeywords = doc.SEO.Keywords
	}
	entry, err := client.Entries.Create(ctx, req)
	if err != nil {
		return err
	}
	return a.render(entryGetResult{Entry: *reGetEntry(ctx, client, entry.ID, entry)})
}

// ----------------------------------------------------------------------------
// entry update
// ----------------------------------------------------------------------------

// entryUpdateOptions entry update 的选项。
type entryUpdateOptions struct {
	file          string
	merge         bool
	changeSummary string
}

func newEntryUpdateCmd(a *appCtx) *cobra.Command {
	opts := &entryUpdateOptions{}
	var mergeFlag, replaceFlag bool
	cmd := &cobra.Command{
		Use:   "update <id> -f <file>",
		Short: "更新条目（默认 --merge：先读远端再合并，避免全量替换清掉别的字段）",
		Long: "admin 的 PUT 是 values **全量替换**，所以默认开启 --merge（read-modify-write）：\n" +
			"先 GET 当前 values，再把你文件里的字段覆盖上去，最后 PUT 合并后的全量。\n" +
			"--replace 关掉合并（文件里没写的字段会被清掉，危险）。",
		Args: exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			// --merge 默认开；--replace 显式关掉合并（两个 flag 不能绑同一个变量：
			// 注册期的默认值会互相覆盖）
			opts.merge = mergeFlag && !replaceFlag
			return runEntryUpdate(a.context(c), a, args[0], opts)
		},
	}
	f := cmd.Flags()
	f.StringVarP(&opts.file, "file", "f", "", "条目文件（YAML / Markdown+frontmatter）")
	f.BoolVar(&mergeFlag, "merge", true, "与远端 values 合并（read-modify-write，默认开）")
	f.BoolVar(&replaceFlag, "replace", false, "等价于 --merge=false：用文件里的 values 全量替换")
	f.StringVar(&opts.changeSummary, "change-summary", "", "变更说明（写进版本历史）")
	return cmd
}

// runEntryUpdate 更新条目。
func runEntryUpdate(ctx context.Context, a *appCtx, id string, opts *entryUpdateOptions) error {
	if err := requireFlag("file", opts.file); err != nil {
		return err
	}
	doc, err := loadEntryDoc(opts.file)
	if err != nil {
		return err
	}
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	remote, err := client.Entries.Get(ctx, id, nil)
	if err != nil {
		return err
	}
	schema, err := resolveSchema(ctx, client, remote.SchemaID)
	if err != nil {
		return err
	}

	patch, err := doc.ToValues(schema)
	if err != nil {
		return err
	}
	// password 占位符不覆盖服务端值（push 与 update 共用同一条规则）
	patch = yamlfs.DropPasswordPlaceholders(patch, schema)

	var values map[string]any
	if opts.merge {
		values = yamlfs.MergeValues(remote.Values, patch)
	} else {
		values = patch
	}

	req := &api.EntryUpdate{ChangeSummary: opts.changeSummary}
	changed := !yamlfs.EqualValues(remote.Values, values)
	if changed {
		req.Values = values
	}
	if locale := firstNonEmptyStr(doc.Meta.Locale); locale != "" && locale != remote.Locale {
		req.Locale = &locale
		changed = true
	}
	if doc.SEO != nil {
		if doc.SEO.Title != remote.SEOTitle {
			title := doc.SEO.Title
			req.SEOTitle = &title
			changed = true
		}
		if doc.SEO.Description != remote.SEODescription {
			desc := doc.SEO.Description
			req.SEODescription = &desc
			changed = true
		}
		if !equalStringSlice(doc.SEO.Keywords, remote.SEOKeywords) {
			req.SEOKeywords = doc.SEO.Keywords
			changed = true
		}
	}
	if doc.SortWeight != remote.SortWeight {
		weight := doc.SortWeight
		req.SortWeight = &weight
		changed = true
	}

	if !changed {
		return a.renderNoChange(fmt.Sprintf("entry %s: 无变更（未发 PUT）", remote.ID))
	}
	updated, err := client.Entries.Update(ctx, remote.ID, req)
	if err != nil {
		return err
	}
	return a.render(entryGetResult{Entry: *reGetEntry(ctx, client, remote.ID, updated)})
}

// ----------------------------------------------------------------------------
// entry publish / unpublish / versions
// ----------------------------------------------------------------------------

func newEntryPublishCmd(a *appCtx) *cobra.Command {
	var summary string
	cmd := &cobra.Command{
		Use:   "publish <id>",
		Short: "发布条目（需要 publish scope）",
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runEntryPublish(a.context(c), a, args[0], summary)
		},
	}
	cmd.Flags().StringVar(&summary, "change-summary", "", "发布说明")
	return cmd
}

// runEntryPublish 发布条目。
func runEntryPublish(ctx context.Context, a *appCtx, id, summary string) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	entry, err := client.Entries.Publish(ctx, id, summary)
	if err != nil {
		return err
	}
	return a.render(entryGetResult{Entry: *entry})
}

func newEntryUnpublishCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "unpublish <id>",
		Short: "取消发布（需要 publish scope）",
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runEntryUnpublish(a.context(c), a, args[0])
		},
	}
}

// runEntryUnpublish 取消发布。
func runEntryUnpublish(ctx context.Context, a *appCtx, id string) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	entry, err := client.Entries.Unpublish(ctx, id)
	if err != nil {
		return err
	}
	return a.render(entryGetResult{Entry: *entry})
}

// entryVersionsResult entry versions 的输出。
type entryVersionsResult struct {
	EntryID  string             `json:"entry_id"`
	Versions []api.EntryVersion `json:"versions"`
	Total    int                `json:"total"`
}

// Tabular 实现 output.Tabular。
func (r entryVersionsResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Versions))
	for _, v := range r.Versions {
		rows = append(rows, []string{
			fmt.Sprintf("%d", v.Version),
			v.CreatedTime,
			v.CreatedBy,
			v.ChangeSummary,
		})
	}
	return []string{"VERSION", "CREATED", "BY", "SUMMARY"}, rows
}

func newEntryVersionsCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "versions <id>",
		Short: "查看条目的版本历史",
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runEntryVersions(a.context(c), a, args[0])
		},
	}
}

// runEntryVersions 版本历史。
func runEntryVersions(ctx context.Context, a *appCtx, id string) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	versions, err := client.Entries.Versions(ctx, id)
	if err != nil {
		return err
	}
	if versions == nil {
		versions = []api.EntryVersion{}
	}
	return a.render(entryVersionsResult{EntryID: id, Versions: versions, Total: len(versions)})
}

// ----------------------------------------------------------------------------
// 共用小工具
// ----------------------------------------------------------------------------

// reGetEntry 输出前重新取一次条目。
//
// 原因与 push 的回写一致（见 push.go 的 writeBackEntry）：admin 的 POST/PUT 响应里
// `values` 恒为空 —— service/entry.go:116（Create）/ :291（Update）是
// `entry.Values = values` 而 parseAndValidateValues 不设 Field 关联，
// model/entry_dto.go:161 的 `if v.Field != nil` 全跳过。
// 照直输出会让 `entry create` / `entry update` 的 --json 结果里 values 是空对象
// （看着像没写进去）。
//
// 取不到就退回响应本身：这只是让输出更完整，不该把一次成功的写入变成错误。
func reGetEntry(ctx context.Context, client *api.Client, id string, fallback *api.Entry) *api.Entry {
	if strings.TrimSpace(id) == "" {
		return fallback
	}
	fresh, err := client.Entries.Get(ctx, id, nil)
	if err != nil {
		return fallback
	}
	return fresh
}

// loadEntryDoc 读条目文件。
func loadEntryDoc(path string) (*yamlfs.EntryFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	doc, err := yamlfs.DecodeEntry(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return doc, nil
}

// equalStringSlice 比较两个字符串切片（顺序敏感）。
func equalStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// renderNoChange 输出「无变更」（json 模式给 {"changed": false, ...}）。
func (a *appCtx) renderNoChange(message string) error {
	mode, err := a.mode()
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return output.Render(a.out, map[string]any{"changed": false, "message": message}, mode)
	}
	return output.Render(a.out, message, mode)
}
