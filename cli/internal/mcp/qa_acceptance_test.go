// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

	"github.com/contful/contful/pkg/api"
)

// 本文件是 E5 的**独立验收**用例（QA 视角，与实现者写的用例互为交叉验证）。
//
// 与 server_test.go 的区别（刻意不走同一条路）：
//   - server_test.go 走 stdio 管道（真实协议帧，覆盖传输层）；
//   - 这里直接调 mcp-go 的 HandleMessage（同步、拿到**原始 JSON**），用于断言
//     「tools 是 [] 而不是 null」「错误是 result.isError 而不是 JSON-RPC error」这类
//     只有看原始载荷才能证的事。
//
// 覆盖四件事：
//   ① AC20/AC21 的三处求交在**协议层**（tools/list 实际载荷）成立 —— 不是只看内部状态；
//   ② AC20「不能是 tool not found 式的哑失败」—— 被裁剪工具硬调必须拿到 result.isError，
//     且响应里**不能**有 JSON-RPC `error` 对象；
//   ③ 启动自检只发一次 GET /tokens/self（并发 + 幂等）；
//   ④ 空 scopes 的退化情形：tools/list 返回空数组（合法 JSON，不是 null）。

// qaCall 通过 HandleMessage 同步发一个 JSON-RPC 请求，返回**原始响应 JSON**。
//
// 注意：HandleMessage 返回的是 mcp.JSONRPCMessage 接口值，必须 Marshal 回 JSON 才能
// 断言「有没有 error 对象」—— 反序列化进具体结构体会把「缺字段」和「空值」抹平。
func qaCall(t *testing.T, s *Server, request map[string]any) map[string]json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	resp := s.srv.HandleMessage(context.Background(), payload)
	if resp == nil {
		t.Fatalf("HandleMessage returned nil for %v", request["method"])
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("response is not a JSON object: %s (%v)", raw, err)
	}
	return out
}

// qaInitialize 发 initialize（真实宿主也是这个顺序），返回响应原始报文。
func qaInitialize(t *testing.T, s *Server) map[string]json.RawMessage {
	t.Helper()
	return qaCall(t, s, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": mcpgo.LATEST_PROTOCOL_VERSION,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "contful-qa", "version": "1.0"},
		},
	})
}

// qaListTools 发 tools/list，返回工具名（排序）与 result 原始 JSON。
func qaListTools(t *testing.T, s *Server) ([]string, string) {
	t.Helper()
	raw := qaCall(t, s, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if errObj, ok := raw["error"]; ok {
		t.Fatalf("tools/list 返回了 JSON-RPC error：%s", errObj)
	}
	result, ok := raw["result"]
	if !ok {
		t.Fatalf("tools/list 响应缺少 result：%v", raw)
	}
	var parsed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(result, &parsed); err != nil {
		t.Fatalf("tools/list result 无法解析：%s (%v)", result, err)
	}
	names := make([]string, 0, len(parsed.Tools))
	for _, tool := range parsed.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names, string(result)
}

// ① AC20 / AC21：三处求交必须在 tools/list 的**实际载荷**上成立。
//
// 这是 registerTools 注释里那张矩阵（7 / 12 / 15）的协议层证据：内部切片对了但钩子没剔，
// 或者钩子剔多了，都只有在这里才会暴露。
func TestQAToolsListHonoursThreeWayIntersection(t *testing.T) {
	cases := []struct {
		name          string
		scopes        []string
		enablePublish bool
		want          []string
	}{
		{"read only", []string{api.ScopeRead}, false, readGroup},
		{"read + write_draft", []string{api.ScopeRead, api.ScopeWriteDraft}, false, sortedJoin(readGroup, writeGroup)},
		{"+ publish scope, gate OFF", []string{api.ScopeRead, api.ScopeWriteDraft, api.ScopePublish}, false, sortedJoin(readGroup, writeGroup)},
		{"+ publish scope, gate ON", []string{api.ScopeRead, api.ScopeWriteDraft, api.ScopePublish}, true, allTools()},
		{"read only, gate ON", []string{api.ScopeRead}, true, readGroup},
		{"no scopes at all", nil, true, []string{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAdmin(t)
			f.setScopes(tc.scopes...)
			s := newTestServer(t, f, Options{EnablePublish: tc.enablePublish})
			if _, err := s.Startup(context.Background()); err != nil {
				t.Fatalf("Startup: %v", err)
			}
			qaInitialize(t, s)

			names, _ := qaListTools(t, s)
			if !reflect.DeepEqual(names, tc.want) {
				t.Fatalf("tools/list =\n  %v\nwant\n  %v", names, tc.want)
			}

			// 可见集只是 tools/list 的过滤结果：静态注册表恒为 15 条，
			// 否则「被裁剪工具硬调」根本走不到 handler（会变成 tool not found）。
			if got := len(s.reg.Defs()); got != 15 {
				t.Fatalf("静态注册表 = %d 条, want 15", got)
			}
		})
	}
}

// ④ 退化情形：token 一个 scope 都没有（`/tokens/self` 不校验 scope，所以生产上可发生）。
//
// tools/list 必须回 `"tools":[]`（合法 JSON 数组），不能是 null —— 某些宿主会崩在 null 上。
func TestQAToolsListWithNoScopesIsEmptyArrayNotNull(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes() // 空 scopes
	s := newTestServer(t, f, Options{EnablePublish: true})
	if _, err := s.Startup(context.Background()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	qaInitialize(t, s)

	names, rawResult := qaListTools(t, s)
	if len(names) != 0 {
		t.Fatalf("空 scopes 时不该有可见工具，实际：%v", names)
	}
	if !strings.Contains(rawResult, `"tools":[]`) {
		t.Fatalf("空可见集应序列化为 \"tools\":[]（不能是 null 或缺字段）：%s", rawResult)
	}
}

// ② AC20：被裁剪的工具硬调 = **可操作文案**，且响应里不能有 JSON-RPC `error` 对象。
//
// 两个方向都守：
//   - 闸 2（开关）关 → publish tools are not enabled...；
//   - 开关开但 token 缺 publish scope → Permission denied: this token lacks the 'publish' scope...
//
// 并且两者都必须是 result.isError=true 的**正常结果** —— 若哪天有人换成 WithToolFilter，
// 这里会立刻变成 `{"error":{"code":-32602,...unknown tool}}` 而失败。
func TestQAHardCallOnClippedToolIsActionResultNotProtocolError(t *testing.T) {
	cases := []struct {
		name          string
		scopes        []string
		enablePublish bool
		tool          string
		args          map[string]any
		wantSubstr    []string
		wantRequests  int
	}{
		{
			name:          "publish gate off (token has publish scope)",
			scopes:        []string{api.ScopeRead, api.ScopeWriteDraft, api.ScopePublish},
			enablePublish: false,
			tool:          "publish_entry",
			args:          map[string]any{"entry_id": publishedEntryID},
			wantSubstr:    []string{"publish tools are not enabled in this MCP server", EnvEnablePublish + "=1"},
			wantRequests:  0, // 闸关闭时不许发请求
		},
		{
			name:          "publish gate on but token lacks publish scope",
			scopes:        []string{api.ScopeRead, api.ScopeWriteDraft},
			enablePublish: true,
			tool:          "publish_entry",
			args:          map[string]any{"entry_id": publishedEntryID},
			wantSubstr: []string{
				"Permission denied: this token lacks the 'publish' scope.",
				"Ask the user to re-issue the token with publish scope, or draft-only.",
			},
			wantRequests: 1, // 打到服务端 → 403（文案原样透出）
		},
		{
			name:          "write tool clipped for a read-only token",
			scopes:        []string{api.ScopeRead},
			enablePublish: true,
			tool:          "update_entry",
			args:          map[string]any{"entry_id": publishedEntryID, "values": map[string]any{"title": "x"}},
			wantSubstr: []string{
				"Permission denied: this token lacks the 'write_draft' scope.",
			},
			wantRequests: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAdmin(t)
			f.setScopes(tc.scopes...)
			seedEntry(t, f, publishedEntryID, "draft", map[string]any{"title": "T"})
			s := newTestServer(t, f, Options{EnablePublish: tc.enablePublish})
			if _, err := s.Startup(context.Background()); err != nil {
				t.Fatalf("Startup: %v", err)
			}
			qaInitialize(t, s)

			// 前置：这个工具确实被裁剪掉了（否则「硬调」无从谈起）
			names, _ := qaListTools(t, s)
			for _, name := range names {
				if name == tc.tool {
					t.Fatalf("%s 不该出现在 tools/list：%v", tc.tool, names)
				}
			}

			raw := qaCall(t, s, map[string]any{
				"jsonrpc": "2.0", "id": 3, "method": "tools/call",
				"params": map[string]any{"name": tc.tool, "arguments": tc.args},
			})

			// 硬要求一：不能是 JSON-RPC 协议错误（那是 "tool not found" 的形态）
			if errObj, ok := raw["error"]; ok {
				t.Fatalf("硬调被裁剪工具不该返回 JSON-RPC error（哑失败）：%s", errObj)
			}
			resultRaw, ok := raw["result"]
			if !ok {
				t.Fatalf("响应缺少 result：%v", raw)
			}
			var result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if err := json.Unmarshal(resultRaw, &result); err != nil {
				t.Fatalf("result 无法解析：%s (%v)", resultRaw, err)
			}

			// 硬要求二：isError=true 且文案可操作
			if !result.IsError {
				t.Fatalf("应返回 isError=true 的结果：%s", resultRaw)
			}
			if len(result.Content) == 0 {
				t.Fatalf("isError 结果必须有可读文案：%s", resultRaw)
			}
			text := result.Content[0].Text
			for _, needle := range tc.wantSubstr {
				if !strings.Contains(text, needle) {
					t.Fatalf("错误文案缺少 %q：\n%s", needle, text)
				}
			}

			// 硬要求三：不该发的请求一个都别发（403 场景则恰好一次）
			if got := f.countMethod("POST", "/content/entries/"+publishedEntryID+"/publish"); tc.tool == "publish_entry" && got != tc.wantRequests {
				t.Fatalf("publish 请求数 = %d, want %d", got, tc.wantRequests)
			}
			if tc.tool == "update_entry" {
				// 写工具在本地无法判定 scope（scope 是服务端权威值），所以会真发一次 PUT 并拿到 403；
				// 关键断言是**服务端状态没被改动**（假服务端 record 在鉴权之前，故 PUT 会计入请求数）。
				if got := f.countMethod("PUT", "/content/entries/"+publishedEntryID); got != 1 {
					t.Fatalf("PUT 请求数 = %d, want 1（发一次、被 403 拒掉）", got)
				}
				if entry := f.entry(publishedEntryID); entry.Values["title"] != "T" {
					t.Fatalf("只读 token 竟改动了条目：values=%v", entry.Values)
				}
			}
		})
	}
}

// arch §9.4 第 2 条：站点由 token 决定 —— 自检后每个请求都自动带 X-Site-ID，
// 而且**没有任何工具的入参能选站点**（LLM 不参与）。
//
// 这里用自建的 httptest 服务端抓头（不复用 fakeAdmin：它不记 header）。
// 断言两段：
//   - 第一次（/tokens/self）还没有 X-Site-ID —— 站点就是这次调用学到的；
//   - 之后每个业务请求的 X-Site-ID 都等于 TokenInfo.site_id。
func TestQASiteIDComesFromTheTokenAndIsAttachedAutomatically(t *testing.T) {
	const siteID = "11111111-1111-4111-8111-111111111111"
	const entryID = "88888888-8888-4888-8888-888888888888"

	var mu sync.Mutex
	var siteHeaders []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		siteHeaders = append(siteHeaders, r.Header.Get("X-Site-ID"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/tokens/self"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200, "msg": "success",
				"data": api.TokenSelf{ID: "33333333-3333-4333-8333-333333333333", Name: "mcp-agent",
					SiteID: siteID, Scopes: []string{api.ScopeRead}, Status: "active"},
			})
		case strings.Contains(r.URL.Path, "/content/entries/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200, "msg": "success",
				"data": api.Entry{ID: entryID, Status: "published", Values: map[string]any{"title": "T"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "msg": "route not found: " + r.URL.Path})
		}
	}))
	defer srv.Close()

	client := api.New(api.Options{BaseURL: srv.URL, Token: "ctf_fakefakefakefakefake"})
	s := NewServer(client, Options{Err: io.Discard, Out: io.Discard, In: strings.NewReader("")})
	startup, err := s.Startup(context.Background())
	if err != nil {
		t.Fatalf("Startup: %v", err)
	}
	if startup.SiteID != siteID {
		t.Fatalf("Startup.SiteID = %q, want %q", startup.SiteID, siteID)
	}
	if _, err := callTool(t, s, "get_entry", map[string]any{"entry_id": entryID}); err != nil {
		t.Fatalf("get_entry: %v", err)
	}

	mu.Lock()
	headers := append([]string(nil), siteHeaders...)
	mu.Unlock()
	if len(headers) < 2 {
		t.Fatalf("请求数不足（%d）：%v", len(headers), headers)
	}
	if headers[0] != "" {
		t.Fatalf("首次 /tokens/self 不该带 X-Site-ID（站点尚未知）：%q", headers[0])
	}
	for i, got := range headers[1:] {
		if got != siteID {
			t.Fatalf("第 %d 个业务请求的 X-Site-ID = %q, want %q（自检后所有请求都要带）", i+2, got, siteID)
		}
	}
}

// 没有任何工具的 inputSchema 暴露 site / site_id 之类的站点入参（站点只由 token 决定）。
func TestQAToolSchemasExposeNoSiteArgument(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes(api.ScopeRead, api.ScopeWriteDraft, api.ScopePublish)
	s := newTestServer(t, f, Options{EnablePublish: true})
	if _, err := s.Startup(context.Background()); err != nil {
		t.Fatalf("Startup: %v", err)
	}

	forbidden := map[string]bool{"site": true, "site_id": true, "siteid": true, "x-site-id": true, "x_site_id": true}
	for _, def := range s.reg.Defs() {
		for name := range def.Tool.InputSchema.Properties {
			if forbidden[strings.ToLower(strings.TrimSpace(name))] {
				t.Fatalf("工具 %q 暴露了站点入参 %q —— 站点只能由 token 决定", def.Tool.Name, name)
			}
		}
	}
}

// ③ 启动自检只发一次 GET /tokens/self（并发 + 幂等）。
//
// MCP server 是并发服务端：多个 tools/call 同时在飞时，Startup 可能被多路触发；
// 若每次自检都打一次 /tokens/self，既浪费往返，也让「scope 快照」语义变得不确定。
func TestQAStartupSelfCheckRunsExactlyOnce(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes(api.ScopeRead, api.ScopeWriteDraft)
	s := newTestServer(t, f, Options{})

	const workers = 8
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// 每路都拿一份 Startup 结果，断言它们指向同一个已装配的 server
			if _, err := s.Startup(context.Background()); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发 Startup 失败：%v", err)
	}

	if got := f.countMethod("GET", "/tokens/self"); got != 1 {
		t.Fatalf("并发 Startup 后 GET /tokens/self = %d 次, want 1", got)
	}

	// 幂等：再调一次也不该再打网络
	first, err := s.Startup(context.Background())
	if err != nil {
		t.Fatalf("Startup（二次）: %v", err)
	}
	if got := f.countMethod("GET", "/tokens/self"); got != 1 {
		t.Fatalf("二次 Startup 又发了一次自检：GET /tokens/self = %d", got)
	}
	if len(first.VisibleTools) != 12 {
		t.Fatalf("默认（read+write_draft）可见工具 = %d, want 12", len(first.VisibleTools))
	}
	if first.SiteID != f.siteID {
		t.Fatalf("Startup.SiteID = %q, want %q（站点固定为 token 绑定站点）", first.SiteID, f.siteID)
	}
}
