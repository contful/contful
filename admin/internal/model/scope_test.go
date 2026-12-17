// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// 本文件覆盖 ai/release-arch-v1.9.0.md §3.2 / §3.3 的 scope 契约纯函数部分
// （AC1–AC5 中不依赖 DB / HTTP 的那一半）：
//   - NormalizeScopes 的 6 条规范化规则（nil / [] / 未知值 / 写类补 read / 去重 / 排序）
//   - ScopeForPermission 白名单查表
//   - (*TokenContext).HasScope 的「写类蕴含 read」双向语义
//   - (*TokenContext).AllowsPermission 的两类拒绝原因
//
// 与 openapi/internal/model/scope_test.go 是**同表用例**：两端任何一侧语义漂移，
// 一侧会立刻失败（另一端还有 scope_parity_test.go 的源码级奇偶校验）。

// TestNormalizeScopes 表驱动：规范化规则逐条覆盖。
func TestNormalizeScopes(t *testing.T) {
	cases := []struct {
		name         string
		in           []string
		want         []string
		wantErr      error  // 非 nil 时用 errors.Is 比较（ErrEmptyScopes）
		wantUnknown  bool   // true 时断言是 *UnknownScopeError 且 Value == wantBadValue
		wantBadValue string // 期望的 UnknownScopeError.Value（空字符串也是合法用例）
	}{
		{
			name: "nil 入参：返回 nil, nil（由调用方决定默认值）",
			in:   nil,
			want: nil,
		},
		{
			name:    "空数组：400（不允许创建无任何 scope 的 Token）",
			in:      []string{},
			wantErr: ErrEmptyScopes,
		},
		{
			name: "只读",
			in:   []string{"read"},
			want: []string{"read"},
		},
		{
			name: "写类自动补 read",
			in:   []string{"write_draft"},
			want: []string{"read", "write_draft"},
		},
		{
			name: "publish 自动补 read",
			in:   []string{"publish"},
			want: []string{"read", "publish"},
		},
		{
			name: "delete 自动补 read",
			in:   []string{"delete"},
			want: []string{"read", "delete"},
		},
		{
			name: "schema_write 自动补 read",
			in:   []string{"schema_write"},
			want: []string{"read", "schema_write"},
		},
		{
			name: "乱序输入按 ScopeOrder 排序",
			in:   []string{"publish", "read"},
			want: []string{"read", "publish"},
		},
		{
			name: "重复值去重",
			in:   []string{"read", "read", "read"},
			want: []string{"read"},
		},
		{
			name: "全集乱序 + 重复 → 固定 5 值顺序",
			in:   []string{"schema_write", "delete", "publish", "write_draft", "read", "delete"},
			want: []string{"read", "write_draft", "publish", "delete", "schema_write"},
		},
		{
			name:        "未知值整请求失败（不静默丢弃）",
			in:          []string{"super"},
			wantUnknown: true, wantBadValue: "super",
		},
		{
			name:        "合法值 + 未知值 → 仍然整请求失败",
			in:          []string{"read", "read_all"},
			wantUnknown: true, wantBadValue: "read_all",
		},
		{
			name:        "空字符串是未知值",
			in:          []string{""},
			wantUnknown: true, wantBadValue: "",
		},
		{
			name:        "大小写敏感：READ 不是合法 scope",
			in:          []string{"READ"},
			wantUnknown: true, wantBadValue: "READ",
		},
		{
			name:        "admin / super 之类的万能 scope 不存在",
			in:          []string{"admin"},
			wantUnknown: true, wantBadValue: "admin",
		},
		{
			// IsValidScope 是精确匹配：不 trim、不做大小写折叠（契约见 arch §3.2）
			name:        "前导空白是未知值（不做 trim）",
			in:          []string{" read"},
			wantUnknown: true, wantBadValue: " read",
		},
		{
			name:        "尾随空白是未知值（不做 trim）",
			in:          []string{"read "},
			wantUnknown: true, wantBadValue: "read ",
		},
		{
			// JSON 里的 ["publish", null] 会被 Unmarshal 成 ["publish", ""]
			name:        "含空元素（JSON null 的反序列化结果）整请求失败",
			in:          []string{"publish", ""},
			wantUnknown: true, wantBadValue: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeScopes(tc.in)

			switch {
			case tc.wantUnknown:
				// 期望 *UnknownScopeError
				var unknown *UnknownScopeError
				if !errors.As(err, &unknown) {
					t.Fatalf("NormalizeScopes(%v) 期望 *UnknownScopeError，得到 err=%v", tc.in, err)
				}
				if unknown.Value != tc.wantBadValue {
					t.Fatalf("UnknownScopeError.Value = %q, 期望 %q", unknown.Value, tc.wantBadValue)
				}
				if got != nil {
					t.Fatalf("出错时必须返回 nil，得到 %v", got)
				}
				if want := "unknown scope: " + tc.wantBadValue; err.Error() != want {
					t.Fatalf("Error() = %q, 期望 %q", err.Error(), want)
				}
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("NormalizeScopes(%v) 期望 err=%v，得到 %v", tc.in, tc.wantErr, err)
				}
				if got != nil {
					t.Fatalf("出错时必须返回 nil，得到 %v", got)
				}
			default:
				if err != nil {
					t.Fatalf("NormalizeScopes(%v) 意外失败: %v", tc.in, err)
				}
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("NormalizeScopes(%v) = %v, 期望 %v", tc.in, got, tc.want)
				}
			}
		})
	}
}

// TestNormalizeScopesDoesNotMutateInput 规范化不得改写调用方切片
// （handler 传入的是请求 DTO 里的切片，被就地排序会污染审计/日志内容）。
func TestNormalizeScopesDoesNotMutateInput(t *testing.T) {
	in := []string{"publish", "write_draft", "publish"}
	snapshot := append([]string(nil), in...)

	if _, err := NormalizeScopes(in); err != nil {
		t.Fatalf("NormalizeScopes 意外失败: %v", err)
	}
	if !reflect.DeepEqual(in, snapshot) {
		t.Fatalf("入参被改写：%v → %v", snapshot, in)
	}
}

// TestNormalizeScopesOutputIsIdempotent 规范化结果再规范化一次必须不变
// （Update 收到已是规范形的内容时不得再变，否则 PUT 幂等性丢失）。
func TestNormalizeScopesOutputIsIdempotent(t *testing.T) {
	first, err := NormalizeScopes([]string{"delete", "write_draft"})
	if err != nil {
		t.Fatalf("NormalizeScopes 意外失败: %v", err)
	}
	second, err := NormalizeScopes(first)
	if err != nil {
		t.Fatalf("二次 NormalizeScopes 意外失败: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("规范化不幂等：%v → %v", first, second)
	}
}

// TestScopeForPermission 白名单查表：10 个内容域权限串命中，其余一律不命中。
func TestScopeForPermission(t *testing.T) {
	cases := []struct {
		perm      string
		wantScope string
		wantOK    bool
	}{
		// 命中（10 条，与 PermissionScope 完全一致）
		{"schema:read", ScopeRead, true},
		{"entry:read", ScopeRead, true},
		{"asset:read", ScopeRead, true},
		{"entry:write", ScopeWriteDraft, true},
		{"asset:write", ScopeWriteDraft, true},
		{"entry:publish", ScopePublish, true},
		{"entry:delete", ScopeDelete, true},
		{"asset:delete", ScopeDelete, true},
		{"schema:write", ScopeSchemaWrite, true},
		{"schema:delete", ScopeSchemaWrite, true},

		// 未命中：管理面权限串（Token 永远不可访问）
		{"api_token:read", "", false},
		{"api_token:write", "", false},
		{"api_token:delete", "", false},
		{"users:read", "", false},
		{"users:write", "", false},
		{"users:delete", "", false},
		{"roles:read", "", false},
		{"roles:write", "", false},
		{"roles:delete", "", false},
		{"sites:read", "", false},
		{"sites:write", "", false},
		{"sites:delete", "", false},
		{"settings:read", "", false},
		{"settings:write", "", false},
		{"audit:read", "", false},
		{"webhook:read", "", false},
		{"webhook:write", "", false},
		{"dashboard:read", "", false},
		{"integrity:read", "", false},

		// 未命中：无意义输入
		{"", "", false},
		{"read", "", false},
		{"ENTRY:READ", "", false},
		{"entry:read ", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.perm, func(t *testing.T) {
			scope, ok := ScopeForPermission(tc.perm)
			if ok != tc.wantOK || scope != tc.wantScope {
				t.Fatalf("ScopeForPermission(%q) = (%q, %v)，期望 (%q, %v)",
					tc.perm, scope, ok, tc.wantScope, tc.wantOK)
			}
		})
	}
}

// TestTokenContextHasScope 「写类蕴含 read」的双向语义（判定时兜底，防 DB 脏值）。
func TestTokenContextHasScope(t *testing.T) {
	cases := []struct {
		name   string
		scopes []string
		scope  string
		want   bool
	}{
		{"只读 token 可读", []string{ScopeRead}, ScopeRead, true},
		{"只读 token 不可写", []string{ScopeRead}, ScopeWriteDraft, false},
		{"只读 token 不可发布", []string{ScopeRead}, ScopePublish, false},
		{"只读 token 不可删除", []string{ScopeRead}, ScopeDelete, false},
		{"只读 token 不可改模型", []string{ScopeRead}, ScopeSchemaWrite, false},

		// 写类蕴含 read（即使 DB 里的 scopes 没写 read 也算可读）
		{"只有 write_draft 也可读", []string{ScopeWriteDraft}, ScopeRead, true},
		{"只有 publish 也可读", []string{ScopePublish}, ScopeRead, true},
		{"只有 delete 也可读", []string{ScopeDelete}, ScopeRead, true},
		{"只有 schema_write 也可读", []string{ScopeSchemaWrite}, ScopeRead, true},

		// 写类之间互不蕴含
		{"write_draft 不蕴含 publish", []string{ScopeWriteDraft}, ScopePublish, false},
		{"publish 不蕴含 delete", []string{ScopePublish}, ScopeDelete, false},
		{"delete 不蕴含 schema_write", []string{ScopeDelete}, ScopeSchemaWrite, false},
		{"schema_write 不蕴含 write_draft", []string{ScopeSchemaWrite}, ScopeWriteDraft, false},

		// 多值
		{"read+write_draft 可写", []string{ScopeRead, ScopeWriteDraft}, ScopeWriteDraft, true},
		{"dirty 值不放开任何写能力", []string{"super"}, ScopeWriteDraft, false},
		{"dirty 值也不算可读", []string{"super"}, ScopeRead, false},
		{"空 scopes 什么都不能做", nil, ScopeRead, false},
		{"空数组什么都不能做", []string{}, ScopeWriteDraft, false},

		// 未知 scope 名永远 false
		{"未知 scope 名", []string{ScopeRead}, "admin", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tcCtx := &TokenContext{Scopes: tc.scopes}
			if got := tcCtx.HasScope(tc.scope); got != tc.want {
				t.Fatalf("HasScope(%q) = %v，期望 %v（scopes=%v）", tc.scope, got, tc.want, tc.scopes)
			}
		})
	}
}

// TestNilTokenContextHasScope nil 上下文一律 false（未鉴权不可能持有 scope）。
func TestNilTokenContextHasScope(t *testing.T) {
	var tc *TokenContext
	for _, s := range ScopeOrder {
		if tc.HasScope(s) {
			t.Fatalf("nil TokenContext 不应持有 scope %q", s)
		}
	}
}

// TestTokenContextAllowsPermission 两类拒绝原因 + 放行。
func TestTokenContextAllowsPermission(t *testing.T) {
	cases := []struct {
		name       string
		scopes     []string
		perm       string
		wantOK     bool
		wantDenied string
		wantNeed   string
	}{
		{
			name:       "白名单内 + 有 scope → 放行",
			scopes:     []string{ScopeRead},
			perm:       "entry:read",
			wantOK:     true,
			wantDenied: "",
			wantNeed:   "",
		},
		{
			name:       "白名单内 + 缺 scope → lacks_scope 并给出所需 scope",
			scopes:     []string{ScopeRead},
			perm:       "entry:publish",
			wantOK:     false,
			wantDenied: DenyReasonLacksScope,
			wantNeed:   ScopePublish,
		},
		{
			name:       "写类蕴含 read：只有 write_draft 也放行 entry:read",
			scopes:     []string{ScopeWriteDraft},
			perm:       "entry:read",
			wantOK:     true,
			wantDenied: "",
			wantNeed:   "",
		},
		{
			name:       "白名单外 → cannot_access，且不给出 needScope",
			scopes:     []string{ScopeRead, ScopeWriteDraft, ScopePublish, ScopeDelete, ScopeSchemaWrite},
			perm:       "api_token:read",
			wantOK:     false,
			wantDenied: DenyReasonCannotAccess,
			wantNeed:   "",
		},
		{
			name:       "白名单外（管理面）即便有全部 scope 也不放行",
			scopes:     []string{ScopeRead, ScopeSchemaWrite},
			perm:       "schema:verify",
			wantOK:     false,
			wantDenied: DenyReasonCannotAccess,
			wantNeed:   "",
		},
		{
			name:       "未知权限串 → cannot_access",
			scopes:     []string{ScopeRead},
			perm:       "",
			wantOK:     false,
			wantDenied: DenyReasonCannotAccess,
			wantNeed:   "",
		},
		{
			name:       "空 scopes 即使白名单内也 lacks_scope",
			scopes:     nil,
			perm:       "asset:read",
			wantOK:     false,
			wantDenied: DenyReasonLacksScope,
			wantNeed:   ScopeRead,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tcCtx := &TokenContext{Scopes: tc.scopes}
			ok, deniedBy, needScope := tcCtx.AllowsPermission(tc.perm)
			if ok != tc.wantOK || deniedBy != tc.wantDenied || needScope != tc.wantNeed {
				t.Fatalf("AllowsPermission(%q) = (%v, %q, %q)，期望 (%v, %q, %q)",
					tc.perm, ok, deniedBy, needScope, tc.wantOK, tc.wantDenied, tc.wantNeed)
			}
		})
	}
}

// TestPermissionScopeCoversEveryRoutePerm 白名单自身的一致性：
// 每个键映射到的值必须是已知 scope，且 5 个 scope 都至少被一个权限串用到
// （否则那个 scope 永远无法被授予任何权限，是死枚举）。
func TestPermissionScopeCoversEveryRoutePerm(t *testing.T) {
	used := make(map[string]bool, len(ScopeOrder))
	for _, perm := range SortedScopeKeys() {
		scope := PermissionScope[perm]
		if !IsValidScope(scope) {
			t.Fatalf("PermissionScope[%q] = %q 不是已知 scope", perm, scope)
		}
		used[scope] = true
	}
	for _, s := range ScopeOrder {
		if !used[s] {
			t.Fatalf("scope %q 没有任何权限串映射到它（死枚举）", s)
		}
	}
	if len(PermissionScope) != 10 {
		t.Fatalf("PermissionScope 应恰好 10 个内容域权限串，实际 %d 个", len(PermissionScope))
	}
}

// TestScopeOrderIsFixed 枚举与顺序是契约（存储/响应/判定三处一致）。
func TestScopeOrderIsFixed(t *testing.T) {
	want := []string{"read", "write_draft", "publish", "delete", "schema_write"}
	if !reflect.DeepEqual(ScopeOrder, want) {
		t.Fatalf("ScopeOrder = %v，期望 %v", ScopeOrder, want)
	}
	if len(writeScopes) != 4 {
		t.Fatalf("writeScopes 应恰好 4 个（不含 read），实际 %d 个", len(writeScopes))
	}
	if writeScopes[ScopeRead] {
		t.Fatal("read 不应被算作写类 scope")
	}
}

// TestIsScopeError 上层 handler 靠它把 scope 入参错误映射成 400（而不是 500）。
func TestIsScopeError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"ErrEmptyScopes", ErrEmptyScopes, true},
		{"包装后的 ErrEmptyScopes", wrapErr(ErrEmptyScopes), true},
		{"UnknownScopeError", &UnknownScopeError{Value: "super"}, true},
		{"包装后的 UnknownScopeError", wrapErr(&UnknownScopeError{Value: "super"}), true},
		{"其它错误不算", errors.New("db down"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsScopeError(tc.err); got != tc.want {
				t.Fatalf("IsScopeError(%v) = %v，期望 %v", tc.err, got, tc.want)
			}
		})
	}
}

// wrapErr 模拟 service 层用 %w 包装错误
func wrapErr(err error) error {
	return errors.Join(errors.New("wrap"), err)
}

// TestTokenResponseScopesNeverNull 响应侧的 scope 永不出现 null（arch §4.3）。
//
// 口径（v1.9 定稿）：
//   - nil（历史行 / 未回填）→ 回落 ["read"]，与 contful_tokens.scopes 的列默认值一致
//     （存量行在 DB 读出来就是 ["read"]）；
//   - 显式空数组 → 原样返回 []：那是**真实状态**（该 Token 一个 scope 都没有，
//     所有门禁一律拒绝），回落成 ["read"] 会把「无权限」误报成「可读」。
func TestTokenResponseScopesNeverNull(t *testing.T) {
	cases := []struct {
		name   string
		scopes StringArray
		want   []string
	}{
		{"nil（历史行 / 未回填）→ 回落 [\"read\"]", nil, []string{ScopeRead}},
		{"显式空数组（真实无权限）→ 原样返回 []", StringArray{}, []string{}},
		{"只读", StringArray{ScopeRead}, []string{ScopeRead}},
		{"已规范化多值原样返回", StringArray{ScopeRead, ScopeWriteDraft}, []string{ScopeRead, ScopeWriteDraft}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			token := &APIToken{Scopes: tc.scopes}
			resp := token.ToResponse()

			if resp.Scopes == nil {
				t.Fatal("APITokenResponse.Scopes 不得为 nil（会序列化成 null）")
			}
			if !reflect.DeepEqual(resp.Scopes, tc.want) {
				t.Fatalf("ToResponse().Scopes = %v，期望 %v", resp.Scopes, tc.want)
			}

			// 序列化后不得出现 "scopes":null
			raw, err := json.Marshal(resp)
			if err != nil {
				t.Fatalf("响应 JSON 序列化失败: %v", err)
			}
			if strings.Contains(string(raw), `"scopes":null`) {
				t.Fatalf("响应 JSON 出现 scopes:null：%s", raw)
			}

			// 必须是防御性拷贝：调用方改响应不得污染持久化对象
			if len(token.Scopes) > 0 {
				before := token.Scopes[0]
				resp.Scopes[0] = "tampered"
				if token.Scopes[0] != before {
					t.Fatalf("ToResponse 没有拷贝 Scopes：改响应污染了源对象（%q → %q）", before, token.Scopes[0])
				}
			}
		})
	}
}

// TestScopesOfNilToken scopesOf 的 nil 接收者兜底（ToResponse 的判空只剩这一层）。
func TestScopesOfNilToken(t *testing.T) {
	got := scopesOf(nil)
	if got == nil {
		t.Fatal("scopesOf(nil) 不得返回 nil")
	}
	if !reflect.DeepEqual(got, []string{ScopeRead}) {
		t.Fatalf("scopesOf(nil) = %v，期望 [\"read\"]", got)
	}
}
