// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package rawapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/contful/contful/pkg/api"
)

// TestDoDecodesEnvelopeData 2xx 时只取信封里的 data。
func TestDoDecodesEnvelopeData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer ctf_x" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("X-Site-ID"); got != "site-1" {
			t.Errorf("X-Site-ID = %q", got)
		}
		if r.URL.Path != "/admin/api/v1/content/schemas" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200, "msg": "ok", "data": map[string]any{"id": "schema-1", "slug": "article"},
		})
	}))
	defer srv.Close()

	client := New(srv.URL+"/admin/api/v1", "ctf_x", "", "site-1", nil)
	var out struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	if err := client.Get(context.Background(), "/content/schemas", &out); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if out.ID != "schema-1" || out.Slug != "article" {
		t.Fatalf("解出的 data 不符：%+v", out)
	}
}

// TestDoErrorMapping 非 2xx 一律映射成 *api.ApiError，msg 原样透出。
func TestDoErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		msg        string
		wantStatus int
		wantMsg    string
	}{
		{"403 缺 scope", 403, "token lacks required scope: schema_write (required by schema:write)", 403,
			"token lacks required scope: schema_write (required by schema:write)"},
		{"404", 404, "schema not found", 404, "schema not found"},
		{"500", 500, "internal error", 500, "internal error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": tc.status, "msg": tc.msg})
			}))
			defer srv.Close()

			client := New(srv.URL+"/admin/api/v1", "ctf_x", "", "", nil)
			err := client.Post(context.Background(), "/content/schemas", map[string]string{"a": "b"}, nil)
			if err == nil {
				t.Fatal("应返回错误")
			}
			apiErr, ok := api.AsApiError(err)
			if !ok {
				t.Fatalf("错误应是 *api.ApiError：%T %v", err, err)
			}
			if apiErr.Status != tc.wantStatus {
				t.Fatalf("status = %d，期望 %d", apiErr.Status, tc.wantStatus)
			}
			if apiErr.Msg != tc.wantMsg {
				t.Fatalf("msg = %q，期望 %q", apiErr.Msg, tc.wantMsg)
			}
		})
	}
}

// TestDoNetworkError 网络不可达时保留 *url.Error（output.IsNetworkError 据此给退出码 3）。
func TestDoNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // 关掉，制造连接失败

	client := New(url+"/admin/api/v1", "ctf_x", "", "", nil)
	err := client.Get(context.Background(), "/content/schemas", nil)
	if err == nil {
		t.Fatal("应返回网络错误")
	}
	if !strings.Contains(err.Error(), "api: GET /content/schemas") {
		t.Fatalf("错误应包含方法与路径：%v", err)
	}
}

// TestDoEmptyData 2xx 但 data 为空 / null 时不算错误（DELETE 场景）。
func TestDoEmptyData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "msg": "ok", "data": nil})
	}))
	defer srv.Close()

	client := New(srv.URL+"/admin/api/v1", "ctf_x", "", "", nil)
	var out map[string]any
	if err := client.Delete(context.Background(), "/content/schemas/x/fields/y", &out); err != nil {
		t.Fatalf("空 data 不应报错：%v", err)
	}
	if len(out) != 0 {
		t.Fatalf("out 应保持零值：%v", out)
	}
}

// TestDoEmptyBaseURL 缺 base_url 时本地报错（不发请求）。
func TestDoEmptyBaseURL(t *testing.T) {
	client := New("", "ctf_x", "", "", nil)
	if err := client.Get(context.Background(), "/content/schemas", nil); err == nil {
		t.Fatal("空 base URL 应报错")
	}
}
