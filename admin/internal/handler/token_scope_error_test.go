// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"os"
	"strings"
	"testing"
)

// 本文件守 arch §3.4 的「scope 入参非法 → 400」：POST/PUT /tokens 收到未知 scope
// 或空数组时，必须是 400（客户端错误），不是 500（服务端错误）。
//
// 为什么用源码断言而不是构造请求：APITokenHandler.Create/Update 必定穿透到
// service → repository（需要真库），本包既有的 token 相关测试为零；而这一条
// 分支是本轮唯一「错误码会被 LLM/CLI 用来决定重试还是改参数」的地方，
// 退化成 500 会让消费端把它当服务端故障无限重试。
// 源码断言与 entry_populate_test.go 的 TestMainGoEntryRoutesRegistered 同款约定。

// apiTokenHandlerMethodBody 取出 (*APITokenHandler).<method> 的方法体文本。
func apiTokenHandlerMethodBody(src, method string) (string, bool) {
	sig := "func (h *APITokenHandler) " + method + "("
	i := strings.Index(src, sig)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest[len(sig):], "\nfunc "); j >= 0 {
		return rest[:len(sig)+j], true
	}
	return rest, true
}

// TestTokenScopeErrorMapsTo400 Create 与 Update 都必须把 scope 入参错误映射成 400。
func TestTokenScopeErrorMapsTo400(t *testing.T) {
	b, err := os.ReadFile("token.go")
	if err != nil {
		t.Fatalf("读取 admin/internal/handler/token.go 失败: %v", err)
	}
	src := string(b)

	for _, method := range []string{"Create", "Update"} {
		t.Run(method, func(t *testing.T) {
			body, ok := apiTokenHandlerMethodBody(src, method)
			if !ok {
				t.Fatalf("未找到 APITokenHandler.%s（方法被改名或搬走了？）", method)
			}

			scopeErrIdx := strings.Index(body, "model.IsScopeError(err)")
			if scopeErrIdx < 0 {
				t.Fatalf("APITokenHandler.%s 未判断 model.IsScopeError(err)：scope 入参非法会退化成 500", method)
			}

			// 取 IsScopeError 之后的窗口（足够覆盖整个 if 分支）
			window := body[scopeErrIdx:]
			if len(window) > 400 {
				window = window[:400]
			}

			badIdx := strings.Index(window, "http.StatusBadRequest")
			if badIdx < 0 {
				t.Fatalf("APITokenHandler.%s 的 scope 错误分支没有返回 400", method)
			}
			internalIdx := strings.Index(window, "http.StatusInternalServerError")
			if internalIdx >= 0 && badIdx > internalIdx {
				t.Fatalf("APITokenHandler.%s 的 400 分支写在 500 之后（条件分支写反了）", method)
			}

			// 400 那一条语句必须同时透出 err.Error()（"unknown scope: <v>" 要能到客户端）
			seg := window[badIdx:]
			if len(seg) > 200 {
				seg = seg[:200]
			}
			if !strings.Contains(seg, "err.Error()") {
				t.Errorf("APITokenHandler.%s 的 400 响应未透出 err.Error()（消费端要看到 unknown scope: <v>）", method)
			}
			// 400 分支必须 return，否则会继续往下写 500 响应
			if !strings.Contains(seg, "return") {
				t.Errorf("APITokenHandler.%s 的 400 分支缺少 return（会继续落到 500 分支）", method)
			}
		})
	}
}
