// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"errors"

	"github.com/contful/contful/admin/internal/model"
)

// EntryStatusTransition 一次状态流转的解析结果（纯值对象，用于权限判定与审计）
type EntryStatusTransition struct {
	From                model.EntryStatus // 流转前状态
	To                  model.EntryStatus // 流转后状态
	Changed             bool              // From != To
	RequiresPublishPerm bool              // 是否跨越 published 边界
	Reason              string            // no-op / publish / unpublish / internal
}

// UpdateOptions Update 的可选行为，由 handler 按调用方权限填充
//
// 权限判定只发生在 middleware / handler 层，service 层只接受这个纯 bool 开关，
// 从而保持服务层可脱离 DB 与 gin.Context 单测。
type UpdateOptions struct {
	// AllowPublish 调用方是否具备 entry:publish（或是超级管理员）。
	// 为 false 时，任何跨越 published 边界的写操作都会被拒绝（ErrEntryStatusForbidden）。
	AllowPublish bool
}

// 状态流转原因（EntryStatusTransition.Reason 的取值）
const (
	// EntryStatusReasonNoop 无变化（幂等：不做任何副作用，也不 version++）
	EntryStatusReasonNoop = "no-op"
	// EntryStatusReasonPublish 进入已发布态（补齐发布副作用）
	EntryStatusReasonPublish = "publish"
	// EntryStatusReasonUnpublish 离开已发布态（补齐取消发布副作用）
	EntryStatusReasonUnpublish = "unpublish"
	// EntryStatusReasonInternal 未跨 published 边界的内部态切换（draft <-> archived）
	EntryStatusReasonInternal = "internal"
)

var (
	// ErrInvalidEntryStatus 非法状态枚举值（→ 400）
	ErrInvalidEntryStatus = errors.New("invalid entry status: must be one of draft|published|archived")
	// ErrEntryStatusForbidden 跨越 published 边界但缺少 entry:publish 权限（→ 403）
	ErrEntryStatusForbidden = errors.New("entry status transition requires entry:publish permission")
)

// IsValidEntryStatus 判断是否为合法的条目状态枚举值。
func IsValidEntryStatus(s model.EntryStatus) bool {
	switch s {
	case model.EntryStatusDraft, model.EntryStatusPublished, model.EntryStatusArchived:
		return true
	default:
		return false
	}
}

// ResolveEntryStatusTransition 解析一次状态流转（纯函数，不依赖 DB / gin.Context）。
//
// 唯一判据：
//
//	RequiresPublishPerm = (from == published) XOR (to == published)
//
// 即任何「进入」或「离开」已发布态的写操作都需要 entry:publish；
// 三个状态之间两两互转都允许（不做人为禁转），风险全部收敛到
// 「跨 published 边界必须 entry:publish + 副作用补齐」。
//
// 非法枚举值（含空串）返回 ErrInvalidEntryStatus。
func ResolveEntryStatusTransition(from, to model.EntryStatus) (EntryStatusTransition, error) {
	if !IsValidEntryStatus(from) || !IsValidEntryStatus(to) {
		return EntryStatusTransition{From: from, To: to}, ErrInvalidEntryStatus
	}

	tr := EntryStatusTransition{
		From:    from,
		To:      to,
		Changed: from != to,
	}

	// 进入或离开 published 都需要 entry:publish（异或，二者不会同时成立）
	tr.RequiresPublishPerm = (from == model.EntryStatusPublished) != (to == model.EntryStatusPublished)

	switch {
	case !tr.Changed:
		tr.Reason = EntryStatusReasonNoop
	case tr.To == model.EntryStatusPublished:
		tr.Reason = EntryStatusReasonPublish
	case tr.From == model.EntryStatusPublished:
		tr.Reason = EntryStatusReasonUnpublish
	default:
		tr.Reason = EntryStatusReasonInternal
	}

	return tr, nil
}
