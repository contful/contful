// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package output

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/contful/contful/pkg/api"
)

// sampleData 同时实现 Tabular（table 模式）与 JSON 序列化。
type sampleData struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Tabular 实现 Tabular 接口。
func (s sampleData) Tabular() ([]string, [][]string) {
	return []string{"ID", "NAME"}, [][]string{{s.ID, s.Name}}
}

// TestRenderJSONOnlyData json 模式只输出 data 字段（没有 {code,msg,data} 信封）。
func TestRenderJSONOnlyData(t *testing.T) {
	var buf bytes.Buffer
	if err := Render(&buf, sampleData{ID: "a1", Name: "文章"}, ModeJSON); err != nil {
		t.Fatalf("Render: %v", err)
	}
	got := strings.TrimSpace(buf.String())
	want := "{\n  \"id\": \"a1\",\n  \"name\": \"文章\"\n}"
	if got != want {
		t.Fatalf("json 输出不符：\n got %q\nwant %q", got, want)
	}
	for _, forbidden := range []string{`"code"`, `"msg"`, `"data"`} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("json 输出里不应出现信封字段 %s：%s", forbidden, got)
		}
	}
}

// TestRenderTable 默认 table 模式（Tabular 实现）。
func TestRenderTable(t *testing.T) {
	var buf bytes.Buffer
	if err := Render(&buf, sampleData{ID: "a1", Name: "文章"}, ModeTable); err != nil {
		t.Fatalf("Render: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "ID") || !strings.Contains(out, "NAME") || !strings.Contains(out, "文章") {
		t.Fatalf("table 输出缺内容：%q", out)
	}
}

// TestRenderStringAndFallback string 原样输出；非 Tabular 退化成 JSON。
func TestRenderStringAndFallback(t *testing.T) {
	var buf bytes.Buffer
	if err := Render(&buf, "hello", ModeTable); err != nil {
		t.Fatalf("Render string: %v", err)
	}
	if buf.String() != "hello\n" {
		t.Fatalf("string 输出不符：%q", buf.String())
	}

	buf.Reset()
	if err := Render(&buf, map[string]int{"b": 2, "a": 1}, ModeTable); err != nil {
		t.Fatalf("Render fallback: %v", err)
	}
	if !strings.Contains(buf.String(), `"a": 1`) {
		t.Fatalf("退化 JSON 输出不符：%q", buf.String())
	}
}

// TestExitCode 退出码映射：0 成功 / 1 业务 4xx / 2 用法 / 3 网络或 5xx。
func TestExitCode(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"成功", nil, ExitOK},
		{"400", &api.ApiError{Status: 400, Msg: "bad"}, ExitBusiness},
		{"401", &api.ApiError{Status: 401, Msg: "invalid token"}, ExitBusiness},
		{"403", &api.ApiError{Status: 403, Msg: "token lacks required scope: publish"}, ExitBusiness},
		{"404", &api.ApiError{Status: 404, Msg: "not found"}, ExitBusiness},
		{"409", &api.ApiError{Status: 409, Msg: "in use"}, ExitBusiness},
		{"500", &api.ApiError{Status: 500, Msg: "boom"}, ExitNetwork},
		{"502", &api.ApiError{Status: 502, Msg: "bad gateway"}, ExitNetwork},
		{"站点冲突", &api.SiteConflictError{Site: "a", TokenSite: "b"}, ExitBusiness},
		{"用法错误", UsageErrorf("缺少 --file"), ExitUsage},
		{"包装后的用法错误", fmt.Errorf("wrap: %w", UsageErrorf("x")), ExitUsage},
		{"网络错误", fmt.Errorf("api: get: %w", &url.Error{Op: "Get", URL: "http://x", Err: errors.New("dial tcp: connection refused")}), ExitNetwork},
		{"4xx 被包装", fmt.Errorf("wrap: %w", &api.ApiError{Status: 403, Msg: "x"}), ExitBusiness},
		{"未知错误按业务错误", errors.New("something failed"), ExitBusiness},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExitCode(tc.err); got != tc.want {
				t.Fatalf("ExitCode = %d, 期望 %d", got, tc.want)
			}
		})
	}
}

// TestErrorfHTTPStatusMsg 错误首行必须是 `HTTP <status> <msg>`，不能简写成 forbidden。
func TestErrorfHTTPStatusMsg(t *testing.T) {
	var buf bytes.Buffer
	Errorf(&buf, &api.ApiError{
		Status: 403,
		Msg:    "token lacks required scope: publish (required by entry:publish)",
	})
	first := strings.SplitN(strings.TrimSpace(buf.String()), "\n", 2)[0]
	want := "HTTP 403 token lacks required scope: publish (required by entry:publish)"
	if first != want {
		t.Fatalf("首行不符：\n got %q\nwant %q", first, want)
	}
	// 附带 hint 说明缺哪个 scope
	if !strings.Contains(buf.String(), "publish") {
		t.Fatalf("应提示缺少的 scope：%q", buf.String())
	}
}

// TestErrorfSiteConflict 站点冲突文案可读（含两边站点）。
func TestErrorfSiteConflict(t *testing.T) {
	var buf bytes.Buffer
	Errorf(&buf, &api.SiteConflictError{Site: "site-a", TokenSite: "site-b"})
	out := buf.String()
	if !strings.Contains(out, "site mismatch") || !strings.Contains(out, "site-a") || !strings.Contains(out, "site-b") {
		t.Fatalf("站点冲突文案不符：%q", out)
	}
}

// TestMask token 脱敏。
func TestMask(t *testing.T) {
	if got := Mask("ctf_1234567890"); got != "ctf_1234…" {
		t.Fatalf("Mask = %q", got)
	}
	if got := Mask(""); got != "(none)" {
		t.Fatalf("Mask 空串 = %q", got)
	}
	if got := Mask("short"); got != "*****" {
		t.Fatalf("Mask 短串 = %q", got)
	}
}

// TestParseMode 输出模式解析。
func TestParseMode(t *testing.T) {
	if mode, err := ParseMode(""); err != nil || mode != ModeTable {
		t.Fatalf("空串应落到 table：%q %v", mode, err)
	}
	if mode, err := ParseMode("JSON"); err != nil || mode != ModeJSON {
		t.Fatalf("JSON 应被接受：%q %v", mode, err)
	}
	if _, err := ParseMode("yaml"); err == nil {
		t.Fatal("非法模式应报错")
	} else if ExitCode(err) != ExitUsage {
		t.Fatalf("非法模式应是用法错误：%d", ExitCode(err))
	}
}
