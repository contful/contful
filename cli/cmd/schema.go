// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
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

// newSchemaCmd contful schema list|get|export|import（PRD §8.2）。
func newSchemaCmd(a *appCtx) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schema",
		Short: "内容模型（内容类型）的查看 / 导出 / 导入",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return c.Help()
		},
	}
	cmd.AddCommand(
		newSchemaListCmd(a),
		newSchemaGetCmd(a),
		newSchemaExportCmd(a),
		newSchemaImportCmd(a),
	)
	return cmd
}

// ----------------------------------------------------------------------------
// schema list
// ----------------------------------------------------------------------------

// schemaListOptions schema list 的选项。
type schemaListOptions struct {
	page     int
	pageSize int
}

// schemaListResult schema list 的输出（与 admin 的 ListResponse 同构）。
type schemaListResult struct {
	Items    []api.Schema `json:"items"`
	Total    int64        `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
}

// Tabular 实现 output.Tabular。
func (r schemaListResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Items))
	for _, s := range r.Items {
		rows = append(rows, []string{
			s.ID,
			s.Slug,
			s.Name,
			s.Kind,
			fmt.Sprintf("%d", len(s.Fields)),
			fmt.Sprintf("%t", s.IsActive),
			s.UpdatedTime,
		})
	}
	return []string{"ID", "SLUG", "NAME", "KIND", "FIELDS", "ACTIVE", "UPDATED"}, rows
}

func newSchemaListCmd(a *appCtx) *cobra.Command {
	opts := &schemaListOptions{page: 1, pageSize: 20}
	cmd := &cobra.Command{
		Use:   "list",
		Short: "列出内容模型",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runSchemaList(a.context(c), a, opts)
		},
	}
	cmd.Flags().IntVar(&opts.page, "page", 1, "页码（从 1 开始）")
	cmd.Flags().IntVar(&opts.pageSize, "page_size", 20, "每页条数（1..100）")
	return cmd
}

// runSchemaList 列出模型。
func runSchemaList(ctx context.Context, a *appCtx, opts *schemaListOptions) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	page, err := client.Schemas.List(ctx, opts.page, opts.pageSize)
	if err != nil {
		return err
	}
	return a.render(schemaListResult{
		Items:    page.Items,
		Total:    page.Total,
		Page:     page.Page,
		PageSize: page.PageSize,
	})
}

// ----------------------------------------------------------------------------
// schema get
// ----------------------------------------------------------------------------

// schemaGetResult schema get 的输出（模型 + 字段）。
type schemaGetResult struct {
	api.Schema
}

// Tabular 实现 output.Tabular：上方是模型属性，下方是字段表。
func (r schemaGetResult) Tabular() ([]string, [][]string) {
	rows := [][]string{
		{"id", r.ID},
		{"slug", r.Slug},
		{"name", r.Name},
		{"kind", r.Kind},
		{"description", r.Description},
		{"versioning_enabled", fmt.Sprintf("%t", r.VersioningEnabled)},
		{"is_active", fmt.Sprintf("%t", r.IsActive)},
		{"sort_order", fmt.Sprintf("%d", r.SortOrder)},
		{"updated_time", r.UpdatedTime},
	}
	if r.DraftAutosaveInterval != nil {
		rows = append(rows, []string{"draft_autosave_interval", fmt.Sprintf("%d", *r.DraftAutosaveInterval)})
	}
	for _, f := range r.Fields {
		rows = append(rows, []string{"field", fmt.Sprintf("%s (%s) — %s #%d", f.Name, f.FieldType, f.Label, f.SortOrder)})
	}
	return []string{"ITEM", "VALUE"}, rows
}

func newSchemaGetCmd(a *appCtx) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id|slug>",
		Short: "查看某个内容模型（含 fields）",
		Args:  exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runSchemaGet(a.context(c), a, args[0])
		},
	}
}

// runSchemaGet 取单个模型。
func runSchemaGet(ctx context.Context, a *appCtx, ref string) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	schema, err := resolveSchema(ctx, client, ref)
	if err != nil {
		return err
	}
	return a.render(schemaGetResult{Schema: *schema})
}

// ----------------------------------------------------------------------------
// schema export
// ----------------------------------------------------------------------------

// schemaExportOptions schema export 的选项。
type schemaExportOptions struct {
	outDir string
	split  bool
}

// schemaExportResult schema export 的输出。
type schemaExportResult struct {
	Dir   string   `json:"dir"`
	Files []string `json:"files"`
	Count int      `json:"count"`
	Split bool     `json:"split"`
}

// Tabular 实现 output.Tabular。
func (r schemaExportResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Files))
	for _, f := range r.Files {
		rows = append(rows, []string{f})
	}
	return []string{"FILE"}, rows
}

func newSchemaExportCmd(a *appCtx) *cobra.Command {
	opts := &schemaExportOptions{outDir: "schema"}
	cmd := &cobra.Command{
		Use:   "export",
		Short: "把内容模型导出成 YAML（Git 化）",
		Long:  "每个模型一个 YAML 文件（含 fields）。--split 时再额外拆成 <slug>/schema.yaml + <slug>/fields/<name>.yaml。",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runSchemaExport(a.context(c), a, opts)
		},
	}
	cmd.Flags().StringVarP(&opts.outDir, "output-dir", "o", "schema", "输出目录")
	cmd.Flags().BoolVar(&opts.split, "split", false, "同时把每个字段拆成单独文件（<slug>/fields/<name>.yaml）")
	return cmd
}

// runSchemaExport 导出全部模型。
func runSchemaExport(ctx context.Context, a *appCtx, opts *schemaExportOptions) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	schemas, err := client.Schemas.ListAll(ctx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(opts.outDir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", opts.outDir, err)
	}

	result := schemaExportResult{Dir: opts.outDir, Split: opts.split}
	for i := range schemas {
		// 列表不带 fields，逐个取详情
		full, err := client.Schemas.Get(ctx, schemas[i].ID)
		if err != nil {
			return err
		}
		doc, err := yamlfs.EncodeSchema(full)
		if err != nil {
			return err
		}
		if opts.split {
			files, err := writeSplitSchema(opts.outDir, doc)
			if err != nil {
				return err
			}
			result.Files = append(result.Files, files...)
			continue
		}
		payload, err := doc.Bytes()
		if err != nil {
			return err
		}
		path := filepath.Join(opts.outDir, doc.Slug+".yaml")
		if err := os.WriteFile(path, payload, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
		result.Files = append(result.Files, path)
	}
	result.Count = len(result.Files)
	sort.Strings(result.Files)
	return a.render(result)
}

// writeSplitSchema 把模型拆成 <out>/<slug>/schema.yaml + <out>/<slug>/fields/<name>.yaml。
func writeSplitSchema(outDir string, doc *yamlfs.SchemaFile) ([]string, error) {
	dir := filepath.Join(outDir, doc.Slug)
	fieldsDir := filepath.Join(dir, "fields")
	if err := os.MkdirAll(fieldsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", fieldsDir, err)
	}
	head := *doc
	head.Fields = nil // 字段单独成文件
	payload, err := head.Bytes()
	if err != nil {
		return nil, err
	}
	schemaPath := filepath.Join(dir, "schema.yaml")
	if err := os.WriteFile(schemaPath, payload, 0o644); err != nil {
		return nil, fmt.Errorf("write %s: %w", schemaPath, err)
	}
	files := []string{schemaPath}
	for _, field := range doc.Fields {
		fieldPayload, err := field.Bytes()
		if err != nil {
			return nil, err
		}
		path := filepath.Join(fieldsDir, field.Name+".yaml")
		if err := os.WriteFile(path, fieldPayload, 0o644); err != nil {
			return nil, fmt.Errorf("write %s: %w", path, err)
		}
		files = append(files, path)
	}
	return files, nil
}

// ----------------------------------------------------------------------------
// schema import
// ----------------------------------------------------------------------------

// schemaImportOptions schema import 的选项。
type schemaImportOptions struct {
	dryRun bool
	prune  bool
}

// importAction 一条 import 动作（--dry-run 时也照打，便于 review）。
type importAction struct {
	Schema string `json:"schema"`
	Target string `json:"target"`
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
}

// schemaImportResult schema import 的输出。
type schemaImportResult struct {
	DryRun    bool           `json:"dry_run"`
	Prune     bool           `json:"prune"`
	Files     int            `json:"files"`
	Created   int            `json:"created"`
	Updated   int            `json:"updated"`
	Deleted   int            `json:"deleted"`
	Unchanged int            `json:"unchanged"`
	Actions   []importAction `json:"actions"`
}

// Tabular 实现 output.Tabular。
func (r schemaImportResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Actions))
	for _, act := range r.Actions {
		rows = append(rows, []string{act.Schema, act.Target, act.Action, act.Detail})
	}
	return []string{"SCHEMA", "TARGET", "ACTION", "DETAIL"}, rows
}

func newSchemaImportCmd(a *appCtx) *cobra.Command {
	opts := &schemaImportOptions{}
	cmd := &cobra.Command{
		Use:   "import <path|dir>",
		Short: "从 YAML 导入内容模型（按 slug 匹配：存在则改差异项，不存在则新建）",
		Long: "import 是 schema 的唯一写入路径（需要 schema_write scope 或 JWT）。\n" +
			"字段按 name 匹配：新增 → POST，有差异 → PUT，服务端多出来的字段保持不动（--prune 才删）。",
		Args: exactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runSchemaImport(a.context(c), a, args[0], opts)
		},
	}
	cmd.Flags().BoolVar(&opts.dryRun, "dry-run", false, "只打印将发生的变更，不写入")
	cmd.Flags().BoolVar(&opts.prune, "prune", false, "删除服务端存在但文件里没有的字段（危险）")
	return cmd
}

// runSchemaImport 导入模型。
func runSchemaImport(ctx context.Context, a *appCtx, path string, opts *schemaImportOptions) error {
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	// import 走 rawapi（pkg/api 之外）→ 在任何请求之前先本地复算一次站点冲突（arch §5.4）
	if err := a.checkSiteConflict(ctx); err != nil {
		return err
	}
	docs, err := loadSchemaDocs(path)
	if err != nil {
		return err
	}
	if len(docs) == 0 {
		return fmt.Errorf("no schema yaml found under %s", path)
	}

	result := &schemaImportResult{DryRun: opts.dryRun, Prune: opts.prune, Files: len(docs)}
	for _, doc := range docs {
		if err := importSchema(ctx, a, client, doc, opts, result); err != nil {
			return err
		}
	}
	return a.render(*result)
}

// loadSchemaDocs 从文件或目录读 schema 文件（目录递归，支持 --split 形态）。
func loadSchemaDocs(path string) ([]*yamlfs.SchemaFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if !info.IsDir() {
		return loadSchemaFile(path)
	}

	var paths []string
	err = filepath.Walk(path, func(p string, fi os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fi.IsDir() {
			return nil
		}
		if ext := strings.ToLower(filepath.Ext(p)); ext == ".yaml" || ext == ".yml" {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", path, err)
	}
	sort.Strings(paths)

	docs := make([]*yamlfs.SchemaFile, 0, len(paths))
	for _, p := range paths {
		base := filepath.Base(p)
		// --split 形态的 fields/<name>.yaml 由 schema.yaml 那一份统一处理
		if strings.EqualFold(base, "schema.yaml") {
			doc, err := loadSplitSchema(filepath.Dir(p))
			if err != nil {
				return nil, err
			}
			docs = append(docs, doc)
			continue
		}
		if strings.EqualFold(filepath.Base(filepath.Dir(p)), "fields") {
			continue
		}
		found, err := loadSchemaFile(p)
		if err != nil {
			return nil, err
		}
		docs = append(docs, found...)
	}
	return docs, nil
}

// loadSchemaFile 读单个文件（可能是单模型或模型列表）。
func loadSchemaFile(path string) ([]*yamlfs.SchemaFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	doc, err := yamlfs.DecodeSchema(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return []*yamlfs.SchemaFile{doc}, nil
}

// loadSplitSchema 读 <dir>/schema.yaml + <dir>/fields/*.yaml。
func loadSplitSchema(dir string) (*yamlfs.SchemaFile, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "schema.yaml"))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Join(dir, "schema.yaml"), err)
	}
	doc, err := yamlfs.DecodeSchema(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, "schema.yaml"), err)
	}
	fieldsDir := filepath.Join(dir, "fields")
	entries, err := os.ReadDir(fieldsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doc, nil
		}
		return nil, fmt.Errorf("read %s: %w", fieldsDir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if ext := strings.ToLower(filepath.Ext(e.Name())); ext != ".yaml" && ext != ".yml" {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		fieldRaw, err := os.ReadFile(filepath.Join(fieldsDir, name))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", filepath.Join(fieldsDir, name), err)
		}
		field, err := yamlfs.DecodeField(fieldRaw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Join(fieldsDir, name), err)
		}
		doc.Fields = append(doc.Fields, *field)
	}
	sort.SliceStable(doc.Fields, func(i, j int) bool {
		return doc.Fields[i].SortOrder < doc.Fields[j].SortOrder
	})
	return doc, nil
}

// importSchema 导入单个模型（新建或按差异更新 + 字段级增删改）。
func importSchema(ctx context.Context, a *appCtx, client *api.Client, doc *yamlfs.SchemaFile,
	opts *schemaImportOptions, result *schemaImportResult) error {

	// 1. 按 slug 找远端（PRD §8.5：import 的匹配键是 slug，不看文件里的 id）
	schemas, err := client.Schemas.ListAll(ctx)
	if err != nil {
		return err
	}
	var remote *api.Schema
	for i := range schemas {
		if schemas[i].Slug == doc.Slug {
			full, err := client.Schemas.Get(ctx, schemas[i].ID)
			if err != nil {
				return err
			}
			remote = full
			break
		}
	}

	raw, err := a.rawClient()
	if err != nil {
		return err
	}
	// 2. 模型不存在 → 新建
	if remote == nil {
		result.Actions = append(result.Actions, importAction{
			Schema: doc.Slug, Target: "schema", Action: "create",
			Detail: fmt.Sprintf("kind=%s fields=%d", doc.Kind, len(doc.Fields)),
		})
		result.Created++
		if opts.dryRun {
			for _, field := range doc.Fields {
				result.Actions = append(result.Actions, importAction{
					Schema: doc.Slug, Target: "field:" + field.Name, Action: "create",
					Detail: fmt.Sprintf("%s", field.FieldType),
				})
				result.Created++
			}
			return nil
		}
		created := &api.Schema{}
		if err := raw.Post(ctx, "/content/schemas", yamlfs.SchemaCreatePayload(doc), created); err != nil {
			return err
		}
		if strings.TrimSpace(created.ID) == "" {
			return fmt.Errorf("create schema %s: 服务端没有返回 id", doc.Slug)
		}
		for _, field := range doc.Fields {
			if err := raw.Post(ctx, "/content/schemas/"+created.ID+"/fields",
				yamlfs.FieldCreatePayload(&field), nil); err != nil {
				return fmt.Errorf("create field %s.%s: %w", doc.Slug, field.Name, err)
			}
			result.Actions = append(result.Actions, importAction{
				Schema: doc.Slug, Target: "field:" + field.Name, Action: "create", Detail: field.FieldType,
			})
			result.Created++
		}
		return nil
	}

	// 3. 模型已存在 → 只发差异项
	metaDiff, err := yamlfs.SchemaMetaDiff(remote, doc)
	if err != nil {
		return err
	}
	if metaDiff.Changed() {
		result.Actions = append(result.Actions, importAction{
			Schema: doc.Slug, Target: "schema", Action: "update", Detail: strings.Join(metaDiff.Keys(), ","),
		})
		result.Updated++
		if !opts.dryRun {
			if err := raw.Put(ctx, "/content/schemas/"+remote.ID, metaDiff.Patch, nil); err != nil {
				return err
			}
		}
	} else {
		detail := "元数据无差异"
		if len(metaDiff.Kept) > 0 {
			detail = "元数据无差异（" + strings.Join(metaDiff.Kept, ",") + " 服务端不支持清空）"
		}
		result.Actions = append(result.Actions, importAction{
			Schema: doc.Slug, Target: "schema", Action: "noop", Detail: detail,
		})
		result.Unchanged++
	}
	// 服务端表达不了清空的项：只提示，绝不进 patch（否则 import 永不收敛）
	for _, name := range metaDiff.Kept {
		result.Actions = append(result.Actions, importAction{
			Schema: doc.Slug, Target: name, Action: "keep",
			Detail: "服务端 DTO 无法表达清空（仅能就地改值）",
		})
	}

	// 4. 字段级
	remoteFields := make(map[string]*api.Field, len(remote.Fields))
	for i := range remote.Fields {
		remoteFields[remote.Fields[i].Name] = &remote.Fields[i]
	}
	for i := range doc.Fields {
		field := &doc.Fields[i]
		existing, ok := remoteFields[field.Name]
		if !ok {
			result.Actions = append(result.Actions, importAction{
				Schema: doc.Slug, Target: "field:" + field.Name, Action: "create", Detail: field.FieldType,
			})
			result.Created++
			if !opts.dryRun {
				if err := raw.Post(ctx, "/content/schemas/"+remote.ID+"/fields",
					yamlfs.FieldCreatePayload(field), nil); err != nil {
					return fmt.Errorf("create field %s.%s: %w", doc.Slug, field.Name, err)
				}
			}
			continue
		}
		fieldDiff, err := yamlfs.FieldDiff(existing, field)
		if err != nil {
			return err
		}
		// 服务端表达不了清空的项：只提示，绝不进 patch
		for _, name := range fieldDiff.Kept {
			result.Actions = append(result.Actions, importAction{
				Schema: doc.Slug, Target: "field:" + field.Name + "." + name, Action: "keep",
				Detail: "服务端 DTO 无法表达清空（仅能就地改值）",
			})
		}
		if !fieldDiff.Changed() {
			result.Actions = append(result.Actions, importAction{
				Schema: doc.Slug, Target: "field:" + field.Name, Action: "noop", Detail: "无差异",
			})
			result.Unchanged++
			continue
		}
		result.Actions = append(result.Actions, importAction{
			Schema: doc.Slug, Target: "field:" + field.Name, Action: "update",
			Detail: strings.Join(fieldDiff.Keys(), ","),
		})
		result.Updated++
		if !opts.dryRun {
			if err := raw.Put(ctx, "/content/schemas/"+remote.ID+"/fields/"+existing.ID, fieldDiff.Patch, nil); err != nil {
				return fmt.Errorf("update field %s.%s: %w", doc.Slug, field.Name, err)
			}
		}
	}

	// 5. 服务端多出来的字段：默认保留，--prune 才删
	fileFields := make(map[string]bool, len(doc.Fields))
	for _, field := range doc.Fields {
		fileFields[field.Name] = true
	}
	var orphans []string
	for name := range remoteFields {
		if !fileFields[name] {
			orphans = append(orphans, name)
		}
	}
	sort.Strings(orphans)
	for _, name := range orphans {
		action := "keep"
		if opts.prune {
			action = "delete"
			result.Deleted++
		}
		result.Actions = append(result.Actions, importAction{
			Schema: doc.Slug, Target: "field:" + name, Action: action, Detail: "文件里没有这个字段",
		})
		if opts.prune && !opts.dryRun {
			if err := raw.Delete(ctx, "/content/schemas/"+remote.ID+"/fields/"+remoteFields[name].ID, nil); err != nil {
				return fmt.Errorf("delete field %s.%s: %w", doc.Slug, name, err)
			}
		}
	}
	return nil
}

// resolveSchema 把 <id|slug> 解析成完整 schema（含 fields）。
func resolveSchema(ctx context.Context, client *api.Client, ref string) (*api.Schema, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, output.UsageErrorf("schema 引用不能为空")
	}
	if looksLikeUUID(ref) {
		schema, err := client.Schemas.Get(ctx, ref)
		if err == nil {
			return schema, nil
		}
		if apiErr, ok := api.AsApiError(err); !ok || !apiErr.IsNotFound() {
			return nil, err
		}
		// 形似 UUID 但 404 → 再按 slug 试一次（slug 恰好是 36 字符的极端情形）
	}
	found, err := client.Schemas.GetBySlug(ctx, ref)
	if err != nil {
		if errors.Is(err, api.ErrSchemaNotFound) {
			return nil, fmt.Errorf("schema %q not found", ref)
		}
		return nil, err
	}
	return client.Schemas.Get(ctx, found.ID)
}

// looksLikeUUID 粗判是否 UUID（36 字符 + 4 个连字符）。
func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	return strings.Count(s, "-") == 4
}
