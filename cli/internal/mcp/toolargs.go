// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/contful/contful/pkg/api"
)

// ----------------------------------------------------------------------------
// 入参解析
// ----------------------------------------------------------------------------

// Args 工具调用入参（mcp-go 交给 handler 的 arguments map 的取值封装）。
//
// 为什么自己做一层：arguments 是 `map[string]any` 的 JSON 原始形态（数字一律 float64，
// 显式 null 是 nil），每个 handler 各写一遍类型断言既啰嗦又容易漏「传了但类型错」的文案。
// 这里的约定：
//
//   - **类型错一律报错，不静默取默认值**（`page: "abc"` 必须让 LLM 知道它传错了，
//     而不是悄悄用默认值把结果变成另一批数据）；
//   - 缺省（键不存在）才用默认值；
//   - 显式 null 视为「清空」（只在 values 合并里有语义，见 update_entry）。
type Args struct {
	raw map[string]any
}

// NewArgs 包装 mcp-go 的 arguments（nil 安全）。
func NewArgs(raw map[string]any) Args {
	if raw == nil {
		raw = map[string]any{}
	}
	return Args{raw: raw}
}

// Raw 原始 arguments 副本访问（values 之类的自由形态入参直接用它）。
func (a Args) Raw() map[string]any { return a.raw }

// Has 是否显式传了某个键（含传 null）。
func (a Args) Has(key string) bool {
	_, ok := a.raw[key]
	return ok
}

// String 取字符串参数（缺省 → def；类型不是字符串 → 报错）。
func (a Args) String(key, def string) (string, error) {
	value, ok := a.raw[key]
	if !ok || value == nil {
		return def, nil
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("argument %q must be a string (got %s)", key, jsonKind(value))
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return def, nil
	}
	return text, nil
}

// StringPtr 取可选字符串参数：没传（或传 null）→ (nil, nil)；传了 → 指向 trim 后的值。
//
// 用途：seo_title / change_summary 这类「不传 = 不改」的可选字段（api.EntryUpdate 的 *string）。
func (a Args) StringPtr(key string) (*string, error) {
	value, ok := a.raw[key]
	if !ok || value == nil {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("argument %q must be a string (got %s)", key, jsonKind(value))
	}
	return &text, nil
}

// Int 取整数参数（缺省 → def；接受 float64 整数与数字字符串，其它 → 报错）。
func (a Args) Int(key string, def int) (int, error) {
	value, ok := a.raw[key]
	if !ok || value == nil {
		return def, nil
	}
	switch v := value.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, fmt.Errorf("argument %q must be an integer (got %v)", key, v)
		}
		return int(v), nil
	case float32:
		if v != float32(int(v)) {
			return 0, fmt.Errorf("argument %q must be an integer (got %v)", key, v)
		}
		return int(v), nil
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0, fmt.Errorf("argument %q must be an integer (got %v)", key, v)
		}
		return int(parsed), nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return def, nil
		}
		var parsed int
		if _, err := fmt.Sscanf(trimmed, "%d", &parsed); err != nil {
			return 0, fmt.Errorf("argument %q must be an integer (got %q)", key, v)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("argument %q must be an integer (got %s)", key, jsonKind(value))
	}
}

// IntPtr 取可选整数参数（没传 → (nil, nil)）。
func (a Args) IntPtr(key string) (*int, error) {
	if _, ok := a.raw[key]; !ok {
		return nil, nil
	}
	if a.raw[key] == nil {
		return nil, nil
	}
	value, err := a.Int(key, 0)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

// Bool 取布尔参数（缺省 → def；接受 "true"/"false" 字符串）。
func (a Args) Bool(key string, def bool) (bool, error) {
	value, ok := a.raw[key]
	if !ok || value == nil {
		return def, nil
	}
	switch v := value.(type) {
	case bool:
		return v, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no":
			return false, nil
		}
	}
	return false, fmt.Errorf("argument %q must be a boolean (got %s)", key, jsonKind(value))
}

// StringSlice 取字符串数组参数（缺省 → nil；接受单个字符串或逗号串，便于 LLM 少犯错）。
func (a Args) StringSlice(key string) ([]string, error) {
	value, ok := a.raw[key]
	if !ok || value == nil {
		return nil, nil
	}
	switch v := value.(type) {
	case []string:
		return trimmedList(v), nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("argument %q must be an array of strings (got an element of type %s)",
					key, jsonKind(item))
			}
			out = append(out, text)
		}
		return trimmedList(out), nil
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, nil
		}
		return trimmedList(strings.Split(v, ",")), nil
	default:
		return nil, fmt.Errorf("argument %q must be an array of strings (got %s)", key, jsonKind(value))
	}
}

// Object 取对象参数（缺省 → nil）。values 用它的自由形态。
func (a Args) Object(key string) (map[string]any, error) {
	value, ok := a.raw[key]
	if !ok || value == nil {
		return nil, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("argument %q must be an object of field name → value (got %s)", key, jsonKind(value))
	}
	return object, nil
}

// trimmedList 去掉空白元素并 trim 每项（保序、不去重 —— 去重交给 joinCSV/populate）。
func trimmedList(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// jsonKind 给错误文案用的 JSON 类型名。
func jsonKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, float32, int, int64:
		return "number"
	case []any, []string:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// ----------------------------------------------------------------------------
// 参数校验（失败都是「工具层本地报错」，不发请求 —— 省一次往返）
// ----------------------------------------------------------------------------

// MaxPopulateFields populate 的字段数上限（PRD §7.3 第 6 条 / arch R3）。
const MaxPopulateFields = 5

// parsePopulate 校验并归并 populate 参数。
//
// 三条约束（PRD §7.3 第 6 条）：
//   - 单次 ≤ 5 个字段名（服务端硬限定是 5，客户端先报错省一次往返）；
//   - 只支持 1 跳：字段名里带 "." 直接报错（服务端也会 400，但文案不如这里清楚）；
//   - 去重保序（重复项会白占 5 个配额）。
func parsePopulate(args Args, key string) ([]string, error) {
	items, err := args.StringSlice(key)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if strings.Contains(item, ".") {
			return nil, fmt.Errorf(
				"populate: only 1 hop is supported (got %q). Pass top-level field names only — nested paths like \"author.name\" are rejected by the server", item)
		}
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	if len(out) > MaxPopulateFields {
		return nil, fmt.Errorf(
			"populate: at most %d field names per request (got %d). Split the call or drop fields you do not need",
			MaxPopulateFields, len(out))
	}
	return out, nil
}

// MaxAssetIDs 资源 ids 批量回查的上限（admin maxAssetIDs = 100）。
const MaxAssetIDs = 100

// isAbsPath 路径是否为绝对路径（upload_asset 只接受本机绝对路径，arch U6）。
func isAbsPath(path string) bool {
	return filepath.IsAbs(strings.TrimSpace(path))
}

// requireUUID 校验必填的 UUID 参数（本地先拦，避免一次注定 400 的往返）。
func requireUUID(args Args, key string) (string, error) {
	value, err := args.String(key, "")
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", fmt.Errorf("argument %q is required", key)
	}
	if _, err := uuid.Parse(value); err != nil {
		return "", fmt.Errorf("argument %q must be a UUID (got %q)", key, value)
	}
	return value, nil
}

// ----------------------------------------------------------------------------
// 错误映射（PRD §7.3 第 12 条 / §6.6）
// ----------------------------------------------------------------------------

// toolError 把底层错误翻成 LLM 读得懂、且能据以改行为的工具错误文案。
//
// 铁律（PRD §7.3 第 12 条 + §6.6 的「文案要求」）：
//
//	401 → token 无效 / 过期 / 已撤销（让用户去换 token，而不是重试）
//	403 → **缺哪个 scope 要说出来**：`Permission denied: this token lacks the 'publish' scope.
//	      Ask the user to re-issue the token with publish scope, or draft-only.`
//	404 → not found（或不属于本 token 绑定的站点）—— 站点隐含在 token 里，LLM 无从排查
//	409 → 资源被引用，原样透出服务端文案（+ blocked 明细）
//	429 → 原样透出 + 建议退避
//	400/422 → 服务端 msg **原样透出**（例如 `field cover: asset ... not found in this site`），
//	      LLM 靠它自我修正（AC24）
//
// 绝不把 4xx 包装成成功，也不把服务端 msg 改写成 "forbidden" 这类通用词（arch §3.4）。
func toolError(err error) string {
	if err == nil {
		return ""
	}
	// 站点冲突（pkg/api 本地拦截，未发请求）
	var siteErr *api.SiteConflictError
	if errors.As(err, &siteErr) {
		return fmt.Sprintf("%s. The MCP server always uses the site this token is bound to; "+
			"remove CONTFUL_SITE_ID from the MCP server config", siteErr.Error())
	}

	var apiErr *api.ApiError
	if !errors.As(err, &apiErr) {
		return err.Error()
	}

	// 缺 scope：按 scope 名给出可操作文案（§6.6）
	if scope := apiErr.RequiredScope(); scope != "" {
		return scopeDeniedMessage(scope) + " (server: " + apiErr.Msg + ")"
	}

	switch {
	case apiErr.IsAuth():
		return fmt.Sprintf("Authentication failed (HTTP 401 %s): the API token in CONTFUL_TOKEN is invalid, expired, or revoked. "+
			"Ask the user to re-issue the token and update CONTFUL_TOKEN — do not retry with the same token.", apiErr.Msg)
	case apiErr.IsSiteConflict():
		return apiErr.Msg
	case apiErr.IsScopeDenied():
		// 其余 403：白名单外的管理面（例如 token cannot access schema:write）—— 原样透出
		return fmt.Sprintf("Permission denied (HTTP 403 %s). This token is not allowed to do that; "+
			"ask the user to re-issue the token with the scopes this operation needs.", apiErr.Msg)
	case apiErr.IsNotFound():
		return fmt.Sprintf("Not found (HTTP 404 %s). The resource does not exist, or it does not belong to the site this token is bound to.", apiErr.Msg)
	case apiErr.IsConflict():
		return conflictMessage(apiErr)
	case apiErr.Status == http.StatusTooManyRequests:
		return fmt.Sprintf("Rate limited (HTTP 429 %s). Back off (wait a few seconds) before retrying, and do not retry in a tight loop.", apiErr.Msg)
	case apiErr.IsBadRequest():
		// 400/422：msg 是服务端写给调用方的可操作文案（如 `field cover: ...`），一字不改地透出
		return fmt.Sprintf("Invalid request (HTTP %d): %s", apiErr.Status, apiErr.Msg)
	case apiErr.Status >= http.StatusInternalServerError:
		return fmt.Sprintf("Server error (HTTP %d %s). Retry once; if it keeps failing, tell the user.", apiErr.Status, apiErr.Msg)
	default:
		return fmt.Sprintf("HTTP %d %s", apiErr.Status, apiErr.Msg)
	}
}

// scopeDeniedMessage 缺 scope 的标准文案（PRD §6.6 定稿）。
func scopeDeniedMessage(scope string) string {
	return fmt.Sprintf(
		"Permission denied: this token lacks the '%s' scope. Ask the user to re-issue the token with %s scope, or draft-only.",
		scope, scope)
}

// conflictMessage 409 文案：原样透出服务端 msg，有明细就把明细一并给它。
func conflictMessage(apiErr *api.ApiError) string {
	base := fmt.Sprintf("Conflict (HTTP 409 %s)", apiErr.Msg)
	if blocked := apiErr.Blocked(); len(blocked) > 0 {
		parts := make([]string, 0, len(blocked))
		for _, item := range blocked {
			parts = append(parts, fmt.Sprintf("%s (%s, used %d)", item.Name, item.AssetID, item.UsedCount))
		}
		return base + ". Referenced by: " + strings.Join(parts, ", ")
	}
	if entries := apiErr.ReferencingEntries(); len(entries) > 0 {
		parts := make([]string, 0, len(entries))
		for _, item := range entries {
			parts = append(parts, fmt.Sprintf("%s (%s)", item.Title, item.EntryID))
		}
		return base + ". Referenced by entries: " + strings.Join(parts, ", ")
	}
	return base
}
