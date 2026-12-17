// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/service"
)

// 本文件覆盖 v1.6.11 的 Issue #115 / R3 —— 审计接入用的三个纯函数。
//
// 它们是 handler 层唯一"可离线断言"的审计逻辑（真正写库的部分在 AuditService，
// 需要 DB）。三个函数各自守一件事：
//   - entryAuditActionForUpdate → §12 验收 V11 里 "create/update/publish/unpublish/delete 各 ≥1"
//     的 action 命名：PUT 改发布态必须与专用端点同名，否则按 action 审计发布行为会漏；
//   - truncateForAudit        → §13 R-8 审计表膨胀：details 必须截断，且按 rune 截
//     （change_summary 是中文，按 byte 截会把汉字切成乱码）；
//   - batchAuditDetails       → 批量操作只记 1 条汇总的数量口径。

// TestEntryAuditActionForUpdate 锁定 PUT 的审计 action 命名规则。
//
// 规则（entryAuditActionForUpdate）：只看 RequiresPublishPerm 与 To ——
//   - 未跨 published 边界 → entry:update
//   - 跨边界且 To==published → entry:publish（与 POST /:id/publish 同名）
//   - 跨边界且 To!=published → entry:unpublish（与 POST /:id/unpublish 同名）
func TestEntryAuditActionForUpdate(t *testing.T) {
	published := model.EntryStatusPublished
	draft := model.EntryStatusDraft
	archived := model.EntryStatusArchived

	// 用真实的 ResolveEntryStatusTransition 产出 transition，避免手搓结构体
	// 掩盖「判据被改」的问题（例如把 XOR 改成 OR 时这里会一起失败）。
	resolve := func(from, to model.EntryStatus) service.EntryStatusTransition {
		t.Helper()
		tr, err := service.ResolveEntryStatusTransition(from, to)
		if err != nil {
			t.Fatalf("ResolveEntryStatusTransition(%q, %q): %v", from, to, err)
		}
		return tr
	}

	tests := []struct {
		name string
		tr   service.EntryStatusTransition
		want string
	}{
		{name: "draft→draft 幂等", tr: resolve(draft, draft), want: "entry:update"},
		{name: "published→published 幂等", tr: resolve(published, published), want: "entry:update"},
		{name: "draft→archived 内部态切换", tr: resolve(draft, archived), want: "entry:update"},
		{name: "archived→draft 恢复", tr: resolve(archived, draft), want: "entry:update"},
		{name: "draft→published 走发布", tr: resolve(draft, published), want: "entry:publish"},
		{name: "archived→published 一步发布", tr: resolve(archived, published), want: "entry:publish"},
		{name: "published→draft 取消发布", tr: resolve(published, draft), want: "entry:unpublish"},
		{name: "published→archived 离开已发布态", tr: resolve(published, archived), want: "entry:unpublish"},
		// 零值 transition：service.Update 在「未传 status」时返回的默认值
		// （From==To==entry.Status，RequiresPublishPerm=false），必须是 entry:update。
		{name: "零值 transition（未传 status）", tr: service.EntryStatusTransition{}, want: "entry:update"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := entryAuditActionForUpdate(tt.tr); got != tt.want {
				t.Errorf("entryAuditActionForUpdate = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestTruncateForAudit 按 rune 截断（§13 R-8）。
//
// 关键性质：结果长度永远不超过 max 个 rune；超长时以 "..." 结尾；
// 中文按 rune 截，不能出现半个字（utf8.ValidString 必须为 true）。
func TestTruncateForAudit(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		max      int
		want     string
		wantLen  int
		wantMore bool // 是否应该被截断（带 ...）
	}{
		{name: "远短于上限", in: "短", max: 10, want: "短", wantLen: 1},
		{name: "刚好等于上限", in: "1234567890", max: 10, want: "1234567890", wantLen: 10},
		{name: "空字符串", in: "", max: 10, want: "", wantLen: 0},
		{name: "max<=0 返回空串", in: "有内容", max: 0, want: "", wantLen: 0},
		{name: "max 为负返回空串", in: "有内容", max: -5, want: "", wantLen: 0},
		{name: "超长 ASCII 截断", in: "0123456789ABCDEF", max: 10, want: "0123456...", wantLen: 10, wantMore: true},
		{name: "超长中文按 rune 截断", in: strings.Repeat("中", 20), max: 10, want: strings.Repeat("中", 7) + "...", wantLen: 10, wantMore: true},
		{name: "max==3 不追加省略号", in: "abcdef", max: 3, want: "abc", wantLen: 3},
		{name: "max==2 不追加省略号", in: "abcdef", max: 2, want: "ab", wantLen: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateForAudit(tt.in, tt.max)

			if got != tt.want {
				t.Errorf("truncateForAudit(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
			}
			if n := utf8.RuneCountInString(got); n != tt.wantLen {
				t.Errorf("rune count = %d, want %d", n, tt.wantLen)
			}
			if tt.max > 0 && utf8.RuneCountInString(got) > tt.max {
				t.Errorf("result has %d runes, exceeds max %d", utf8.RuneCountInString(got), tt.max)
			}
			// 按 byte 截断会把汉字切碎 —— utf8 合法性就是这条的守卫
			if !utf8.ValidString(got) {
				t.Errorf("result is not valid UTF-8: %q", got)
			}
			if gotMore := strings.HasSuffix(got, "..."); gotMore != tt.wantMore {
				t.Errorf("ends with \"...\" = %v, want %v", gotMore, tt.wantMore)
			}
		})
	}
}

// TestTruncateForAuditChangeSummaryLimit 用真实的 auditChangeSummaryMaxLen 走一遍：
// 200 个 rune 上限，超长 change_summary 必须被截到 200 rune 以内（§13 R-8）。
func TestTruncateForAuditChangeSummaryLimit(t *testing.T) {
	long := strings.Repeat("发布说明", 100) // 400 rune

	got := truncateForAudit(long, auditChangeSummaryMaxLen)

	if n := utf8.RuneCountInString(got); n != auditChangeSummaryMaxLen {
		t.Errorf("rune count = %d, want %d", n, auditChangeSummaryMaxLen)
	}
	if !strings.HasSuffix(got, "...") {
		t.Errorf("result = %q, want suffix \"...\"", got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("result is not valid UTF-8")
	}
}

// TestBatchAuditDetails 批量操作汇总口径：ids / success / failed。
//
// 批量操作只记 1 条汇总（不记每一条，§12 R-8），参数取请求里的 ids 数与
// BatchResponse 的 success/failed；result 为 nil 时不得 panic（防御性分支）。
func TestBatchAuditDetails(t *testing.T) {
	tests := []struct {
		name      string
		requested int
		result    *model.BatchResponse
		want      string
	}{
		{
			name:      "全成功",
			requested: 3,
			result:    &model.BatchResponse{SuccessCount: 3, FailedCount: 0},
			want:      "ids=3;success=3;failed=0",
		},
		{
			name:      "部分失败",
			requested: 3,
			result:    &model.BatchResponse{SuccessCount: 2, FailedCount: 1},
			want:      "ids=3;success=2;failed=1",
		},
		{
			name:      "全失败",
			requested: 2,
			result:    &model.BatchResponse{SuccessCount: 0, FailedCount: 2},
			want:      "ids=2;success=0;failed=2",
		},
		{
			name:      "result 为 nil（防御分支）",
			requested: 1,
			result:    nil,
			want:      "ids=1;success=0;failed=0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := batchAuditDetails(tt.requested, tt.result); got != tt.want {
				t.Errorf("batchAuditDetails(%d, %v) = %q, want %q", tt.requested, tt.result, got, tt.want)
			}
		})
	}
}
