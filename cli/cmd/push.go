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
	"time"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/output"
	"github.com/contful/contful/cli/internal/yamlfs"
	"github.com/contful/contful/pkg/api"
)

// pushOptions push 的选项。
type pushOptions struct {
	all    bool
	dir    string
	dryRun bool
	force  bool
}

// pushAction 一个文件的处理结果。
type pushAction struct {
	Path    string `json:"path"`
	EntryID string `json:"entry_id,omitempty"`
	Action  string `json:"action"`
	Detail  string `json:"detail,omitempty"`
}

// pushResult push 的输出。
type pushResult struct {
	DryRun    bool         `json:"dry_run"`
	Force     bool         `json:"force"`
	Files     int          `json:"files"`
	Created   int          `json:"created"`
	Updated   int          `json:"updated"`
	Unchanged int          `json:"unchanged"`
	Failed    int          `json:"failed"`
	Actions   []pushAction `json:"actions"`
}

// Tabular 实现 output.Tabular。
func (r pushResult) Tabular() ([]string, [][]string) {
	rows := make([][]string, 0, len(r.Actions))
	for _, a := range r.Actions {
		rows = append(rows, []string{a.Path, a.Action, a.EntryID, a.Detail})
	}
	return []string{"FILE", "ACTION", "ENTRY_ID", "DETAIL"}, rows
}

// newPushCmd contful push <path|--all>（P1，PRD §8.2）。
func newPushCmd(a *appCtx) *cobra.Command {
	opts := &pushOptions{dir: DefaultContentDir}
	cmd := &cobra.Command{
		Use:   "push [path]",
		Short: "把本地 Markdown+frontmatter 推回服务端（先 diff 再写，无变更不发请求）",
		Long: "逐文件比对远端：\n" +
			"  · frontmatter 没有 contful.id → 新建（POST）并把新 id 回写进文件；\n" +
			"  · 有 id → GET 远端、合并 values、只在与远端不同时才 PUT；\n" +
			"  · 冲突（远端 version 比文件里的新，或 updated_time 与文件里的不一致）→ 拒绝，\n" +
			"    先 `contful pull`；只有 --force 才覆盖。\n" +
			"    version 在内容更新与发布时都会递增（v1.9.1 起），两者相差本就是最强信号；\n" +
			"    但仍要再比一次 updated_time —— 同一版本窗口内的两次写入（或只有 status 流转的写入）\n" +
			"    不会改 version，只靠 version 会静默覆盖；文件里的 updated_time 不是 RFC3339（手写）时该项跳过。\n" +
			"push 永远是 read-modify-write：文件里没写的字段值保持服务端原样。",
		Args: rangeArgs(0, 1),
		RunE: func(c *cobra.Command, args []string) error {
			return runPush(a.context(c), a, args, opts)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&opts.all, "all", false, "推送整个内容目录")
	f.StringVarP(&opts.dir, "dir", "d", DefaultContentDir, "--all 时的内容目录（同 --output-dir）")
	f.StringVar(&opts.dir, "output-dir", DefaultContentDir, "同 --dir（与 pull -o 对齐）")
	f.BoolVar(&opts.dryRun, "dry-run", false, "只打印将发生的变更，不写入")
	f.BoolVar(&opts.force, "force", false, "忽略冲突（远端 version 更新 / updated_time 不一致），强制覆盖")
	return cmd
}

// runPush 执行推送。
func runPush(ctx context.Context, a *appCtx, args []string, opts *pushOptions) error {
	if !opts.all && len(args) == 0 {
		return output.UsageErrorf("需要指定条目文件 / 目录，或用 --all")
	}
	if opts.all && len(args) > 0 {
		return output.UsageErrorf("--all 与 <path> 不能同时给")
	}
	target := opts.dir
	if len(args) == 1 {
		target = args[0]
	}

	files, err := collectEntryFiles(target)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("%s 下没有条目文件（*.md）", target)
	}

	client, err := a.apiClient()
	if err != nil {
		return err
	}
	resolver := newSchemaResolver(client)

	result := pushResult{DryRun: opts.dryRun, Force: opts.force, Files: len(files)}
	var firstErr error
	for _, file := range files {
		action, err := pushEntryFile(ctx, client, resolver, file, opts, &result)
		if err != nil {
			result.Failed++
			result.Actions = append(result.Actions, pushAction{
				Path: file, Action: "error", Detail: err.Error(),
			})
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		result.Actions = append(result.Actions, action)
	}

	if err := a.render(result); err != nil {
		return err
	}
	if firstErr != nil {
		return fmt.Errorf("push 有 %d 个文件失败（首个：%v）", result.Failed, firstErr)
	}
	return nil
}

// collectEntryFiles 收集待推送的条目文件（文件或目录，目录递归）。
func collectEntryFiles(target string) ([]string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", target, err)
	}
	if !info.IsDir() {
		return []string{target}, nil
	}
	var files []string
	err = filepath.Walk(target, func(p string, fi os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fi.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".md") {
			files = append(files, p)
			return nil
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", target, err)
	}
	sort.Strings(files)
	return files, nil
}

// pushEntryFile 推送单个文件（新建 / 更新 / 无变更）。
func pushEntryFile(ctx context.Context, client *api.Client, resolver *schemaResolver, path string,
	opts *pushOptions, result *pushResult) (pushAction, error) {

	raw, err := os.ReadFile(path)
	if err != nil {
		return pushAction{}, fmt.Errorf("read %s: %w", path, err)
	}
	doc, err := yamlfs.DecodeEntry(raw)
	if err != nil {
		return pushAction{}, fmt.Errorf("%s: %w", path, err)
	}
	schemaRef := firstNonEmptyStr(doc.Meta.Schema)
	if schemaRef == "" {
		return pushAction{}, fmt.Errorf("%s: frontmatter 缺少 contful.schema", path)
	}
	schema, err := resolver.Resolve(ctx, schemaRef)
	if err != nil {
		return pushAction{}, err
	}
	patch, err := doc.ToValues(schema)
	if err != nil {
		return pushAction{}, fmt.Errorf("%s: %w", path, err)
	}
	// password 占位符 / 空值 → 不覆盖服务端（PRD §8.4）
	patch = yamlfs.DropPasswordPlaceholders(patch, schema)

	// ── 新建 ────────────────────────────────────────────────
	if strings.TrimSpace(doc.Meta.ID) == "" {
		created, err := createEntryFromDoc(ctx, client, doc, schema, patch, opts)
		if err != nil {
			return pushAction{}, fmt.Errorf("%s: %w", path, err)
		}
		result.Created++
		action := pushAction{Path: path, EntryID: created.ID, Action: "create", Detail: "新建（draft）"}
		if !opts.dryRun {
			// 回写 id（否则下次 push 会重复创建），形态取自 GET（见 writeBackEntry）
			if _, err := writeBackEntry(ctx, client, path, created.ID, schema); err != nil {
				return action, err
			}
			action.Detail = fmt.Sprintf("新建（draft），id 已回写：%s", created.ID)
		}
		return action, nil
	}

	// ── 更新 ────────────────────────────────────────────────
	remote, err := client.Entries.Get(ctx, doc.Meta.ID, nil)
	if err != nil {
		if apiErr, ok := api.AsApiError(err); ok && apiErr.IsNotFound() {
			return pushAction{}, fmt.Errorf("%s: 条目 %s 在服务端不存在（远端已删除？先 pull）", path, doc.Meta.ID)
		}
		return pushAction{}, err
	}
	if doc.Meta.Version > 0 && remote.Version > doc.Meta.Version && !opts.force {
		return pushAction{}, fmt.Errorf(
			"%s: 远端 version %d 比文件里的 %d 新，拒绝覆盖（先 `contful pull`，或加 --force）",
			path, remote.Version, doc.Meta.Version)
	}
	// 并发编辑检测（PRD §8.4 的「updated_time + version 双向比对」第二项）：
	// v1.9.1 起内容更新也会 version++（admin service/entry.go 的 applyEntryContentFields），
	// 但**只改 status** 的写入（draft→archived / 取消发布）不动 version —— 那就只能靠
	// updated_time 发现「别人动过这条」。两者都留着，缺一就是 last-write-wins。
	// 放在这里（在 opts.dryRun 提前返回之前）→ --dry-run 也会照实报冲突。
	timeCheckNote := ""
	if !opts.force {
		fileAt, fileParsed := parseRFC3339Time(doc.Meta.UpdatedTime)
		remoteAt, remoteParsed := parseRFC3339Time(remote.UpdatedTime)
		switch {
		case fileParsed && remoteParsed && !fileAt.Equal(remoteAt):
			// 两个时间原文都印出来：这是用户唯一线索，要能一眼看出谁比谁新
			return pushAction{}, fmt.Errorf(
				"%s: 远端 updated_time 是 %s，文件里是 %s（他人改过该条目），拒绝覆盖（先 `contful pull`，或加 --force）",
				path, remote.UpdatedTime, doc.Meta.UpdatedTime)
		case !fileParsed && strings.TrimSpace(doc.Meta.UpdatedTime) != "" &&
			strings.TrimSpace(doc.Meta.UpdatedTime) != strings.TrimSpace(remote.UpdatedTime):
			// 文件里是手写的时间文本（非 RFC3339）→ 跳过该项比较（逐字比必然误判成冲突），
			// 但要留痕：否则用户日后问「为什么别人改了我还是覆盖了」没法定位。
			timeCheckNote = "（updated_time 非 RFC3339，已跳过冲突比较）"
		}
	}

	values := yamlfs.MergeValues(remote.Values, patch)
	req := &api.EntryUpdate{}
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
		result.Unchanged++
		return pushAction{Path: path, EntryID: remote.ID, Action: "unchanged",
			Detail: "与远端一致（未发 PUT）" + timeCheckNote}, nil
	}
	if opts.dryRun {
		result.Updated++
		return pushAction{Path: path, EntryID: remote.ID, Action: "update",
			Detail: "（dry-run）values 有差异" + timeCheckNote}, nil
	}
	if _, err := client.Entries.Update(ctx, remote.ID, req); err != nil {
		return pushAction{}, err
	}
	result.Updated++
	action := pushAction{Path: path, EntryID: remote.ID, Action: "update", Detail: "已更新"}
	// 回写（新 version / updated_time / values 的权威形态）：否则下次 push 会撞 version
	// 冲突，或文件里只剩空壳（见 writeBackEntry 的注释：PUT 响应不能当文件来源）
	version, err := writeBackEntry(ctx, client, path, remote.ID, schema)
	if err != nil {
		return action, err
	}
	action.Detail = fmt.Sprintf("已更新（version 回写为 %d）", version) + timeCheckNote
	return action, nil
}

// parseRFC3339Time 解析服务端 / 文件里的 RFC3339 时间文本。
//
// 解析失败一律**不计入冲突**（调用方据此跳过该项比较）：文件里的 updated_time 可能是
// 用户手写的（`2026/05/20 14:22`），逐字比必然与服务端的 RFC3339 不同 → 那是假冲突，
// 比「不比较」更糟（用户会被反复要求先 pull、pull 完格式又变回去，更加困惑）。
// time.Parse(time.RFC3339) 能吃掉小数秒，time.Equal 比较也不受 `Z` / `+08:00` 写法影响。
func parseRFC3339Time(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// writeBackEntry 用**服务端最新形态**回写本地条目文件（push 成功之后）。
//
// 为什么必须重新 GET，而不是直接用 POST/PUT 的响应 —— 这是真实联调踩到的坑
// （行号为 2026-12 的 admin 代码）：
//
//	admin/internal/service/entry.go:116（Create）/ :291（Update）都是
//	`entry.Values = values`，而 parseAndValidateValues（:717-721）只设 FieldID、
//	**不设 Field 关联**；admin/internal/model/entry_dto.go:161 的
//	`if v.Field != nil` 于是全部跳过 → POST/PUT 响应里的 values 是空 map
//	（`json:"values,omitempty"` 直接省略）。
//
// 拿这个响应去 EncodeEntry，`fields:` 整段（含正文）会被写空 —— 本地文件立刻失真，
// 而服务端其实是好的。只有 GET 带 values（Preload("Field")，repository/entry.go:395
// 的 GetValuesByEntry 路径），才是与 `pull` **同源**的形态；因此回写后的文件与
// 「pull 该条目」逐字节一致（cmd/sync_test.go::TestPushWriteBackKeepsFieldsSection 断言）。
func writeBackEntry(ctx context.Context, client *api.Client, path, entryID string, schema *api.Schema) (int, error) {
	fresh, err := client.Entries.Get(ctx, entryID, nil)
	if err != nil {
		return 0, fmt.Errorf("回写 %s 前重新取条目 %s 失败（服务端已写入，本地文件未更新，请重跑 pull）：%w",
			path, entryID, err)
	}
	payload, err := yamlfs.EncodeEntry(fresh, schema)
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return 0, fmt.Errorf("回写 %s 失败：%w", path, err)
	}
	return fresh.Version, nil
}

// createEntryFromDoc 用文件内容新建条目（dry-run 时只返回占位结果，不发请求）。
func createEntryFromDoc(ctx context.Context, client *api.Client, doc *yamlfs.EntryFile,
	schema *api.Schema, values map[string]any, opts *pushOptions) (*api.Entry, error) {

	if opts.dryRun {
		return &api.Entry{ID: "(dry-run)", SchemaID: schema.ID, Locale: doc.Meta.Locale, Status: "draft", Version: 1}, nil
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
	return client.Entries.Create(ctx, req)
}
