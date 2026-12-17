// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"fmt"
	"os"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

	"github.com/contful/contful/pkg/api"
)

// 组 B — Write(draft)（scope `write_draft`，PRD §7.2 #8–#12）。
//
// 必做 3 个：create_entry / update_entry / upload_asset；P1 2 个：update_asset / list_asset_folders。
//
// 三条必须做对的语义（PRD §7.3）：
//
//	① update_entry 是 **read-modify-write**（底层 PUT 的 values 是全量替换）—— 见 mergeEntryValues；
//	② update_entry **没有 status 参数**（发布只走 publish_entry，从根上避开跨发布边界的 403）；
//	③ create_entry **恒为草稿**（服务端 EntryCreate 没有 status 字段）——描述里写清，让 LLM 记得再发布。
//
// 另一条来自 E4 联调的服务端事实（已核 admin 源码）：admin 的 POST/PUT 响应里 values **恒为空**
// （service/entry.go 的 parseAndValidateValues 只设 FieldID、不设 Field 关联，而 ToResponse 是
// `if v.Field != nil` 才收值）。所以写操作的返回值都**再 GET 一次**，否则 LLM 会看到
// `values: {}` 并以为没写进去。

// registerWriteTools 装配组 B 的 5 个工具。
func (s *Server) registerWriteTools() {
	s.reg.Register(api.ScopeWriteDraft, ToolDef{
		Tool: mcpgo.NewTool("create_entry",
			mcpgo.WithDescription(
				"在指定内容模型中创建一条**草稿**条目。values 是字段名到字段值的映射，键必须与 get_schema 返回的 "+
					"fields[].name 一致。media 字段的值形态是 {\"asset_ids\":[\"<asset-uuid>\"]}（**即使单选也是数组**）；"+
					"relation 字段的值形态是 {\"refs\":[\"<entry-uuid>\"]}。写错类型/引用了不存在或跨站的资源时"+
					"服务端返回 400 且文案形如 `field <字段名>: <原因>`，请按文案修正后重试。"+
					"**新条目一定是 draft 状态**（没有 status 参数）：要上线请再调 publish_entry（需要 publish scope）。"+
					"返回值是写后再 GET 到的条目（含落库后的 values）。"),
			mcpgo.WithString("schema",
				mcpgo.Description("内容模型的 UUID 或 slug（可用 list_schemas 查）"),
				mcpgo.Required()),
			mcpgo.WithString("locale",
				mcpgo.Description("语言标记（默认 zh-CN）"),
				mcpgo.DefaultString("zh-CN")),
			mcpgo.WithObject("values",
				mcpgo.Description("字段名 → 字段值 的映射（键 = get_schema 的 fields[].name）"),
				mcpgo.AdditionalProperties(true),
				mcpgo.Required()),
			mcpgo.WithString("seo_title", mcpgo.Description("SEO 标题")),
			mcpgo.WithString("seo_description", mcpgo.Description("SEO 描述")),
			mcpgo.WithArray("seo_keywords", mcpgo.Description("SEO 关键词数组"),
				mcpgo.WithStringItems()),
			mcpgo.WithNumber("sort_weight", mcpgo.Description("排序权重（越大越靠前）")),
		),
		Run: s.toolCreateEntry,
	})

	s.reg.Register(api.ScopeWriteDraft, ToolDef{
		Tool: mcpgo.NewTool("update_entry",
			mcpgo.WithDescription(
				"更新已存在条目的字段。本工具**按字段名合并**（read-modify-write）：只需传要改的字段，"+
					"未提及的字段保持不变——注意底层 PUT 的 values 是全量替换，工具已替你取回当前 values、"+
					"合并后再提交。**把某个字段的值传 null 表示清空该字段**（从合并结果里删掉该键）。"+
					"本工具**没有 status 参数**：不要用它改发布状态，发布/下架请用 publish_entry / unpublish_entry"+
					"（传 status 会直接报错）。seo_title / seo_description / seo_keywords / sort_weight 只有传了才会改。"+
					"⚠️ 内容确实变了（字段值 / seo / sort_weight）会让条目的 version **+1**（不写 version_history）；"+
					"只有 status 变化那次不算。version 不是并发令牌 —— 并发编辑请比对 updated_time。"+
					"字段类型为 password 的字段值在返回里显示为 \"***\"（脱敏）。"+
					"返回值是写后再 GET 到的条目（含落库后的 values）。"),
			mcpgo.WithString("entry_id", mcpgo.Description("条目 UUID"), mcpgo.Required()),
			mcpgo.WithObject("values",
				mcpgo.Description("要改的字段名 → 新值；值为 null 表示清空该字段"),
				mcpgo.AdditionalProperties(true),
				mcpgo.Required()),
			mcpgo.WithString("seo_title", mcpgo.Description("SEO 标题")),
			mcpgo.WithString("seo_description", mcpgo.Description("SEO 描述")),
			mcpgo.WithArray("seo_keywords", mcpgo.Description("SEO 关键词数组"),
				mcpgo.WithStringItems()),
			mcpgo.WithNumber("sort_weight", mcpgo.Description("排序权重")),
			mcpgo.WithString("change_summary", mcpgo.Description("本次改动的说明（写进版本历史）")),
		),
		Run: s.toolUpdateEntry,
	})

	s.reg.Register(api.ScopeWriteDraft, ToolDef{
		Tool: mcpgo.NewTool("upload_asset",
			mcpgo.WithDescription(
				"从**运行本 MCP 服务端的这台机器**上读取一个本地文件并上传到媒体库"+
					"（v1.9 只支持本地绝对路径，不支持 URL / base64）。file_path 必须是绝对路径且文件存在可读，"+
					"否则工具在本地就报错、不发请求。上传成功后文件即进入媒体库，返回值里的 id 就是 media 字段要填的 asset id。"+
					"⚠️ 上传后文件即进媒体库：**本工具集不提供删除能力**（删除需要 delete scope，v1.9 未开放），"+
					"误传的资源会一直占着媒体库。"),
			mcpgo.WithString("file_path",
				mcpgo.Description("本机文件的绝对路径（MCP 服务端所在机器）"),
				mcpgo.Required()),
			mcpgo.WithString("folder_id", mcpgo.Description("目标文件夹 UUID（不传 = 根目录）")),
			mcpgo.WithString("alt", mcpgo.Description("图片替代文本（alt）")),
			mcpgo.WithString("title", mcpgo.Description("资源标题")),
		),
		Run: s.toolUploadAsset,
	})

	s.reg.Register(api.ScopeWriteDraft, ToolDef{
		Tool: mcpgo.NewTool("update_asset",
			mcpgo.WithDescription(
				"更新资源元数据（部分更新：只传要改的字段，其它保持不变）。可改：name / alt / title / caption / "+
					"description / tags / visibility / folder_id（folder_id 传空串表示移回根目录）。"+
					"**不能改文件本体**（要换文件请重新 upload_asset）。"),
			mcpgo.WithString("asset_id", mcpgo.Description("资源 UUID"), mcpgo.Required()),
			mcpgo.WithString("name", mcpgo.Description("资源名称")),
			mcpgo.WithString("alt", mcpgo.Description("替代文本（alt）")),
			mcpgo.WithString("title", mcpgo.Description("标题")),
			mcpgo.WithString("caption", mcpgo.Description("说明文字")),
			mcpgo.WithString("description", mcpgo.Description("描述")),
			mcpgo.WithArray("tags", mcpgo.Description("标签数组"), mcpgo.WithStringItems()),
			mcpgo.WithString("visibility", mcpgo.Description("可见性"),
				mcpgo.Enum("public", "private")),
			mcpgo.WithString("folder_id", mcpgo.Description("目标文件夹 UUID（空串 = 根目录）")),
		),
		Run: s.toolUpdateAsset,
	})

	s.reg.Register(api.ScopeWriteDraft, ToolDef{
		Tool: mcpgo.NewTool("list_asset_folders",
			mcpgo.WithDescription(
				"取媒体文件夹树（每个文件夹含 id/name/slug/path 与 children/assets）。"+
					"upload_asset / update_asset / list_assets 的 folder_id 就从这里拿。"),
		),
		Run: s.toolListAssetFolders,
	})
}

// ----------------------------------------------------------------------------
// create_entry
// ----------------------------------------------------------------------------

// entryWriteResult 写操作（create / update）的返回：条目本体 + 备注。
//
// 为什么是「再 GET 一次」：admin 的 POST/PUT 响应里 values 恒为空（见文件头注释），
// 直接把写入响应交给 LLM，它会看到 values 为空并以为没写进去。
type entryWriteResult struct {
	*api.Entry
	// Notes 给 LLM 的备注（例如 re-GET 失败时说明「数值以服务端为准但本次没取到」）。
	Notes []string `json:"_notes,omitempty"`
}

// toolCreateEntry #8 create_entry。
func (s *Server) toolCreateEntry(ctx context.Context, args Args) (any, error) {
	ref, err := args.String("schema", "")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ref) == "" {
		return nil, fmt.Errorf("argument \"schema\" is required (a schema UUID or slug; call list_schemas)")
	}
	values, err := args.Object("values")
	if err != nil {
		return nil, err
	}
	if !args.Has("values") || values == nil {
		return nil, fmt.Errorf("argument \"values\" is required (an object of field name → value; use get_schema to see fields[].name)")
	}
	locale, err := args.String("locale", "zh-CN")
	if err != nil {
		return nil, err
	}
	seoTitle, err := args.String("seo_title", "")
	if err != nil {
		return nil, err
	}
	seoDescription, err := args.String("seo_description", "")
	if err != nil {
		return nil, err
	}
	seoKeywords, err := args.StringSlice("seo_keywords")
	if err != nil {
		return nil, err
	}
	sortWeight, err := args.Int("sort_weight", 0)
	if err != nil {
		return nil, err
	}

	schemaID, err := s.resolveSchema(ctx, ref)
	if err != nil {
		return nil, err
	}

	req := &api.EntryCreate{
		SchemaID:       schemaID,
		Locale:         locale,
		Values:         values,
		SEOTitle:       seoTitle,
		SEODescription: seoDescription,
		SEOKeywords:    seoKeywords,
		SortWeight:     sortWeight,
	}
	created, err := s.api.Entries.Create(ctx, req)
	if err != nil {
		return nil, err
	}
	if created == nil {
		return nil, fmt.Errorf("the server accepted the create request but returned an empty entry payload")
	}
	return s.reGetEntry(ctx, created.ID, created, nil), nil
}

// ----------------------------------------------------------------------------
// update_entry（read-modify-write）
// ----------------------------------------------------------------------------

// toolUpdateEntry #9 update_entry。
func (s *Server) toolUpdateEntry(ctx context.Context, args Args) (any, error) {
	// PRD §7.3 第 2 条：status 参数被**故意**去掉（发布只走 publish_entry）。
	// 显式报错而不是静默忽略 —— 静默忽略会让 LLM 以为状态已经改了。
	if args.Has("status") {
		return nil, fmt.Errorf(
			"this tool has no \"status\" argument: publishing/unpublishing an entry always goes through " +
				"publish_entry / unpublish_entry (which need the publish scope). Call update_entry with values only")
	}
	entryID, err := requireUUID(args, "entry_id")
	if err != nil {
		return nil, err
	}
	patch, err := args.Object("values")
	if err != nil {
		return nil, err
	}
	if !args.Has("values") || patch == nil {
		return nil, fmt.Errorf("argument \"values\" is required (an object of field name → new value; pass null to clear a field)")
	}
	seoTitle, err := args.StringPtr("seo_title")
	if err != nil {
		return nil, err
	}
	seoDescription, err := args.StringPtr("seo_description")
	if err != nil {
		return nil, err
	}
	seoKeywords, err := args.StringSlice("seo_keywords")
	if err != nil {
		return nil, err
	}
	sortWeight, err := args.IntPtr("sort_weight")
	if err != nil {
		return nil, err
	}
	changeSummary, err := args.String("change_summary", "")
	if err != nil {
		return nil, err
	}

	// ① 读：拿当前 values（admin 的 PUT 是**全量替换**，不合并就会清掉未提及的字段 —— AC22）
	current, err := s.api.Entries.Get(ctx, entryID, nil)
	if err != nil {
		return nil, err
	}
	merged := mergeEntryValues(current.Values, patch)

	// ② 改：提交合并后的全量（不带 status → 不跨发布边界，不会触发 publish 判定）
	req := &api.EntryUpdate{
		Values:         merged,
		SEOTitle:       seoTitle,
		SEODescription: seoDescription,
		SEOKeywords:    seoKeywords,
		SortWeight:     sortWeight,
		ChangeSummary:  changeSummary,
	}
	updated, err := s.api.Entries.Update(ctx, entryID, req)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		updated = &api.Entry{ID: entryID}
	}
	// merged 为空（把最后一个字段也清掉了）是合法请求：`values: {}` 现在表示
	// 「清空该条目的全部字段值」（v1.9.1 ⑤ 之前会被服务端 `len(values) > 0` 吞掉）。
	// 不再需要一句「做不到」的 _notes。
	return s.reGetEntry(ctx, entryID, updated, nil), nil
}

// mergeEntryValues 按字段名合并（PRD §7.3 第 1 条）。
//
// 规则：
//   - patch 里值为 null 的键 → 从合并结果里**删掉该键**（= 清空该字段）。
//     等价于在 PUT 里发 null：admin 的 parseAndValidateValues 对 `value == nil` 不落
//     entry_values 行（service/entry.go:723-728），而 PUT 是全量替换 —— 两种写法结果一致。
//   - 其它键覆盖当前值；
//   - 未提及的键保持原值。
func mergeEntryValues(current, patch map[string]any) map[string]any {
	out := make(map[string]any, len(current)+len(patch))
	for key, value := range current {
		out[key] = value
	}
	for key, value := range patch {
		if value == nil {
			delete(out, key)
			continue
		}
		out[key] = value
	}
	return out
}

// reGetEntry 写后重取一次条目（POST/PUT 响应的 values 恒为空）。
//
// 取不到就用写入响应兜底，并在 _notes 里说明 —— 不因为一次额外的 GET 失败就把
// 「已经写成功」的结果丢掉（那会让 LLM 重试一次写操作）。
//
// 最后统一做 password 脱敏（v1.9.1 ③）：写工具的返回里也带着 values，
// 一样会进 LLM 上下文 —— 脱敏不了的说明会追加进 _notes（这里能挂得上去）。
func (s *Server) reGetEntry(ctx context.Context, entryID string, fallback *api.Entry, notes []string) *entryWriteResult {
	result := &entryWriteResult{Entry: fallback, Notes: notes}
	if strings.TrimSpace(entryID) != "" {
		fresh, err := s.api.Entries.Get(ctx, entryID, nil)
		if err != nil {
			result.Notes = append(result.Notes,
				fmt.Sprintf("the write succeeded but the follow-up GET failed (%s): the entry fields above come from the write response and may omit values",
					toolError(err)))
		} else {
			result.Entry = fresh
		}
	}
	if result.Entry != nil {
		result.Notes = append(result.Notes, s.redactEntry(ctx, result.Entry)...)
	}
	return result
}

// ----------------------------------------------------------------------------
// upload_asset
// ----------------------------------------------------------------------------

// toolUploadAsset #10 upload_asset。
func (s *Server) toolUploadAsset(ctx context.Context, args Args) (any, error) {
	filePath, err := args.String("file_path", "")
	if err != nil {
		return nil, err
	}
	if filePath == "" {
		return nil, fmt.Errorf("argument \"file_path\" is required (an absolute path on the machine running this MCP server)")
	}
	if err := checkUploadPath(filePath); err != nil {
		return nil, err
	}
	folderID, err := args.String("folder_id", "")
	if err != nil {
		return nil, err
	}
	if folderID != "" {
		if _, err := requireUUID(Args{raw: map[string]any{"folder_id": folderID}}, "folder_id"); err != nil {
			return nil, err
		}
	}
	alt, err := args.String("alt", "")
	if err != nil {
		return nil, err
	}
	title, err := args.String("title", "")
	if err != nil {
		return nil, err
	}
	return s.api.Assets.Upload(ctx, filePath, folderID, alt, title)
}

// checkUploadPath 本地校验上传路径（arch U6：文件不存在/不可读 → 工具层先报错，不发请求）。
func checkUploadPath(path string) error {
	if !isAbsPath(path) {
		return fmt.Errorf(
			"argument \"file_path\" must be an absolute path on the machine running this MCP server (got %q): "+
				"v1.9 uploads read local files only (no URLs, no base64)", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("file not found: %s (the path must exist on the machine running this MCP server)", path)
		}
		return fmt.Errorf("cannot read %s: %v", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory, not a file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("cannot read %s: %v", path, err)
	}
	_ = file.Close()
	return nil
}

// ----------------------------------------------------------------------------
// update_asset（P1）
// ----------------------------------------------------------------------------

// toolUpdateAsset #11 update_asset。
func (s *Server) toolUpdateAsset(ctx context.Context, args Args) (any, error) {
	assetID, err := requireUUID(args, "asset_id")
	if err != nil {
		return nil, err
	}
	req := &api.AssetUpdate{}
	touched := false

	name, err := args.StringPtr("name")
	if err != nil {
		return nil, err
	}
	if name != nil {
		req.Name = name
		touched = true
	}
	alt, err := args.StringPtr("alt")
	if err != nil {
		return nil, err
	}
	if alt != nil {
		req.Alt = alt
		touched = true
	}
	title, err := args.StringPtr("title")
	if err != nil {
		return nil, err
	}
	if title != nil {
		req.Title = title
		touched = true
	}
	caption, err := args.StringPtr("caption")
	if err != nil {
		return nil, err
	}
	if caption != nil {
		req.Caption = caption
		touched = true
	}
	description, err := args.StringPtr("description")
	if err != nil {
		return nil, err
	}
	if description != nil {
		req.Description = description
		touched = true
	}
	visibility, err := args.StringPtr("visibility")
	if err != nil {
		return nil, err
	}
	if visibility != nil {
		if *visibility != "public" && *visibility != "private" {
			return nil, fmt.Errorf("argument \"visibility\" must be public or private (got %q)", *visibility)
		}
		req.Visibility = visibility
		touched = true
	}
	// folder_id 特殊：允许显式空串 = 移回根目录（所以看 Has 而不是看 trim 后非空）
	if args.Has("folder_id") {
		raw := args.Raw()["folder_id"]
		if raw == nil {
			return nil, fmt.Errorf("argument \"folder_id\" must be a string (pass \"\" to move the asset to the root folder)")
		}
		folderID, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("argument \"folder_id\" must be a string (pass \"\" to move the asset to the root folder)")
		}
		trimmed := strings.TrimSpace(folderID)
		if trimmed != "" {
			if _, err := requireUUID(Args{raw: map[string]any{"folder_id": trimmed}}, "folder_id"); err != nil {
				return nil, err
			}
		}
		req.FolderID = &trimmed
		touched = true
	}
	if args.Has("tags") {
		tags, err := args.StringSlice("tags")
		if err != nil {
			return nil, err
		}
		req.Tags = tags
		touched = true
	}
	if !touched {
		return nil, fmt.Errorf("nothing to update: pass at least one of name / alt / title / caption / description / tags / visibility / folder_id")
	}
	return s.api.Assets.Update(ctx, assetID, req)
}

// ----------------------------------------------------------------------------
// list_asset_folders（P1）
// ----------------------------------------------------------------------------

// toolListAssetFolders #12 list_asset_folders。
//
// 走 rawapi：pkg/api 没有 /assets/folders/tree（E3 已冻结，E4/E5 不改它）。
func (s *Server) toolListAssetFolders(ctx context.Context, _ Args) (any, error) {
	if s.raw == nil {
		return nil, fmt.Errorf("asset folder tree is unavailable: no admin client was configured for this MCP server")
	}
	folders := make([]api.Folder, 0, 8)
	if err := s.raw.Get(ctx, "/assets/folders/tree", &folders); err != nil {
		return nil, err
	}
	return folders, nil
}
