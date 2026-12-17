// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/contful/contful/cli/internal/output"
)

// statusOptions status 的选项（零值 = 默认行为，避免 flag 注册期把默认值覆盖成 false）。
type statusOptions struct {
	// skipSchemas 跳过 list_schemas 探活（schemas 数是 status 的输出项之一，默认要探）。
	skipSchemas bool
}

// statusResult status 的结构化输出（--output json 直接输出它 = data 字段）。
type statusResult struct {
	// BaseURL 配置的站点根地址。
	BaseURL string `json:"base_url"`
	// AdminAPI / OpenAPI 推导后的两个基地址（pkg/api 的 deriveBaseURLs 结果）。
	AdminAPI string `json:"admin_api"`
	OpenAPI  string `json:"openapi"`
	// AuthMode token | jwt。
	AuthMode string `json:"auth_mode"`
	// SiteID 生效站点：优先本次配置的 --site，否则 token 绑定站点。
	SiteID string `json:"site_id"`
	// TokenPrefix token 前 8 位（不打印明文）。
	TokenPrefix string `json:"token_prefix"`
	// TokenName / TokenStatus / ExpiresTime 来自 GET /tokens/self。
	TokenName   string   `json:"token_name,omitempty"`
	TokenStatus string   `json:"token_status,omitempty"`
	ExpiresTime *string  `json:"expires_time"`
	Scopes      []string `json:"scopes"`
	// Schemas 站点下的内容模型数量（list_schemas?page_size=1 的 total）。
	Schemas int64 `json:"schemas"`
	// Notes 给人和脚本都看得到的提示（如 JWT 模式拿不到 scopes）。
	Notes []string `json:"notes,omitempty"`
}

// Tabular 实现 output.Tabular。
func (r *statusResult) Tabular() ([]string, [][]string) {
	scopes := "(none)"
	if len(r.Scopes) > 0 {
		scopes = strings.Join(r.Scopes, ",")
	}
	siteID := r.SiteID
	if siteID == "" {
		siteID = "(token 绑定站点)"
	}
	rows := [][]string{
		{"BASE_URL", r.BaseURL},
		{"ADMIN_API", r.AdminAPI},
		{"OPENAPI", r.OpenAPI},
		{"AUTH", r.AuthMode},
		{"SITE_ID", siteID},
		{"TOKEN", r.TokenPrefix},
		{"SCOPES", scopes},
		{"SCHEMAS", fmt.Sprintf("%d", r.Schemas)},
	}
	if r.TokenName != "" {
		rows = append(rows, []string{"TOKEN_NAME", r.TokenName})
	}
	if r.TokenStatus != "" {
		rows = append(rows, []string{"TOKEN_STATUS", r.TokenStatus})
	}
	if r.ExpiresTime != nil {
		rows = append(rows, []string{"EXPIRES_TIME", *r.ExpiresTime})
	} else if r.AuthMode == "token" {
		rows = append(rows, []string{"EXPIRES_TIME", "(never)"})
	}
	for _, note := range r.Notes {
		rows = append(rows, []string{"NOTE", note})
	}
	return []string{"ITEM", "VALUE"}, rows
}

// newStatusCmd contful status（PRD §8.1）。
func newStatusCmd(a *appCtx) *cobra.Command {
	opts := &statusOptions{}
	cmd := &cobra.Command{
		Use:   "status",
		Short: "查看当前配置与连通性（base_url / site_id / token 前缀 / scopes / schemas 数）",
		Long: "探活顺序：GET /tokens/self（拿 scopes 与 token 绑定站点）→ GET /content/schemas?page_size=1（拿模型数量）。\n" +
			"JWT 模式下 /tokens/self 不适用（服务端 400），因此只探活 schemas 并在 notes 里说明。",
		Args: exactArgs(0),
		RunE: func(c *cobra.Command, args []string) error {
			return runStatus(a.context(c), a, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.skipSchemas, "no-schemas", false, "跳过 list_schemas 探活")
	return cmd
}

// runStatus 执行 status。
func runStatus(ctx context.Context, a *appCtx, opts *statusOptions) error {
	if opts == nil {
		opts = &statusOptions{}
	}
	cred, err := a.credential()
	if err != nil {
		return err
	}
	client, err := a.apiClient()
	if err != nil {
		return err
	}

	result := &statusResult{
		BaseURL:  cred.BaseURL,
		AdminAPI: client.AdminBaseURL(),
		OpenAPI:  client.OpenAPIBaseURL(),
		SiteID:   cred.SiteID,
		Scopes:   []string{},
	}

	switch {
	case cred.Token != "":
		result.AuthMode = "token"
		result.TokenPrefix = output.Mask(cred.Token)
		self, err := client.TokenInfo(ctx)
		if err != nil {
			return err
		}
		result.TokenName = self.Name
		result.TokenStatus = self.Status
		result.ExpiresTime = self.ExpiresTime
		if len(self.Scopes) > 0 {
			result.Scopes = self.Scopes
		}
		// token 绑定站点是权威值：未显式给 --site 时用它
		if result.SiteID == "" {
			result.SiteID = self.SiteID
		} else if !strings.EqualFold(result.SiteID, self.SiteID) {
			// 不在这里报错（下一个请求会被 pkg/api 本地拦下），但要让用户看见
			result.Notes = append(result.Notes,
				fmt.Sprintf("--site %s 与 token 绑定站点 %s 不一致：后续请求会在本地被拦下", result.SiteID, self.SiteID))
		}
		if !self.Active() {
			result.Notes = append(result.Notes, "token 状态不是 active（已撤销 / 已过期）")
		}
	case cred.JWT != "":
		result.AuthMode = "jwt"
		result.TokenPrefix = "(jwt session)"
		result.Notes = append(result.Notes,
			"当前用 JWT 会话鉴权：/tokens/self 只适用于 API Token，因此拿不到 scope 列表")
		if cred.SiteID == "" {
			result.Notes = append(result.Notes, "JWT 通道必须显式指定 --site / CONTFUL_SITE_ID")
		}
	}

	if !opts.skipSchemas {
		page, err := client.Schemas.List(ctx, 1, 1)
		if err != nil {
			return err
		}
		result.Schemas = page.Total
	}

	if mode, err := a.mode(); err == nil && mode == output.ModeJSON {
		return output.Render(a.out, result, mode)
	}
	return output.Render(a.out, result, output.ModeTable)
}
