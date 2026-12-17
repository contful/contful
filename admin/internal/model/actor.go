// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package model

import "github.com/google/uuid"

// ActorType 操作主体类型（v1.9 / D6，arch §4.2 / §7）。
//
// 取值与 contful_audit_logs.actor_type 的 CHECK 口径一致：
//
//	"user"  —— 人类用户（JWT 通道），主体 ID = contful_system_users.id
//	"token" —— API Token（ctf_ 通道），主体 ID = contful_tokens.id，
//	           此时审计行的 user_id 是"责任人"（token.created_by，可为 NULL）
type ActorType string

const (
	// ActorUser 人类用户主体（JWT 通道）
	ActorUser ActorType = "user"
	// ActorToken API Token 主体（ctf_ 通道）
	ActorToken ActorType = "token"
)

// Actor 一次请求的操作主体（v1.9）。
//
// 与「责任人」严格区分：
//   - JWT 通道：调用者就是人 → Type=user、ID=claims.UserID、UserID=&claims.UserID
//   - Token 通道：调用者是 Token → Type=token、ID=token.ID、
//     UserID=token.created_by（责任人，可为 nil）
//
// ID 永远非空（鉴权成功必然有一个主体），UserID 可空。
// 禁止在 Token 通道里伪造人类身份（arch §5.5「禁止事项」）。
type Actor struct {
	Type   ActorType  // 主体类型：user | token
	ID     uuid.UUID  // 主体 ID：user→system_users.id；token→tokens.id
	UserID *uuid.UUID // 责任人：JWT→claims.UserID；token→token.created_by（可 nil）
	Name   string     // 仅 token 通道填充：token.name（写审计 details 用）
}

// EffectiveUserID 返回该主体的「责任人」ID（可空）。
//
// 与 AuditLog.EffectiveActorID 的读取语义配对：
//
//	Token 主体 → 责任人（token.created_by，可 nil → 落库为 NULL，
//	             语义是「这张 Token 没有责任人」，绝不回落成 token id）
//	User  主体 → 主体自身 ID（与 v1.8.0 的 user_id 逐字同值）
func (a Actor) EffectiveUserID() *uuid.UUID {
	if a.UserID != nil {
		u := *a.UserID
		return &u
	}
	if a.Type == ActorUser {
		id := a.ID
		return &id
	}
	return nil
}
