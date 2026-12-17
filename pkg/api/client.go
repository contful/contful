// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

// Package api 是 Contful 的共享 HTTP 客户端（v1.9，arch §12.2 / T07）。
//
// 两个消费方：CLI（E4）与 MCP Server（E5）。设计约束：
//
//   - 零第三方依赖（只标准库），CLI 用 replace 引本 module 时不传染依赖面；
//   - 不依赖 admin / openapi 的 internal 包（编译期也不允许，见 types.go 注释）；
//   - 错误文案**原样透出**服务端 msg（arch §3.4）—— 那是写给 LLM 看的可操作文案；
//   - 分支只看 HTTP Status，不看信封里的 code（两端 code 语义不同）。
//
// 用法：
//
//	c := api.New(api.Options{BaseURL: "https://cms.example.com", Token: "ctf_xxx"})
//	self, err := c.TokenInfo(ctx)        // 启动自检：拿到 scopes 再裁剪能力
//	page, err := c.Entries.List(ctx, api.ListEntriesQuery{SchemaID: self.ScopeSchema…})
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTimeout 默认 HTTP 超时。
	DefaultTimeout = 30 * time.Second
	// DefaultUserAgent 默认 User-Agent。
	DefaultUserAgent = "contful-go-client/1.9.0"
	// maxResponseBytes 响应体读取上限（8 MiB），防止超大响应把内存打爆。
	maxResponseBytes = 8 << 20
)

// adminAPIPrefix admin 侧的 API 前缀。
const adminAPIPrefix = "/admin/api/v1"

// openAPIPrefix 开放 API 的前缀（v1.9 客户端只做 baseURL 推导，尚无方法用到）。
const openAPIPrefix = "/api/v1"

// Options 客户端构造参数（arch §15.1 E3 关键签名）。
type Options struct {
	// BaseURL 站点根地址，例如 "https://cms.example.com"。
	//
	// 允许三种写法（baseURL 推导规则见 deriveBaseURLs）：
	//
	//	"https://host"                  → admin=https://host/admin/api/v1  openapi=https://host/api/v1
	//	"https://host/admin"            → admin=https://host/admin/api/v1  openapi=https://host/api/v1
	//	"https://host/admin/api/v1"     → 按字面用；openapi 反推回 https://host/api/v1
	//	"https://host/api/v1"           → 按字面用；admin 反推回 https://host/admin/api/v1
	BaseURL string
	// Token API Token（ctf_ 前缀）。与 JWT 同时给时 **Token 优先**。
	Token string
	// JWT 会话令牌（登录后拿到的 access_token）。Token 通道不可用时用。
	JWT string
	// SiteID 站点 ID，注入 X-Site-ID。
	//
	// Token 通道**可缺省**：服务端会用 token 绑定的站点回填（arch §5.4）。
	// JWT 通道必填（服务端缺它返回 400 "X-Site-ID header is required"）。
	SiteID string
	// HTTPClient 自定义 client；nil → 用 Timeout 新建一个。
	HTTPClient *http.Client
	// UserAgent 自定义 UA；空 → DefaultUserAgent。
	UserAgent string
	// Timeout 仅在 HTTPClient == nil 时生效；<=0 → DefaultTimeout。
	Timeout time.Duration
}

// Client Contful API 客户端。零值不可用，必须经 New 构造。
//
// **并发契约**：`*Client` 可被多个 goroutine 并发使用（MCP server 是并发服务端，
// 共用同一个 client）。实现上：
//
//   - 构造期字段（adminBaseURL / openAPIBaseURL / token / jwt / http / userAgent /
//     configErr / 四个 *Service）在 New 之后**只读**，无需加锁；
//   - 两个运行期可变字段 siteID / tokenSiteID 由 mu 保护（SetSiteID / TokenInfo
//     会写，applyAuth / checkSiteConflict 会读）；
//   - 锁只在取快照的那几行持有，**绝不跨越网络调用**（不会出现持锁等 IO）。
type Client struct {
	adminBaseURL   string
	openAPIBaseURL string

	token string
	jwt   string

	// mu 保护 siteID / tokenSiteID（唯一两个可变字段）。
	mu     sync.RWMutex
	siteID string

	// tokenSiteID 由 TokenInfo 学到的「这张 token 绑定的站点」。
	// 用途：本地拦截 `--site` 与 token 站点冲突（arch §5.4，省一次 403 往返）。
	tokenSiteID string

	http      *http.Client
	userAgent string

	// configErr 构造期发现的配置错误（BaseURL 为空等）。
	// 不在 New 里 panic：构造失败也要能让调用方拿到可读错误，且签名保持
	// New(Options) *Client（arch §15.1 定稿签名）。
	configErr error

	// 资源方法（arch §11 类图：Client.Schemas / .Entries / .Assets / .Tokens）
	Schemas *SchemasService
	Entries *EntriesService
	Assets  *AssetsService
	Tokens  *TokensService
}

// New 构造客户端。BaseURL 非法时仍返回可用对象，但任何请求都会报该配置错误。
func New(opts Options) *Client {
	adminBase, openAPIBase, configErr := deriveBaseURLs(opts.BaseURL)

	c := &Client{
		adminBaseURL:   adminBase,
		openAPIBaseURL: openAPIBase,
		token:          strings.TrimSpace(opts.Token),
		jwt:            strings.TrimSpace(opts.JWT),
		siteID:         strings.TrimSpace(opts.SiteID),
		http:           opts.HTTPClient,
		userAgent:      strings.TrimSpace(opts.UserAgent),
		configErr:      configErr,
	}
	if c.userAgent == "" {
		c.userAgent = DefaultUserAgent
	}
	if c.http == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		c.http = &http.Client{Timeout: timeout}
	}

	c.Schemas = &SchemasService{client: c}
	c.Entries = &EntriesService{client: c}
	c.Assets = &AssetsService{client: c}
	c.Tokens = &TokensService{client: c}
	return c
}

// AdminBaseURL admin API 的基地址（推导后），如 https://host/admin/api/v1。
func (c *Client) AdminBaseURL() string { return c.adminBaseURL }

// OpenAPIBaseURL 开放 API 的基地址（推导后），如 https://host/api/v1。
func (c *Client) OpenAPIBaseURL() string { return c.openAPIBaseURL }

// SiteID 当前配置的站点 ID（可能为空：Token 通道由服务端回填）。并发安全。
func (c *Client) SiteID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.siteID
}

// TokenSiteID 由 TokenInfo 学到的 token 绑定站点（未调用过 TokenInfo 时为空）。并发安全。
func (c *Client) TokenSiteID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.tokenSiteID
}

// siteSnapshot 一次性取两个可变字段的一致快照（避免两次 RLock 之间被改）。
func (c *Client) siteSnapshot() (siteID, tokenSiteID string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.siteID, c.tokenSiteID
}

// deriveBaseURLs 从 Options.BaseURL 推导出 (adminBase, openAPIBase)。
//
// 规则（顺序即优先级）：
//
//	""                             → 配置错误（错误信息里给出示例）
//	".../admin/api/v1"             → admin 字面；openapi 换前缀
//	".../api/v1"                   → openapi 字面；admin 换前缀
//	".../admin"                    → admin 补 /api/v1；openapi 换前缀
//	其他（含 "/"、含 "?query"）      → admin 补 /admin/api/v1；openapi 补 /api/v1
//
// 末尾斜杠会被裁剪；BaseURL 自带 query 会被丢弃（不支持，返回配置错误）。
func deriveBaseURLs(raw string) (admin, openAPI string, err error) {
	base := strings.TrimSpace(raw)
	if base == "" {
		return "", "", errors.New("api: BaseURL is required (e.g. https://cms.example.com)")
	}
	if i := strings.IndexAny(base, "?#"); i >= 0 {
		return "", "", fmt.Errorf("api: BaseURL must not contain %q (got %q)", base[i:i+1], base)
	}
	base = strings.TrimRight(base, "/")

	switch {
	case strings.HasSuffix(base, adminAPIPrefix):
		admin = base
		openAPI = strings.TrimSuffix(base, adminAPIPrefix) + openAPIPrefix
	case strings.HasSuffix(base, openAPIPrefix):
		openAPI = base
		admin = strings.TrimSuffix(base, openAPIPrefix) + adminAPIPrefix
	case strings.HasSuffix(base, "/admin"):
		admin = base + "/api/v1"
		openAPI = strings.TrimSuffix(base, "/admin") + openAPIPrefix
	default:
		admin = base + adminAPIPrefix
		openAPI = base + openAPIPrefix
	}
	return admin, openAPI, nil
}

// ----------------------------------------------------------------------------
// 请求执行
// ----------------------------------------------------------------------------

// adminURL 拼 admin 侧绝对地址。path 必须以 "/" 开头。
func (c *Client) adminURL(path string) string {
	return c.adminBaseURL + path
}

// withQuery 把 url.Values 拼到 base 上（values 为空时原样返回）。
func withQuery(base string, values url.Values) string {
	if len(values) == 0 {
		return base
	}
	return base + "?" + values.Encode()
}

// doRequest 发请求并把响应翻译成 (data, error)。
//
//   - 站点冲突 / 配置错误在**发请求前**本地拦截（arch §5.4）；
//   - 非 2xx 一律映射成 *ApiError，msg 原样透出（errors.go decodeEnvelope）。
func (c *Client) doRequest(ctx context.Context, method, rawURL string, body io.Reader, contentType string) (json.RawMessage, error) {
	if c.configErr != nil {
		return nil, c.configErr
	}
	if err := c.checkSiteConflict(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, fmt.Errorf("api: build %s %s: %w", method, rawURL, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	c.applyAuth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("api: %s %s: %w", method, req.URL.Path, err)
	}
	defer func() {
		// 连接复用要求 body 读尽；decodeEnvelope 已读完，这里只需关闭。
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
		_ = resp.Body.Close()
	}()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("api: read response of %s %s: %w", method, req.URL.Path, err)
	}
	return decodeEnvelope(resp.StatusCode, raw)
}

// doJSON 发 JSON 请求并解析响应 data 到 out（out 可为 nil）。
//
// in 为 nil 时不发 body（GET / 无体 POST 都走这里）；out 为 nil 时丢弃 data。
func (c *Client) doJSON(ctx context.Context, method, rawURL string, in, out interface{}) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		payload, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("api: marshal %s %s request: %w", method, rawURL, err)
		}
		body = strings.NewReader(string(payload))
		contentType = "application/json"
	}

	data, err := c.doRequest(ctx, method, rawURL, body, contentType)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		// 空 data（DELETE / 无内容响应）：保持 out 为零值，不算错误。
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("api: decode %s %s response: %w", method, rawURL, err)
	}
	return nil
}

// get / post / put / delete 是各资源方法用的薄封装（都走 doJSON）。
func (c *Client) get(ctx context.Context, rawURL string, out interface{}) error {
	return c.doJSON(ctx, http.MethodGet, rawURL, nil, out)
}

func (c *Client) post(ctx context.Context, rawURL string, in, out interface{}) error {
	return c.doJSON(ctx, http.MethodPost, rawURL, in, out)
}

func (c *Client) put(ctx context.Context, rawURL string, in, out interface{}) error {
	return c.doJSON(ctx, http.MethodPut, rawURL, in, out)
}

func (c *Client) delete(ctx context.Context, rawURL string, in, out interface{}) error {
	return c.doJSON(ctx, http.MethodDelete, rawURL, in, out)
}

// clampPaging 归一化分页参数（与 admin 的默认值/dry 上限一致：page>=1，1<=size<=100）。
func clampPaging(page, size int) (int, int) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	return page, size
}

// pageQuery 拼分页 query（所有 List 方法共用，保证参数名一致：page / page_size）。
func pageQuery(page, size int) url.Values {
	page, size = clampPaging(page, size)
	return url.Values{
		"page":      {fmt.Sprint(page)},
		"page_size": {fmt.Sprint(size)},
	}
}

// joinCSV 把切片拼成逗号串（populate / ids 等参数形态）。
//
// 三条归一化规则：
//   - 空切片 → 空串（调用方据此决定「不发这个参数」）；
//   - 元素自身含逗号 → 丢弃：否则会伪造出额外字段，绕过服务端的字段数上限校验；
//   - 去重（保序）：服务端的 populate 上限按「字段数」算，重复项会白占配额。
func joinCSV(items []string) string {
	cleaned := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || strings.Contains(item, ",") || seen[item] {
			continue
		}
		seen[item] = true
		cleaned = append(cleaned, item)
	}
	return strings.Join(cleaned, ",")
}
