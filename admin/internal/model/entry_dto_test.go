// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"reflect"
	"testing"

	"github.com/go-playground/validator/v10"
)

// 本文件覆盖 v1.6.11 的 Issue #115 / R4 里「非法 status 必须 400 而不是 500」这一层（
// ai/release-arch-v1.6.11.md §2.2 规则表第 9 行、§12 验收 V7）。
//
// 为什么单独测 DTO 而不是靠 entry_status_test.go：
//   - entry_status_test.go 测的是 service 层的 ResolveEntryStatusTransition（第二道防线）；
//   - 第一道防线是 EntryUpdate.Status 上的 `binding:"omitempty,oneof=..."`，
//     它决定了请求根本进不到 service（handler 直接 400）。
//     这道防线一旦被人误删/改错，非法值就会落到 PG 的 entry_status 枚举上变成 500。
//
// 注意：必须用 SetTagName("binding")。gin 的 ShouldBindJSON 用的是 binding tag，
// 而 validator.New() 默认读 validate tag —— 用默认值测会让所有非法值"通过"，
// 得到一个假绿的测试（这也是这道防线长期没有测试也没被发现的原因）。

// newBindingValidator 构造与 gin 一致的校验器（读 binding tag）。
func newBindingValidator() *validator.Validate {
	v := validator.New()
	v.SetTagName("binding")
	return v
}

// entryUpdateStatus 构造带 status 的 EntryUpdate 请求体。
func entryUpdateStatus(status string) EntryUpdate {
	s := EntryStatus(status)
	return EntryUpdate{Status: &s}
}

// TestEntryUpdateStatusBindingRejectsInvalid 规则表第 9 行（第一道防线）：
// 非法枚举值必须被 binding 拒绝，合法三值与未传必须放行。
func TestEntryUpdateStatusBindingRejectsInvalid(t *testing.T) {
	v := newBindingValidator()

	locale := "zh-CN"

	tests := []struct {
		name    string
		req     EntryUpdate
		wantErr bool
	}{
		// 未传 status：console 的唯一走法（规则表第 10 行），绝不能误杀
		{name: "未传 status（nil）", req: EntryUpdate{Locale: &locale}, wantErr: false},
		// 三个合法值
		{name: "draft", req: entryUpdateStatus("draft"), wantErr: false},
		{name: "published", req: entryUpdateStatus("published"), wantErr: false},
		{name: "archived", req: entryUpdateStatus("archived"), wantErr: false},
		// 非法值：必须 400，不能落到 DM 枚举上变 500
		{name: "未定义值 bogus", req: entryUpdateStatus("bogus"), wantErr: true},
		{name: "空串", req: entryUpdateStatus(""), wantErr: true},
		{name: "大小写错误 Published", req: entryUpdateStatus("Published"), wantErr: true},
		{name: "未纳入枚举的 deleted", req: entryUpdateStatus("deleted"), wantErr: true},
		{name: "尾部空格 published ", req: entryUpdateStatus("published "), wantErr: true},
		{name: "归档态 typo achived", req: entryUpdateStatus("achived"), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v.Struct(tt.req)
			if tt.wantErr && err == nil {
				t.Fatalf("binding passed an invalid status, want validation error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("binding rejected a valid request: %v", err)
			}
		})
	}
}

// TestEntryUpdateStatusBindingIsRegistered 守卫 tag 本身还在。
//
// 如果 tag 被误删（例如重构 EntryUpdate 时丢了 binding），上面的表驱动测试会全部变绿
// 而防线其实已经消失 —— 这里直接断言 tag 文本存在，作为「防线被删」的哨兵。
func TestEntryUpdateStatusBindingIsRegistered(t *testing.T) {
	f, ok := reflect.TypeOf(EntryUpdate{}).FieldByName("Status")
	if !ok {
		t.Fatal("EntryUpdate.Status field not found")
	}

	const want = "omitempty,oneof=draft published archived"
	if got := f.Tag.Get("binding"); got != want {
		t.Errorf("EntryUpdate.Status binding tag = %q, want %q", got, want)
	}
}
