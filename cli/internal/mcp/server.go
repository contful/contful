// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/contful/contful/cli/internal/rawapi"
	"github.com/contful/contful/pkg/api"
)

// EnvEnablePublish publish 双闸的第二闸（第一闸是 token 自身的 publish scope）。
//
// 默认 0：即使 token 带 publish scope，publish 组也不可见、不可用；=1 才在
// 「token 有 publish scope」的前提下暴露组 C（PRD §7.2 组 C / arch §9.4）。
const EnvEnablePublish = "CONTFUL_MCP_ENABLE_PUBLISH"

// ServerName MCP server 名字（initialize 响应的 serverInfo.name）。
const ServerName = "contful"

// DefaultVersion 默认 serverInfo.version（与 CLI 版本对齐，由 cmd 覆盖）。
const DefaultVersion = "1.9.0"

// publishDisabledMessage 开关关闭时调用 publish 工具得到的说明性错误（AC20）。
//
// 「不能是 tool not found 式的哑失败」是 AC20 的硬要求：publish 三件套始终注册在
// server 上（只是不出现在 tools/list 里），被硬调时返回这句话，LLM 才知道该让用户改配置。
const publishDisabledMessage = "publish tools are not enabled in this MCP server " +
	"(set CONTFUL_MCP_ENABLE_PUBLISH=1 to enable publish_entry / unpublish_entry / batch_publish). " +
	"They stay disabled even when the token carries the publish scope."

// Options MCP Server 的启动选项（由 cmd/mcp.go 从环境变量解析后传入，见 PRD §7.1）。
type Options struct {
	// Token 生效的 API Token 明文（ctf_ 前缀）。
	//
	// 启动自检之后用它构造 rawapi：有两个端点 pkg/api 没覆盖（GET /assets/folders/tree、
	// POST /content/entries/batch-publish），而 pkg/api 在 E3 已冻结 —— 复用 cli/internal/rawapi，
	// 它把错误统一成 *api.ApiError，上层错误映射无需区分二者。
	Token string
	// SiteID 来自 CONTFUL_SITE_ID（可空）。
	//
	// 非空且与 /tokens/self 返回的 site_id 不一致 → 启动直接失败：MCP 固定用 token 绑定站点
	// （arch §9.4「site_id 固定为 TokenInfo.site_id」），站点选择不接受 LLM 或环境变量覆盖。
	SiteID string
	// EnablePublish CONTFUL_MCP_ENABLE_PUBLISH=1 时为 true。
	EnablePublish bool
	// DisablePasswordRedaction 关闭 password 字段脱敏（v1.9.1 ③）。
	//
	// ⚠️ 零值 = **开启脱敏**（安全默认）：只有显式设成 true（由
	// CONTFUL_MCP_REDACT_PASSWORD=0 解析而来）才关闭。命名取「Disable」正是为了让
	// 「忘了配」落到安全的那一侧。
	DisablePasswordRedaction bool
	// Version serverInfo.version；空 → DefaultVersion。
	Version string
	// In / Out / Err 默认 os.Stdin / os.Stdout / os.Stderr。
	//
	// **stdout 只能出现 MCP 协议帧**：所有诊断信息走 Err（stderr），否则会污染协议流。
	In  io.Reader
	Out io.Writer
	Err io.Writer
	// SchemaCacheTTL 覆盖 slug↔uuid 缓存 TTL（测试用；<=0 → DefaultSchemaCacheTTL）。
	SchemaCacheTTL time.Duration
}

// Startup 启动自检的结果（AC20 / AC21 的断言落点）。
type Startup struct {
	// TokenID / TokenName / SiteID / Scopes 来自 GET /admin/api/v1/tokens/self。
	TokenID   string
	TokenName string
	SiteID    string
	Scopes    []string
	// VisibleTools 本次上下文的可见工具集（= tools/list 的返回集合，按名字排序）。
	VisibleTools []string
	// EnablePublish publish 闸是否打开（只表示开关，不代表 token 有 publish scope）。
	EnablePublish bool
}

// Server Contful MCP Server：stdio 传输 + 工具集裁剪 + 15 个工具。
//
// 并发契约（MCP server 是并发服务端）：
//   - api.Client 自带锁（E3 已保证，可并发使用）；
//   - TokenInfo 只在启动自检时调用**一次**，之后 self / reg / cache 都是只读共享数据；
//   - SchemaCache 自带锁 + single-flight（并发 tools/call 只触发一次 list_schemas 全量拉取）；
//   - Startup 由 mu 串行化（避免并发调用重复自检）。
type Server struct {
	api  *api.Client
	opts Options

	reg   *Registrar
	cache *SchemaCache

	// redactor password 字段脱敏器（v1.9.1 ③）；nil = 未启用（CONTFUL_MCP_REDACT_PASSWORD=0）
	redactor *passwordRedactor

	// self 启动自检拿到的 token 元数据（只读共享）。
	self *api.TokenSelf
	// raw 覆盖 pkg/api 没有的两个端点（folders/tree、batch-publish）。
	raw *rawapi.Client

	// srv mcp-go 的 server 实例（Startup 里装配）。
	srv *mcpserver.MCPServer

	mu      sync.Mutex
	startup *Startup
}

// NewServer 构造 MCP Server（arch §15.1 E5 关键签名：NewServer(api *api.Client, opts Options) *Server）。
//
// 这里**不发任何请求**：所有网络访问都发生在 Startup / Run 里（便于 CLI 先用 --help、测试可先断言默认值）。
func NewServer(client *api.Client, opts Options) *Server {
	if opts.Version == "" {
		opts.Version = DefaultVersion
	}
	if opts.In == nil {
		opts.In = os.Stdin
	}
	if opts.Out == nil {
		opts.Out = os.Stdout
	}
	if opts.Err == nil {
		opts.Err = os.Stderr
	}

	s := &Server{api: client, opts: opts}
	s.cache = NewSchemaCache(func(ctx context.Context) ([]api.Schema, error) {
		// list_schemas 全量拉取（page_size=100 翻页），作为 slug↔uuid 的权威来源
		return client.Schemas.ListAll(ctx)
	}, opts.SchemaCacheTTL)
	// password 字段脱敏（v1.9.1 ③）：默认开；CONTFUL_MCP_REDACT_PASSWORD=0 → 关。
	if !opts.DisablePasswordRedaction {
		s.redactor = newPasswordRedactor(func(ctx context.Context, schemaID string) ([]api.Field, error) {
			schema, err := client.Schemas.Get(ctx, schemaID)
			if err != nil {
				return nil, err
			}
			return schema.Fields, nil
		}, opts.SchemaCacheTTL)
	}
	return s
}

// Run 跑 MCP Server（stdio，阻塞到 stdin EOF 或 ctx 取消）。
func (s *Server) Run(ctx context.Context) error {
	return s.Serve(ctx, s.opts.In, s.opts.Out)
}

// Serve 与 Run 相同，但显式指定 stdio 流（测试注入用）。
//
// 顺序：①启动自检（GET /tokens/self）→ ②裁剪并装配工具 → ③监听 stdio。
// 第 ① 步失败时**不进入监听**，错误向上返回（由 cmd 打印到 stderr 并以非 0 退出）。
func (s *Server) Serve(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	if _, err := s.Startup(ctx); err != nil {
		return err
	}
	if stdin == nil || stdout == nil {
		return errors.New("mcp: stdio streams must not be nil")
	}
	stdio := mcpserver.NewStdioServer(s.srv)
	stdio.SetErrorLogger(log.New(s.opts.Err, "", 0))
	return stdio.Listen(ctx, stdin, stdout)
}

// Startup 跑启动自检并装配 MCP server；幂等（第二次起直接返回缓存结果）。
//
// 自检的三件事（arch §9.4）：
//
//  1. `GET /admin/api/v1/tokens/self` —— 401/403/400 都是「配置问题」，直接返回可操作错误让进程退出；
//  2. 用返回的 scopes 与 CONTFUL_MCP_ENABLE_PUBLISH 求交，得出可见工具集（只影响 tools/list）；
//  3. 把 site_id 固定成 token 绑定的站点（后续请求自动带 X-Site-ID，LLM 不参与）。
func (s *Server) Startup(ctx context.Context) (*Startup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startup != nil {
		return s.startup, nil
	}

	// ① 启动自检：拿 scopes（顺带确认 token 还有效；这也是唯一一次 /tokens/self 调用）
	self, err := s.api.TokenInfo(ctx)
	if err != nil {
		return nil, selfCheckError(err)
	}
	if self == nil {
		return nil, errors.New("startup self-check (GET /tokens/self) returned an empty payload: " +
			"the server did not report the token's scopes, so the tool set cannot be clipped")
	}
	s.self = self

	// ② 站点：固定为 token 绑定的站点
	siteID := strings.TrimSpace(self.SiteID)
	configured := strings.TrimSpace(s.opts.SiteID)
	if configured != "" && !strings.EqualFold(configured, siteID) {
		return nil, fmt.Errorf(
			"CONTFUL_SITE_ID %s does not match the site this token is bound to (%s): "+
				"an MCP server always serves the token's own site — remove CONTFUL_SITE_ID from the MCP server config",
			configured, siteID)
	}
	if siteID != "" {
		// 固定站点：之后每个请求都会带 X-Site-ID（applyAuth 读这个字段），LLM 无从干预
		s.api.SetSiteID(siteID)
	}

	// raw 客户端（folders/tree、batch-publish）：站点与 token 与主 client 一致
	s.raw = rawapi.New(s.api.AdminBaseURL(), s.opts.Token, "", siteID, nil)

	// ③ 裁剪 + 装配
	s.reg = NewRegistrar(self.Scopes, s.opts.EnablePublish)
	s.registerTools()
	s.srv = s.newMCPServer()

	names := s.reg.VisibleNames()
	s.startup = &Startup{
		TokenID:       self.ID,
		TokenName:     self.Name,
		SiteID:        siteID,
		Scopes:        append([]string(nil), self.Scopes...),
		VisibleTools:  names,
		EnablePublish: s.opts.EnablePublish,
	}
	// 启动信息只走 stderr：stdout 是 MCP 协议通道
	fmt.Fprintf(s.opts.Err, "contful mcp serve: site=%s token=%q scopes=[%s] publish_gate=%v tools=%d (%s)\n",
		siteID, self.Name, strings.Join(s.reg.Scopes(), ","), s.opts.EnablePublish,
		len(names), strings.Join(names, ","))
	return s.startup, nil
}

// registerTools 装配 15 个工具（组 A read 7 / 组 B write_draft 5 / 组 C publish 3）。
//
// 清单来源 PRD §7.2：必做 9 个（#1–#4、#6、#8–#10、#13），P1 6 个（#5、#7、#11、#12、#14、#15）。
// 必做与 P1 一视同仁地按 scope 裁剪 —— 也就是说默认启动（无 publish 开关、token=[read,write_draft]）时
// 可见工具 = 组 A 7 + 组 B 5 = 12 个，其中 9 个必做里除去 publish_entry 就是 PRD 说的「默认 8 个」；
// P1 的 4 个读写工具（get_entry_versions / get_asset / update_asset / list_asset_folders）也在里面。
func (s *Server) registerTools() {
	s.registerReadTools()
	s.registerWriteTools()
	s.registerPublishTools()
}

// newMCPServer 装配 mcp-go server：全部 15 个工具都 AddTool（含不可见的），
// 再挂一个 OnAfterListTools 钩子把不可见的从 tools/list 里剔掉。
//
// 为什么不用 mcp-go 的 WithToolFilter：那个 filter 在 tools/call 路径上也会生效，
// 会把被裁剪的工具变成 `tool not found` —— 正好违反 AC20「不能是哑失败」。
// 用 list 钩子做可见性 + handler 自己做出说明，两个要求同时满足。
func (s *Server) newMCPServer() *mcpserver.MCPServer {
	hooks := &mcpserver.Hooks{}
	hooks.AddAfterListTools(func(_ context.Context, _ any, _ *mcpgo.ListToolsRequest, result *mcpgo.ListToolsResult) {
		if result == nil {
			return
		}
		visible := s.reg.VisibleSet()
		kept := make([]mcpgo.Tool, 0, len(result.Tools))
		for _, tool := range result.Tools {
			if visible[tool.Name] {
				kept = append(kept, tool)
			}
		}
		result.Tools = kept
	})

	opts := []mcpserver.ServerOption{
		mcpserver.WithHooks(hooks),
		mcpserver.WithRecovery(),
		mcpserver.WithInstructions(s.instructions()),
	}
	srv := mcpserver.NewMCPServer(ServerName, s.opts.Version, opts...)
	for _, def := range s.reg.Defs() {
		srv.AddTool(def.Tool, s.toolCallFunc(def))
	}
	return srv
}

// instructions initialize 响应里给 LLM 的使用说明（PRD §7.3 的要点浓缩版）。
func (s *Server) instructions() string {
	var b strings.Builder
	b.WriteString("Contful CMS MCP server (stdio, v1.9). Tools operate on the site this API token is bound to; ")
	b.WriteString("X-Site-ID is attached by the server and is not a tool argument.\n")
	fmt.Fprintf(&b, "This token's scopes: [%s]. Visible tools: %d.\n",
		strings.Join(s.reg.Scopes(), ", "), len(s.reg.Visible()))
	b.WriteString("Recommended flow: list_schemas → get_schema (confirm fields[].name) → list_assets → ")
	b.WriteString("create_entry (always creates a draft) → get_entry with populate → publish_entry.\n")
	b.WriteString("update_entry merges by field name (pass null to clear a field); it has no status argument — ")
	b.WriteString("publishing always goes through the publish tools.\n")
	b.WriteString("populate accepts at most 5 top-level field names, 1 hop. List tools never auto-paginate.\n")
	if !s.reg.EnablePublish() {
		b.WriteString("Publish tools are disabled on this server (CONTFUL_MCP_ENABLE_PUBLISH is not 1).\n")
	}
	return b.String()
}

// toolCallFunc 把 ToolDef 包成 mcp-go 的 handler。
//
// 两条语义：
//   - publish 闸关闭时，publish 组的工具返回说明性错误（不发请求）；
//   - handler 的错误一律转成 isError 的**正常结果**（不是 JSON-RPC 错误），
//     LLM 才能读到文案并据此改行为（PRD §7.3 第 12 条）。
func (s *Server) toolCallFunc(def *ToolDef) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		if def.PublishGated && !s.reg.EnablePublish() {
			return mcpgo.NewToolResultError(publishDisabledMessage), nil
		}
		out, err := def.Run(ctx, NewArgs(request.GetArguments()))
		if err != nil {
			return mcpgo.NewToolResultError(toolError(err)), nil
		}
		payload, marshalErr := json.MarshalIndent(out, "", "  ")
		if marshalErr != nil {
			return mcpgo.NewToolResultError(
				fmt.Sprintf("failed to encode the tool result as JSON: %v", marshalErr)), nil
		}
		return mcpgo.NewToolResultText(string(payload)), nil
	}
}

// selfCheckError 把 /tokens/self 的失败翻成一句可操作提示（stderr 打印、进程退出）。
//
// 三类（PRD §7.1）：
//
//	401 → token invalid/expired/revoked
//	400 → 用的不是 API Token（JWT 不行；CONTFUL_TOKEN 必须是 ctf_ 开头）
//	403 → token lacks scope: read
func selfCheckError(err error) error {
	var apiErr *api.ApiError
	if !errors.As(err, &apiErr) {
		return fmt.Errorf("startup self-check (GET /admin/api/v1/tokens/self) failed: %w", err)
	}
	switch {
	case apiErr.IsAuth():
		return fmt.Errorf("startup self-check failed: token invalid/expired/revoked (HTTP 401 %s). "+
			"Check CONTFUL_TOKEN or re-run `contful init`", apiErr.Msg)
	case apiErr.Status == http.StatusBadRequest:
		return fmt.Errorf("startup self-check failed: HTTP 400 %s. "+
			"/tokens/self only accepts API tokens — CONTFUL_TOKEN must be a token starting with \"ctf_\" "+
			"(a JWT session from `contful login` cannot be used by `contful mcp serve`)", apiErr.Msg)
	case apiErr.IsScopeDenied():
		return fmt.Errorf("startup self-check failed: token lacks scope: read (HTTP 403 %s). "+
			"Re-issue the token in Console with at least the read scope", apiErr.Msg)
	case apiErr.Status >= http.StatusInternalServerError:
		return fmt.Errorf("startup self-check failed: server error (HTTP %d %s)", apiErr.Status, apiErr.Msg)
	default:
		return fmt.Errorf("startup self-check failed: HTTP %d %s", apiErr.Status, apiErr.Msg)
	}
}
