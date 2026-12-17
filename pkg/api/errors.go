// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// envelope admin / openapi 的统一响应信封：{code, msg, data}（arch §3.4 / F10）。
//
// code 在两端语义不同（admin 用 HTTP 码，openapi 用 40101/40301 这类业务码），
// 所以**客户端分支只看 Status，不看 Code**（arch §3.4 口径）。
type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// ApiError 服务端返回的非 2xx 响应（arch §15.1 E3 关键签名）。
//
// 关键约定：**Msg 原样透出**服务端的 msg —— 它是写给 LLM / 人看的可操作文案
// （例如 "token lacks required scope: publish (required by entry:publish)"），
// 客户端绝不允许把它改写成 "forbidden" 之类的通用词（arch §3.4 / E3 Review 关注 ④）。
type ApiError struct {
	// Status HTTP 状态码（分支判据）。
	Status int
	// Code 服务端信封里的 code（admin：HTTP 码；openapi：40101/40301 等业务码）。
	// 跨端不保证一致，**不要**用它做分支。
	Code int
	// Msg 服务端 msg，原样透出，未做任何改写。
	Msg string
	// Data 服务端响应里的 data 原文（409 的 blocked[] 等），未解析时可为空。
	Data json.RawMessage
}

// Error 实现 error。格式为 "api: <status> <msg>"，msg 逐字保留。
func (e *ApiError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Msg != "" {
		return fmt.Sprintf("api: %d %s", e.Status, e.Msg)
	}
	return fmt.Sprintf("api: %d %s", e.Status, http.StatusText(e.Status))
}

// IsAuth 401：Token/JWT 无效、过期或缺失。
func (e *ApiError) IsAuth() bool {
	return e != nil && e.Status == http.StatusUnauthorized
}

// IsScopeDenied 403：缺 scope / 白名单外 / 站点不匹配。
//
// 注意 403 有三种成因（arch §3.4），区分请看 Msg 或 IsSiteConflict() / RequiredScope()。
func (e *ApiError) IsScopeDenied() bool {
	return e != nil && e.Status == http.StatusForbidden
}

// IsConflict 409：资源被引用保护拦下（data.blocked 给出引用方）。
func (e *ApiError) IsConflict() bool {
	return e != nil && e.Status == http.StatusConflict
}

// IsNotFound 404。
func (e *ApiError) IsNotFound() bool {
	return e != nil && e.Status == http.StatusNotFound
}

// IsBadRequest 400 / 422：参数非法（含未知 scope、X-Site-ID 非法、字段校验失败）。
func (e *ApiError) IsBadRequest() bool {
	if e == nil {
		return false
	}
	return e.Status == http.StatusBadRequest || e.Status == http.StatusUnprocessableEntity
}

// IsSiteConflict 403 且文案是站点不匹配（arch §5.4）。
func (e *ApiError) IsSiteConflict() bool {
	return e != nil && e.Status == http.StatusForbidden && strings.HasPrefix(e.Msg, "site mismatch:")
}

// RequiredScope 从 403 文案里解析出「缺哪个 scope」。
//
// 两种文案（arch §3.4）：
//
//	admin   : "token lacks required scope: publish (required by entry:publish)"  → "publish"
//	openapi : "token lacks required scope: write_draft"                          → "write_draft"
//
// 解析不出来（白名单外 / 站点不匹配 / 非 403）时返回空串。
// 用途：MCP 据它给出「这张 token 缺 X，请重新签发」的可操作错误（AC21）。
func (e *ApiError) RequiredScope() string {
	if e == nil {
		return ""
	}
	const marker = "token lacks required scope:"
	idx := strings.Index(e.Msg, marker)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(e.Msg[idx+len(marker):])
	// 截断到第一个空格或左括号：admin 文案带 " (required by ...)" 尾巴
	if cut := strings.IndexAny(rest, " ("); cut >= 0 {
		rest = rest[:cut]
	}
	return strings.TrimSpace(rest)
}

// Blocked 解析 409 响应 data.blocked（资源删除被引用保护，arch §6 / F11）。
//
// 契约形态：{"blocked":[{"asset_id","name","used_count"}]}。
// 文件夹删除被拦时服务端给的是 data.folder_id + data.blocked_count（不列 blocked[]），
// 此时返回 nil，调用方据 IsConflict() 自行处理。
func (e *ApiError) Blocked() []AssetInUseItem {
	if e == nil || len(e.Data) == 0 {
		return nil
	}
	var payload struct {
		Blocked []AssetInUseItem `json:"blocked"`
	}
	if err := json.Unmarshal(e.Data, &payload); err != nil {
		return nil
	}
	return payload.Blocked
}

// ReferencingEntries 解析 409 响应 data.referencing_entries（条目删除被引用保护）。
func (e *ApiError) ReferencingEntries() []ReferencingEntry {
	if e == nil || len(e.Data) == 0 {
		return nil
	}
	var payload struct {
		ReferencingEntries []ReferencingEntry `json:"referencing_entries"`
	}
	if err := json.Unmarshal(e.Data, &payload); err != nil {
		return nil
	}
	return payload.ReferencingEntries
}

// AsApiError 取 error 链上的 *ApiError（errors.As 的糖）。
func AsApiError(err error) (*ApiError, bool) {
	if err == nil {
		return nil, false
	}
	var apiErr *ApiError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}

// decodeEnvelope 把 HTTP 响应翻译成 (data, error)。
//
// 分支只看 status（arch §3.4 口径）：< 400 → 返回 data 原文；>= 400 → 构造 *ApiError。
// 非 JSON 响应不会被吞掉：msg 里带上原文片段，保证「原样透出」。
func decodeEnvelope(status int, raw []byte) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))

	var env envelope
	decoded := false
	if trimmed != "" {
		if err := json.Unmarshal(raw, &env); err == nil {
			decoded = true
		}
	}

	if status >= http.StatusBadRequest {
		apiErr := &ApiError{Status: status}
		if decoded {
			apiErr.Code = env.Code
			apiErr.Msg = env.Msg
			apiErr.Data = env.Data
		}
		if apiErr.Msg == "" {
			// 信封缺失（网关 502 HTML / 空 body）时也不丢信息
			if trimmed != "" {
				apiErr.Msg = truncate(trimmed, 512)
			} else {
				apiErr.Msg = http.StatusText(status)
			}
		}
		return nil, apiErr
	}

	if !decoded {
		if trimmed == "" {
			// 204 / 空 body：合法成功，无 data
			return nil, nil
		}
		// 2xx 但不是信封（极少数直出场景）—— 原样返回，调用方按需解析
		return json.RawMessage(raw), nil
	}
	return env.Data, nil
}

// truncate 截断过长字符串（保留头部），用于错误文案兜底。
func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
