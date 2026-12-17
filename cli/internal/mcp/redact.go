// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/contful/contful/pkg/api"
)

// EnvRedactPassword password 字段脱敏开关（v1.9.1 ③）。
//
// 默认**开启**；只有显式设为 "0" 才关闭。
// 取向与 EnvEnablePublish 相反（那个是「显式开才生效的危险动作」，这个是
// 「显式关才失效的安全措施」）—— 安全侧默认值取 fail-safe：忘配 = 已经脱敏。
const EnvRedactPassword = "CONTFUL_MCP_REDACT_PASSWORD"

// RedactedValue password 字段在 MCP 返回里的占位值。
//
// 与 CLI 导出的占位符（yamlfs 的密码占位符）刻意不同：在 MCP 这一侧只要
// 「不是一个可用的口令、又能看出这里原本有值」即可。
const RedactedValue = "***"

// passwordFieldType schema 里 password 字段的 field_type 值（唯一事实源在 admin 的
// Field.field_type 枚举；MCP 只认这个字面量）。
const passwordFieldType = "password"

// passwordRedactor 基于 schema 字段类型的 password 脱敏器（v1.9.1 ③）。
//
// 为什么要看 schema 而不是按字段名猜（比如名字里带 "pass" 就当密码）：
//   - 字段名是用户自定义的（`secret` / `口令` / `api_key` 都可能是 password 类型，
//     也可能只是普通文本）；
//   - 只有 schema 的 field_type 是**权威**的。
//
// 为什么缓存：get_entry / list_entries 每次调用都要知道该模型有哪些 password 字段。
// 不缓存就是「每次读工具多一次 GET /content/schemas/:id」。缓存按 schema id 存
// password 字段名，TTL 与 SchemaCache 一致（模型结构变更不频繁；取不到就按下面的
// 「找不到 schema → 不脱敏 + 记 _notes」处理）。
type passwordRedactor struct {
	// load 取某模型的字段定义（生产 = api.Schemas.Get；测试可注入）。
	load func(ctx context.Context, schemaID string) ([]api.Field, error)

	ttl time.Duration
	now func() time.Time

	mu    sync.Mutex
	cache map[string]cachedPasswordFields
}

// cachedPasswordFields 一个模型的 password 字段名缓存项。
type cachedPasswordFields struct {
	names     []string
	expiresAt time.Time
}

// newPasswordRedactor 构造脱敏器。ttl <= 0 → DefaultSchemaCacheTTL。
func newPasswordRedactor(load func(ctx context.Context, schemaID string) ([]api.Field, error), ttl time.Duration) *passwordRedactor {
	if ttl <= 0 {
		ttl = DefaultSchemaCacheTTL
	}
	return &passwordRedactor{
		load:  load,
		ttl:   ttl,
		now:   time.Now,
		cache: make(map[string]cachedPasswordFields),
	}
}

// PasswordFieldNames 取某内容模型里 field_type == "password" 的字段名（带 TTL 缓存）。
//
// 没有 password 字段时返回空切片 + nil error（这是最常见的情况，不该被当成错误）。
func (r *passwordRedactor) PasswordFieldNames(ctx context.Context, schemaID string) ([]string, error) {
	if r == nil {
		return nil, nil
	}
	id := strings.TrimSpace(schemaID)
	if id == "" {
		return nil, errEmptySchemaID
	}

	now := r.now()
	r.mu.Lock()
	if cached, ok := r.cache[id]; ok && now.Before(cached.expiresAt) {
		names := cached.names
		r.mu.Unlock()
		return names, nil
	}
	r.mu.Unlock()

	if r.load == nil {
		return nil, errNoSchemaLoader
	}
	fields, err := r.load(ctx, id)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, 1)
	for _, field := range fields {
		if strings.EqualFold(strings.TrimSpace(field.FieldType), passwordFieldType) {
			names = append(names, field.Name)
		}
	}

	r.mu.Lock()
	r.cache[id] = cachedPasswordFields{names: names, expiresAt: now.Add(r.ttl)}
	r.mu.Unlock()
	return names, nil
}

// RedactValues 就地脱敏 values 里属于 schema password 字段的键，返回被替换的键数。
//
// 找不到 schema（或模型里没有 password 字段）时**不改动** values 并把错误原样返回 ——
// 调用方把错误翻成 _notes，让 LLM/用户知道「这次的 values 没有脱敏」。
func (r *passwordRedactor) RedactValues(ctx context.Context, schemaID string, values map[string]interface{}) (int, error) {
	if r == nil || len(values) == 0 {
		return 0, nil
	}
	names, err := r.PasswordFieldNames(ctx, schemaID)
	if err != nil {
		return 0, err
	}
	if len(names) == 0 {
		return 0, nil
	}
	redacted := 0
	for _, name := range names {
		if _, ok := values[name]; !ok {
			continue
		}
		values[name] = RedactedValue
		redacted++
	}
	return redacted, nil
}

// RedactEntry 就地脱敏 entry.Values（entry 的 schema_id 决定哪些字段是 password）。
func (r *passwordRedactor) RedactEntry(ctx context.Context, entry *api.Entry) (int, error) {
	if r == nil || entry == nil || len(entry.Values) == 0 {
		return 0, nil
	}
	return r.RedactValues(ctx, entry.SchemaID, entry.Values)
}

// errEmptySchemaID 条目没有 schema_id（数据异常）→ 拿不到字段类型。
var errEmptySchemaID = redactError("the entry has no schema_id, so its field types are unknown")

// errNoSchemaLoader 脱敏器没有注入字段加载器（装配错误）。
var errNoSchemaLoader = redactError("no schema loader is configured for password redaction")

// redactError 本文件的哨兵错误类型（只需要可读文案，不需要被 errors.Is 匹配）。
type redactError string

func (e redactError) Error() string { return string(e) }

// ============================================================================
// Server 侧的接线（工具 handler 只调这两个）
// ============================================================================

// redactEntry 就地脱敏一条条目的 password 字段，返回给 LLM 的 _notes（无问题 → nil）。
//
// 失败处理（场景：token 没有 schema 读权限 / 模型被删 / 网络抖动）：
//   - **不**让整次工具调用失败（读工具的核心职责是把内容给出去）；
//   - 但也不能静默 —— 既写一条 stderr 日志，也返回一句 _notes（调用方若能把 notes
//     带出去就带出去：create_entry / update_entry 的返回里有 _notes 字段）。
//
// 返回值类型是 pkg/api 的 *api.Entry / *api.Page（E5 已冻结、且协议层测试断言过
// 这两个具体类型），没有 _notes 可挂 —— get_entry / list_entries 只走 stderr 日志。
func (s *Server) redactEntry(ctx context.Context, entry *api.Entry) []string {
	if s == nil || s.redactor == nil || entry == nil {
		return nil
	}
	_, err := s.redactor.RedactEntry(ctx, entry)
	if err == nil {
		return nil
	}
	fmt.Fprintf(s.opts.Err,
		"contful mcp: WARNING password fields of entry %s were NOT redacted (schema %s): %v; "+
			"values with field_type=password may appear in clear text\n", entry.ID, entry.SchemaID, err)
	return []string{redactionNote(entry.ID, err)}
}

// redactEntries 就地脱敏一页条目。
//
// 同一个模型的字段类型只查一次（passwordRedactor 的 TTL 缓存），所以一页里
// N 条同模型条目最多只多一次 GET /content/schemas/:id，且随后 60s 内不再查。
func (s *Server) redactEntries(ctx context.Context, entries []api.Entry) {
	for i := range entries {
		s.redactEntry(ctx, &entries[i])
	}
}

// redactionNote 给 LLM 的说明文案（说清「哪个条目没脱敏」+「为什么」+「怎么办」）。
func redactionNote(entryID string, err error) string {
	return fmt.Sprintf("password fields of entry %s were NOT redacted (%v): the schema of this entry "+
		"could not be loaded, so any value whose field_type is \"password\" may appear in clear text. "+
		"The token needs the read scope (schema:read) for the server to know the field types", entryID, err)
}
