// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// Package rawapi 是 CLI 内部的最小 HTTP 客户端，**只**用于 pkg/api 尚未覆盖的端点：
//
//   - schema 写侧（POST/PUT/DELETE /content/schemas、字段的增删改）——`contful schema import`；
//   - 登录链路（GET /auth/public/key、POST /auth/login、POST /auth/mfa/verify）——`contful login`。
//
// 为什么不把这些方法加进 pkg/api：pkg/api（E3）已交付并冻结，E4 的硬约束是"不改 pkg/api"。
// 本包刻意与 pkg/api 保持**同一套语义**（信封 {code,msg,data}、只看 HTTP status 分支、
// msg 原样透出、错误类型复用 *api.ApiError），这样上层错误处理无需区分二者：
//
//	status >= 400           → &api.ApiError{Status, Code, Msg, Data}
//	2xx + 信封              → data 反序列化到 out
//	2xx + 非信封 / 空 body  → 忽略（out 保持零值）
//
// base URL 仍由 pkg/api 的 deriveBaseURLs 推导（调用方传 api.Client.AdminBaseURL()），
// 保证 `https://host` / `.../admin` / `.../admin/api/v1` / `.../api/v1` 四种写法口径一致。
package rawapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/contful/contful/pkg/api"
)

const (
	// DefaultTimeout 默认超时（与 pkg/api 一致）。
	DefaultTimeout = 30 * time.Second
	// maxResponseBytes 响应体上限（8 MiB，与 pkg/api 一致）。
	maxResponseBytes = 8 << 20
	// UserAgent CLI 默认 UA。
	UserAgent = "contful-cli/1.9.0"
)

// Client 直连 admin API 的客户端（零第三方依赖，仅标准库）。
type Client struct {
	baseURL string // admin 侧基地址（含 /admin/api/v1）
	token   string // API Token（ctf_ 前缀），可空
	jwt     string // 会话 JWT，可空
	siteID  string // X-Site-ID，可空
	http    *http.Client
}

// New 构造客户端。adminBaseURL 应为 api.Client.AdminBaseURL() 的返回值。
func New(adminBaseURL, token, jwt, siteID string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: DefaultTimeout}
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(adminBaseURL), "/"),
		token:   strings.TrimSpace(token),
		jwt:     strings.TrimSpace(jwt),
		siteID:  strings.TrimSpace(siteID),
		http:    hc,
	}
}

// Get / Post / Put / Delete 是 Do 的语法糖。
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

func (c *Client) Post(ctx context.Context, path string, in, out any) error {
	return c.Do(ctx, http.MethodPost, path, in, out)
}

func (c *Client) Put(ctx context.Context, path string, in, out any) error {
	return c.Do(ctx, http.MethodPut, path, in, out)
}

func (c *Client) Delete(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodDelete, path, nil, out)
}

// Do 发一次请求。path 必须以 "/" 开头（拼在 admin 基地址之后）。
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	if c.baseURL == "" {
		return fmt.Errorf("api: admin base URL is empty (check base_url)")
	}

	var body io.Reader
	contentType := ""
	if in != nil {
		payload, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("api: marshal %s %s request: %w", method, path, err)
		}
		body = strings.NewReader(string(payload))
		contentType = "application/json"
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return fmt.Errorf("api: build %s %s: %w", method, path, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	if cred := c.credential(); cred != "" {
		req.Header.Set("Authorization", "Bearer "+cred)
	}
	if c.siteID != "" {
		req.Header.Set("X-Site-ID", c.siteID)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// 保留 *url.Error 包装（output.IsNetworkError 靠它判网络故障 → 退出码 3）
		return fmt.Errorf("api: %s %s: %w", method, path, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
		_ = resp.Body.Close()
	}()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("api: read response of %s %s: %w", method, path, err)
	}
	return decodeEnvelope(resp.StatusCode, raw, out)
}

// credential 生效的 Bearer 凭据（Token 优先于 JWT，与 pkg/api 同语义）。
func (c *Client) credential() string {
	if c.token != "" {
		return c.token
	}
	return c.jwt
}

// envelope admin 的统一响应信封（与 pkg/api/errors.go 同构）。
type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// decodeEnvelope 把响应翻译成 (out, error)，语义与 pkg/api/errors.go:decodeEnvelope 一致。
func decodeEnvelope(status int, raw []byte, out any) error {
	trimmed := strings.TrimSpace(string(raw))

	var env envelope
	decoded := false
	if trimmed != "" {
		if err := json.Unmarshal(raw, &env); err == nil {
			decoded = true
		}
	}

	if status >= http.StatusBadRequest {
		apiErr := &api.ApiError{Status: status}
		if decoded {
			apiErr.Code = env.Code
			apiErr.Msg = env.Msg
			apiErr.Data = env.Data
		}
		if apiErr.Msg == "" {
			if trimmed != "" {
				apiErr.Msg = trimText(trimmed, 512)
			} else {
				apiErr.Msg = http.StatusText(status)
			}
		}
		return apiErr
	}

	if !decoded || out == nil {
		return nil
	}
	data := strings.TrimSpace(string(env.Data))
	if data == "" || data == "null" {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("api: decode response: %w", err)
	}
	return nil
}

// trimText 截断过长文本（保留头部）。
func trimText(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
