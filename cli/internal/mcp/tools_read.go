// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"fmt"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

	"github.com/contful/contful/pkg/api"
)

// 组 A — Read（scope `read`，PRD §7.2 #1–#7）。
//
// 全部是只读工具：list_schemas / get_schema / list_entries / get_entry / list_assets
// 是 v1.9 必做，#5 get_entry_versions 与 #7 get_asset 是 P1。
//
// 三条共用的语义（PRD §7.3）：
//   - 分页**不自动循环**（第 11 条）：一次只回一页，LLM 需要下一页就传 page；
//   - `schema` 参数接受 UUID 或 slug（第 7 条），未命中报 `unknown schema: <v>`；
//   - `populate` ≤ 5 个字段名、1 跳（第 6 条），客户端先拦（省一次往返）。

// registerReadTools 装配组 A 的 7 个工具。
func (s *Server) registerReadTools() {
	s.reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("list_schemas",
			mcpgo.WithDescription(
				"列出当前站点下的内容模型（content schema）。返回 {items,total,page,page_size}，items 里含 "+
					"id/slug/name/kind/fields。**不会自动翻页**：需要更多就传 page 或更大的 page_size（上限 100）。"+
					"这里拿到的 id（UUID）或 slug 可以直接传给其它工具的 schema 参数。"),
			mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"),
				mcpgo.DefaultNumber(1), mcpgo.Min(1)),
			mcpgo.WithNumber("page_size", mcpgo.Description("每页条数（1–100）"),
				mcpgo.DefaultNumber(20), mcpgo.Min(1), mcpgo.Max(100)),
		),
		Run: s.toolListSchemas,
	})

	s.reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("get_schema",
			mcpgo.WithDescription(
				"按 UUID 或 slug 取一个内容模型的完整定义（含 fields：name/field_type/config/validation/default_value）。"+
					"写条目之前先调它确认字段名与类型——create_entry / update_entry 的 values 键必须等于 fields[].name。"+
					"include_fields=false 只返回模型元数据（字段多时可以省 token）。"),
			mcpgo.WithString("schema",
				mcpgo.Description("内容模型的 UUID 或 slug（可用 list_schemas 查）"),
				mcpgo.Required()),
			mcpgo.WithBoolean("include_fields",
				mcpgo.Description("是否返回 fields 数组（默认 true）"),
				mcpgo.DefaultBool(true)),
		),
		Run: s.toolGetSchema,
	})

	s.reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("list_entries",
			mcpgo.WithDescription(
				"按条件列出条目。schema 传 UUID 或 slug 可限定模型（不传 = 全站全部模型）；status 取 draft|published|archived；"+
					"locale 形如 zh-CN；keyword 匹配标题/正文；sort_field 取 updated_time|created_time|published_time|sort_weight，"+
					"sort_order 取 asc|desc。populate 传 media/relation 字段名数组，会把这些字段展开到 _resolved 里"+
					"（**最多 5 个字段名、只支持 1 跳**，传 \"author.name\" 这种带点路径会被拒绝）。"+
					"**不会自动翻页**：一次只回一页，需要下一页请自己传 page。返回 {items,total,page,page_size}。"+
					"注意：列表项的 values 可能为空，要看字段值请对具体条目用 get_entry。"+
					"字段类型为 password 的字段值一律显示为 \"***\"（脱敏）。"),
			mcpgo.WithString("schema", mcpgo.Description("内容模型的 UUID 或 slug")),
			mcpgo.WithString("status", mcpgo.Description("条目状态"),
				mcpgo.Enum("draft", "published", "archived")),
			mcpgo.WithString("locale", mcpgo.Description("语言标记，如 zh-CN / en-US")),
			mcpgo.WithString("keyword", mcpgo.Description("按标题/正文关键字过滤")),
			mcpgo.WithArray("populate",
				mcpgo.Description("要展开的 media/relation 字段名（最多 5 个，1 跳）"),
				mcpgo.WithStringItems()),
			mcpgo.WithString("sort_field", mcpgo.Description("排序字段"),
				mcpgo.Enum("updated_time", "created_time", "published_time", "sort_weight"),
				mcpgo.DefaultString("updated_time")),
			mcpgo.WithString("sort_order", mcpgo.Description("排序方向"),
				mcpgo.Enum("asc", "desc"), mcpgo.DefaultString("desc")),
			mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"),
				mcpgo.DefaultNumber(1), mcpgo.Min(1)),
			mcpgo.WithNumber("page_size", mcpgo.Description("每页条数（1–100）"),
				mcpgo.DefaultNumber(20), mcpgo.Min(1), mcpgo.Max(100)),
		),
		Run: s.toolListEntries,
	})

	s.reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("get_entry",
			mcpgo.WithDescription(
				"取单条条目（含 values 字段值、status、version、seo_*、时间戳）。populate 传 media/relation 字段名数组"+
					"（最多 5 个字段名、1 跳），响应里会多出 `_resolved.<字段名>[]`，元素是资源/条目摘要"+
					"（含 url / thumbnail_url / width / height / alt / title）——「看图对不对」就走这条路。"+
					"⚠️ **`_resolved` 里的某个键可能根本不出现**：资源已被删除或不在本站点时该字段不出现"+
					"（不是 null、不是空数组）；不传 populate 时 `_resolved` 整个键不出现。"+
					"字段类型为 password 的字段值一律显示为 \"***\"（脱敏后再返回给你）。"),
			mcpgo.WithString("entry_id", mcpgo.Description("条目 UUID"), mcpgo.Required()),
			mcpgo.WithArray("populate",
				mcpgo.Description("要展开的 media/relation 字段名（最多 5 个，1 跳）"),
				mcpgo.WithStringItems()),
		),
		Run: s.toolGetEntry,
	})

	s.reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("get_entry_versions",
			mcpgo.WithDescription(
				"取条目的历史版本行（每条含 version / created_time / change_summary / created_by；"+
					"`values_snapshot` 字段存在但**当前恒为空** —— admin 侧还没有代码写版本快照行）。"+
					"⚠️ 该列表**当前恒为空数组**：要看「改了什么」请用 `get_entry` 的 `version_history`"+
					"（发布流水，只在进入已发布态时追加）与 `updated_time`；**本工具不能回滚**到历史版本。"+
					"version 在「内容更新（改了字段值 / seo / 排序权重 / locale）」以及「进入已发布态」时递增："+
					"发布流水写在 `version_history` 里，纯内容编辑只涨 version 不写 `version_history`。"),
			mcpgo.WithString("entry_id", mcpgo.Description("条目 UUID"), mcpgo.Required()),
		),
		Run: s.toolGetEntryVersions,
	})

	s.reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("list_assets",
			mcpgo.WithDescription(
				"列出媒体库资源。type 取 image|video|audio|document|file；folder_id 限定文件夹（先用 list_asset_folders 拿 id）；"+
					"keyword 按名称搜；ids 按资源 ID 批量回查（**最多 100 个**；给了 ids 时其它过滤条件会被服务端忽略）。"+
					"**不会自动翻页**：需要下一页请自己传 page。返回 {items,total,page,page_size}。"+
					"拿到的 id 就是 media 字段要填的 asset id。"),
			mcpgo.WithString("type", mcpgo.Description("资源类型"),
				mcpgo.Enum("image", "video", "audio", "document", "file")),
			mcpgo.WithString("folder_id", mcpgo.Description("文件夹 UUID")),
			mcpgo.WithString("keyword", mcpgo.Description("按名称/原始文件名关键字过滤")),
			mcpgo.WithArray("ids", mcpgo.Description("资源 UUID 数组，批量回查（最多 100 个）"),
				mcpgo.WithStringItems(), mcpgo.MaxItems(MaxAssetIDs)),
			mcpgo.WithNumber("page", mcpgo.Description("页码，从 1 开始"),
				mcpgo.DefaultNumber(1), mcpgo.Min(1)),
			mcpgo.WithNumber("page_size", mcpgo.Description("每页条数（1–100）"),
				mcpgo.DefaultNumber(20), mcpgo.Min(1), mcpgo.Max(100)),
		),
		Run: s.toolListAssets,
	})

	s.reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("get_asset",
			mcpgo.WithDescription(
				"按资源 ID 取单个资源的详情：url / thumbnail_url / width / height / mime_type / size / type / alt / title / "+
					"tags / visibility / used_count（被多少处内容引用）。"),
			mcpgo.WithString("asset_id", mcpgo.Description("资源 UUID"), mcpgo.Required()),
		),
		Run: s.toolGetAsset,
	})
}

// resolveSchema 把 schema 参数（UUID 或 slug）解析成 UUID 字符串（走 SchemaCache）。
func (s *Server) resolveSchema(ctx context.Context, ref string) (string, error) {
	id, err := s.cache.Resolve(ctx, ref)
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// checkPaging 本地校验分页参数（pkg/api 会静默 clamp，这里报错更利于 LLM 自我修正）。
func checkPaging(page, size int) error {
	if page < 1 {
		return fmt.Errorf("argument \"page\" must be >= 1 (got %d)", page)
	}
	if size < 1 || size > 100 {
		return fmt.Errorf("argument \"page_size\" must be between 1 and 100 (got %d)", size)
	}
	return nil
}

// toolListSchemas #1 list_schemas。
func (s *Server) toolListSchemas(ctx context.Context, args Args) (any, error) {
	page, err := args.Int("page", 1)
	if err != nil {
		return nil, err
	}
	size, err := args.Int("page_size", 20)
	if err != nil {
		return nil, err
	}
	if err := checkPaging(page, size); err != nil {
		return nil, err
	}
	res, err := s.api.Schemas.List(ctx, page, size)
	if err != nil {
		return nil, err
	}
	// 顺手回填 slug↔uuid 缓存（只合并，不替换 —— 一页结果不等于全量）
	s.cache.Prime(res.Items)
	return res, nil
}

// toolGetSchema #2 get_schema。
func (s *Server) toolGetSchema(ctx context.Context, args Args) (any, error) {
	ref, err := args.String("schema", "")
	if err != nil {
		return nil, err
	}
	id, err := s.resolveSchema(ctx, ref)
	if err != nil {
		return nil, err
	}
	includeFields, err := args.Bool("include_fields", true)
	if err != nil {
		return nil, err
	}
	schema, err := s.api.Schemas.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !includeFields {
		schema.Fields = nil
	}
	return schema, nil
}

// toolListEntries #3 list_entries。
func (s *Server) toolListEntries(ctx context.Context, args Args) (any, error) {
	ref, err := args.String("schema", "")
	if err != nil {
		return nil, err
	}
	status, err := args.String("status", "")
	if err != nil {
		return nil, err
	}
	if status != "" && status != "draft" && status != "published" && status != "archived" {
		return nil, fmt.Errorf("argument \"status\" must be one of draft|published|archived (got %q)", status)
	}
	locale, err := args.String("locale", "")
	if err != nil {
		return nil, err
	}
	keyword, err := args.String("keyword", "")
	if err != nil {
		return nil, err
	}
	populate, err := parsePopulate(args, "populate")
	if err != nil {
		return nil, err
	}
	sortField, err := args.String("sort_field", "updated_time")
	if err != nil {
		return nil, err
	}
	if !validSortField(sortField) {
		return nil, fmt.Errorf(
			"argument \"sort_field\" must be one of updated_time|created_time|published_time|sort_weight (got %q)", sortField)
	}
	sortOrder, err := args.String("sort_order", "desc")
	if err != nil {
		return nil, err
	}
	if sortOrder != "asc" && sortOrder != "desc" {
		return nil, fmt.Errorf("argument \"sort_order\" must be asc or desc (got %q)", sortOrder)
	}
	page, err := args.Int("page", 1)
	if err != nil {
		return nil, err
	}
	size, err := args.Int("page_size", 20)
	if err != nil {
		return nil, err
	}
	if err := checkPaging(page, size); err != nil {
		return nil, err
	}

	query := api.ListEntriesQuery{
		Status:    status,
		Locale:    locale,
		Keyword:   keyword,
		Populate:  populate,
		SortField: sortField,
		SortOrder: sortOrder,
		Page:      page,
		PageSize:  size,
	}
	if ref != "" {
		id, err := s.resolveSchema(ctx, ref)
		if err != nil {
			return nil, err
		}
		query.SchemaID = id
	}
	resultPage, err := s.api.Entries.List(ctx, query)
	if err != nil {
		return nil, err
	}
	if resultPage != nil {
		// v1.9.1 ③：password 字段（schema.field_type == "password"）不进 LLM 上下文
		s.redactEntries(ctx, resultPage.Items)
	}
	return resultPage, nil
}

// validSortField 服务端只认这 4 个排序字段（admin repository/entry.go 的 validFields），
// 传错会被**静默忽略**——所以这里本地拦下来。
func validSortField(field string) bool {
	switch field {
	case "updated_time", "created_time", "published_time", "sort_weight":
		return true
	default:
		return false
	}
}

// toolGetEntry #4 get_entry。
func (s *Server) toolGetEntry(ctx context.Context, args Args) (any, error) {
	entryID, err := requireUUID(args, "entry_id")
	if err != nil {
		return nil, err
	}
	populate, err := parsePopulate(args, "populate")
	if err != nil {
		return nil, err
	}
	entry, err := s.api.Entries.Get(ctx, entryID, populate)
	if err != nil {
		return nil, err
	}
	// v1.9.1 ③：password 字段（schema.field_type == "password"）不进 LLM 上下文
	s.redactEntry(ctx, entry)
	return entry, nil
}

// toolGetEntryVersions #5 get_entry_versions（P1）。
//
// ⚠️ values_snapshot **未脱敏**，原因：admin 侧目前没有任何代码写 contful_entry_versions
// 行（repository 只有读，没有 CreateVersion 调用），所以该字段恒为空 → 当前无泄漏面。
// TODO(v1.9.x)：一旦 admin 接上 CreateVersion（开始落 values_snapshot），必须在这里接
// passwordRedactor —— 但版本行只有 entry_id、没有 schema_id，届时要么服务端补 schema_id，
// 要么先 GET 一次条目拿 schema（多一次请求）。详见 doc/cli-mcp.zh-CN.md §6。
func (s *Server) toolGetEntryVersions(ctx context.Context, args Args) (any, error) {
	entryID, err := requireUUID(args, "entry_id")
	if err != nil {
		return nil, err
	}
	versions, err := s.api.Entries.Versions(ctx, entryID)
	if err != nil {
		return nil, err
	}
	if versions == nil {
		versions = []api.EntryVersion{}
	}
	return versions, nil
}

// toolListAssets #6 list_assets。
func (s *Server) toolListAssets(ctx context.Context, args Args) (any, error) {
	assetType, err := args.String("type", "")
	if err != nil {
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
	keyword, err := args.String("keyword", "")
	if err != nil {
		return nil, err
	}
	ids, err := args.StringSlice("ids")
	if err != nil {
		return nil, err
	}
	if len(ids) > MaxAssetIDs {
		return nil, fmt.Errorf("argument \"ids\" accepts at most %d asset IDs per request (got %d)", MaxAssetIDs, len(ids))
	}
	page, err := args.Int("page", 1)
	if err != nil {
		return nil, err
	}
	size, err := args.Int("page_size", 20)
	if err != nil {
		return nil, err
	}
	if err := checkPaging(page, size); err != nil {
		return nil, err
	}

	query := api.ListAssetsQuery{
		Type:     assetType,
		FolderID: folderID,
		Keyword:  keyword,
		IDs:      ids,
		Page:     page,
		PageSize: size,
	}
	return s.api.Assets.List(ctx, query)
}

// toolGetAsset #7 get_asset（P1）。
func (s *Server) toolGetAsset(ctx context.Context, args Args) (any, error) {
	assetID, err := requireUUID(args, "asset_id")
	if err != nil {
		return nil, err
	}
	return s.api.Assets.Get(ctx, assetID)
}
