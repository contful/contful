// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// Package cmd 是 `contful` CLI 的命令树（arch §12.2 / §15.1 E4）。
//
// 结构与约定：
//
//   - 每个命令都是「薄 cobra 壳 + 可测的 runXxx 函数」：flag 解析在壳里，逻辑在
//     runXxx(ctx, app, opts) 里 —— 这样 httptest 假服务端可以把整条链路跑通（不需要真 CLI）；
//   - 所有命令共用 appCtx（凭据解析 / client 懒加载 / 输出渲染）；
//   - 退出码与错误文案统一由 internal/output 决定（0/1/2/3，`HTTP 403 <msg>`）。
package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/config"
	"github.com/contful/contful/cli/internal/output"
	"github.com/contful/contful/cli/internal/rawapi"
	"github.com/contful/contful/pkg/api"
)

// Version CLI 版本（与仓库版本对齐，v1.9.0）。
const Version = "1.9.0"

// UserAgent 请求的 UA（服务端日志里能区分 CLI 与 SDK）。
const UserAgent = "contful-cli/" + Version

// appCtx 命令运行上下文：全局 flag + IO + 懒加载的凭据 / client。
type appCtx struct {
	flags      config.Flags
	env        config.Env
	configPath string
	in         io.Reader
	out        io.Writer
	errOut     io.Writer

	file       *config.File
	fileLoaded bool
	cred       *config.Credential
	client     *api.Client
	raw        *rawapi.Client

	// reader 交互式输入用的行读取器（懒建；**必须复用**，否则 bufio 的缓冲会丢输入）
	reader *bufio.Reader
}

// readLine 交互式读一行（带默认值）。EOF / 空输入 → 用默认值。
func (a *appCtx) readLine(label, def string) string {
	if a.reader == nil {
		a.reader = bufio.NewReader(a.in)
	}
	switch {
	case label != "" && def != "":
		fmt.Fprintf(a.out, "%s [%s]: ", label, def)
	case label != "":
		fmt.Fprintf(a.out, "%s: ", label)
	}
	line, err := a.reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		if label != "" {
			fmt.Fprintln(a.out)
		}
		return def
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

// newAppCtx 生产环境上下文（真实 IO + 真实环境变量 + 默认配置路径）。
func newAppCtx() *appCtx {
	path, err := config.DefaultPath()
	if err != nil {
		path = ""
	}
	return newAppCtxWith(config.Flags{}, config.EnvFromOS(), os.Stdin, os.Stdout, os.Stderr, path)
}

// newAppCtxWith 可注入上下文（测试用：自定义 flag / env / IO / 配置路径）。
func newAppCtxWith(flags config.Flags, env config.Env, in io.Reader, out, errOut io.Writer, configPath string) *appCtx {
	if in == nil {
		in = strings.NewReader("")
	}
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	return &appCtx{
		flags:      flags,
		env:        env,
		configPath: configPath,
		in:         in,
		out:        out,
		errOut:     errOut,
	}
}

// loadFile 读配置文件（一次，缓存）。
func (a *appCtx) loadFile() (*config.File, error) {
	if a.fileLoaded {
		return a.file, nil
	}
	file, err := config.Load(a.configPath)
	if err != nil {
		return nil, output.UsageErrorf("read config: %v", err)
	}
	a.file = file
	a.fileLoaded = true
	return a.file, nil
}

// saveFile 落盘（config set / init / login 用）。
func (a *appCtx) saveFile(file *config.File) error {
	if strings.TrimSpace(a.configPath) == "" {
		return output.UsageErrorf("config path is unknown: set %s or pass --config", config.EnvConfigPath)
	}
	if err := config.Save(a.configPath, file); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	a.file = file
	a.fileLoaded = true
	return nil
}

// credential 解析生效凭据（--token > env > 配置文件 > 报错；配置类问题一律用法错误）。
func (a *appCtx) credential() (*config.Credential, error) {
	if a.cred != nil {
		return a.cred, nil
	}
	file, err := a.loadFile()
	if err != nil {
		return nil, err
	}
	cred, err := config.Resolve(a.flags, a.env, file)
	if err != nil {
		return nil, output.UsageErrorf("%v", err)
	}
	a.cred = &cred
	return a.cred, nil
}

// apiClient 构造（并缓存）共享 client。这是 HTTP 请求的唯一入口（schema 写侧除外）。
func (a *appCtx) apiClient() (*api.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	cred, err := a.credential()
	if err != nil {
		return nil, err
	}
	a.client = api.New(api.Options{
		BaseURL:   cred.BaseURL,
		Token:     cred.Token,
		JWT:       cred.JWT,
		SiteID:    cred.SiteID,
		UserAgent: UserAgent,
	})
	return a.client, nil
}

// rawClient 直连 admin 的最小客户端（schema 写侧用：带凭据与站点）。
//
// 基地址取自 apiClient 的推导结果，保证四种 base_url 写法的口径一致。
func (a *appCtx) rawClient() (*rawapi.Client, error) {
	if a.raw != nil {
		return a.raw, nil
	}
	cred, err := a.credential()
	if err != nil {
		return nil, err
	}
	client, err := a.apiClient()
	if err != nil {
		return nil, err
	}
	a.raw = rawapi.New(client.AdminBaseURL(), cred.Token, cred.JWT, cred.SiteID, nil)
	return a.raw, nil
}

// anonRawClient 无凭据的 admin 客户端（login 链路：还没有 token 就要调 /auth/*）。
//
// 基地址同样走 pkg/api 的 deriveBaseURLs（api.New 不要求凭据），四种写法口径一致。
func (a *appCtx) anonRawClient() (*rawapi.Client, error) {
	base, err := a.adminBaseURL()
	if err != nil {
		return nil, err
	}
	return rawapi.New(base, "", "", "", nil), nil
}

// baseURL 解析 base_url：--base-url > CONTFUL_BASE_URL > 配置文件 > 报错。
func (a *appCtx) baseURL() (string, error) {
	file, err := a.loadFile()
	if err != nil {
		return "", err
	}
	base := firstNonEmptyStr(a.flags.BaseURL, a.env.BaseURL, file.BaseURL)
	if base == "" {
		return "", output.UsageErrorf("base_url is required: pass --base-url, set %s, or run `contful init`",
			config.EnvBaseURL)
	}
	return base, nil
}

// adminBaseURL 只由 base_url 推导出 admin 侧基地址（不依赖凭据）。
func (a *appCtx) adminBaseURL() (string, error) {
	base, err := a.baseURL()
	if err != nil {
		return "", err
	}
	return api.New(api.Options{BaseURL: base}).AdminBaseURL(), nil
}

// checkSiteConflict 在走 rawapi（pkg/api 之外）的写请求前，本地复算一次站点冲突。
//
// pkg/api 的 checkSiteConflict 是私有的，只对 pkg/api 自己的请求生效；
// 这里用 TokenInfo 学到的 token 站点（Client.TokenSiteID）做同一判定，
// 保证「--site 冲突不发请求」这条约定对所有路径都成立（arch §5.4）。
func (a *appCtx) checkSiteConflict(ctx context.Context) error {
	cred, err := a.credential()
	if err != nil {
		return err
	}
	if cred.Token == "" || cred.SiteID == "" {
		return nil
	}
	client, err := a.apiClient()
	if err != nil {
		return err
	}
	tokenSite := client.TokenSiteID()
	if tokenSite == "" {
		// 还没调过 /tokens/self → 先学一次 token 绑定站点（失败不阻塞，交给服务端兜底）
		if _, err := client.TokenInfo(ctx); err != nil {
			return nil
		}
		tokenSite = client.TokenSiteID()
	}
	if tokenSite == "" {
		return nil
	}
	if !strings.EqualFold(tokenSite, cred.SiteID) {
		return &api.SiteConflictError{Site: cred.SiteID, TokenSite: tokenSite}
	}
	return nil
}

// mode 解析输出模式。
func (a *appCtx) mode() (output.Mode, error) {
	cred, err := a.credential()
	if err != nil {
		return output.ModeTable, err
	}
	return output.ParseMode(cred.Output)
}

// render 按模式输出结果到 stdout。
func (a *appCtx) render(data any) error {
	mode, err := a.mode()
	if err != nil {
		return err
	}
	return output.Render(a.out, data, mode)
}

// context 取命令上下文（cobra 的 cmd.Context() 可能为 nil）。
func (a *appCtx) context(cmd *cobra.Command) context.Context {
	if cmd != nil {
		if ctx := cmd.Context(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

// ----------------------------------------------------------------------------
// 入口
// ----------------------------------------------------------------------------

// Execute 执行 `contful`，返回进程退出码（main 直接 os.Exit）。
func Execute() int { return execute(os.Args[1:], nil) }

// ExecuteMCP 执行 `contful-mcp` 薄壳（等价 `contful mcp serve`，arch U10）。
func ExecuteMCP() int { return execute([]string{"mcp", "serve"}, nil) }

// execute 组装命令树并跑一次（setup 为 nil 时用生产上下文；测试可注入）。
//
// 顺序很关键：先 NewRootCmd（flag 注册时会把默认值写进 app），再 setup
// （否则测试注入的 flag 会被注册期的默认值覆盖），最后 SetArgs/Execute。
func execute(args []string, setup func(*appCtx)) int {
	app := newAppCtx()
	root := NewRootCmd(app)
	if setup != nil {
		setup(app)
	}
	// out/errOut 要在 setup 之后再绑一次：cobra 的 help/usage 走 OutOrStdout()，
	// 测试注入的 writer 必须在这里生效（注册期绑的是生产 writer）
	root.SetOut(app.out)
	root.SetErr(app.errOut)
	root.SetArgs(args)

	err := root.Execute()
	if err == nil {
		return output.ExitOK
	}
	err = classifyCobraError(err)
	output.Errorf(app.errOut, err)
	return output.ExitCode(err)
}

// classifyCobraError 把 cobra 自己产生的用法错误（未知命令 / 未知 flag）归到退出码 2。
func classifyCobraError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, output.ErrUsage) {
		return err
	}
	var apiErr *api.ApiError
	if errors.As(err, &apiErr) {
		return err
	}
	msg := err.Error()
	for _, prefix := range []string{
		"unknown command", "unknown flag", "unknown shorthand flag",
		"flag needs an argument", "invalid argument", "bad flag syntax",
		"required flag", `invalid argument "`,
	} {
		if strings.HasPrefix(msg, prefix) {
			return output.UsageErrorf("%s", msg)
		}
	}
	return err
}

// NewRootCmd 组装命令树（导出版本便于测试与文档生成）。
func NewRootCmd(a *appCtx) *cobra.Command {
	root := &cobra.Command{
		Use:           "contful",
		Short:         "Contful CLI —— 内容、模型与资源管理",
		Long:          "contful 是 Contful 社区版的命令行工具：init/config/status、schema、entry、asset，以及 pull/push（Git 工作流）与 mcp serve。",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	root.SetOut(a.out)
	root.SetErr(a.errOut)

	pf := root.PersistentFlags()
	pf.StringVar(&a.flags.BaseURL, "base-url", "", "站点根地址（https://host 或 .../admin/api/v1）；env CONTFUL_BASE_URL")
	pf.StringVar(&a.flags.Token, "token", "", "API Token（ctf_ 前缀）；env CONTFUL_TOKEN")
	pf.StringVar(&a.flags.SiteID, "site", "", "站点 ID（X-Site-ID）；env CONTFUL_SITE_ID；Token 通道可缺省")
	pf.StringVar(&a.flags.Output, "output", "", "输出模式：table（默认）| json")
	pf.BoolVar(&a.flags.JSON, "json", false, "等价于 --output json（只输出 data 字段）")
	pf.StringVar(&a.configPath, "config", a.configPath, "配置文件路径（默认 ~/.contful/config.yaml）")

	root.AddCommand(
		newInitCmd(a),
		newConfigCmd(a),
		newStatusCmd(a),
		newLoginCmd(a),
		newLogoutCmd(a),
		newSchemaCmd(a),
		newEntryCmd(a),
		newAssetCmd(a),
		newPullCmd(a),
		newPushCmd(a),
		newMCPCmd(a),
	)
	return root
}

// ----------------------------------------------------------------------------
// 参数校验（返回用法错误 → 退出码 2）
// ----------------------------------------------------------------------------

// exactArgs 恰好 n 个位置参数。
func exactArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return output.UsageErrorf("%s 需要 %d 个参数，实际 %d 个（--help 看用法）",
				cmd.CommandPath(), n, len(args))
		}
		return nil
	}
}

// rangeArgs 位置参数个数在 [min, max] 之间。
func rangeArgs(min, max int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < min || len(args) > max {
			return output.UsageErrorf("%s 需要 %d~%d 个参数，实际 %d 个（--help 看用法）",
				cmd.CommandPath(), min, max, len(args))
		}
		return nil
	}
}

// firstNonEmptyStr 返回第一个非空（trim 后）字符串。
func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// requireFlag 必填 flag 的显式校验（比 cobra 的 MarkFlagRequired 文案更清楚，且退出码 2）。
func requireFlag(name, value string) error {
	if strings.TrimSpace(value) != "" {
		return nil
	}
	return output.UsageErrorf("缺少必填参数 --%s", name)
}
