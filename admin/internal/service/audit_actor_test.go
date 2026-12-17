// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/model"
)

// 本文件守 v1.9 D6 的审计主体语义（ai/release-arch-v1.9.0.md §7），全部是纯函数断言，
// 不连 DB（与 audit_content_test.go 同口径）。
//
// 三条不变式：
//  1. JWT 用户：actor_type=user / actor_id=user_id / details 不追加任何东西（v1.8.0 逐字一致）；
//  2. Token（有责任人）：actor_type=token / actor_id=token.ID / user_id=责任人，
//     且 user_id **绝不能**等于 token.ID（§5.7 不变量 5）；
//  3. Token（无责任人）：user_id=NULL 但行**照样写**（§5.7 不变量 4 / R5 "不允许执行成功但无审计"），
//     且 `;actor=token:<name>` 追加在最终 details 之后（不被 WithDetails 覆盖）。

func TestBuildAuditLogJWTUserParity(t *testing.T) {
	userID := uuid.New()

	got := buildAuditLog(model.Actor{Type: model.ActorUser, ID: userID, UserID: &userID},
		model.AuditLevelInfo, model.AuditTypeContent, "entry:create",
		WithDetails("schema_id=abc"))

	if got.ActorType != model.ActorUser {
		t.Errorf("ActorType = %q, want %q", got.ActorType, model.ActorUser)
	}
	if got.ActorID == nil || *got.ActorID != userID {
		t.Errorf("ActorID = %v, want %s", got.ActorID, userID)
	}
	if got.UserID == nil || *got.UserID != userID {
		t.Errorf("UserID = %v, want %s（与 v1.8.0 逐字同值）", got.UserID, userID)
	}
	if got.Details != "schema_id=abc" {
		t.Errorf("Details = %q, want %q（人操作不追加 actor 后缀）", got.Details, "schema_id=abc")
	}
	if eff := got.EffectiveActorID(); eff == nil || *eff != userID {
		t.Errorf("EffectiveActorID = %v, want %s", eff, userID)
	}
}

func TestBuildAuditLogTokenWithOwner(t *testing.T) {
	tokenID := uuid.New()
	owner := uuid.New()

	got := buildAuditLog(
		model.Actor{Type: model.ActorToken, ID: tokenID, UserID: &owner, Name: "mcp-agent"},
		model.AuditLevelInfo, model.AuditTypeContent, "entry:create",
		WithDetails("schema_id=abc"))

	if got.ActorType != model.ActorToken {
		t.Errorf("ActorType = %q, want %q", got.ActorType, model.ActorToken)
	}
	if got.ActorID == nil || *got.ActorID != tokenID {
		t.Fatalf("ActorID = %v, want %s（主体 ID 是 token.id）", got.ActorID, tokenID)
	}
	if got.UserID == nil || *got.UserID != owner {
		t.Fatalf("UserID = %v, want %s（user_id 是责任人 token.created_by）", got.UserID, owner)
	}
	if *got.UserID == tokenID {
		t.Fatalf("UserID == token.ID —— user_id 绝不允许写成 token id（§5.7 不变量 5）")
	}
	// 后缀追加在最终 details 之后
	if got.Details != "schema_id=abc;actor=token:mcp-agent" {
		t.Errorf("Details = %q, want %q", got.Details, "schema_id=abc;actor=token:mcp-agent")
	}
	if eff := got.EffectiveActorID(); eff == nil || *eff != tokenID {
		t.Errorf("EffectiveActorID = %v, want %s（新行取 actor_id）", eff, tokenID)
	}
}

func TestBuildAuditLogTokenWithoutOwner(t *testing.T) {
	tokenID := uuid.New()

	got := buildAuditLog(
		model.Actor{Type: model.ActorToken, ID: tokenID, Name: "ci-token"},
		model.AuditLevelWarn, model.AuditTypeContent, "entry:delete")

	if got.UserID != nil {
		t.Fatalf("UserID = %v, want nil（无责任人的 Token → user_id NULL）", got.UserID)
	}
	if got.ActorType != model.ActorToken || got.ActorID == nil || *got.ActorID != tokenID {
		t.Fatalf("actor = (%q, %v), want (token, %s)", got.ActorType, got.ActorID, tokenID)
	}
	// 空 details 也带主体标识（不带前导分号）
	if got.Details != "actor=token:ci-token" {
		t.Errorf("Details = %q, want %q", got.Details, "actor=token:ci-token")
	}
	// 历史行读取语义：actor_id 有值就取它
	if eff := got.EffectiveActorID(); eff == nil || *eff != tokenID {
		t.Errorf("EffectiveActorID = %v, want %s", eff, tokenID)
	}
}

// TestBuildAuditLogActorSuffixSurvivesCallerDetails 主体后缀必须在 applyLogOptions 之后追加，
// 因此调用方的 WithDetails(...) 不会把它整段冲掉（applyLogOptions 是"后者覆盖前者"）。
func TestBuildAuditLogActorSuffixSurvivesCallerDetails(t *testing.T) {
	tokenID := uuid.New()

	got := buildAuditLog(
		model.Actor{Type: model.ActorToken, ID: tokenID, Name: "mcp-agent"},
		model.AuditLevelInfo, model.AuditTypeContent, "entry:update",
		WithDetails("schema_id=abc;status=draft->published;version=2"),
		WithDetails("schema_id=abc;status=draft->published;version=3"),
	)

	if strings.Count(got.Details, "actor=token:") != 1 {
		t.Fatalf("Details = %q, want exactly one actor suffix", got.Details)
	}
	if !strings.HasSuffix(got.Details, ";actor=token:mcp-agent") {
		t.Fatalf("Details = %q, want suffix %q", got.Details, ";actor=token:mcp-agent")
	}
	if !strings.Contains(got.Details, "version=3") {
		t.Fatalf("Details = %q, want last caller WithDetails to win", got.Details)
	}
}

// TestAuditLogEffectiveActorID 读取侧语义：COALESCE(actor_id, user_id)。
func TestAuditLogEffectiveActorID(t *testing.T) {
	actorID := uuid.New()
	userID := uuid.New()

	tests := []struct {
		name string
		log  *model.AuditLog
		want *uuid.UUID
	}{
		{
			name: "新行：actor_id 有值 → 取 actor_id",
			log:  &model.AuditLog{ActorID: &actorID, UserID: &userID},
			want: &actorID,
		},
		{
			name: "历史行：actor_id = NULL → 回落 user_id",
			log:  &model.AuditLog{UserID: &userID},
			want: &userID,
		},
		{
			name: "两列皆空 → nil",
			log:  &model.AuditLog{},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.log.EffectiveActorID()
			switch {
			case tt.want == nil && got != nil:
				t.Fatalf("EffectiveActorID = %v, want nil", got)
			case tt.want != nil && (got == nil || *got != *tt.want):
				t.Fatalf("EffectiveActorID = %v, want %s", got, tt.want)
			}
		})
	}
}
