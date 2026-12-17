// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"fmt"
	"net/http"
	"strings"
)

// 本文件的职责（arch §12.2）：两种鉴权、X-Site-ID 注入、`--site` 冲突本地报错。

// AuthMode 当前生效的凭据类型。
type AuthMode string

const (
	// AuthNone 未配置凭据（请求会以匿名身份发出，服务端返回 401）。
	AuthNone AuthMode = ""
	// AuthToken API Token（ctf_ 前缀）→ admin 的 dualAuth 组。
	AuthToken AuthMode = "token"
	// AuthJWT 会话 JWT → 传统 protected 组。
	AuthJWT AuthMode = "jwt"
)

// AuthMode 当前会用哪种凭据。Token 优先于 JWT（两者同时配置时）。
func (c *Client) AuthMode() AuthMode {
	if c.token != "" {
		return AuthToken
	}
	if c.jwt != "" {
		return AuthJWT
	}
	return AuthNone
}

// authToken 生效的 Bearer 凭据原文（不含 "Bearer " 前缀）。
func (c *Client) authToken() string {
	if c.token != "" {
		return c.token
	}
	return c.jwt
}

// applyAuth 给请求挂鉴权头与站点头。
//
//   - Authorization: Bearer <token|jwt>（两者都走 Bearer，服务端按 ctf_ 前缀分派）
//   - X-Site-ID: <SiteID>（SiteID 为空则**不发**这个头 —— Token 通道由服务端回填，
//     JWT 通道服务端会返回 400 "X-Site-ID header is required"）
//
// 「不发头」与「发空值头」是两种不同行为，别看 `Header.Get` 的返回值区分
// （两者都返回 ""）：`TestAuthDispatch` 用 `_, ok := req.Header["X-Site-Id"]` 断言存在性。
func (c *Client) applyAuth(req *http.Request) {
	if cred := c.authToken(); cred != "" {
		req.Header.Set("Authorization", "Bearer "+cred)
	}
	// siteID 是运行期可变字段（SetSiteID 会写）→ 取 RLock 保护下的值
	if siteID, _ := c.siteSnapshot(); siteID != "" {
		req.Header.Set("X-Site-ID", siteID)
	}
}

// setTokenSite 记下 TokenInfo 学到的 token 绑定站点（内部用）。并发安全。
func (c *Client) setTokenSite(siteID string) {
	if siteID = strings.TrimSpace(siteID); siteID != "" {
		c.mu.Lock()
		c.tokenSiteID = siteID
		c.mu.Unlock()
	}
}

// SetSiteID 覆盖站点 ID（CLI 解析完 --site / CONTFUL_SITE_ID 后调用）。
// 与已学到的 token 站点冲突时，后续请求会在本地报错（见 checkSiteConflict）。
// 并发安全：可与正在进行的请求并发调用（下一次请求起生效）。
func (c *Client) SetSiteID(siteID string) {
	c.mu.Lock()
	c.siteID = strings.TrimSpace(siteID)
	c.mu.Unlock()
}

// SiteConflictError 本地拦截的站点冲突（**未发出请求**，arch §5.4）。
//
// 为什么不直接让服务端返回 403：既省一次往返，错误信息也更清楚
// （明确告诉调用方「--site 与这张 token 绑定的站点不一致，去掉 --site 即可」）。
type SiteConflictError struct {
	// Site 调用方配置的站点（--site / CONTFUL_SITE_ID）。
	Site string
	// TokenSite 这张 token 绑定的站点（来自 GET /tokens/self）。
	TokenSite string
}

// Error 实现 error。文案对齐服务端 §3.4 口径，便于日志/search 对齐。
func (e *SiteConflictError) Error() string {
	return fmt.Sprintf("site mismatch: --site %s does not match the site this token is bound to (%s)",
		e.Site, e.TokenSite)
}

// checkSiteConflict 在发请求前拦截 --site 与 token 站点冲突。
//
// 只在「token 通道 + 已配置 siteID + 已通过 TokenInfo 学到 token 站点」时才可能触发；
// JWT 通道与「token 通道但未给 --site」都不拦截（后者由服务端回填 token 站点）。
//
// 并发安全：两个字段取自同一次 RLock 快照（c.token 是构造期只读字段，无需加锁），
// 因此不会读到「A 的 siteID + B 的 tokenSiteID」这种撕裂组合。
func (c *Client) checkSiteConflict() error {
	if c.token == "" {
		return nil
	}
	siteID, tokenSiteID := c.siteSnapshot()
	if siteID == "" || tokenSiteID == "" {
		return nil
	}
	// UUID 大小写不敏感比较：服务端按 uuid.Parse 后等值比较
	if !strings.EqualFold(siteID, tokenSiteID) {
		return &SiteConflictError{Site: siteID, TokenSite: tokenSiteID}
	}
	return nil
}
