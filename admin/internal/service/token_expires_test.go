// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件是 v1.9.1 ①（expires_in_days 空操作）在 service 层的判据测试。
//
// APITokenService 的 Create/Update 直接依赖 *repository.APITokenRepository（真库），
// 本包没有 DB 测试夹具 —— 所以这里做两件事：
//  1. 按 Create / Update **实际的调用形态**（current 分别为 nil / 现有值）表驱动地钉住
//     语义：30 天 → expires_time≈now+30d；0 → nil；负 → 400；更新时 nil 不动 / 0 切永久；
//  2. 源码守卫：Create 与 Update 都必须把 req.ExpiresInDays 交给 model.ResolveExpiresTime
//     （否则又会退回「只认 expires_time、expires_in_days 被静默忽略」的空操作）。

// findServiceMethodBody 切出 service/token.go 里某个方法（不含 receiver 类型约束）的源码段。
func findServiceMethodBody(src, method string) (string, bool) {
	sig := "func (s *APITokenService) " + method + "("
	i := strings.Index(src, sig)
	if i < 0 {
		return "", false
	}
	rest := src[i:]
	if j := strings.Index(rest[len(sig):], "\nfunc "); j >= 0 {
		return rest[:len(sig)+j], true
	}
	return rest, true
}

// TestTokenServiceResolvesExpiresInDays Create / Update 的调用形态必须落在同一套语义上。
func TestTokenServiceResolvesExpiresInDays(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	days := func(n int) *int { return &n }
	future := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

	// ① Create：current 恒为 nil
	createCases := []struct {
		name    string
		days    *int
		wantNil bool
		wantAdd time.Duration
		wantErr error
	}{
		{name: "Console 选 30 天 → now+30d（不再是永久）", days: days(30), wantAdd: 30 * 24 * time.Hour},
		{name: "Console 选永久（0）→ nil", days: days(0), wantNil: true},
		{name: "未传 → nil（永久）", days: nil, wantNil: true},
		{name: "负天数 → ErrInvalidExpiresInDays", days: days(-3), wantErr: model.ErrInvalidExpiresInDays},
	}
	for _, c := range createCases {
		t.Run("create/"+c.name, func(t *testing.T) {
			got, err := model.ResolveExpiresTime(now, nil, c.days, nil)
			if c.wantErr != nil {
				if !errors.Is(err, c.wantErr) {
					t.Fatalf("err = %v, want %v", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if c.wantNil {
				if got != nil {
					t.Fatalf("expires = %v, want nil", got)
				}
				return
			}
			if got == nil || got.Sub(now) != c.wantAdd {
				t.Fatalf("expires = %v, want now+%v", got, c.wantAdd)
			}
		})
	}

	// ② Update：current = 现有有效期
	updateCases := []struct {
		name    string
		days    *int
		wantNil bool
		wantAdd time.Duration
		wantErr error
	}{
		{name: "传 90 天 → 从 now 重算", days: days(90), wantAdd: 90 * 24 * time.Hour},
		{name: "传 0 → 切回永久（nil）", days: days(0), wantNil: true},
		{name: "不传 → 原有效期不动", days: nil, wantAdd: future.Sub(now)},
		{name: "负天数 → ErrInvalidExpiresInDays", days: days(-1), wantErr: model.ErrInvalidExpiresInDays},
	}
	for _, c := range updateCases {
		t.Run("update/"+c.name, func(t *testing.T) {
			current := future
			got, err := model.ResolveExpiresTime(now, &current, c.days, nil)
			if c.wantErr != nil {
				if !errors.Is(err, c.wantErr) {
					t.Fatalf("err = %v, want %v", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if c.wantNil {
				if got != nil {
					t.Fatalf("expires = %v, want nil", got)
				}
				return
			}
			if got == nil || !got.Equal(now.Add(c.wantAdd)) {
				t.Fatalf("expires = %v, want %v", got, now.Add(c.wantAdd))
			}
		})
	}
}

// TestTokenServiceExpiresInDaysWired Create 与 Update 都必须调用 model.ResolveExpiresTime，
// 并且不得再有「只认 req.ExpiresTime」的旧写法。
func TestTokenServiceExpiresInDaysWired(t *testing.T) {
	b, err := os.ReadFile("token.go")
	if err != nil {
		t.Fatalf("读取 service/token.go 失败: %v", err)
	}
	src := string(b)

	for _, method := range []string{"Create", "Update"} {
		t.Run(method, func(t *testing.T) {
			body, ok := findServiceMethodBody(src, method)
			if !ok {
				t.Fatalf("未找到 (*APITokenService).%s", method)
			}
			if !strings.Contains(body, "model.ResolveExpiresTime(") {
				t.Fatalf("APITokenService.%s 未调用 model.ResolveExpiresTime："+
					"expires_in_days 会再次变成空操作", method)
			}
			if !strings.Contains(body, "req.ExpiresInDays") {
				t.Fatalf("APITokenService.%s 没有把 req.ExpiresInDays 传下去", method)
			}
			// 旧写法：`if req.ExpiresTime != nil { token.ExpiresTime = req.ExpiresTime }`
			// 它会绕过 expires_in_days（且与 ResolveExpiresTime 的分支顺序打架）
			if strings.Contains(body, "token.ExpiresTime = req.ExpiresTime") {
				t.Errorf("APITokenService.%s 仍有旧的「只认 expires_time」赋值", method)
			}
		})
	}
}
