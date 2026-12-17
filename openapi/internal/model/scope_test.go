// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"reflect"
	"testing"
)

// 本文件是 admin/internal/model/scope_test.go 的**同表用例**（跨端同表守漂移）：
// 两端 HasScope 的语义必须逐条一致 —— 尤其「写类 scope 蕴含 read」。
// 若哪天有人只在一侧改了判定规则，这两张表里必有一侧 fail。
// 另有 scope_parity_test.go 做源码级的常量奇偶校验。

// TestHasScopeTable openapi 侧 scope 判定表驱动
func TestHasScopeTable(t *testing.T) {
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

		// 写类蕴含 read
		{"只有 write_draft 也可读", []string{ScopeWriteDraft}, ScopeRead, true},
		{"只有 publish 也可读", []string{ScopePublish}, ScopeRead, true},
		{"只有 delete 也可读", []string{ScopeDelete}, ScopeRead, true},
		{"只有 schema_write 也可读", []string{ScopeSchemaWrite}, ScopeRead, true},

		// 写类之间互不蕴含
		{"write_draft 不蕴含 publish", []string{ScopeWriteDraft}, ScopePublish, false},
		{"publish 不蕴含 delete", []string{ScopePublish}, ScopeDelete, false},
		{"delete 不蕴含 schema_write", []string{ScopeDelete}, ScopeSchemaWrite, false},
		{"schema_write 不蕴含 write_draft", []string{ScopeSchemaWrite}, ScopeWriteDraft, false},

		// 多值与脏值
		{"read+write_draft 可写", []string{ScopeRead, ScopeWriteDraft}, ScopeWriteDraft, true},
		{"空 scopes 什么都不能做", nil, ScopeRead, false},
		{"空数组什么都不能做", []string{}, ScopeWriteDraft, false},
		{"dirty 值不放开读写", []string{"super"}, ScopeRead, false},
		{"未知 scope 名", []string{ScopeRead}, "admin", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tcCtx := &TokenContext{Scopes: tc.scopes}
			// 包级函数与方法形式必须同结果
			if got := HasScope(tcCtx, tc.scope); got != tc.want {
				t.Fatalf("HasScope(%q) = %v，期望 %v（scopes=%v）", tc.scope, got, tc.want, tc.scopes)
			}
			if got := tcCtx.HasScope(tc.scope); got != tc.want {
				t.Fatalf("(*TokenContext).HasScope(%q) = %v，期望 %v（scopes=%v）", tc.scope, got, tc.want, tc.scopes)
			}
		})
	}
}

// TestHasScopeNilContext nil TokenContext 一律 false（未鉴权）——
// RequireScope 的 401 分支与 HasScope 的 nil 兜底是两层防线。
func TestHasScopeNilContext(t *testing.T) {
	var tc *TokenContext
	for _, s := range ScopeOrder {
		if HasScope(tc, s) {
			t.Fatalf("nil TokenContext 不应持有 scope %q", s)
		}
	}
}

// TestScopeConstants 枚举值本身是外部契约（写进 DB 的 JSONB 与 API 响应）
func TestScopeConstants(t *testing.T) {
	want := map[string]string{
		"ScopeRead":        "read",
		"ScopeWriteDraft":  "write_draft",
		"ScopePublish":     "publish",
		"ScopeDelete":      "delete",
		"ScopeSchemaWrite": "schema_write",
	}
	got := map[string]string{
		"ScopeRead":        ScopeRead,
		"ScopeWriteDraft":  ScopeWriteDraft,
		"ScopePublish":     ScopePublish,
		"ScopeDelete":      ScopeDelete,
		"ScopeSchemaWrite": ScopeSchemaWrite,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scope 常量值漂移：%v，期望 %v", got, want)
	}
	wantOrder := []string{"read", "write_draft", "publish", "delete", "schema_write"}
	if !reflect.DeepEqual(ScopeOrder, wantOrder) {
		t.Fatalf("ScopeOrder = %v，期望 %v", ScopeOrder, wantOrder)
	}
	for _, s := range ScopeOrder {
		if !IsValidScope(s) {
			t.Fatalf("IsValidScope(%q) = false", s)
		}
	}
	if IsValidScope("admin") || IsValidScope("") || IsValidScope("READ") {
		t.Fatal("IsValidScope 不应接受 admin / 空串 / 大写")
	}
}
