// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"errors"
	"testing"
	"time"

	"github.com/contful/contful/admin/internal/model"
	"github.com/google/uuid"
)

// 本文件覆盖 v1.6.11 的 Issue #115 / R4（条目状态写入无校验 + 权限漏洞）。
//
// 全部为纯函数测试：不依赖 DB、不依赖 gin.Context。
// 依据 ai/release-arch-v1.6.11.md §2.2 的「状态转换规则表」（10 行）与「实现要点 ① / ②」。

// TestResolveEntryStatusTransition 表驱动覆盖 §2.2 规则表的 9 个 (from,to) 组合。
//
// 唯一判据（规则表第 1~8 行收敛成一句）：
//
//	RequiresPublishPerm = (from == published) XOR (to == published)
func TestResolveEntryStatusTransition(t *testing.T) {
	draft := model.EntryStatusDraft
	published := model.EntryStatusPublished
	archived := model.EntryStatusArchived

	tests := []struct {
		name string
		// 规则表行号（ai/release-arch-v1.6.11.md §2.2），仅作阅读索引
		ruleRow             int
		from                model.EntryStatus
		to                  model.EntryStatus
		wantChanged         bool
		wantRequiresPublish bool
		wantReason          string
	}{
		{
			name:                "draft → draft 幂等（不 version++）",
			ruleRow:             1,
			from:                draft,
			to:                  draft,
			wantChanged:         false,
			wantRequiresPublish: false,
			wantReason:          EntryStatusReasonNoop,
		},
		{
			name:                "draft → published 发布",
			ruleRow:             2,
			from:                draft,
			to:                  published,
			wantChanged:         true,
			wantRequiresPublish: true,
			wantReason:          EntryStatusReasonPublish,
		},
		{
			name:                "draft → archived 内部态切换",
			ruleRow:             3,
			from:                draft,
			to:                  archived,
			wantChanged:         true,
			wantRequiresPublish: false,
			wantReason:          EntryStatusReasonInternal,
		},
		{
			name:                "published → published 幂等（不重复 version++）",
			ruleRow:             4,
			from:                published,
			to:                  published,
			wantChanged:         false,
			wantRequiresPublish: false,
			wantReason:          EntryStatusReasonNoop,
		},
		{
			name:                "published → draft 取消发布",
			ruleRow:             5,
			from:                published,
			to:                  draft,
			wantChanged:         true,
			wantRequiresPublish: true,
			wantReason:          EntryStatusReasonUnpublish,
		},
		{
			name:                "published → archived 归档（离开 published 仍需发布权限）",
			ruleRow:             6,
			from:                published,
			to:                  archived,
			wantChanged:         true,
			wantRequiresPublish: true,
			wantReason:          EntryStatusReasonUnpublish,
		},
		{
			name:                "archived → draft 恢复",
			ruleRow:             7,
			from:                archived,
			to:                  draft,
			wantChanged:         true,
			wantRequiresPublish: false,
			wantReason:          EntryStatusReasonInternal,
		},
		{
			name:                "archived → published 一步发布",
			ruleRow:             8,
			from:                archived,
			to:                  published,
			wantChanged:         true,
			wantRequiresPublish: true,
			wantReason:          EntryStatusReasonPublish,
		},
		{
			name:                "archived → archived 幂等",
			ruleRow:             0, // 规则表未单列，属 1/4 的同构幂等情形
			from:                archived,
			to:                  archived,
			wantChanged:         false,
			wantRequiresPublish: false,
			wantReason:          EntryStatusReasonNoop,
		},
	}

	// 3 个状态两两互转都必须被允许（规则表结论：不做人为禁转）
	if len(tests) != 9 {
		t.Fatalf("expected 3x3 = 9 transitions, got %d", len(tests))
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, err := ResolveEntryStatusTransition(tt.from, tt.to)
			if err != nil {
				t.Fatalf("ResolveEntryStatusTransition(%q, %q) unexpected error: %v", tt.from, tt.to, err)
			}

			if tr.From != tt.from {
				t.Errorf("From = %q, want %q", tr.From, tt.from)
			}
			if tr.To != tt.to {
				t.Errorf("To = %q, want %q", tr.To, tt.to)
			}
			if tr.Changed != tt.wantChanged {
				t.Errorf("Changed = %v, want %v", tr.Changed, tt.wantChanged)
			}
			if tr.RequiresPublishPerm != tt.wantRequiresPublish {
				t.Errorf("RequiresPublishPerm = %v, want %v", tr.RequiresPublishPerm, tt.wantRequiresPublish)
			}
			if tr.Reason != tt.wantReason {
				t.Errorf("Reason = %q, want %q", tr.Reason, tt.wantReason)
			}

			// 交叉校验唯一判据：异或真值表
			wantXOR := (tt.from == model.EntryStatusPublished) != (tt.to == model.EntryStatusPublished)
			if tr.RequiresPublishPerm != wantXOR {
				t.Errorf("RequiresPublishPerm = %v, but (from==published) XOR (to==published) = %v",
					tr.RequiresPublishPerm, wantXOR)
			}
		})
	}
}

// TestResolveEntryStatusTransitionInvalid 规则表第 9 行：非法枚举值一律 ErrInvalidEntryStatus（→ 400）。
//
// 服务层的这层兜底防的是"绕过 handler/DTO binding 的内部调用"，
// 所以空串、大小写错误、未定义值都必须被拒绝，且不能返回任何"可继续执行"的 transition。
func TestResolveEntryStatusTransitionInvalid(t *testing.T) {
	draft := model.EntryStatusDraft
	published := model.EntryStatusPublished
	archived := model.EntryStatusArchived

	tests := []struct {
		name string
		from model.EntryStatus
		to   model.EntryStatus
	}{
		{name: "to 为未定义值", from: draft, to: model.EntryStatus("bogus")},
		{name: "from 为未定义值", from: model.EntryStatus("bogus"), to: published},
		{name: "to 为空串", from: draft, to: model.EntryStatus("")},
		{name: "from 为空串", from: model.EntryStatus(""), to: draft},
		{name: "to 为大小写错误（Published）", from: draft, to: model.EntryStatus("Published")},
		{name: "to 为未纳入枚举的 deleted", from: published, to: model.EntryStatus("deleted")},
		{name: "两侧均非法", from: model.EntryStatus("nope"), to: model.EntryStatus("nope")},
		{name: "归档态 typo（achived）", from: archived, to: model.EntryStatus("achived")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, err := ResolveEntryStatusTransition(tt.from, tt.to)
			if err == nil {
				t.Fatalf("ResolveEntryStatusTransition(%q, %q) = nil error, want ErrInvalidEntryStatus", tt.from, tt.to)
			}
			if !errors.Is(err, ErrInvalidEntryStatus) {
				t.Fatalf("error = %v, want ErrInvalidEntryStatus", err)
			}

			// 非法请求不得产生可行的 transition（否则调用方可能误当成合法流转继续执行）
			if tr.Changed {
				t.Errorf("Changed = true on invalid status, want false")
			}
			if tr.RequiresPublishPerm {
				t.Errorf("RequiresPublishPerm = true on invalid status, want false")
			}
			if tr.Reason != "" {
				t.Errorf("Reason = %q on invalid status, want empty", tr.Reason)
			}
			// From/To 原样回传，便于审计/日志定位非法输入
			if tr.From != tt.from || tr.To != tt.to {
				t.Errorf("From/To = (%q, %q), want (%q, %q)", tr.From, tr.To, tt.from, tt.to)
			}
		})
	}
}

// TestEntryStatusReasonConstants 锁定 Reason 的字面值。
//
// 上面两张表用的是常量本身（同值比较），若有人把 publish / unpublish 的取值互换，
// 表格测试依然会通过；这里对 §2.2 文档里写死的 "no-op / publish / unpublish / internal"
// 再做一次字面断言，作为常量值互换/误改的守卫。
func TestEntryStatusReasonConstants(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "no-op", got: EntryStatusReasonNoop, want: "no-op"},
		{name: "publish", got: EntryStatusReasonPublish, want: "publish"},
		{name: "unpublish", got: EntryStatusReasonUnpublish, want: "unpublish"},
		{name: "internal", got: EntryStatusReasonInternal, want: "internal"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("reason constant = %q, want %q", tt.got, tt.want)
			}
		})
	}
}

// TestIsValidEntryStatus 枚举白名单：只有 draft / published / archived 三个值合法。
func TestIsValidEntryStatus(t *testing.T) {
	tests := []struct {
		name   string
		status model.EntryStatus
		want   bool
	}{
		{name: "draft", status: model.EntryStatusDraft, want: true},
		{name: "published", status: model.EntryStatusPublished, want: true},
		{name: "archived", status: model.EntryStatusArchived, want: true},
		{name: "空串", status: model.EntryStatus(""), want: false},
		{name: "未定义值 bogus", status: model.EntryStatus("bogus"), want: false},
		{name: "大小写错误 Draft", status: model.EntryStatus("Draft"), want: false},
		{name: "尾部空格 published ", status: model.EntryStatus("published "), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsValidEntryStatus(tt.status); got != tt.want {
				t.Errorf("IsValidEntryStatus(%q) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}

// TestApplyPublishState 发布副作用（规则表第 2/8 行，实现要点 ②）：
//
//	status=published、version++、published_time=now、published_by=userID、
//	version_history 追加 {version, created_time, change_summary}（version 记录发布前的版本号）。
func TestApplyPublishState(t *testing.T) {
	userID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	now := time.Date(2026, 12, 16, 10, 20, 30, 0, time.UTC)

	// 发布前的旧发布信息（模拟"归档后重新发布"的条目）
	oldTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	oldUserID := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	entry := &model.Entry{
		Status:        model.EntryStatusArchived,
		Version:       3,
		PublishedTime: &oldTime,
		PublishedBy:   &oldUserID,
		VersionHistory: model.JSONArray{
			map[string]interface{}{
				"version":        1,
				"created_time":   "2026-01-01T00:00:00Z",
				"change_summary": "首次发布",
			},
		},
	}

	applyPublishState(entry, &userID, "补一段说明", now)

	// 1) status
	if entry.Status != model.EntryStatusPublished {
		t.Errorf("Status = %q, want %q", entry.Status, model.EntryStatusPublished)
	}

	// 2) version++ （3 → 4）
	if entry.Version != 4 {
		t.Errorf("Version = %d, want 4", entry.Version)
	}

	// 3) published_time / published_by 被覆盖为本次发布
	if entry.PublishedTime == nil {
		t.Fatalf("PublishedTime = nil, want %v", now)
	}
	if !entry.PublishedTime.Equal(now) {
		t.Errorf("PublishedTime = %v, want %v", *entry.PublishedTime, now)
	}
	if entry.PublishedBy == nil {
		t.Fatalf("PublishedBy = nil, want %v", userID)
	}
	if *entry.PublishedBy != userID {
		t.Errorf("PublishedBy = %v, want %v", *entry.PublishedBy, userID)
	}

	// 4) version_history 追加一条（旧记录保留）
	if len(entry.VersionHistory) != 2 {
		t.Fatalf("len(VersionHistory) = %d, want 2", len(entry.VersionHistory))
	}
	record, ok := entry.VersionHistory[1].(map[string]interface{})
	if !ok {
		t.Fatalf("VersionHistory[1] type = %T, want map[string]interface{}", entry.VersionHistory[1])
	}
	// 记录"发布前"的版本号（既有语义，不要改成发布后）
	if got, ok := record["version"].(int); !ok || got != 3 {
		t.Errorf("VersionHistory[1][version] = %v, want 3 (发布前版本号)", record["version"])
	}
	// created_time 是既有落库 key 名，不能改名
	if got, ok := record["created_time"].(string); !ok || got != now.Format(time.RFC3339) {
		t.Errorf("VersionHistory[1][created_time] = %v, want %q", record["created_time"], now.Format(time.RFC3339))
	}
	if got, ok := record["change_summary"].(string); !ok || got != "补一段说明" {
		t.Errorf("VersionHistory[1][change_summary] = %v, want %q", record["change_summary"], "补一段说明")
	}
}

// TestApplyPublishStateFromDraft 规则表第 2 行：draft → published，VersionHistory 为 nil 时也要能追加。
func TestApplyPublishStateFromDraft(t *testing.T) {
	now := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)
	entry := &model.Entry{
		Status:  model.EntryStatusDraft,
		Version: 1,
	}

	// userID 为 nil（匿名/系统触发）与空 change_summary 都必须不 panic
	applyPublishState(entry, nil, "", now)

	if entry.Status != model.EntryStatusPublished {
		t.Errorf("Status = %q, want %q", entry.Status, model.EntryStatusPublished)
	}
	if entry.Version != 2 {
		t.Errorf("Version = %d, want 2", entry.Version)
	}
	if entry.PublishedTime == nil || !entry.PublishedTime.Equal(now) {
		t.Errorf("PublishedTime = %v, want %v", entry.PublishedTime, now)
	}
	if entry.PublishedBy != nil {
		t.Errorf("PublishedBy = %v, want nil", entry.PublishedBy)
	}
	if len(entry.VersionHistory) != 1 {
		t.Fatalf("len(VersionHistory) = %d, want 1", len(entry.VersionHistory))
	}
	record, ok := entry.VersionHistory[0].(map[string]interface{})
	if !ok {
		t.Fatalf("VersionHistory[0] type = %T, want map[string]interface{}", entry.VersionHistory[0])
	}
	if got, ok := record["version"].(int); !ok || got != 1 {
		t.Errorf("VersionHistory[0][version] = %v, want 1", record["version"])
	}
	if got, ok := record["change_summary"].(string); !ok || got != "" {
		t.Errorf("VersionHistory[0][change_summary] = %v, want empty string", record["change_summary"])
	}
}

// TestApplyPublishStateNilEntry nil 条目不得 panic（helper 自带守卫）。
func TestApplyPublishStateNilEntry(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("applyPublishState(nil, ...) panicked: %v", r)
		}
	}()

	userID := uuid.New()
	applyPublishState(nil, &userID, "noop", time.Now())
}

// TestApplyUnpublishState 取消发布副作用（规则表第 5 行，实现要点 ②）：
//
//	status=draft、published_time=null、published_by=null；version / version_history 不动。
func TestApplyUnpublishState(t *testing.T) {
	publishedAt := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	publishedBy := uuid.MustParse("33333333-3333-3333-3333-333333333333")

	entry := &model.Entry{
		Status:        model.EntryStatusPublished,
		Version:       5,
		PublishedTime: &publishedAt,
		PublishedBy:   &publishedBy,
		VersionHistory: model.JSONArray{
			map[string]interface{}{"version": 5},
		},
	}

	applyUnpublishState(entry)

	if entry.Status != model.EntryStatusDraft {
		t.Errorf("Status = %q, want %q", entry.Status, model.EntryStatusDraft)
	}
	if entry.PublishedTime != nil {
		t.Errorf("PublishedTime = %v, want nil", entry.PublishedTime)
	}
	if entry.PublishedBy != nil {
		t.Errorf("PublishedBy = %v, want nil", entry.PublishedBy)
	}
	// 取消发布不是新版本：version 与 version_history 都不应变化
	if entry.Version != 5 {
		t.Errorf("Version = %d, want 5 (取消发布不增版本号)", entry.Version)
	}
	if len(entry.VersionHistory) != 1 {
		t.Errorf("len(VersionHistory) = %d, want 1 (取消发布不追加快照)", len(entry.VersionHistory))
	}
}

// TestApplyUnpublishStateNilEntry nil 条目不得 panic。
func TestApplyUnpublishStateNilEntry(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("applyUnpublishState(nil) panicked: %v", r)
		}
	}()

	applyUnpublishState(nil)
}

// TestApplyUnpublishStateCompositionForArchive 规则表第 6 行（published → archived）的副作用组合。
//
// EntryService.Update 的实现（entry.go:217-220，实现要点 ③）是：
//
//	applyUnpublishState(entry)   // 清空 published_time / published_by，先回 draft
//	entry.Status = tr.To         // 再覆盖为 archived
//
// 这里按同样顺序组合两个 helper，锁定"归档后不残留 published_by、且不再对外可见"的最终状态。
//
// 注意：规则表第 6 行的「副作用」列写的是「published_time/published_by 保留」，
// 与实现要点 ③ 的代码（先 applyUnpublishState 再覆盖 status）不一致。
// 本测试以实现要点 ③（= T02 实际实现，也是 review 通过的代码）为准，
// 差异已在 T04 的交付说明中告知团队，待架构/主理人确认后如要改语义，须同时改 entry.go 与本测试。
func TestApplyUnpublishStateCompositionForArchive(t *testing.T) {
	publishedAt := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	publishedBy := uuid.MustParse("44444444-4444-4444-4444-444444444444")

	entry := &model.Entry{
		Status:        model.EntryStatusPublished,
		Version:       2,
		PublishedTime: &publishedAt,
		PublishedBy:   &publishedBy,
	}

	tr, err := ResolveEntryStatusTransition(entry.Status, model.EntryStatusArchived)
	if err != nil {
		t.Fatalf("ResolveEntryStatusTransition(published, archived) unexpected error: %v", err)
	}
	// 规则表第 6 行：离开 published 必须发布权限
	if !tr.RequiresPublishPerm {
		t.Errorf("RequiresPublishPerm = false, want true for published → archived")
	}

	// 复刻 entry.go:217-220 的副作用顺序
	applyUnpublishState(entry)
	entry.Status = tr.To

	if entry.Status != model.EntryStatusArchived {
		t.Errorf("Status = %q, want %q", entry.Status, model.EntryStatusArchived)
	}
	if entry.PublishedTime != nil {
		t.Errorf("PublishedTime = %v, want nil", entry.PublishedTime)
	}
	if entry.PublishedBy != nil {
		t.Errorf("PublishedBy = %v, want nil", entry.PublishedBy)
	}
	if entry.Version != 2 {
		t.Errorf("Version = %d, want 2 (归档不增版本号)", entry.Version)
	}
}
