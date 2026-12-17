// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// 本文件覆盖「启动自检失败路径」与 stdio JSON-RPC 的端到端行为（AC20 / AC21）。
//
// 走的是真实协议帧：把 JSON-RPC 文本喂进 Serve 的 stdin，再从 stdout 里读回结果 ——
// 这样「tools/list 到底返回哪几个」「tools/call 的错误长什么样」是端到端可证的，不是靠内部状态猜。

// ---------------------------------------------------------------------------
// 启动自检失败路径（arch §9.4：401/403/400 → 进程退出并在 stderr 打印清晰提示）
// ---------------------------------------------------------------------------

func TestStartupSelfCheckFailures(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		msg        string
		wantSubstr string
	}{
		{
			name:       "401 token invalid",
			status:     401,
			msg:        "invalid token",
			wantSubstr: "token invalid/expired/revoked (HTTP 401 invalid token)",
		},
		{
			name:       "403 missing scope",
			status:     403,
			msg:        "token lacks required scope: read (required by schema:read)",
			wantSubstr: "token lacks scope: read (HTTP 403",
		},
		{
			name:       "400 not an API token",
			status:     400,
			msg:        "this endpoint only applies to API token requests",
			wantSubstr: `CONTFUL_TOKEN must be a token starting with "ctf_"`,
		},
		{
			name:       "500 server error",
			status:     500,
			msg:        "boom",
			wantSubstr: "server error (HTTP 500 boom)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAdmin(t)
			f.mu.Lock()
			f.selfStatus = tc.status
			f.selfMsg = tc.msg
			f.mu.Unlock()
			s := newTestServer(t, f, Options{})

			_, err := s.Startup(context.Background())
			if err == nil {
				t.Fatal("want startup error, got nil")
			}
			if !strings.Contains(err.Error(), "startup self-check failed") {
				t.Fatalf("error should be prefixed with the self-check context: %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error = %q, want it to contain %q", err.Error(), tc.wantSubstr)
			}

			// 自检失败时不许进入 stdio 循环
			if err := s.Serve(context.Background(), strings.NewReader(""), &strings.Builder{}); err == nil {
				t.Fatal("Serve must not start when the self-check fails")
			}
		})
	}
}

// CONT FUL_SITE_ID 与 token 绑定站点不一致 → 启动直接失败（MCP 固定用 token 的站点）。
func TestStartupRejectsConflictingSiteID(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{SiteID: "99999999-9999-4999-8999-999999999999"})

	_, err := s.Startup(context.Background())
	if err == nil {
		t.Fatal("want site mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "does not match the site this token is bound to") {
		t.Fatalf("error = %q", err.Error())
	}

	// 相同站点（大小写不敏感）是允许的
	f2 := newFakeAdmin(t)
	s2 := newTestServer(t, f2, Options{SiteID: strings.ToUpper(f2.siteID)})
	if _, err := s2.Startup(context.Background()); err != nil {
		t.Fatalf("matching site should be accepted: %v", err)
	}
}

// 启动后 site_id 被固定在 client 上：后续请求自动带 X-Site-ID（LLM 不参与）。
func TestStartupFixesSiteOnClient(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})
	if _, err := s.Startup(context.Background()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	if got := s.api.SiteID(); got != f.siteID {
		t.Fatalf("client siteID = %q, want %q", got, f.siteID)
	}
	if got := s.api.TokenSiteID(); got != f.siteID {
		t.Fatalf("client tokenSiteID = %q, want %q", got, f.siteID)
	}
}

// ---------------------------------------------------------------------------
// stdio 端到端
// ---------------------------------------------------------------------------

// runStdio 把一组请求帧喂给 Serve 的 stdin，收到 want 里列出的所有响应后关 stdin。
//
// 为什么用 Pipe 而不是 strings.Reader：stdio server 在 stdin EOF 时会**取消**请求上下文
// （mcp-go 的既定行为），一口气把帧全塞进去再立刻 EOF，在飞的 tools/call 会拿到
// context canceled。真实宿主（Claude Code / Cursor）的 stdin 是常开的，所以这里也用常开的 Pipe。
func runStdio(t *testing.T, s *Server, frames []map[string]any, want ...float64) map[float64]stdioResponse {
	t.Helper()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, inR, outW) }()

	// 写帧（单独的 goroutine：io.Pipe 是同步的，边写边读才不会互锁）
	go func() {
		writer := bufio.NewWriter(inW)
		for _, frame := range frames {
			payload, err := json.Marshal(frame)
			if err != nil {
				_ = inW.CloseWithError(err)
				return
			}
			if _, err := writer.Write(payload); err != nil {
				return
			}
			if err := writer.WriteByte('\n'); err != nil {
				return
			}
		}
		if err := writer.Flush(); err != nil {
			return
		}
		// 刻意不关 inW：保持会话开着，等所有响应收完再关
	}()

	pending := make(map[float64]bool, len(want))
	for _, id := range want {
		pending[id] = true
	}
	responses := map[float64]stdioResponse{}
	scanner := bufio.NewScanner(outR)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var resp stdioResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("stdout is not valid JSON-RPC: %q (%v)", line, err)
		}
		if resp.ID == nil {
			continue // 通知（没有 id）
		}
		responses[*resp.ID] = resp
		delete(pending, *resp.ID)
		if len(pending) == 0 {
			break
		}
	}

	// 收完就关 stdin（Serve 会正常退出），并把 stdout 剩下的部分排空避免写者阻塞
	_ = inW.Close()
	go func() { _, _ = io.Copy(io.Discard, outR) }()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after stdin was closed")
	}
	_ = outR.Close()

	if len(pending) != 0 {
		missing := make([]float64, 0, len(pending))
		for id := range pending {
			missing = append(missing, id)
		}
		t.Fatalf("no response for ids %v", missing)
	}
	return responses
}

// stdioResponse 一条 JSON-RPC 响应（只取断言用得到的字段）。
type stdioResponse struct {
	ID     *float64 `json:"id"`
	Result *struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// toolNames 从 tools/list 响应里取工具名（保持返回顺序）。
func toolNames(resp stdioResponse) []string {
	if resp.Result == nil {
		return nil
	}
	names := make([]string, 0, len(resp.Result.Tools))
	for _, tool := range resp.Result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// toolResultText tools/call 的文本内容。
func toolResultText(resp stdioResponse) string {
	if resp.Result == nil || len(resp.Result.Content) == 0 {
		return ""
	}
	return resp.Result.Content[0].Text
}

// handshake 初始化帧（initialize + initialized 通知）。
func handshake() []map[string]any {
	return []map[string]any{
		{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": map[string]any{
				"protocolVersion": mcpgo.LATEST_PROTOCOL_VERSION,
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "contful-test", "version": "1.0"},
			},
		},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
	}
}

// AC20：默认（无 publish 开关）tools/list 不含 publish 三件套；硬调时拿到的是**说明性错误**。
func TestStdioToolsListAndPublishGateOff(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes("read", "write_draft", "publish") // token 有 publish scope，但开关是关的
	seedEntry(t, f, publishedEntryID, "draft", map[string]any{"title": "T"})

	s := newTestServer(t, f, Options{EnablePublish: false})
	frames := append(handshake(),
		map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{
			"name": "publish_entry", "arguments": map[string]any{"entry_id": publishedEntryID},
		}},
		map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{
			"name": "list_schemas", "arguments": map[string]any{},
		}},
	)
	responses := runStdio(t, s, frames, 2, 3, 4)

	listed := toolNames(responses[2])
	for _, name := range publishGroup {
		for _, got := range listed {
			if got == name {
				t.Fatalf("publish 工具 %q 在开关关闭时不该出现在 tools/list：%v", name, listed)
			}
		}
	}
	if len(listed) != 12 {
		t.Fatalf("tools/list 返回 %d 个，want 12：%v", len(listed), listed)
	}

	// publish_entry 硬调 → 说明性错误（不是 tool not found），且不该发出任何请求
	publishResp := responses[3]
	if publishResp.Result == nil || !publishResp.Result.IsError {
		t.Fatalf("publish_entry 应返回 isError 结果：%+v", publishResp)
	}
	if text := toolResultText(publishResp); !strings.Contains(text, "publish tools are not enabled in this MCP server") ||
		!strings.Contains(text, EnvEnablePublish+"=1") {
		t.Fatalf("publish 闸关闭的错误文案不符：%q", text)
	}
	if n := f.countMethod("POST", "/content/entries/"+publishedEntryID+"/publish"); n != 0 {
		t.Fatalf("闸关闭时不该发请求，实际 %d 次", n)
	}
	if entry := f.entry(publishedEntryID); entry.Status != "draft" {
		t.Fatalf("条目被发布了：%q", entry.Status)
	}

	// 同一次会话里，可见工具照常可用（顺带证明 stdio 链路通）
	if text := toolResultText(responses[4]); !strings.Contains(text, `"slug": "article"`) {
		t.Fatalf("list_schemas 的结果异常：%q", text)
	}
}

// 开关打开 + token 有 publish scope → publish 三件套出现在 tools/list 里，且真能发布（AC12 的 MCP 面）。
func TestStdioPublishGateOn(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes("read", "write_draft", "publish")
	seedEntry(t, f, publishedEntryID, "draft", map[string]any{"title": "T"})

	s := newTestServer(t, f, Options{EnablePublish: true})
	frames := append(handshake(),
		map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{
			"name": "publish_entry", "arguments": map[string]any{"entry_id": publishedEntryID},
		}},
	)
	responses := runStdio(t, s, frames, 2, 3)

	listed := toolNames(responses[2])
	if len(listed) != 15 {
		t.Fatalf("双闸都打开时 tools/list 应有 15 个工具，实际 %d：%v", len(listed), listed)
	}
	text := toolResultText(responses[3])
	if !strings.Contains(text, `"status": "published"`) {
		t.Fatalf("publish_entry 结果异常：%q", text)
	}
	if entry := f.entry(publishedEntryID); entry.Status != "published" {
		t.Fatalf("条目状态 = %q，want published", entry.Status)
	}
}

// AC21：只读 token 的 tools/list 只有 read 组；硬调写工具 → 服务端 403 文案原样透出（可操作）。
func TestStdioReadOnlyTokenHiddenWriteTools(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes("read")

	s := newTestServer(t, f, Options{EnablePublish: true})
	frames := append(handshake(),
		map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{
			"name": "create_entry",
			"arguments": map[string]any{
				"schema": "article",
				"values": map[string]any{"title": "T"},
			},
		}},
	)
	responses := runStdio(t, s, frames, 2, 3)

	listed := toolNames(responses[2])
	if len(listed) != len(readGroup) {
		t.Fatalf("只读 token 的 tools/list 应有 %d 个，实际 %d：%v", len(readGroup), len(listed), listed)
	}
	for _, name := range append(append([]string{}, writeGroup...), publishGroup...) {
		for _, got := range listed {
			if got == name {
				t.Fatalf("只读 token 不该看到 %q", name)
			}
		}
	}

	writeResp := responses[3]
	if writeResp.Result == nil || !writeResp.Result.IsError {
		t.Fatalf("硬调 create_entry 应返回 isError 结果：%+v", writeResp)
	}
	text := toolResultText(writeResp)
	want := "Permission denied: this token lacks the 'write_draft' scope. Ask the user to re-issue the token with write_draft scope, or draft-only."
	if !strings.Contains(text, want) {
		t.Fatalf("403 文案未按 §6.6 透出：%q", text)
	}
}

// 读工具走完整协议链路（含 tools/call 的参数是 JSON 原始形态：page 是 float64）。
func TestStdioReadToolCallRoundTrip(t *testing.T) {
	f := newFakeAdmin(t)
	seedEntry(t, f, publishedEntryID, "published", map[string]any{"title": "hello"})

	s := newTestServer(t, f, Options{})
	frames := append(handshake(),
		map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
			"name": "get_entry",
			"arguments": map[string]any{
				"entry_id": publishedEntryID,
				"populate": []any{"cover"},
			},
		}},
		map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{
			"name":      "list_entries",
			"arguments": map[string]any{"schema": "article", "page": 1, "page_size": 5},
		}},
	)
	responses := runStdio(t, s, frames, 2, 3)

	text := toolResultText(responses[2])
	if !strings.Contains(text, `"https://cdn.example.com/cover.png"`) {
		t.Fatalf("get_entry 未返回 _resolved.cover：%q", text)
	}
	listText := toolResultText(responses[3])
	if !strings.Contains(listText, `"total": 1`) {
		t.Fatalf("list_entries 结果异常：%q", listText)
	}
}
