// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/contful/contful/admin/internal/service"
)

// 本文件是 v1.8.0 T02 的 handler 层接线守卫（不依赖 DB）：字段值非法一律 400（F8）。
//
// 覆盖：
//  1. *service.FieldValueError → 400，文案原样透传（US4：必须指明字段名）；
//  2. 包装后的 FieldValueError（service 层可能用 %w 再包一层）仍能 400；
//  3. relation 的既有校验也从 500 变 400（N-2 顺手修掉的行为变更）。
//
// 复用 entry_populate_test.go 的 newPopulateTestContext / errorResponseOf（同包，不重复声明）。

// TestHandleErrorMapsFieldValueErrorTo400 media 的 8 条规则失败 → 400 + 文案带字段名。
func TestHandleErrorMapsFieldValueErrorTo400(t *testing.T) {
	h := NewEntryHandler(nil, nil, nil, nil, nil)

	cases := []struct {
		name       string
		err        error
		wantSubstr []string
	}{
		{
			name:       "nonexistent asset id",
			err:        &service.FieldValueError{Field: "cover", Reason: "asset 7f3c1e8a-0000-0000-0000-000000000000 not found in this site"},
			wantSubstr: []string{"cover", "not found in this site"},
		},
		{
			name:       "string value in media field",
			err:        &service.FieldValueError{Field: "cover", Reason: "media value must be an object with asset_ids"},
			wantSubstr: []string{"cover", "media value must be an object with asset_ids"},
		},
		{
			name:       "single select limit",
			err:        &service.FieldValueError{Field: "cover", Reason: "media single select only accepts 1 asset, got 2"},
			wantSubstr: []string{"cover", "got 2"},
		},
		{
			name:       "asset type not allowed",
			err:        &service.FieldValueError{Field: "cover", Reason: "asset x type 'video' is not allowed, allowed: [image]"},
			wantSubstr: []string{"cover", "not allowed"},
		},
		{
			// relation 的既有校验（N-2：原先裸 error → 500）
			name:       "relation invalid value",
			err:        &service.FieldValueError{Field: "author", Reason: "relation value must be an object with refs"},
			wantSubstr: []string{"author", "relation value must be an object with refs"},
		},
		{
			// 被 %w 包装后仍要能识别（service 层可能再包一层上下文）
			name:       "wrapped field value error",
			err:        fmt.Errorf("validate values: %w", &service.FieldValueError{Field: "cover", Reason: "asset_ids[0] is not a valid uuid"}),
			wantSubstr: []string{"cover", "asset_ids[0] is not a valid uuid"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c2, rec := newPopulateTestContext(http.MethodPost, "/content/entries")

			h.handleError(c2, c.err)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400（body=%s）", rec.Code, rec.Body.String())
			}
			var resp errorResponseOf
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("响应体不是统一错误结构: %v", err)
			}
			if resp.Code != http.StatusBadRequest {
				t.Errorf("resp.Code = %d, want 400", resp.Code)
			}
			for _, want := range c.wantSubstr {
				if !strings.Contains(resp.Msg, want) {
					t.Errorf("msg 应包含 %q，实际 %q", want, resp.Msg)
				}
			}
		})
	}
}

// TestHandleErrorFieldValueErrorBeatsSentinelOrder 400 分支必须在 ErrEntryReferenced 之前命中，
// 且不能被 default 的 500 抢走（errors.Is 依赖 FieldValueError.Is 的实现）。
func TestHandleErrorFieldValueErrorIsNotInternalError(t *testing.T) {
	h := NewEntryHandler(nil, nil, nil, nil, nil)
	c, rec := newPopulateTestContext(http.MethodPut, "/content/entries/1")

	h.handleError(c, &service.FieldValueError{Field: "cover", Reason: "boom"})

	if rec.Code == http.StatusInternalServerError {
		t.Fatalf("status = 500, want 400（F8：字段值非法不是服务端错误）")
	}
}

// TestFieldValueErrorSentinelIsReachable service 层的哨兵与 handler 分支必须对上号。
//
// 只有 errors.Is(err, service.ErrInvalidFieldValue) 成立，handler 才会走 400 分支；
// 这里直接钉住「FieldValueError → 哨兵」这一条契约（T02 的 validateMediaValue /
// validateRelationValue 都依赖它）。
func TestFieldValueErrorSentinelIsReachable(t *testing.T) {
	err := error(&service.FieldValueError{Field: "cover", Reason: "x"})
	if !errors.Is(err, service.ErrInvalidFieldValue) {
		t.Fatal("errors.Is(FieldValueError, ErrInvalidFieldValue) = false —— handler 的 400 分支会失效")
	}
	if got := err.Error(); got != "field cover: x" {
		t.Errorf("Error() = %q, want %q", got, "field cover: x")
	}
}
