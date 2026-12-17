// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/contful/contful/pkg/api"
)

// DefaultSchemaCacheTTL slug↔uuid 缓存的默认 TTL（PRD §7.3 第 7 条：TTL 60s）。
const DefaultSchemaCacheTTL = 60 * time.Second

// ErrUnknownSchema 传进来的 schema 参数（UUID 或 slug）在当前站点的模型表里查不到。
//
// 这是**本地判定**（没有 HTTP 状态码）：PRD §7.3 第 7 条要求「未命中报 unknown schema: <v>，
// 不要静默当成 UUID 去请求」——把 slug 当 UUID 发出去只会拿到一个 400 invalid schema id，
// LLM 无从判断是拼错还是权限问题。
var ErrUnknownSchema = errors.New("unknown schema")

// SchemaLoader 拉全量模型列表的函数（生产上就是 api.Client.Schemas.ListAll）。
type SchemaLoader func(ctx context.Context) ([]api.Schema, error)

// SchemaCache 内容模型的 slug/id ↔ UUID 映射缓存（arch §11 类图 / §15.1 E5 关键签名）。
//
// 为什么需要它：admin 没有 `GET /content/schemas?slug=` 过滤，只有 page/page_size，
// 所以 slug→uuid 只能在客户端解析。缓存 TTL 60s —— 模型结构变更不频繁，
// 而 TTL 过期后一次全量拉取（站点级模型通常 < 50 个）成本可接受。
//
// 并发：MCP server 是并发服务端，多个 tools/call 会同时 Resolve。
//   - 读写缓存由 mu 保护（RWMutex）；
//   - 刷新由 refreshMu 串行化（single-flight）：并发 miss 只触发一次 ListAll，
//     后到的 goroutine 拿到锁后先复查缓存（double-check），命中就直接用。
//
// 已知边界（**故意的**）：只缓存「解析结果」，不缓存业务数据（PRD §7.5）。
type SchemaCache struct {
	mu       sync.RWMutex
	bySlug   map[string]string
	byID     map[string]string
	loadedAt time.Time

	ttl  time.Duration
	now  func() time.Time
	load SchemaLoader

	refreshMu sync.Mutex
}

// NewSchemaCache 构造缓存。load 为 nil 时任何 Resolve 都会失败（装配错误，测试可据此断言）。
func NewSchemaCache(load SchemaLoader, ttl time.Duration) *SchemaCache {
	if ttl <= 0 {
		ttl = DefaultSchemaCacheTTL
	}
	return &SchemaCache{
		bySlug: make(map[string]string),
		byID:   make(map[string]string),
		ttl:    ttl,
		now:    time.Now,
		load:   load,
	}
}

// TTL 生效的缓存 TTL。
func (c *SchemaCache) TTL() time.Duration { return c.ttl }

// Prime 用已知的模型列表回填缓存（list_schemas 的结果）。
//
// 只做**合并**不做替换：list_schemas 可能只取了一页（page_size=1 也是合法调用），
// 用一页结果覆盖全量映射会让后续解析假性 miss。命中率靠 Resolve 的「miss → 刷新」兜底。
func (c *SchemaCache) Prime(schemas []api.Schema) {
	if c == nil || len(schemas) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range schemas {
		c.put(schemas[i])
	}
	c.loadedAt = c.now()
}

// put 写入一条映射（调用方必须持写锁）。
func (c *SchemaCache) put(schema api.Schema) {
	id := strings.TrimSpace(schema.ID)
	if id == "" {
		return
	}
	c.byID[id] = id
	if slug := strings.TrimSpace(schema.Slug); slug != "" {
		c.bySlug[slug] = id
	}
	if name := strings.TrimSpace(schema.Name); name != "" {
		// 名字也认（LLM 常把 name 当 slug 传）；与 slug 冲突时 slug 优先（后写会被 slug 覆盖）。
		if _, exists := c.bySlug[name]; !exists {
			c.bySlug[name] = id
		}
	}
}

// Refresh 强制从服务端拉一次全量模型列表并替换映射。
//
// 并发安全：refreshMu 保证同一时刻只有一个刷新在飞（避免 tools/call 并发时打爆 API）。
func (c *SchemaCache) Refresh(ctx context.Context) error {
	if c == nil {
		return errors.New("mcp: nil schema cache")
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	return c.refreshLocked(ctx)
}

// refreshLocked 已持有 refreshMu 的刷新实现。
func (c *SchemaCache) refreshLocked(ctx context.Context) error {
	if c.load == nil {
		return errors.New("mcp: schema cache has no loader configured")
	}
	schemas, err := c.load(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bySlug = make(map[string]string, len(schemas))
	c.byID = make(map[string]string, len(schemas))
	for i := range schemas {
		c.put(schemas[i])
	}
	c.loadedAt = c.now()
	return nil
}

// lookup 查一个 ref（slug / name / UUID）对应的模型 ID，并报告缓存是否仍在 TTL 内。
func (c *SchemaCache) lookup(ref string) (id string, hit bool, fresh bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if found, ok := c.bySlug[ref]; ok {
		return found, true, c.freshLocked()
	}
	if found, ok := c.byID[ref]; ok {
		return found, true, c.freshLocked()
	}
	return "", false, c.freshLocked()
}

// freshLocked 缓存是否仍在 TTL 内（调用方必须持锁）。
func (c *SchemaCache) freshLocked() bool {
	if c.loadedAt.IsZero() {
		return false
	}
	return c.now().Sub(c.loadedAt) < c.ttl
}

// Resolve 把 schema 参数（UUID 或 slug）解析成模型 UUID（arch §15.1 E5 关键签名）。
//
// 解析策略（PRD §7.3 第 7 条）：
//  1. 命中缓存且未过 TTL → 直接用（0 次网络请求）；
//  2. 未命中或已过 TTL → 拉一次全量（single-flight）后复查；
//  3. 仍查不到 → ErrUnknownSchema（文案 `unknown schema: <v>`），**不**把它当 UUID 硬发出去。
//
// 拉取失败（403 / 网络 / 5xx）且**有**过期命中时：用过期命中兜底（比让整次工具调用失败更有用，
// 代价最多是一次 404）；没有任何命中时把拉取的错误原样返回（由上层映射成可读文案）。
func (c *SchemaCache) Resolve(ctx context.Context, ref string) (uuid.UUID, error) {
	if c == nil {
		return uuid.Nil, errors.New("mcp: nil schema cache")
	}
	clean := strings.TrimSpace(ref)
	if clean == "" {
		return uuid.Nil, errors.New("schema is required: pass the schema UUID or slug (call list_schemas to see them)")
	}

	if id, hit, fresh := c.lookup(clean); hit && fresh {
		return parseSchemaID(clean, id)
	}

	c.refreshMu.Lock()
	// double-check：等锁期间别的 goroutine 可能已经把缓存刷新好了
	if id, hit, fresh := c.lookup(clean); hit && fresh {
		c.refreshMu.Unlock()
		return parseSchemaID(clean, id)
	}
	err := c.refreshLocked(ctx)
	c.refreshMu.Unlock()

	if id, hit, _ := c.lookup(clean); hit {
		return parseSchemaID(clean, id)
	}
	if err != nil {
		return uuid.Nil, err
	}
	return uuid.Nil, fmt.Errorf("%w: %s (call list_schemas to see the schemas available to this token)", ErrUnknownSchema, clean)
}

// parseSchemaID 把缓存里的 ID 解析成 uuid.UUID（缓存里是脏值时报 unknown schema）。
func parseSchemaID(ref, id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: %s (server returned a non-UUID schema id %q)", ErrUnknownSchema, ref, id)
	}
	return parsed, nil
}
