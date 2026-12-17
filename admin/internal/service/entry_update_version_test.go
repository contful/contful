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

// 本文件是 v1.9.1 ④（version 不因内容更新递增）+ ⑤（清空最后一个字段不可表达）的
// 纯函数判据测试（service 层没有 DB 夹具，判定逻辑全部收在 prepareEntryUpdate /
// applyEntryContentFields 里，见 entry.go）。
//
// ④ 的唯一口径（applyEntryContentFields）：
//
//	内容字段（values / locale / seo_* / sort_weight）**真的变了** → version++
//	仅 status 流转                                   → 不动 version（发布除外）
//	进入 published（applyPublishState）              → version++ 且写 version_history（既有行为）
//	同一请求里既进发布态又改了内容                    → 只 +1（不重复加）
//
// ⑤ 的判据：req.Values 的 nil / 非 nil 是两种请求 —— nil 不动字段值，非 nil（含空对象
// `{}`）才算「带了 values」，空对象 = 清空全部字段值；两边都必须算内容变更（version++）。

// newEntryForUpdate 造一条 draft 条目（version=1，无 version_history）。
func newEntryForUpdate() *model.Entry {
	return &model.Entry{
		ID:              uuid.New(),
		ContentSchemaID: uuid.New(),
		SiteID:          uuid.New(),
		Locale:          "zh-CN",
		Status:          model.EntryStatusDraft,
		Version:         1,
		VersionHistory:  model.JSONArray{},
		SEOTitle:        "原标题",
		SEODescription:  "原描述",
		SEOKeywords:     []string{"a", "b"},
		SortWeight:      10,
	}
}

func strPtr(s string) *string { return &s }
func intPtrSvc(v int) *int    { return &v }

// TestPrepareEntryUpdateContentBumpsVersion ④：内容变更 → version+1，且**不写** version_history。
func TestPrepareEntryUpdateContentBumpsVersion(t *testing.T) {
	tests := []struct {
		name    string
		req     *model.EntryUpdate
		wantVer int
	}{
		{
			name:    "values 有值 → +1",
			req:     &model.EntryUpdate{Values: map[string]interface{}{"title": "新标题"}},
			wantVer: 2,
		},
		{
			name:    "values 显式空对象（⑤ 清空全部字段）→ +1",
			req:     &model.EntryUpdate{Values: map[string]interface{}{}},
			wantVer: 2,
		},
		{
			name:    "seo_title 变了 → +1",
			req:     &model.EntryUpdate{SEOTitle: strPtr("新标题")},
			wantVer: 2,
		},
		{
			name:    "seo_description 变了 → +1",
			req:     &model.EntryUpdate{SEODescription: strPtr("新描述")},
			wantVer: 2,
		},
		{
			name:    "seo_keywords 变了 → +1",
			req:     &model.EntryUpdate{SEOKeywords: []string{"a", "c"}},
			wantVer: 2,
		},
		{
			name:    "sort_weight 变了 → +1",
			req:     &model.EntryUpdate{SortWeight: intPtrSvc(20)},
			wantVer: 2,
		},
		{
			name:    "locale 变了 → +1",
			req:     &model.EntryUpdate{Locale: strPtr("en-US")},
			wantVer: 2,
		},
		{
			name:    "seo_title 传了但值相同 → 不变（不是「传了就涨」）",
			req:     &model.EntryUpdate{SEOTitle: strPtr("原标题")},
			wantVer: 1,
		},
		{
			name:    "seo_keywords 传了但值相同 → 不变",
			req:     &model.EntryUpdate{SEOKeywords: []string{"a", "b"}},
			wantVer: 1,
		},
		{
			name:    "sort_weight 传了但值相同 → 不变",
			req:     &model.EntryUpdate{SortWeight: intPtrSvc(10)},
			wantVer: 1,
		},
		{
			name:    "values 没传（nil）→ 不动 version（也没有内容变更）",
			req:     &model.EntryUpdate{SEOTitle: strPtr("原标题")},
			wantVer: 1,
		},
		{
			name:    "排期时间不是内容 → 不涨版本",
			req:     &model.EntryUpdate{ScheduledPublishTime: timePtr(time.Now().Add(time.Hour))},
			wantVer: 1,
		},
		{
			name:    "空请求 → 不变",
			req:     &model.EntryUpdate{},
			wantVer: 1,
		},
		{
			name:    "draft→draft 幂等 + 无内容变更 → 不变",
			req:     &model.EntryUpdate{Status: statusPtr(model.EntryStatusDraft)},
			wantVer: 1,
		},
		{
			name:    "draft→archived（仅状态）→ 不变",
			req:     &model.EntryUpdate{Status: statusPtr(model.EntryStatusArchived)},
			wantVer: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := newEntryForUpdate()
			historyBefore := len(entry.VersionHistory)

			transition, err := prepareEntryUpdate(entry, tt.req, nil, UpdateOptions{AllowPublish: true})
			if err != nil {
				t.Fatalf("prepareEntryUpdate err = %v, want nil", err)
			}
			if transition.From != model.EntryStatusDraft {
				t.Errorf("transition.From = %q, want draft", transition.From)
			}
			if entry.Version != tt.wantVer {
				t.Fatalf("version = %d, want %d", entry.Version, tt.wantVer)
			}
			// ④ 明确不改 version_history（它是「发布流水」，唯一写入点是 applyPublishState）
			if len(entry.VersionHistory) != historyBefore {
				t.Errorf("version_history 多了 %d 条（内容更新不该写 version_history）",
					len(entry.VersionHistory)-historyBefore)
			}
		})
	}
}

// TestPrepareEntryUpdatePublishStillBumpsOnce 发布语义不变，且与内容变更同一请求时**只加一次**。
func TestPrepareEntryUpdatePublishStillBumpsOnce(t *testing.T) {
	t.Run("仅发布 → version+1 且写一条 version_history", func(t *testing.T) {
		entry := newEntryForUpdate()
		summary := "首次发布"
		req := &model.EntryUpdate{Status: statusPtr(model.EntryStatusPublished), ChangeSummary: summary}

		tr, err := prepareEntryUpdate(entry, req, nil, UpdateOptions{AllowPublish: true})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !tr.Changed || tr.To != model.EntryStatusPublished {
			t.Fatalf("transition = %+v, want changed→published", tr)
		}
		if entry.Version != 2 {
			t.Fatalf("version = %d, want 2", entry.Version)
		}
		if len(entry.VersionHistory) != 1 {
			t.Fatalf("version_history = %d 条, want 1", len(entry.VersionHistory))
		}
		if entry.PublishedTime == nil {
			t.Error("published_time 未设置")
		}
	})

	t.Run("发布 + 同时改内容 → 只 +1（不重复加）", func(t *testing.T) {
		entry := newEntryForUpdate()
		req := &model.EntryUpdate{
			Status: statusPtr(model.EntryStatusPublished),
			Values: map[string]interface{}{"title": "新标题"},
		}

		if _, err := prepareEntryUpdate(entry, req, nil, UpdateOptions{AllowPublish: true}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if entry.Version != 2 {
			t.Fatalf("version = %d, want 2（发布副作用已经 ++，不得再加一次）", entry.Version)
		}
		if len(entry.VersionHistory) != 1 {
			t.Fatalf("version_history = %d 条, want 1", len(entry.VersionHistory))
		}
	})

	t.Run("已发布 → draft（取消发布）+ 改内容 → 只 +1（内容那一次）", func(t *testing.T) {
		entry := newEntryForUpdate()
		entry.Status = model.EntryStatusPublished
		entry.Version = 5

		req := &model.EntryUpdate{
			Status: statusPtr(model.EntryStatusDraft),
			Values: map[string]interface{}{"title": "改后的标题"},
		}
		if _, err := prepareEntryUpdate(entry, req, nil, UpdateOptions{AllowPublish: true}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if entry.Status != model.EntryStatusDraft {
			t.Errorf("status = %q, want draft", entry.Status)
		}
		if entry.PublishedTime != nil || entry.PublishedBy != nil {
			t.Errorf("取消发布必须清空 published_*（time=%v by=%v）", entry.PublishedTime, entry.PublishedBy)
		}
		if entry.Version != 6 {
			t.Fatalf("version = %d, want 6（取消发布本身不 ++，内容变更 +1）", entry.Version)
		}
	})

	t.Run("仅取消发布（无内容变更）→ version 不变", func(t *testing.T) {
		entry := newEntryForUpdate()
		entry.Status = model.EntryStatusPublished
		entry.Version = 5

		req := &model.EntryUpdate{Status: statusPtr(model.EntryStatusDraft)}
		if _, err := prepareEntryUpdate(entry, req, nil, UpdateOptions{AllowPublish: true}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if entry.Version != 5 {
			t.Fatalf("version = %d, want 5（status-only 变更不涨版本）", entry.Version)
		}
		if len(entry.VersionHistory) != 0 {
			t.Errorf("version_history 不该被写（=%d 条）", len(entry.VersionHistory))
		}
	})
}

// TestPrepareEntryUpdateKeepsStatusPermissionGuard 权限校验早于任何副作用（既有行为回归）。
func TestPrepareEntryUpdateKeepsStatusPermissionGuard(t *testing.T) {
	entry := newEntryForUpdate()
	req := &model.EntryUpdate{
		Status: statusPtr(model.EntryStatusPublished),
		Values: map[string]interface{}{"title": "不该被应用"},
	}

	_, err := prepareEntryUpdate(entry, req, nil, UpdateOptions{AllowPublish: false})
	if !errors.Is(err, ErrEntryStatusForbidden) {
		t.Fatalf("err = %v, want ErrEntryStatusForbidden", err)
	}
	// 无权限 → 不该有任何副作用（不开事务、不改 version / status / values 判定）
	if entry.Status != model.EntryStatusDraft || entry.Version != 1 {
		t.Fatalf("无权限时仍有副作用：status=%q version=%d", entry.Status, entry.Version)
	}
}

// TestPrepareEntryUpdateRejectsInvalidStatus 非法枚举值仍由 service 层兜底（第一道在 binding）。
func TestPrepareEntryUpdateRejectsInvalidStatus(t *testing.T) {
	entry := newEntryForUpdate()
	_, err := prepareEntryUpdate(entry, &model.EntryUpdate{Status: statusPtr("bogus")}, nil, UpdateOptions{AllowPublish: true})
	if !errors.Is(err, ErrInvalidEntryStatus) {
		t.Fatalf("err = %v, want ErrInvalidEntryStatus", err)
	}
	if entry.Version != 1 {
		t.Fatalf("非法请求改了 version：%d", entry.Version)
	}
}

// TestApplyEntryContentFieldsValuesNilVsEmpty ⑤ 的核心：nil 与空 map 必须区分开。
func TestApplyEntryContentFieldsValuesNilVsEmpty(t *testing.T) {
	t.Run("未传 values（nil）→ 无内容变更", func(t *testing.T) {
		entry := newEntryForUpdate()
		if changed := applyEntryContentFields(entry, &model.EntryUpdate{}); changed {
			t.Fatal("values 未传却判定为内容变更")
		}
	})

	t.Run("显式空对象 {} → 判定为内容变更（清空全部字段）", func(t *testing.T) {
		entry := newEntryForUpdate()
		req := &model.EntryUpdate{Values: map[string]interface{}{}}
		if req.Values == nil {
			t.Fatal("测试构造有误：{} 必须是非 nil 空 map")
		}
		if changed := applyEntryContentFields(entry, req); !changed {
			t.Fatal("values={} 必须算内容变更（否则清空最后一个字段不涨版本）")
		}
	})

	t.Run("非空 values → 判定为内容变更", func(t *testing.T) {
		entry := newEntryForUpdate()
		if changed := applyEntryContentFields(entry, &model.EntryUpdate{
			Values: map[string]interface{}{"title": "x"},
		}); !changed {
			t.Fatal("values 非空必须算内容变更")
		}
	})
}

// TestApplyEntryContentFieldsMutates 字段赋值行为不变（原来 Update 里的直写逻辑搬进来）。
func TestApplyEntryContentFieldsMutates(t *testing.T) {
	entry := newEntryForUpdate()
	applyEntryContentFields(entry, &model.EntryUpdate{
		Locale:         strPtr("en-US"),
		SEOTitle:       strPtr("T"),
		SEODescription: strPtr("D"),
		SEOKeywords:    []string{"k"},
		SortWeight:     intPtrSvc(99),
	})
	if entry.Locale != "en-US" || entry.SEOTitle != "T" || entry.SEODescription != "D" ||
		len(entry.SEOKeywords) != 1 || entry.SEOKeywords[0] != "k" || entry.SortWeight != 99 {
		t.Fatalf("字段未按请求赋值：%+v", entry)
	}
}

func statusPtr(s model.EntryStatus) *model.EntryStatus { return &s }
func timePtr(t time.Time) *time.Time                   { return &t }
