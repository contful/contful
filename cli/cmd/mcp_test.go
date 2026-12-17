// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMCPCommandContract `contful mcp serve` 的命令行契约（替换 E4 的骨架占位测试）。
//
// 覆盖（按 cmd/mcp.go 的分支）：
//
//	① mcp --help 列出 serve，退出 0；
//	② 完全没有凭据 → 退出码 2（用法/配置错误）；
//	③ 只有 JWT 会话（没有 ctf_ token）→ 退出码 2 且说明 JWT 不支持 MCP；
//	④ --stdio=false → 退出码 2；
//	⑤ 服务端 401（token 无效）→ 退出码 1 + stderr 有 HTTP 401 与自检上下文；
//	⑥ 正常启动 + 空 stdin（宿主立刻关流）→ 退出码 0，启动信息打在 stderr（不污染 stdout 协议流）。
//
// 工具集裁剪、publish 双闸、update_entry 合并这些语义在 cli/internal/mcp 的测试里覆盖。
func TestMCPCommandContract(t *testing.T) {
	f := newFakeAdmin(t)
	testSrv := newTestServer(t, f)
	cfg := filepath.Join(t.TempDir(), "config.yaml")

	// ① --help
	code, out, errOut := runCLI(t, testSrv, cfg, "mcp", "--help")
	if code != 0 {
		t.Fatalf("mcp --help 应退出码 0，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(out, "serve") {
		t.Fatalf("mcp --help 应列出 serve 子命令：%s", out)
	}

	// ② 无凭据：--base-url 给了，但没有任何 token / JWT
	code, _, errOut = runCLI(t, nil, cfg, "mcp", "serve", "--base-url", testSrv.URL)
	if code != 2 {
		t.Fatalf("无凭据应退出码 2，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(errOut, "no credentials") {
		t.Fatalf("无凭据的提示不符：%s", errOut)
	}

	// ③ 只有 JWT 会话（没有 ctf_ token）→ 2 + 明确说明 JWT 不支持 MCP
	jwtCfg := filepath.Join(t.TempDir(), "jwt.yaml")
	payload := "base_url: " + testSrv.URL + "\naccess_token: jwt-session-token\n"
	if err := os.WriteFile(jwtCfg, []byte(payload), 0o600); err != nil {
		t.Fatalf("write jwt config: %v", err)
	}
	code, _, errOut = runCLI(t, nil, jwtCfg, "mcp", "serve")
	if code != 2 {
		t.Fatalf("只有 JWT 时应退出码 2，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(errOut, "JWT 会话不支持 MCP") {
		t.Fatalf("JWT 场景的提示应说明不支持 MCP：%s", errOut)
	}

	// ④ --stdio=false：v1.9 只有 stdio
	code, _, errOut = runCLI(t, testSrv, cfg, "mcp", "serve", "--stdio=false")
	if code != 2 {
		t.Fatalf("--stdio=false 应退出码 2，实际 %d（stderr=%s）", code, errOut)
	}

	// ⑤ 启动自检失败（服务端 401）：退出码 1，stderr 有可操作提示
	f.mu.Lock()
	f.failStatus, f.failMsg = 401, "invalid token"
	f.mu.Unlock()
	code, _, errOut = runCLI(t, testSrv, cfg, "mcp", "serve")
	if code != 1 {
		t.Fatalf("启动自检 401 应退出码 1，实际 %d（stderr=%s）", code, errOut)
	}
	if !strings.Contains(errOut, "HTTP 401 invalid token") {
		t.Fatalf("401 的提示应含 HTTP 401 与 msg：%s", errOut)
	}
	if !strings.Contains(errOut, "startup self-check") {
		t.Fatalf("错误应带自检上下文（便于定位是 /tokens/self 挂了）：%s", errOut)
	}

	// ⑥ 正常启动 + 空 stdin（宿主立刻关流）→ 退出码 0
	f.mu.Lock()
	f.failStatus, f.failMsg = 0, ""
	f.mu.Unlock()
	code, out, errOut = runCLI(t, testSrv, cfg, "mcp", "serve")
	if code != 0 {
		t.Fatalf("正常启动应退出码 0，实际 %d（stderr=%s）", code, errOut)
	}
	if strings.Contains(out, "contful mcp serve") {
		t.Fatalf("stdout 是 MCP 协议通道，启动信息不该出现在 stdout：%q", out)
	}
	if !strings.Contains(errOut, "contful mcp serve: site=") ||
		!strings.Contains(errOut, "tools=12") {
		t.Fatalf("启动信息应打在 stderr 并报出可见工具数：%s", errOut)
	}
}

// publish 开关只认 CONTFUL_MCP_ENABLE_PUBLISH=1（宽松值一律当关闭）。
func TestPublishEnabledEnvParsing(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"1", true},
		{" 1 ", true},
		{"0", false},
		{"", false},
		{"true", false},
		{"yes", false},
		{"on", false},
	}
	for _, tc := range cases {
		t.Setenv("CONTFUL_MCP_ENABLE_PUBLISH", tc.value)
		if got := publishEnabled(); got != tc.want {
			t.Fatalf("CONTFUL_MCP_ENABLE_PUBLISH=%q → %v, want %v", tc.value, got, tc.want)
		}
	}
}

// password 脱敏开关（v1.9.1 ③）：**默认开启**，只有 "0" 关闭（与 publish 闸相反的取向）。
func TestRedactPasswordEnabledEnvParsing(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"1", true},
		{" 1 ", true},
		{"0", false},
		{" 0 ", false},
		{"", true},     // 未设置 → 默认开（fail-safe）
		{"true", true}, // 宽松值按默认（开）处理，只有显式 "0" 才关
		{"off", true},
	}
	for _, tc := range cases {
		t.Setenv("CONTFUL_MCP_REDACT_PASSWORD", tc.value)
		if got := redactPasswordEnabled(); got != tc.want {
			t.Fatalf("CONTFUL_MCP_REDACT_PASSWORD=%q → %v, want %v", tc.value, got, tc.want)
		}
	}
}
