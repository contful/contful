// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

// TestIsMCPShim 按 argv[0] 判定 `contful` / `contful-mcp` 两种身份（arch U10）。
//
// 判据只看可执行文件的 basename（含 "mcp" 即视为薄壳），与路径 / 大小写 / .exe 无关。
func TestIsMCPShim(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "contful 自身不是薄壳", args: []string{"contful"}, want: false},
		{name: "contful-mcp 是薄壳", args: []string{"contful-mcp"}, want: true},
		{name: "绝对路径只看 basename（contful）", args: []string{"/usr/local/bin/contful"}, want: false},
		{name: "绝对路径只看 basename（contful-mcp）", args: []string{"/usr/local/bin/contful-mcp"}, want: true},
		{name: "相对路径也不算", args: []string{"./bin/contful-mcp"}, want: true},
		{name: "大小写不敏感", args: []string{"/opt/CONTFUL-MCP"}, want: true},
		{name: "Windows 后缀被裁掉", args: []string{"contful-mcp.exe"}, want: true},
		{name: "带子命令参数不影响判定", args: []string{"contful-mcp", "mcp", "serve"}, want: true},
		{name: "空 argv 不算薄壳", args: nil, want: false},
		{name: "目录名含 mcp 不影响（只看 basename）", args: []string{"/home/mcp/contful"}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMCPShim(tc.args); got != tc.want {
				t.Fatalf("isMCPShim(%q) = %v，期望 %v", tc.args, got, tc.want)
			}
		})
	}
}
