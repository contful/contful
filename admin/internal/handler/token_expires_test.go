// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/service"
)

// 本文件是 v1.9.1 ① 的 400 通道测试：expires_in_days < 0 必须是 400，不是 500。
//
// Create 走的是**真实 handler 链路**（service 的 repo/crypter 都为 nil 也安全 ——
// 负天数的判定发生在签发 Token 之前，见 service/token.go 的 ResolveExpiresTime 调用点）。
// Update 需要先读库（tokenRepo.GetByID），本包没有 DB 夹具，因此用源码断言钉住
// 它的错误映射分支（与 token_scope_error_test.go 同款约定）。

// TestAPITokenCreateNegativeExpiresInDaysIs400 真实请求：expires_in_days=-1 → 400。
func TestAPITokenCreateNegativeExpiresInDaysIs400(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := service.NewAPITokenService(nil, nil) // 负天数在签发前就返回，不会碰 repo/crypter
	h := NewAPITokenHandler(svc, nil)

	r := gin.New()
	r.POST("/tokens", func(c *gin.Context) {
		c.Set(middleware.UserContextKey, uuid.New().String())
		c.Set(middleware.SiteContextKey, uuid.New())
		h.Create(c)
	})

	req := httptest.NewRequest(http.MethodPost, "/tokens",
		strings.NewReader(`{"name":"mcp-agent","expires_in_days":-1}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body=%s）", w.Code, w.Body.String())
	}
	var body model.Response
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 admin 信封：%s (%v)", w.Body.String(), err)
	}
	if body.Code != model.CodeBadRequest {
		t.Errorf("code = %d, want %d", body.Code, model.CodeBadRequest)
	}
	if !strings.Contains(body.Msg, "invalid expires_in_days") {
		t.Errorf("msg = %q, want 含 \"invalid expires_in_days\"（消费端要能据此改参数）", body.Msg)
	}
}

// TestAPITokenHandlerMapsInvalidExpiresInDays Update 也必须把 ErrInvalidExpiresInDays 映射成 400。
//
// 用源码断言（Update 必定穿透到 repository.GetByID，需要真库）。
func TestAPITokenHandlerMapsInvalidExpiresInDays(t *testing.T) {
	b, err := os.ReadFile("token.go")
	if err != nil {
		t.Fatalf("读取 admin/internal/handler/token.go 失败: %v", err)
	}
	src := string(b)

	for _, method := range []string{"Create", "Update"} {
		t.Run(method, func(t *testing.T) {
			body, ok := apiTokenHandlerMethodBody(src, method)
			if !ok {
				t.Fatalf("未找到 APITokenHandler.%s", method)
			}
			if !strings.Contains(body, "model.ErrInvalidExpiresInDays") {
				t.Fatalf("APITokenHandler.%s 未判断 model.ErrInvalidExpiresInDays："+
					"负天数会退化成 500", method)
			}
			// 判定必须与 StatusBadRequest 在同一个分支窗口里（顺序检查：
			// 「ErrInvalidExpiresInDays 出现在 StatusBadRequest 之前」）。
			errIdx := strings.Index(body, "model.ErrInvalidExpiresInDays")
			badIdx := strings.Index(body, "http.StatusBadRequest")
			if errIdx < 0 || badIdx < 0 {
				t.Fatalf("APITokenHandler.%s 缺少关键分支（err@%d, 400@%d）", method, errIdx, badIdx)
			}
			// 只看「第一个 400」是否就在判断之后（status 绑定失败那条 400 在更前面，需跳过）
			if seg := body[errIdx:]; !strings.Contains(seg, "http.StatusBadRequest") {
				t.Errorf("APITokenHandler.%s 的 ErrInvalidExpiresInDays 分支没有返回 400", method)
			}
		})
	}
}
