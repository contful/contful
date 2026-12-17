// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// 本文件守 arch §8 里被标为「风险」的那一条：`GET /tokens/self` 与 JWT-only 组的
// `GET /tokens/:id` 是「静态 vs 参数」兄弟节点，而且**分处两个不同的路由组**。
//
// main.go 的注册顺序是：protected 组（`/tokens/:id`）先注册，dualAuth 组
// （`/tokens/self`）后注册。若 gin 的路由树按"先到先得"把 self 当参数解析，
// `/tokens/self` 就会落到 `:id` → 恒 400 invalid token id，MCP 启动自检直接失败。
//
// main.go 的 runServer() 依赖 DB 无法在单测里直接构造，因此这里复刻**完全相同的
// 注册形状**（同前缀、参数路由在前、静态路由在后、且分属两个组）。
func TestTokenSelfStaticRouteBeatsParamRouteAcrossGroups(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/admin/api/v1")

	// ── JWT-only 组：先注册 /tokens/:id（与 main.go 一致）──
	protected := api.Group("")
	protected.Use(func(c *gin.Context) { c.Next() })
	{
		protected.GET("/tokens/:id", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"handler": "param", "id": c.Param("id")})
		})
	}

	// ── 双通道组：后注册静态 /tokens/self ──
	dualAuth := api.Group("")
	dualAuth.Use(func(c *gin.Context) { c.Next() })
	{
		dualAuth.GET("/tokens/self", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"handler": "self"})
		})
	}

	t.Run("/tokens/self 必须命中 Self 而不是 :id", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/tokens/self", nil))

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
		}
		if body := w.Body.String(); body != `{"handler":"self"}` {
			t.Fatalf("body = %s, want {\"handler\":\"self\"}（静态路径必须优先于 :id）", body)
		}
	})

	t.Run("/tokens/:id 仍然可用（未被打断）", func(t *testing.T) {
		id := uuid.New()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/api/v1/tokens/"+id.String(), nil))

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if body := w.Body.String(); body != `{"handler":"param","id":"`+id.String()+`"}` {
			t.Fatalf("body = %s, want param handler with id=%s", body, id)
		}
	})
}
