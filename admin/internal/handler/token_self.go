// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
)

// Self GET /admin/api/v1/tokens/self —— 返回调用者自身 Token 的元数据（v1.9，arch §8）。
//
// 为什么需要它：MCP 启动自检要拿到"这张 Token 到底有哪些 scope"才能裁剪 tools/list，
// CLI `contful status` 要打印 scopes —— 只靠"逐个端点试 200/403"既费往返又会误判
// （写类 scope 隐式蕴含 read）。
//
// 安全边界：**只回显调用者自己的 token**（TokenID 取自已鉴权的 TokenContext，
// 不接受任何入参 / query / body / path 参数），因此不需要权限串 ——
// 它是 model.PermissionScope 白名单的**唯一**例外（scope_whitelist_test.go 显式放行）。
//
// 路由归属：注册在 dualAuth 组（JWT + ctf_ 双通道）+ 无 RequirePermission。
// JWT 调用 → 400（这个方法只对 API Token 有意义；不返回 401/403，避免把
// "用错了凭据类型"伪装成"没权限"）。
func (h *APITokenHandler) Self(c *gin.Context) {
	tc := middleware.GetTokenContext(c)
	if tc == nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest,
			"this endpoint only applies to API token requests"))
		return
	}

	// 从 DB 取一次权威行：status / last_used_time 只存在于表里，TokenContext 里没有。
	// 查询主键 = 已鉴权 TokenContext 的 TokenID（不接受任何入参 → 不可能越权读别人的 token）。
	tok, err := h.tokenService.Get(c.Request.Context(), tc.TokenID)
	if err != nil {
		// 刚鉴权成功的 Token 读不到 —— 属服务端异常（并发删除 / DB 故障），不伪装成 404
		middleware.InternalError(c, "failed to load token")
		return
	}

	scopes := tok.ToResponse().Scopes // 防御性拷贝，永不为 null（nil → ["read"]）
	middleware.OK(c, model.TokenSelfResponse{
		ID:           tok.ID,
		Name:         tok.Name,
		SiteID:       tok.SiteID,
		Scopes:       scopes,
		Status:       tok.Status,
		ExpiresTime:  tok.ExpiresTime,
		CreatedBy:    tok.CreatedBy,
		LastUsedTime: tok.LastUsedTime,
	})
}
