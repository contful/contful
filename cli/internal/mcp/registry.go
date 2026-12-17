// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// Package mcp 是 Contful 的 MCP Server（v1.9，arch §12.2 / §15.1 E5）。
//
// 职责边界（PRD §7）：
//
//	stdio JSON-RPC 传输（mcp-go v1.10.0）+ 启动自检（GET /tokens/self）+ 工具集裁剪（三处求交）
//	+ 15 个工具的 handler（组 A read / 组 B write_draft / 组 C publish）。
//
// 三条硬约定（都来自 arch §9.4 / §15.1 E5 Review 关注）：
//
//  1. **工具集 = 静态注册表 ∩ 服务端 scopes ∩ CONTFUL_MCP_ENABLE_PUBLISH**（三处求交，见 Registrar）；
//  2. **站点由 token 决定**：site_id 固定为 /tokens/self 返回的 site_id，后续请求自动带
//     X-Site-ID，LLM 不参与站点选择（所以工具参数里没有 site）；
//  3. **publish 双闸仅两闸**：token 的 `publish` scope + 环境变量开关。不加 `confirm:true` 这类
//     对 LLM 形同虚设的"假闸"（PRD §7.2 组 C 的说明）。
//
// 不做的事（PRD §7.5）：不提供 MCP Resources / Prompts；不写 schema；不删条目/资源；
// 不缓存业务数据（唯一缓存是 list_schemas 的 slug↔id，TTL 60s，见 SchemaCache）。
package mcp

import (
	"context"
	"sort"
	"strings"
	"sync"

	mcpgo "github.com/mark3labs/mcp-go/mcp"

	"github.com/contful/contful/pkg/api"
)

// ToolHandler 工具执行函数。
//
// 入参是 mcp-go 解析出来的 arguments（JSON 原始形态：数字是 float64、嵌套对象是
// map[string]any、显式 null 是 nil），见 Args。返回值会被 json.MarshalIndent 成
// 工具结果的文本内容；返回 error 时由 Server.callTool 统一翻成 isError 结果
// （**不是** JSON-RPC 协议错误 —— 这样 LLM 能读到错误文案并据此改行为）。
type ToolHandler func(ctx context.Context, args Args) (any, error)

// ToolDef 一个 MCP 工具的静态定义：可见性分组 + 工具描述 / inputSchema + 执行函数。
type ToolDef struct {
	// Tool 工具定义（name / description / inputSchema）。Name 是裁剪与错误文案的主键。
	Tool mcpgo.Tool
	// Scope 可见性分组：api.ScopeRead / api.ScopeWriteDraft / api.ScopePublish。
	Scope string
	// PublishGated 是否受 CONTFUL_MCP_ENABLE_PUBLISH 闸控制（组 C 恒 true，由 Register 设置）。
	PublishGated bool
	// Run 执行函数。
	Run ToolHandler
}

// Name 工具名（Tool.Name 的语法糖）。
func (d *ToolDef) Name() string {
	if d == nil {
		return ""
	}
	return d.Tool.Name
}

// Registrar 工具注册表：静态注册表 ∩ 服务端 scopes ∩ publish 开关 → 可见工具集（arch §9.4）。
//
// 三处求交的落点就是 visible()：
//
//	① 静态注册表 = defs（15 条，装配期一次性写入）；
//	② 服务端 scopes = 启动自检 GET /tokens/self 的 data.scopes（权威值，服务端已规范化）；
//	③ publish 开关 = CONTFUL_MCP_ENABLE_PUBLISH=1（第二闸；第一闸是 token 的 publish scope）。
//
// 「可见」只影响 tools/list 的返回集合。**不可见的工具仍然注册在 server 上**（见 Server.registerTools）：
// 这样 LLM 硬调一个被裁剪的工具时，得到的是可操作文案（缺哪个 scope / 开关没开），
// 而不是 tool not found 式的哑失败（AC20）——但代价是所有 handler 都必须自己能说清为什么不能用。
type Registrar struct {
	mu            sync.RWMutex
	defs          []*ToolDef
	scopes        map[string]bool
	enablePublish bool
}

// NewRegistrar 按启动自检拿到的 scopes 与 publish 开关建注册表。
func NewRegistrar(scopes []string, enablePublish bool) *Registrar {
	set := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		if trimmed := strings.TrimSpace(scope); trimmed != "" {
			set[trimmed] = true
		}
	}
	return &Registrar{scopes: set, enablePublish: enablePublish}
}

// Register 把一个工具登记到某个 scope 分组（arch §15.1 E5 关键签名）。
//
// scope == api.ScopePublish 的工具自动受 CONTFUL_MCP_ENABLE_PUBLISH 闸控制。
// 只应在装配期调用（Server.registerTools）；名字为空的工具是编程错误，直接 panic
// （装配期崩溃远好过运行期给 LLM 返回一个没有名字的工具）。
func (r *Registrar) Register(scope string, def ToolDef) {
	if def.Tool.Name == "" {
		panic("mcp: Register called with an unnamed tool")
	}
	if def.Run == nil {
		panic("mcp: Register called without a handler: " + def.Tool.Name)
	}
	def.Scope = scope
	if scope == api.ScopePublish {
		def.PublishGated = true
	}
	r.mu.Lock()
	r.defs = append(r.defs, &def)
	r.mu.Unlock()
}

// Defs 静态注册表的全部工具（含当前不可见的），顺序 = 注册顺序。
func (r *Registrar) Defs() []*ToolDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ToolDef, len(r.defs))
	copy(out, r.defs)
	return out
}

// Visible 当前上下文中可见的工具（tools/list 的返回集合），按名字排序（顺序稳定，便于断言）。
func (r *Registrar) Visible() []*ToolDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ToolDef, 0, len(r.defs))
	for _, def := range r.defs {
		if r.visibleLocked(def) {
			out = append(out, def)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tool.Name < out[j].Tool.Name })
	return out
}

// VisibleNames 可见工具名（排序）。
func (r *Registrar) VisibleNames() []string {
	visible := r.Visible()
	names := make([]string, 0, len(visible))
	for _, def := range visible {
		names = append(names, def.Tool.Name)
	}
	return names
}

// VisibleSet 可见工具名集合（server 的 tools/list 钩子做过滤用）。
func (r *Registrar) VisibleSet() map[string]bool {
	visible := r.Visible()
	set := make(map[string]bool, len(visible))
	for _, def := range visible {
		set[def.Tool.Name] = true
	}
	return set
}

// Has 这张 token 是否有某个 scope。
//
// 只做成员判定，不做「写类蕴含 read」的推断：服务端返回的 scopes 已经规范化过
// （arch §3.1，写类自动补 read），在这里再推断一遍只会掩盖脏数据。
func (r *Registrar) Has(scope string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.scopes[scope]
}

// Scopes 服务端返回的 scope 集合（排序副本，打印/断言用）。
func (r *Registrar) Scopes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.scopes))
	for scope := range r.scopes {
		out = append(out, scope)
	}
	sort.Strings(out)
	return out
}

// EnablePublish publish 闸（CONTFUL_MCP_ENABLE_PUBLISH=1）是否打开。
func (r *Registrar) EnablePublish() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.enablePublish
}

// visibleLocked 判定单条工具是否可见（调用方必须持锁 —— 避免 RLock 嵌套：
// Go 的 RWMutex 在有写者排队时会阻塞新的 RLock，递归加读锁可能自锁）。
func (r *Registrar) visibleLocked(def *ToolDef) bool {
	if def == nil || def.Tool.Name == "" {
		return false
	}
	if !r.scopes[def.Scope] {
		return false
	}
	if def.Scope == api.ScopePublish && !r.enablePublish {
		return false
	}
	return true
}
