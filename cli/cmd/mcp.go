// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/output"
)

// ErrNotImplementedMCP MCP server 属于 E5（v1.9 的 T12/T13），本 Epic 只落命令骨架。
var ErrNotImplementedMCP = errors.New("mcp serve: not implemented (E5)")

// newMCPCmd contful mcp serve —— MCP Server 入口（PRD §8.2 / arch U10）。
//
// E4 只落**命令骨架**：`contful mcp --help` 可用，`serve` 明确报 "not implemented (E5)"
// 并以非 0 退出码结束（E5 的 T12 会把 internal/mcp 的服务端接进来）。
func newMCPCmd(a *appCtx) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "MCP Server（Model Context Protocol，给 Claude Code / Cursor 用）",
		Args:  exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return c.Help()
		},
	}
	cmd.AddCommand(newMCPServeCmd(a))
	return cmd
}

// newMCPServeCmd contful mcp serve [--stdio]
func newMCPServeCmd(a *appCtx) *cobra.Command {
	var stdio bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "启动 MCP stdio server（v1.9 仅 stdio 本地模式）",
		Long: "启动后工具集 = 静态注册表 ∩ 服务端 /tokens/self 返回的 scopes ∩ CONTFUL_MCP_ENABLE_PUBLISH。\n" +
			"v1.9 仅支持 stdio transport（本地进程），凭据读 CONTFUL_BASE_URL / CONTFUL_TOKEN / CONTFUL_SITE_ID。\n" +
			"注意：本命令在 E4（v1.9.0 的 CLI Epic）里只是骨架，实际实现在 E5。",
		Args: exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			if !stdio {
				return output.UsageErrorf("v1.9 只支持 stdio transport（去掉 --stdio=false）")
			}
			// 先校验凭据，让配置问题在启动阶段就暴露（错误文案与退出码与其它命令一致）
			if _, err := a.credential(); err != nil {
				return err
			}
			return fmt.Errorf("%w", ErrNotImplementedMCP)
		},
	}
	cmd.Flags().BoolVar(&stdio, "stdio", true, "使用 stdio transport（v1.9 唯一支持的形态）")
	return cmd
}
