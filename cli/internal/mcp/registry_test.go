// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

	"github.com/contful/contful/pkg/api"
)

// 工具集裁剪矩阵（AC20 / AC21 / PRD §7.2）。
//
// 求交规则：静态注册表（15 条）∩ 服务端 scopes ∩ CONTFUL_MCP_ENABLE_PUBLISH。
// 这里用真实的 15 个工具断言（不是替身），因为「哪个工具属于哪个 scope 组」本身就是要守的契约。

// readGroup 组 A（scope read）—— 7 个：必做 5 + P1 2。
var readGroup = []string{
	"get_asset",
	"get_entry",
	"get_entry_versions",
	"get_schema",
	"list_assets",
	"list_entries",
	"list_schemas",
}

// writeGroup 组 B（scope write_draft）—— 5 个：必做 3 + P1 2。
var writeGroup = []string{
	"create_entry",
	"list_asset_folders",
	"update_asset",
	"update_entry",
	"upload_asset",
}

// publishGroup 组 C（scope publish + 开关）—— 3 个：必做 1 + P1 2。
var publishGroup = []string{
	"batch_publish",
	"publish_entry",
	"unpublish_entry",
}

// allTools 15 个工具名（排序）。
func allTools() []string {
	out := append([]string{}, readGroup...)
	out = append(out, writeGroup...)
	out = append(out, publishGroup...)
	sort.Strings(out)
	return out
}

func TestToolSetClippingMatrix(t *testing.T) {
	cases := []struct {
		name          string
		scopes        []string
		enablePublish bool
		want          []string
	}{
		{
			name:   "read only",
			scopes: []string{api.ScopeRead},
			want:   readGroup,
		},
		{
			name:   "read+write_draft, publish gate off",
			scopes: []string{api.ScopeRead, api.ScopeWriteDraft},
			want:   sortedJoin(readGroup, writeGroup),
		},
		{
			name:          "read+write_draft+publish, gate OFF",
			scopes:        []string{api.ScopeRead, api.ScopeWriteDraft, api.ScopePublish},
			enablePublish: false,
			want:          sortedJoin(readGroup, writeGroup),
		},
		{
			name:          "read+write_draft+publish, gate ON",
			scopes:        []string{api.ScopeRead, api.ScopeWriteDraft, api.ScopePublish},
			enablePublish: true,
			want:          allTools(),
		},
		{
			name:          "read only, gate ON (no publish scope → still no group C)",
			scopes:        []string{api.ScopeRead},
			enablePublish: true,
			want:          readGroup,
		},
		{
			name:          "read+publish, gate ON (no write_draft → no group B)",
			scopes:        []string{api.ScopeRead, api.ScopePublish},
			enablePublish: true,
			want:          sortedJoin(readGroup, publishGroup),
		},
		{
			name:          "unknown / extra scopes are ignored",
			scopes:        []string{api.ScopeRead, api.ScopeDelete, api.ScopeSchemaWrite, "admin", ""},
			enablePublish: true,
			want:          readGroup,
		},
		{
			name:   "empty scopes → nothing visible",
			scopes: nil,
			want:   []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAdmin(t)
			f.setScopes(tc.scopes...)
			s := newTestServer(t, f, Options{EnablePublish: tc.enablePublish})
			startup, err := s.Startup(context.Background())
			if err != nil {
				t.Fatalf("Startup: %v", err)
			}
			if !reflect.DeepEqual(startup.VisibleTools, tc.want) {
				t.Fatalf("visible tools =\n  %v\nwant\n  %v", startup.VisibleTools, tc.want)
			}
			// 静态注册表恒为 15 条（不可见的仍注册着 → 硬调时能给出说明性错误）
			if n := len(s.reg.Defs()); n != 15 {
				t.Fatalf("registered tools = %d, want 15", n)
			}
		})
	}
}

// PRD 的「默认启动只暴露 8 个」= 必做 9 个去掉 publish_entry。
// 15 个工具全实现时，默认可见数是 12（多了 4 个 P1 的读写工具）—— 这条用例把口径钉死。
func TestDefaultVisibleSetCoversRequiredEight(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes(api.ScopeRead, api.ScopeWriteDraft)
	s := newTestServer(t, f, Options{})
	startup, err := s.Startup(context.Background())
	if err != nil {
		t.Fatalf("Startup: %v", err)
	}
	visible := map[string]bool{}
	for _, name := range startup.VisibleTools {
		visible[name] = true
	}
	required := []string{
		"list_schemas", "get_schema", "list_entries", "get_entry", "list_assets",
		"create_entry", "update_entry", "upload_asset",
	}
	for _, name := range required {
		if !visible[name] {
			t.Fatalf("必做工具 %q 不可见（可见：%v）", name, startup.VisibleTools)
		}
	}
	for _, name := range publishGroup {
		if visible[name] {
			t.Fatalf("publish 工具 %q 在开关关闭时不该可见", name)
		}
	}
	if got := len(startup.VisibleTools); got != 12 {
		t.Fatalf("默认可见工具数 = %d, want 12（必做 8 + P1 4，见 registerTools 的注释）", got)
	}
}

// AC21：只读 token 看不到写工具。
func TestReadOnlyTokenHidesWriteAndPublishTools(t *testing.T) {
	f := newFakeAdmin(t)
	f.setScopes(api.ScopeRead)
	s := newTestServer(t, f, Options{EnablePublish: true})
	startup, err := s.Startup(context.Background())
	if err != nil {
		t.Fatalf("Startup: %v", err)
	}
	for _, name := range append(append([]string{}, writeGroup...), publishGroup...) {
		for _, visible := range startup.VisibleTools {
			if visible == name {
				t.Fatalf("只读 token 不该看到 %q", name)
			}
		}
	}
}

func TestRegistrarRegisterAssignsPublishGate(t *testing.T) {
	reg := NewRegistrar([]string{api.ScopeRead}, false)
	reg.Register(api.ScopeRead, ToolDef{
		Tool: mcpgo.NewTool("a"),
		Run:  func(context.Context, Args) (any, error) { return nil, nil },
	})
	reg.Register(api.ScopePublish, ToolDef{
		Tool: mcpgo.NewTool("p"),
		Run:  func(context.Context, Args) (any, error) { return nil, nil },
	})
	defs := reg.Defs()
	if len(defs) != 2 {
		t.Fatalf("defs=%d, want 2", len(defs))
	}
	if defs[0].PublishGated {
		t.Fatal("read 组不该被打上 publish 闸")
	}
	if !defs[1].PublishGated {
		t.Fatal("publish scope 注册的工具必须自动打上 publish 闸")
	}
	if names := reg.VisibleNames(); len(names) != 1 || names[0] != "a" {
		t.Fatalf("visible=%v, want [a]", names)
	}
	if !reg.Has(api.ScopeRead) || reg.Has(api.ScopePublish) {
		t.Fatalf("Has() mismatch: %v", reg.Scopes())
	}
}

func TestRegistrarPanicsOnUnnamedOrHandlerlessTool(t *testing.T) {
	reg := NewRegistrar(nil, false)
	defer func() {
		if recover() == nil {
			t.Fatal("want panic for unnamed tool")
		}
	}()
	reg.Register(api.ScopeRead, ToolDef{Run: func(context.Context, Args) (any, error) { return nil, nil }})
}

// 工具描述里必须写死的关键语义（PRD §7.3 / §15.1 E5 Review 关注 ④）。
//
// 这些文案是给 LLM 看的契约：写丢了，LLM 就会按错误的假设调工具（例如只传一个字段
// 就以为 update_entry 是部分更新，或者以为 create_entry 能直接发布）。
func TestToolDescriptionsCarryKeySemantics(t *testing.T) {
	f := newFakeAdmin(t)
	s := newTestServer(t, f, Options{})
	if _, err := s.Startup(context.Background()); err != nil {
		t.Fatalf("Startup: %v", err)
	}
	byName := map[string]string{}
	for _, def := range s.reg.Defs() {
		byName[def.Tool.Name] = def.Tool.Description
	}

	mustContain := map[string][]string{
		"update_entry": {
			"按字段名合并",       // read-modify-write 的合并语义
			"全量替换",         // 底层 PUT 是全量替换
			"null 表示清空",    // 清空字段
			"没有 status 参数", // 发布只走 publish_entry
		},
		"create_entry": {
			"草稿", "publish_entry", `"asset_ids"`, // 恒草稿 + media 值形态
		},
		"get_entry": {
			"_resolved", "根本不出现", // asset 已删/跨站时 key 不出现
		},
		"list_entries": {
			"不会自动翻页", "最多 5 个字段名", // 分页不自动循环 + populate 上限
		},
		"list_assets": {
			"不会自动翻页", "最多 100",
		},
		"upload_asset": {
			"绝对路径", "不提供删除能力",
		},
		"publish_entry": {
			"webhook", "publish scope", EnvEnablePublish,
		},
	}
	for name, needles := range mustContain {
		desc, ok := byName[name]
		if !ok {
			t.Fatalf("tool %q is not registered", name)
		}
		for _, needle := range needles {
			if !strings.Contains(desc, needle) {
				t.Fatalf("tool %q 的描述缺少 %q：\n%s", name, needle, desc)
			}
		}
	}
}

// visibleTools 是可排序的 string 切片拼接工具（矩阵期望值用）。
func sortedJoin(groups ...[]string) []string {
	out := []string{}
	for _, group := range groups {
		out = append(out, group...)
	}
	sort.Strings(out)
	return out
}
