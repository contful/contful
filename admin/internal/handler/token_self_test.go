// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
)

// 本文件守 v1.9 arch §8 `GET /admin/api/v1/tokens/self` 的**入口分支**。
//
// 200 分支需要 tokenService.Get（要 DB），属集成测试范围；这里守的是
// 「用错凭据类型」这一条：JWT 请求（无 TokenContext）必须 400，而不是 401/403
// —— 把"用错了凭据类型"伪装成"没权限"会让 MCP/CLI 的错误映射错位。

// doSelf 在指定上下文状态下打一次 Self。
func doSelf(t *testing.T, prepare func(*gin.Context)) (int, model.Response) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	r := gin.New()
	// tokenService 传 nil：JWT 分支不应触碰它（一旦触碰就 panic，等于把顺序编码成断言）
	h := NewAPITokenHandler(nil, nil)
	r.GET("/tokens/self", func(c *gin.Context) {
		if prepare != nil {
			prepare(c)
		}
		h.Self(c)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tokens/self", nil))

	var body model.Response
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

// TestTokenSelfRejectsJWTRequest JWT 调用 → 400，且不触碰 tokenService。
func TestTokenSelfRejectsJWTRequest(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*gin.Context)
	}{
		{
			name: "JWT 通道（有 claims 与 user，无 TokenContext）",
			prepare: func(c *gin.Context) {
				userID := uuid.New()
				c.Set(middleware.ClaimsContextKey, &middleware.Claims{UserID: userID})
				c.Set(middleware.UserContextKey, userID)
			},
		},
		{
			name:    "什么上下文都没有",
			prepare: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doSelf(t, tt.prepare)

			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400（JWT 不能用 /tokens/self）", status)
			}
			if body.Code != model.CodeBadRequest {
				t.Errorf("code = %d, want %d", body.Code, model.CodeBadRequest)
			}
			const wantMsg = "this endpoint only applies to API token requests"
			if body.Msg != wantMsg {
				t.Errorf("msg = %q, want %q", body.Msg, wantMsg)
			}
		})
	}
}

// TestTokenSelfResponseFieldSet 响应 DTO 必须恰好是 arch §8 定稿的 8 个字段
// （多一个字段就可能泄露 token 明文 / hash / 内部备注）。
func TestTokenSelfResponseFieldSet(t *testing.T) {
	want := map[string]bool{
		"id": true, "name": true, "site_id": true, "scopes": true,
		"status": true, "expires_time": true, "created_by": true, "last_used_time": true,
	}

	raw, err := json.Marshal(model.TokenSelfResponse{})
	if err != nil {
		t.Fatalf("marshal TokenSelfResponse: %v", err)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal TokenSelfResponse: %v", err)
	}

	if len(got) != len(want) {
		t.Fatalf("字段数 = %d，期望 %d；实际字段：%v", len(got), len(want), got)
	}
	for k := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("缺少字段 %q（arch §8 的响应契约）", k)
		}
	}
}
