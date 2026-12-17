// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/config"
	"github.com/contful/contful/cli/internal/output"
)

// initOptions init 的私有选项（其余参数走全局 flag：--base-url / --token / --site）。
type initOptions struct {
	// noVerify 只写配置，不立即调 status 验证连通性。
	noVerify bool
	// force 覆盖已有配置时不再确认。
	force bool
}

// newInitCmd contful init —— 交互写入 ~/.contful/config.yaml，结束立刻调 status 验证（PRD §8.1）。
func newInitCmd(a *appCtx) *cobra.Command {
	opts := &initOptions{}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "初始化配置（交互写入 ~/.contful/config.yaml 并验证连通性）",
		Long: "交互式写入配置文件（base_url / token / site_id / output）。\n" +
			"已存在的值会作为默认值显示，直接回车即保留；结束会立刻调用 `status` 验证连通性与 scope。",
		Args: exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runInit(a.context(c), a, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.noVerify, "no-verify", false, "只写配置，不调用 status 验证")
	cmd.Flags().BoolVar(&opts.force, "force", false, "覆盖已有配置时不再询问")
	return cmd
}

// runInit 执行初始化。
func runInit(ctx context.Context, a *appCtx, opts *initOptions) error {
	if opts == nil {
		opts = &initOptions{}
	}
	file, err := a.loadFile()
	if err != nil {
		return err
	}
	existing := file.BaseURL != "" || file.Token != "" || file.AccessToken != ""

	fmt.Fprintln(a.out, "Contful CLI 初始化（直接回车 = 采用方括号里的默认值）")

	// base_url：flag/env > 已存配置 > 提示
	baseURL := firstNonEmptyStr(a.flags.BaseURL, a.env.BaseURL, file.BaseURL)
	baseURL = a.readLine("站点地址 base_url（如 https://cms.example.com）", baseURL)
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return output.UsageErrorf("base_url 不能为空")
	}

	// token：flag/env > 已存配置 > 提示
	token := firstNonEmptyStr(a.flags.Token, a.env.Token, file.Token)
	token = a.readLine("API Token（ctf_ 前缀，Console → API Token 里签发）", token)

	// site_id：flag/env > 已存配置 > 提示（可留空 = 用 token 绑定站点）
	siteID := firstNonEmptyStr(a.flags.SiteID, a.env.SiteID, file.SiteID)
	siteID = a.readLine("站点 ID site_id（可留空 = 用 token 绑定站点）", siteID)

	if token == "" && file.AccessToken == "" {
		return output.UsageErrorf("至少需要一个凭据：API Token（--token / 上面的提示）或先 `contful login`")
	}
	if existing && !opts.force {
		// 默认值是 "n"：直接回车 = 不覆盖（与提示文案 (y/N) 一致）。
		// 覆盖已有配置必须显式打 y 或加 --force —— 误按回车不该把 token 冲掉。
		answer := strings.ToLower(a.readLine(fmt.Sprintf("将覆盖现有配置 %s，继续？(y/N)", a.configPath), "n"))
		if answer != "y" && answer != "yes" {
			return output.UsageErrorf("已取消（未修改配置）")
		}
	}

	next := &config.File{
		BaseURL:      baseURL,
		Token:        token,
		SiteID:       siteID,
		Output:       file.Output,
		Email:        file.Email,
		AccessToken:  file.AccessToken,
		RefreshToken: file.RefreshToken,
	}
	if next.Output == "" {
		next.Output = config.OutputTable
	}
	if err := a.saveFile(next); err != nil {
		return err
	}
	// 保存后重置凭据缓存，让 status 用新配置
	a.cred = nil
	a.client = nil
	a.raw = nil

	fmt.Fprintf(a.out, "配置已写入 %s\n", a.configPath)
	if opts.noVerify {
		return nil
	}
	// init 结束立刻调 status 验证连通与 scope（PRD §8.1）
	fmt.Fprintln(a.out, "—— 验证连通性 ——")
	return runStatus(ctx, a, &statusOptions{})
}
