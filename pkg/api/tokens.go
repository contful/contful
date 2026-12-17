// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import "context"

// TokensService Token 自身元数据（v1.9 只有 /tokens/self 一个端点）。
//
// 为什么只有 self：/tokens* 的其余路由在 admin 的 JWT-only 组（arch §5.1），
// API Token 物理上不可达 —— 对 Token 通道来说，能读到「自己这张 token 有什么权限」
// 就够了（MCP 启动自检 + CLI status 都要它）。
type TokensService struct {
	client *Client
}

// Self GET /admin/api/v1/tokens/self —— 返回调用者自身 Token 的元数据（arch §8）。
//
// 成功时会顺手记下 out.SiteID，供后续 --site 冲突本地拦截（arch §5.4）。
//
// 可能的错误：
//   - 401：token 无效 / 过期 / 已撤销（msg 原样透出）
//   - 400 "this endpoint only applies to API token requests"：用的是 JWT
//     —— 这是**凭据类型用错**，不是没权限，所以服务端给 400 而非 403。
func (s *TokensService) Self(ctx context.Context) (*TokenSelf, error) {
	var out TokenSelf
	if err := s.client.get(ctx, s.client.adminURL("/tokens/self"), &out); err != nil {
		return nil, err
	}
	// 拿到 token 绑定站点 → 之后任何 --site 冲突都会在本地被拦下
	s.client.setTokenSite(out.SiteID)
	return &out, nil
}

// TokenInfo GET /admin/api/v1/tokens/self 的顶层便捷入口（arch §15.1 E3 关键签名）。
//
// 等价于 c.Tokens.Self(ctx)。MCP `serve` 的启动第一步、CLI `contful status` 都走它。
func (c *Client) TokenInfo(ctx context.Context) (*TokenSelf, error) {
	return c.Tokens.Self(ctx)
}

// Scopes GET /tokens/self 后只取 scope 集合（MCP 裁剪 tools 的最短路径）。
//
// 一个额外好处：token 通道无需先猜「写类是否蕴含 read」—— 服务端响应已经规范化过，
// 这里拿到的就是权威集合（arch §3.1）。
func (c *Client) Scopes(ctx context.Context) ([]string, error) {
	self, err := c.TokenInfo(ctx)
	if err != nil {
		return nil, err
	}
	return self.Scopes, nil
}
