// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// 本文件是 v1.9.1 ①（expires_in_days 空操作）的判据测试。
//
// 背景：Console 的「30/90/180/365 天 / 永久」下拉一直发 expires_in_days，但 admin 的
// APITokenCreate/Update 只声明了 expires_time —— 该字段被 gin 静默忽略，于是
// 「选 30 天实际签发永久」。修复把「有效期归一」收敛到 model.ResolveExpiresTime 一处。

// intPtr 构造 *int（表驱动用例用）
func intPtr(v int) *int { return &v }

// TestResolveExpiresTimeCreate 创建语义：expires_time 为空时按 days 算，0/nil → 永久。
func TestResolveExpiresTimeCreate(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	absolute := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		days        *int
		expiresTime *time.Time
		// wantNil 结果应为 nil（永久）
		wantNil bool
		// wantOffset 相对 now 的偏移（wantNil 为 false 且 wantExact 为 nil 时校验）
		wantOffset time.Duration
		wantExact  *time.Time
		wantErr    error
	}{
		{
			name:    "未传 days（Console 老版本 / curl）→ 永久",
			days:    nil,
			wantNil: true,
			wantErr: nil,
		},
		{
			name:    "days=0（下拉选「永久」）→ 永久",
			days:    intPtr(0),
			wantNil: true,
		},
		{
			name:       "days=30 → now + 30 天",
			days:       intPtr(30),
			wantOffset: 30 * 24 * time.Hour,
		},
		{
			name:       "days=90 → now + 90 天",
			days:       intPtr(90),
			wantOffset: 90 * 24 * time.Hour,
		},
		{
			name:       "days=365 → now + 365 天",
			days:       intPtr(365),
			wantOffset: 365 * 24 * time.Hour,
		},
		{
			name:       "days=1（边界最小值）→ now + 1 天",
			days:       intPtr(1),
			wantOffset: 24 * time.Hour,
		},
		{
			name:        "显式 expires_time → 原样",
			expiresTime: &absolute,
			wantExact:   &absolute,
		},
		{
			name:        "days 与 expires_time 同时给 → expires_time 为准",
			days:        intPtr(30),
			expiresTime: &absolute,
			wantExact:   &absolute,
		},
		{
			name:    "days=-1 → ErrInvalidExpiresInDays（400）",
			days:    intPtr(-1),
			wantErr: ErrInvalidExpiresInDays,
		},
		{
			name:        "days=-1 且同时给了 expires_time → 仍然 400（入参畸形不静默忽略）",
			days:        intPtr(-1),
			expiresTime: &absolute,
			wantErr:     ErrInvalidExpiresInDays,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create：current 恒为 nil（新建前没有有效期）
			got, err := ResolveExpiresTime(now, nil, tt.days, tt.expiresTime)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if got != nil {
					t.Fatalf("出错时 expires = %v, want nil", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			switch {
			case tt.wantNil:
				if got != nil {
					t.Fatalf("expires = %v, want nil（永久）", got)
				}
			case tt.wantExact != nil:
				if got == nil || !got.Equal(*tt.wantExact) {
					t.Fatalf("expires = %v, want %v（expires_time 优先）", got, tt.wantExact)
				}
			default:
				if got == nil {
					t.Fatalf("expires = nil, want now%+v", tt.wantOffset)
				}
				if diff := got.Sub(now); diff != tt.wantOffset {
					t.Fatalf("expires - now = %v, want %v", diff, tt.wantOffset)
				}
			}
		})
	}
}

// TestResolveExpiresTimeUpdate 更新语义：nil → 不动；0 → 切永久；>0 → 重算；<0 → 400。
func TestResolveExpiresTimeUpdate(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	existing := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		days        *int
		expiresTime *time.Time
		wantNil     bool
		wantKeep    bool // 保持 current 原样
		wantOffset  time.Duration
		wantErr     error
	}{
		{
			name:     "两个字段都没传 → 不动（保持原有效期）",
			wantKeep: true,
		},
		{
			name:    "days=0 → 清空（切成永久）",
			days:    intPtr(0),
			wantNil: true,
		},
		{
			name:       "days=90 → 从现在重算 90 天",
			days:       intPtr(90),
			wantOffset: 90 * 24 * time.Hour,
		},
		{
			name:    "days=-1 → 400",
			days:    intPtr(-1),
			wantErr: ErrInvalidExpiresInDays,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cur := existing
			got, err := ResolveExpiresTime(now, &cur, tt.days, tt.expiresTime)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			switch {
			case tt.wantKeep:
				if got == nil || !got.Equal(existing) {
					t.Fatalf("expires = %v, want %v（未传 = 不动）", got, existing)
				}
			case tt.wantNil:
				if got != nil {
					t.Fatalf("expires = %v, want nil（永久）", got)
				}
			default:
				if got == nil || got.Sub(now) != tt.wantOffset {
					t.Fatalf("expires = %v, want now%+v", got, tt.wantOffset)
				}
			}
		})
	}
}

// TestTokenDTOExpiresInDaysJSONJSON 字段名与「未传 ≠ 0」的 JSON 语义。
//
// 判据：`{"name":"x"}` → ExpiresInDays == nil（创建 = 永久）；
// `{"name":"x","expires_in_days":0}` → 非 nil 的 0（Update = 切成永久）。
func TestTokenDTOExpiresInDaysJSON(t *testing.T) {
	t.Run("create: 缺省 → nil", func(t *testing.T) {
		var req APITokenCreate
		if err := json.Unmarshal([]byte(`{"name":"mcp-agent"}`), &req); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if req.ExpiresInDays != nil {
			t.Fatalf("ExpiresInDays = %v, want nil", *req.ExpiresInDays)
		}
		if req.ExpiresTime != nil {
			t.Fatalf("ExpiresTime = %v, want nil", req.ExpiresTime)
		}
	})

	t.Run("create: 30 天", func(t *testing.T) {
		var req APITokenCreate
		if err := json.Unmarshal([]byte(`{"name":"mcp-agent","expires_in_days":30}`), &req); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if req.ExpiresInDays == nil || *req.ExpiresInDays != 30 {
			t.Fatalf("ExpiresInDays = %v, want 30", req.ExpiresInDays)
		}
	})

	t.Run("create: 显式 null → nil（永久）", func(t *testing.T) {
		var req APITokenCreate
		if err := json.Unmarshal([]byte(`{"name":"mcp-agent","expires_in_days":null}`), &req); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if req.ExpiresInDays != nil {
			t.Fatalf("ExpiresInDays = %v, want nil", *req.ExpiresInDays)
		}
	})

	t.Run("update: 缺省 → nil（不动） vs 0 → 非 nil（切成永久）", func(t *testing.T) {
		var absent, zero APITokenUpdate
		if err := json.Unmarshal([]byte(`{"name":"x"}`), &absent); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if absent.ExpiresInDays != nil {
			t.Fatalf("缺省时 ExpiresInDays = %v, want nil（不动有效期）", *absent.ExpiresInDays)
		}
		if err := json.Unmarshal([]byte(`{"expires_in_days":0}`), &zero); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if zero.ExpiresInDays == nil || *zero.ExpiresInDays != 0 {
			t.Fatalf("ExpiresInDays = %v, want 非 nil 的 0（切成永久）", zero.ExpiresInDays)
		}
	})
}
