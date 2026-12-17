// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"fmt"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

	"github.com/contful/contful/pkg/api"
)

// 组 C — Publish（scope `publish` + 开关 CONTFUL_MCP_ENABLE_PUBLISH=1，PRD §7.2 #13–#15）。
//
// **双闸，仅此两闸**（PRD §7.2 组 C 的说明 / arch D4）：
//
//	闸 1：token 的 scopes 里有 "publish"（服务端权威判定，缺了就是 403）
//	闸 2：环境变量 CONTFUL_MCP_ENABLE_PUBLISH=1（本地闸，服务端不知道）
//
// 不加任何 `confirm: true` 之类的「二次确认参数」—— 对 LLM 是假闸（它总会传 true），
// 只会污染 schema 并让人误以为有保护。要限流就让 token 不带 publish，要禁就关开关。
//
// 两个闸都是**启动期**判定的（工具集裁剪），但闸 2 违反时的表现是：
// 工具不出现在 tools/list 里，但**仍可被调用**，调用时返回一句说明性错误
// （AC20 明确要求「不能是 tool not found 式的哑失败」）。
//
// 副作用（PRD §7.3 第 10 条）：发布/取消发布都会发 webhook（content.published 等）
// 并让 openapi 的内容缓存失效 —— 这是期望行为，工具描述里写清了。

// registerPublishTools 装配组 C 的 3 个工具。
func (s *Server) registerPublishTools() {
	s.reg.Register(api.ScopePublish, ToolDef{
		Tool: mcpgo.NewTool("publish_entry",
			mcpgo.WithDescription(
				"发布条目（draft / archived → published），让 openapi 能读到它。"+
					"**副作用**：会发出 webhook 事件 content.published，并让 openapi 的内容缓存失效（这是期望行为）。"+
					"需要这张 token 带 publish scope，且 MCP 服务端启动时设了 CONTFUL_MCP_ENABLE_PUBLISH=1。"+
					"返回发布后的条目（status=published）。"),
			mcpgo.WithString("entry_id", mcpgo.Description("条目 UUID"), mcpgo.Required()),
			mcpgo.WithString("change_summary", mcpgo.Description("发布说明（写进版本历史）")),
		),
		Run: s.toolPublishEntry,
	})

	s.reg.Register(api.ScopePublish, ToolDef{
		Tool: mcpgo.NewTool("unpublish_entry",
			mcpgo.WithDescription(
				"取消发布条目（published → draft），openapi 随即读不到它。同样会触发 webhook 与缓存失效。"+
					"需要 publish scope 且 CONTFUL_MCP_ENABLE_PUBLISH=1。"),
			mcpgo.WithString("entry_id", mcpgo.Description("条目 UUID"), mcpgo.Required()),
		),
		Run: s.toolUnpublishEntry,
	})

	s.reg.Register(api.ScopePublish, ToolDef{
		Tool: mcpgo.NewTool("batch_publish",
			mcpgo.WithDescription(
				"批量发布多条条目（entry_ids 至少 1 个）。返回 {success_count, failed_count, failed_ids}："+
					"**部分成功是可能的**，请检查 failed_ids 并逐条排查。"+
					"需要 publish scope 且 CONTFUL_MCP_ENABLE_PUBLISH=1。"),
			mcpgo.WithArray("entry_ids",
				mcpgo.Description("要发布的条目 UUID 数组"),
				mcpgo.WithStringItems(), mcpgo.Required()),
		),
		Run: s.toolBatchPublish,
	})
}

// BatchPublishRequest 批量发布请求（admin model.BatchPublishRequest 的客户端副本，字段名 ids）。
type BatchPublishRequest struct {
	IDs []string `json:"ids"`
}

// BatchPublishResult 批量发布响应（admin model.BatchResponse）。
type BatchPublishResult struct {
	SuccessCount int      `json:"success_count"`
	FailedCount  int      `json:"failed_count"`
	FailedIDs    []string `json:"failed_ids,omitempty"`
}

// toolPublishEntry #13 publish_entry。
//
// 注意：publish 的响应**是**带 values 的（Publish 走的不是 Create/Update 的
// parseAndValidateValues 路径），所以这里不必再 GET 一次。
func (s *Server) toolPublishEntry(ctx context.Context, args Args) (any, error) {
	entryID, err := requireUUID(args, "entry_id")
	if err != nil {
		return nil, err
	}
	summary, err := args.String("change_summary", "")
	if err != nil {
		return nil, err
	}
	entry, err := s.api.Entries.Publish(ctx, entryID, summary)
	if err != nil {
		return nil, err
	}
	// v1.9.1 ③：返回的条目带 values → password 字段同样脱敏
	s.redactEntry(ctx, entry)
	return entry, nil
}

// toolUnpublishEntry #14 unpublish_entry（P1）。
func (s *Server) toolUnpublishEntry(ctx context.Context, args Args) (any, error) {
	entryID, err := requireUUID(args, "entry_id")
	if err != nil {
		return nil, err
	}
	entry, err := s.api.Entries.Unpublish(ctx, entryID)
	if err != nil {
		return nil, err
	}
	// v1.9.1 ③：返回的条目带 values → password 字段同样脱敏
	s.redactEntry(ctx, entry)
	return entry, nil
}

// toolBatchPublish #15 batch_publish（P1）。
//
// 走 rawapi：pkg/api 没有 batch-publish（E3 已冻结，E4/E5 不改它）。
func (s *Server) toolBatchPublish(ctx context.Context, args Args) (any, error) {
	ids, err := args.StringSlice("entry_ids")
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("argument \"entry_ids\" is required and must contain at least 1 entry UUID")
	}
	for _, id := range ids {
		if _, err := requireUUID(Args{raw: map[string]any{"entry_ids": id}}, "entry_ids"); err != nil {
			return nil, fmt.Errorf("argument \"entry_ids\" contains an invalid UUID %q: every element must be an entry UUID", id)
		}
	}
	if s.raw == nil {
		return nil, fmt.Errorf("batch publish is unavailable: no admin client was configured for this MCP server")
	}
	var out BatchPublishResult
	if err := s.raw.Post(ctx, "/content/entries/batch-publish", BatchPublishRequest{IDs: ids}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
