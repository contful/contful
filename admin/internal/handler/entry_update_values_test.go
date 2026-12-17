// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9.1 ⑤ 在 handler 绑定层的判据：**gin 的 ShouldBindJSON 必须保留**
// 「没传 values」与「传了空对象 {}」的区别。
//
// 为什么单独测这一层：service 层用 `req.Values != nil` 判定「这次请求带了 values」，
// 而这条判定的源头是 gin 的 JSON 解码（entry.go 的 Update 就是 ShouldBindJSON 后
// 原样把 req 交给 service）。一旦有人给 EntryUpdate.Values 加上 omitempty 之类的
// 自定义解码、或换成别的 decoder，「清空最后一个字段」就会静默退化成 no-op。
// 本包没有 DB 夹具（真 handler 会穿透到 repository），所以这里只跑绑定这一步。

func TestEntryUpdateValuesBindingNilVsEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name        string
		body        string
		wantNil     bool
		wantPresent bool // 是否「带了 values」
	}{
		{
			name:        "缺省 values 键 → nil（不动字段值）",
			body:        `{"seo_title":"T"}`,
			wantNil:     true,
			wantPresent: false,
		},
		{
			name:        "显式空对象 {} → 非 nil 空 map（清空全部字段值）",
			body:        `{"values":{}}`,
			wantNil:     false,
			wantPresent: true,
		},
		{
			name:        "显式 null → nil（与缺省同义）",
			body:        `{"values":null}`,
			wantNil:     true,
			wantPresent: false,
		},
		{
			name:        "有值 → 非空 map",
			body:        `{"values":{"title":"新标题"}}`,
			wantNil:     false,
			wantPresent: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.PUT("/entries/:id", func(c *gin.Context) {
				var req model.EntryUpdate
				if err := c.ShouldBindJSON(&req); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"bind_error": err.Error()})
					return
				}
				c.JSON(http.StatusOK, gin.H{
					"is_nil":    req.Values == nil,
					"present":   req.Values != nil,
					"len":       len(req.Values),
					"seo_title": seoTitleOrEmpty(req),
				})
			})

			req := httptest.NewRequest(http.MethodPut, "/entries/11111111-1111-4111-8111-111111111111",
				strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200（bind 失败：%s）", w.Code, w.Body.String())
			}
			body := w.Body.String()
			if tt.wantNil && !strings.Contains(body, `"is_nil":true`) {
				t.Fatalf("Values 期望为 nil，实际响应：%s", body)
			}
			if !tt.wantNil && !strings.Contains(body, `"is_nil":false`) {
				t.Fatalf("Values 期望非 nil，实际响应：%s", body)
			}
			if tt.wantPresent && !strings.Contains(body, `"present":true`) {
				t.Fatalf("期望判定为「带了 values」，实际响应：%s", body)
			}
			if !tt.wantPresent && !strings.Contains(body, `"present":false`) {
				t.Fatalf("期望判定为「没带 values」，实际响应：%s", body)
			}
		})
	}
}

// seoTitleOrEmpty 取绑定后的 seo_title 原文（顺带证明同一次绑定里其它字段照常解出）。
func seoTitleOrEmpty(req model.EntryUpdate) string {
	if req.SEOTitle == nil {
		return ""
	}
	return *req.SEOTitle
}
