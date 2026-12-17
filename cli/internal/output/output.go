// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// Package output 统一 CLI 的输出与退出码（PRD §8.3 / arch §15.1 E4 Review 关注 ②③）。
//
// 两条硬约定：
//
//  1. `--output json`（等价 `--json`）**只输出 data 字段**，不带 {code,msg,data} 信封
//     —— 信封已由 pkg/api 拆掉，这里把拿到的载荷原样序列化；
//  2. 退出码：0 成功 / 1 业务错误（4xx）/ 2 用法错误 / 3 网络或 5xx；
//     错误文案统一 `HTTP <status> <msg>`，绝不简写成 "forbidden"（msg 是服务端
//     写给调用方的可操作文案，arch §3.4）。
package output

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"

	"github.com/contful/contful/pkg/api"
)

// 进程退出码（PRD §8.3）。
const (
	// ExitOK 成功。
	ExitOK = 0
	// ExitBusiness 业务错误（4xx / 本地凭据问题）。
	ExitBusiness = 1
	// ExitUsage 用法错误（参数 / flag / 配置键非法）。
	ExitUsage = 2
	// ExitNetwork 网络故障或服务端 5xx。
	ExitNetwork = 3
)

// ErrUsage 用法 / 配置错误的哨兵（errors.Is 判定 → 退出码 2）。
var ErrUsage = errors.New("usage error")

// UsageErrorf 构造一个用法错误（自动带上 ErrUsage 哨兵）。
func UsageErrorf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUsage, fmt.Sprintf(format, args...))
}

// Mode 输出模式。
type Mode string

const (
	// ModeTable 人读表格（默认）。
	ModeTable Mode = "table"
	// ModeJSON 机器读 JSON（只给 data）。
	ModeJSON Mode = "json"
)

// ParseMode 校验并归一化输出模式；空串 → table。
func ParseMode(raw string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ModeTable):
		return ModeTable, nil
	case string(ModeJSON):
		return ModeJSON, nil
	default:
		return "", UsageErrorf("unknown output mode %q (want table or json)", raw)
	}
}

// Tabular 能给出表格形态的结果。
//
// JSON 模式不会调用 Tabular()（JSON 直接序列化原对象），所以对象本身
// （api.Schema / api.Entry …）无需为 JSON 做任何适配。
type Tabular interface {
	// Tabular 返回表头与数据行（行内列数应等于表头列数）。
	Tabular() (headers []string, rows [][]string)
}

// Render 把结果写到 w。
//
//   - json 模式：MarshalIndent 原样输出（不带信封；调用方传进来的就是 data）；
//   - table 模式：Tabular → 对齐表格；string → 原样一行；其余 → 退化成 JSON（仍可读）。
func Render(w io.Writer, data any, mode Mode) error {
	if w == nil {
		return errors.New("output: nil writer")
	}
	if mode == ModeJSON {
		return writeJSON(w, data)
	}
	switch v := data.(type) {
	case nil:
		return nil
	case string:
		_, err := fmt.Fprintln(w, v)
		return err
	case Tabular:
		headers, rows := v.Tabular()
		return writeTable(w, headers, rows)
	default:
		return writeJSON(w, data)
	}
}

// writeJSON 缩进 JSON + 换行（脚本管道友好：结尾一定有换行）。
func writeJSON(w io.Writer, data any) error {
	payload, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("output: encode json: %w", err)
	}
	_, err = fmt.Fprintf(w, "%s\n", payload)
	return err
}

// writeTable 用 tabwriter 渲染对齐表格（空表只打印表头 + 一行提示）。
func writeTable(w io.Writer, headers []string, rows [][]string) error {
	if len(headers) == 0 {
		// 无表头（例如只返回一行字符串）→ 逐行输出
		for _, row := range rows {
			if _, err := fmt.Fprintln(w, strings.Join(row, "\t")); err != nil {
				return err
			}
		}
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, strings.Join(headers, "\t")); err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(tw, strings.Join(row, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// Mask 把敏感串收成「前缀…」形态（token 展示用；长度不足时全遮）。
func Mask(secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "(none)"
	}
	const keep = 8
	if len(secret) <= keep {
		return strings.Repeat("*", len(secret))
	}
	return secret[:keep] + "…"
}

// Errorf 打印错误。**绝不**把服务端 msg 改写成 "forbidden" 这类通用词。
//
// 三种形态：
//
//	*api.ApiError        → `HTTP 403 token lacks required scope: publish (required by entry:publish)`
//	*api.SiteConflictError → `site mismatch: --site <a> does not match ...`（本地拦截，未发请求）
//	其他                 → 原样一行
//
// 附加提示（hint）另起一行，不污染首行 —— 首行是可 grep 的契约。
func Errorf(w io.Writer, err error) {
	if w == nil || err == nil {
		return
	}

	var siteErr *api.SiteConflictError
	if errors.As(err, &siteErr) {
		fmt.Fprintf(w, "site mismatch: --site %s does not match the site this token is bound to (%s)\n",
			siteErr.Site, siteErr.TokenSite)
		fmt.Fprintln(w, "hint: 去掉 --site / CONTFUL_SITE_ID 即使用 token 绑定站点（请求未发出）")
		return
	}

	var apiErr *api.ApiError
	if errors.As(err, &apiErr) {
		msg := apiErr.Msg
		if msg == "" {
			msg = http.StatusText(apiErr.Status)
		}
		fmt.Fprintf(w, "HTTP %d %s\n", apiErr.Status, msg)
		switch {
		case apiErr.IsSiteConflict():
			fmt.Fprintln(w, "hint: 不要传与 token 绑定站点不同的 --site")
		case apiErr.RequiredScope() != "":
			fmt.Fprintf(w, "hint: 这张 token 缺 %s scope，需要重新签发带该 scope 的 token\n", apiErr.RequiredScope())
		case apiErr.IsAuth():
			fmt.Fprintln(w, "hint: token 无效或已过期，检查 --token / CONTFUL_TOKEN 或重新 `contful init`")
		}
		return
	}

	fmt.Fprintln(w, err.Error())
}

// ExitCode 把错误映射为进程退出码（PRD §8.3）。
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	if errors.Is(err, ErrUsage) {
		return ExitUsage
	}
	var apiErr *api.ApiError
	if errors.As(err, &apiErr) {
		if apiErr.Status >= http.StatusInternalServerError {
			return ExitNetwork
		}
		return ExitBusiness
	}
	var siteErr *api.SiteConflictError
	if errors.As(err, &siteErr) {
		return ExitBusiness
	}
	if IsNetworkError(err) {
		return ExitNetwork
	}
	return ExitBusiness
}

// IsNetworkError 判定是否为网络层故障（连接失败 / 超时 / DNS，而非服务端响应）。
func IsNetworkError(err error) bool {
	if err == nil {
		return false
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "context deadline exceeded")
}
