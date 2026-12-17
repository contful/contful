// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/model"
)

// ActorContextKey gin 上下文键：操作主体（model.Actor），仅 Token 通道写入。
//
// JWT 通道**不写**它 —— GetActor 会从 claims / "user" 现场合成，
// 这样 v1.8.0 的写入语义（user_id = claims.UserID）逐字不变。
const ActorContextKey = "actor"

// GetActor 取本次请求的操作主体（v1.9 / arch §5.5）。
//
// 三条路径，顺序即优先级：
//  1. Token 通道：tokenAuth 已写入 ActorContextKey → 直接返回
//     （**即使 UserID == nil 也返回 ok=true**，审计必须照写一行）
//  2. JWT 通道  ：与 v1.8.0 同源同值 —— 先看中间件写入的 "user"（uuid.UUID），
//     没有则回落到 claims，合成 Actor{user, userID, &userID, ""}
//  3. 两者都没有：ok=false（= 中间件没跑，属编程错误）
func GetActor(c *gin.Context) (model.Actor, bool) {
	if val, exists := c.Get(ActorContextKey); exists {
		switch a := val.(type) {
		case model.Actor:
			return a, true
		case *model.Actor:
			if a != nil {
				return *a, true
			}
		}
	}

	// JWT 通道：与 v1.8.0 的 LogFromGin 读的是同一个 key（"user"），逐字同值
	if userIDVal, exists := c.Get(UserContextKey); exists {
		if uid, ok := userIDVal.(uuid.UUID); ok {
			u := uid
			return model.Actor{Type: model.ActorUser, ID: uid, UserID: &u}, true
		}
	}

	// 兜底：只有 claims（例如只注入了 claims 的调用方 / 单测）
	if claimsVal, exists := c.Get(ClaimsContextKey); exists {
		if claims, ok := claimsVal.(*Claims); ok && claims != nil {
			u := claims.UserID
			return model.Actor{Type: model.ActorUser, ID: u, UserID: &u}, true
		}
	}

	return model.Actor{}, false
}

// GetActorUserID 「责任人」ID（可空）。
//
// **所有需要写 created_by / published_by / uploaded_by 的地方都必须用它**，
// 禁止再直接用 middleware.GetUserID 或 c.Get("user")：
//
//	JWT   → claims.UserID（与 v1.8.0 的 GetUserID 逐字同值）
//	Token → token.CreatedBy（可 nil → 落库为 NULL，语义是"无责任人"；
//	        绝不允许写成 token id —— arch §5.7 不变量 5）
func GetActorUserID(c *gin.Context) *uuid.UUID {
	// Token 通道：责任人 = token.created_by，可为 nil
	if tc := GetTokenContext(c); tc != nil {
		return tc.CreatedBy
	}

	// JWT 通道：与 v1.8.0 的 GetUserID 完全等价
	if uid, ok := GetUserID(c); ok {
		return uid
	}

	// 兜底：只有 Actor 上下文而无 TokenContext（异常装配，不应发生）
	if actor, ok := GetActor(c); ok {
		return actor.EffectiveUserID()
	}

	return nil
}
