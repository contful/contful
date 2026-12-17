// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// contful —— Contful 社区版 CLI（v1.9，arch §12.2 / §15.1 E4）。
//
// 同一个二进制两种身份（arch U10）：
//
//	contful      → 完整命令树（init/config/status/schema/entry/asset/pull/push/mcp）
//	contful-mcp  → 薄壳，等价 `contful mcp serve`（MCP host 里直接配 contful-mcp 即可）
//
// 身份按 argv[0] 判定（构建脚本把同一个二进制复制/软链成两个名字）。
package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/contful/contful/cli/cmd"
)

func main() {
	if isMCPShim(os.Args) {
		os.Exit(cmd.ExecuteMCP())
	}
	os.Exit(cmd.Execute())
}

// isMCPShim 判定是否以 contful-mcp 的身份被调用。
//
// 只看可执行文件名（argv[0] 的 basename）：含 "mcp" 即视为 MCP 薄壳。
func isMCPShim(args []string) bool {
	if len(args) == 0 {
		return false
	}
	base := strings.ToLower(filepath.Base(args[0]))
	base = strings.TrimSuffix(base, ".exe")
	return strings.Contains(base, "mcp")
}
