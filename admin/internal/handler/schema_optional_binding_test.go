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

// 本文件是 v1.9.3 方案 B（`Optional[T]`）在**绑定层**的判据。
//
// 两层要同时成立：
//  1. gin 的 ShouldBindJSON（含 validator 校验）必须能绑 `Optional[T]` 字段 —— 它内部是
//     两个未导出字段，validator 会走 validateStruct，一旦它去反射取值就会 panic；
//  2. 绑定之后「缺省 / null / 值」三态必须原样保留 —— service 层完全依赖它。
//
// 本包没有 DB 夹具（真 handler 会穿透到 repository），所以这里只跑绑定这一步
// （与 entry_update_values_test.go 同一套路）。

// postJSON 把一段 JSON 体喂给 ShouldBindJSON，返回绑定后的请求对象。
func bindSchemaUpdate(t *testing.T, body string) (model.ContentSchemaUpdate, int, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	var req model.ContentSchemaUpdate
	var bindErr string
	r := gin.New()
	r.PUT("/schemas/:id", func(c *gin.Context) {
		if err := c.ShouldBindJSON(&req); err != nil {
			bindErr = err.Error()
			c.JSON(http.StatusBadRequest, gin.H{"bind_error": bindErr})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	hreq := httptest.NewRequest(http.MethodPut, "/schemas/11111111-1111-4111-8111-111111111111",
		strings.NewReader(body))
	hreq.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, hreq)
	return req, w.Code, bindErr
}

// TestContentSchemaUpdateOptionalBindDraftAutosaveInterval `draft_autosave_interval` 三态。
func TestContentSchemaUpdateOptionalBindDraftAutosaveInterval(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		set     bool
		isNull  bool
		wantVal int
	}{
		{name: "缺省 → 不改", body: `{}`, set: false, isNull: false},
		{name: "显式 null → 清空", body: `{"draft_autosave_interval":null}`, set: true, isNull: true},
		{name: "有值 → 改值", body: `{"draft_autosave_interval":30}`, set: true, isNull: false, wantVal: 30},
		// 0 是合法值：不能和「清空」混为一谈（清空只有 null）。
		{name: "0 → 改值（不是清空）", body: `{"draft_autosave_interval":0}`, set: true, isNull: false, wantVal: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, code, bindErr := bindSchemaUpdate(t, tt.body)
			if code != http.StatusOK {
				t.Fatalf("bind 失败（%d）：%s", code, bindErr)
			}
			got := req.DraftAutosaveInterval
			if got.IsSet() != tt.set {
				t.Fatalf("IsSet() = %v, want %v", got.IsSet(), tt.set)
			}
			if got.IsNull() != tt.isNull {
				t.Fatalf("IsNull() = %v, want %v", got.IsNull(), tt.isNull)
			}
			if tt.set && !tt.isNull {
				v, ok := got.Get()
				if !ok || v != tt.wantVal {
					t.Fatalf("Get() = (%v, %v), want (%d, true)", v, ok, tt.wantVal)
				}
			}
			// 同一次绑定里其它 *T 字段照常工作（不该被 Optional 改造波及）。
			if req.Name != nil {
				t.Fatalf("本用例没传 name，应保持 nil，实际 %v", *req.Name)
			}
		})
	}
}

// TestFieldUpdateOptionalBindJSONBFields 5 个 Optional[JSONB] 字段的三态 +
// 未被改造的 *T 字段（label / sort_order）行为不变。
func TestFieldUpdateOptionalBindJSONBFields(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var req model.FieldUpdate
	var bindErr string
	r := gin.New()
	r.PUT("/fields/:id", func(c *gin.Context) {
		if err := c.ShouldBindJSON(&req); err != nil {
			bindErr = err.Error()
			c.JSON(http.StatusBadRequest, gin.H{"bind_error": bindErr})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	body := `{"config":null,"validation":{"required":true},"display":{},"label":"新标签","sort_order":2}`
	hreq := httptest.NewRequest(http.MethodPut, "/fields/11111111-1111-4111-8111-111111111111",
		strings.NewReader(body))
	hreq.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, hreq)
	if w.Code != http.StatusOK {
		t.Fatalf("bind 失败（%d）：%s", w.Code, bindErr)
	}

	// config:null → 清空
	if !req.Config.IsSet() || !req.Config.IsNull() {
		t.Fatal("config:null 应为 IsSet && IsNull（清空）")
	}
	// validation:{...} → 有值
	if v, ok := req.Validation.Get(); !ok || v["required"] != true {
		t.Fatalf("validation 应为 required=true，实际 %#v", v)
	}
	// display:{} → 显式空对象（有值，不是 null）
	if !req.Display.IsSet() || req.Display.IsNull() {
		t.Fatal("display:{} 应为 IsSet && !IsNull")
	}
	// 未出现的两个 JSONB 字段 → 不改
	if req.DefaultValue.IsSet() {
		t.Fatal("未出现的 default_value 不应 IsSet")
	}
	if req.ConditionalDisplay.IsSet() {
		t.Fatal("未出现的 conditional_display 不应 IsSet")
	}
	// 未被改造的 *T 字段照常
	if req.Label == nil || *req.Label != "新标签" {
		t.Fatalf("label 应为 新标签，实际 %v", req.Label)
	}
	if req.SortOrder == nil || *req.SortOrder != 2 {
		t.Fatalf("sort_order 应为 2，实际 %v", req.SortOrder)
	}
	if req.FieldType != nil {
		t.Fatal("未出现的 field_type 应保持 nil（oneof 校验不该误报）")
	}
}
