// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"strings"

	"github.com/spf13/cobra"

	mcpserver "github.com/contful/contful/cli/internal/mcp"
	"github.com/contful/contful/cli/internal/output"
)

// newMCPCmd contful mcp serve —— MCP Server 入口（PRD §8.2 / arch U10）。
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
//
// 启动顺序（arch §9.4）：
//
//	① 凭据解析（必须是有 ctf_ 前缀的 API Token；MCP 不支持 JWT 会话）；
//	② 启动自检 GET /admin/api/v1/tokens/self —— 401/403/400 直接报错退出（stderr）；
//	③ 求交裁剪工具集（token scopes ∩ CONTFUL_MCP_ENABLE_PUBLISH）→ tools/list 只返回可见工具；
//	④ 进 stdio 循环（stdout 是 MCP 协议通道，诊断信息只走 stderr）。
func newMCPServeCmd(a *appCtx) *cobra.Command {
	var stdio bool
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "启动 MCP stdio server（v1.9 仅 stdio 本地模式）",
		Long: "启动后工具集 = 静态注册表 ∩ 服务端 /tokens/self 返回的 scopes ∩ CONTFUL_MCP_ENABLE_PUBLISH。\n" +
			"v1.9 仅支持 stdio transport（本地进程），凭据读 CONTFUL_BASE_URL / CONTFUL_TOKEN / CONTFUL_SITE_ID。\n" +
			"publish 组（publish_entry / unpublish_entry / batch_publish）需要**双闸**：token 带 publish scope + " +
			"CONTFUL_MCP_ENABLE_PUBLISH=1（默认 0）。\n" +
			"注意：stdout 是 MCP 协议通道，任何日志都走 stderr。",
		Args: exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			if !stdio {
				return output.UsageErrorf("v1.9 只支持 stdio transport（去掉 --stdio=false）")
			}
			// 先校验凭据，让配置问题在启动阶段就暴露（错误文案与退出码与其它命令一致）
			cred, err := a.credential()
			if err != nil {
				return err
			}
			if strings.TrimSpace(cred.Token) == "" {
				return output.UsageErrorf(
					"`contful mcp serve` 需要 API Token：设置 CONTFUL_TOKEN（ctf_ 前缀）或先 `contful init`；JWT 会话不支持 MCP")
			}
			client, err := a.apiClient()
			if err != nil {
				return err
			}
			server := mcpserver.NewServer(client, mcpserver.Options{
				Token:                    cred.Token,
				SiteID:                   cred.SiteID,
				EnablePublish:            publishEnabled(),
				DisablePasswordRedaction: !redactPasswordEnabled(),
				Version:                  Version,
				In:                       a.in,
				Out:                      a.out,
				Err:                      a.errOut,
			})
			return server.Run(a.context(c))
		},
	}
	cmd.Flags().BoolVar(&stdio, "stdio", true, "使用 stdio transport（v1.9 唯一支持的形态）")
	return cmd
}

// publishEnabled CONTFUL_MCP_ENABLE_PUBLISH 是否打开（默认 0，只有 "1" 才开）。
//
// 只认 "1"：PRD §7.1 的配置示例就是 "0" / "1"；宽松值（"true" / "yes" / "on"）一律当关闭 ——
// publish 是对外可见动作，宁可让人按文档改一眼配置，也不要因为环境里恰好有个 "true" 就把闸打开。
func publishEnabled() bool {
	return strings.TrimSpace(os.Getenv(mcpserver.EnvEnablePublish)) == "1"
}

// redactPasswordEnabled CONTFUL_MCP_REDACT_PASSWORD 是否开启 password 字段脱敏（v1.9.1 ③）。
//
// 默认**开启**，只认 "1"（开启）/ "0"（关闭）；未设置或其它值一律按开启处理 ——
// 这是安全侧开关，fail-safe 的方向与 publish 闸相反（见 mcp.EnvRedactPassword 注释）。
func redactPasswordEnabled() bool {
	return strings.TrimSpace(os.Getenv(mcpserver.EnvRedactPassword)) != "0"
}
