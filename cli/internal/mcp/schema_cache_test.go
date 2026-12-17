// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/contful/contful/pkg/api"
)

// 同一个 schema 的 id / slug / name 三态都认（LLM 常把 name 当 slug 传）。
func TestSchemaCacheResolveBySlugNameAndID(t *testing.T) {
	loads := 0
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		loads++
		return []api.Schema{
			{ID: "22222222-2222-4222-8222-222222222222", Slug: "article", Name: "Article"},
			{ID: "22222222-2222-4222-8222-333333333333", Slug: "page", Name: "Page"},
		}, nil
	}, time.Minute)

	for _, ref := range []string{"article", "Article", "22222222-2222-4222-8222-222222222222", "  page  "} {
		id, err := cache.Resolve(context.Background(), ref)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", ref, err)
		}
		if id.String() == "" {
			t.Fatalf("Resolve(%q) returned the nil UUID", ref)
		}
	}
	if loads != 1 {
		t.Fatalf("loader called %d times, want 1 (TTL 内只拉一次)", loads)
	}
}

func TestSchemaCacheUnknownRefMessage(t *testing.T) {
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		return []api.Schema{{ID: "22222222-2222-4222-8222-222222222222", Slug: "article"}}, nil
	}, time.Minute)

	_, err := cache.Resolve(context.Background(), "nope")
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !errors.Is(err, ErrUnknownSchema) {
		t.Fatalf("want ErrUnknownSchema, got %v", err)
	}
	// PRD §7.3 第 7 条的定稿文案前缀
	if !strings.HasPrefix(err.Error(), "unknown schema: nope") {
		t.Fatalf("message = %q", err.Error())
	}
	// 空 ref 的文案要能指导 LLM 怎么补
	if _, err := cache.Resolve(context.Background(), "   "); err == nil ||
		!strings.Contains(err.Error(), "schema is required") {
		t.Fatalf("empty ref error = %v", err)
	}
}

// TTL 过期后要重新拉（否则模型改名 / 新增后 MCP 会一直解析失败）。
func TestSchemaCacheTTLTriggersRefresh(t *testing.T) {
	var loads int32
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		return []api.Schema{{ID: "22222222-2222-4222-8222-222222222222", Slug: "article"}}, nil
	}, time.Minute)
	// 可控时钟：now 由测试推进
	now := time.Now()
	cache.now = func() time.Time { return now }
	load := cache.load
	cache.load = func(ctx context.Context) ([]api.Schema, error) {
		atomic.AddInt32(&loads, 1)
		return load(ctx)
	}

	if _, err := cache.Resolve(context.Background(), "article"); err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	if got := atomic.LoadInt32(&loads); got != 1 {
		t.Fatalf("loads=%d, want 1", got)
	}

	// 30s 后仍在 TTL 内 → 不再拉
	now = now.Add(30 * time.Second)
	if _, err := cache.Resolve(context.Background(), "article"); err != nil {
		t.Fatalf("resolve within ttl: %v", err)
	}
	if got := atomic.LoadInt32(&loads); got != 1 {
		t.Fatalf("loads=%d, want 1 (TTL 内)", got)
	}

	// 61s 后过期 → 再拉一次
	now = now.Add(31 * time.Second)
	if _, err := cache.Resolve(context.Background(), "article"); err != nil {
		t.Fatalf("resolve after ttl: %v", err)
	}
	if got := atomic.LoadInt32(&loads); got != 2 {
		t.Fatalf("loads=%d, want 2 (TTL 过期后刷新)", got)
	}
}

// Prime 只合并不替换：list_schemas 拿到的可能只是一页。
func TestSchemaCachePrimeMergesInsteadOfReplacing(t *testing.T) {
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		return []api.Schema{
			{ID: "22222222-2222-4222-8222-222222222222", Slug: "article"},
			{ID: "22222222-2222-4222-8222-333333333333", Slug: "page"},
		}, nil
	}, time.Minute)

	cache.Prime([]api.Schema{{ID: "22222222-2222-4222-8222-333333333333", Slug: "page"}})
	cache.Prime([]api.Schema{{ID: "22222222-2222-4222-8222-222222222222", Slug: "article"}})

	for _, ref := range []string{"page", "article"} {
		if _, err := cache.Resolve(context.Background(), ref); err != nil {
			t.Fatalf("Resolve(%q) after two primed pages: %v", ref, err)
		}
	}
}

// 并发 Resolve：single-flight 生效（N 个 goroutine 只触发 1 次全量拉取）。
func TestSchemaCacheConcurrentResolveSingleFlight(t *testing.T) {
	var loads int32
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		atomic.AddInt32(&loads, 1)
		time.Sleep(10 * time.Millisecond)
		return []api.Schema{{ID: "22222222-2222-4222-8222-222222222222", Slug: "article"}}, nil
	}, time.Minute)

	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cache.Resolve(context.Background(), "article"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Resolve: %v", err)
	}
	if got := atomic.LoadInt32(&loads); got > 2 {
		t.Fatalf("loader called %d times for %d goroutines —— single-flight 没生效", got, workers)
	}
}

// 拉取失败时：没有命中 → 把底层错误原样返回（交给 toolError 映射）；
// 有过期命中 → 用过期命中兜底（比让整次工具调用失败更有用）。
func TestSchemaCacheLoaderErrorFallback(t *testing.T) {
	boom := errors.New("boom: 403 token lacks required scope: read")

	// 情形 A：从没成功过
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) { return nil, boom }, time.Minute)
	if _, err := cache.Resolve(context.Background(), "article"); !errors.Is(err, boom) {
		t.Fatalf("want the loader error, got %v", err)
	}

	// 情形 B：先成功一次，再让 loader 失败 + 时钟推进到 TTL 之外
	now := time.Now()
	fail := false
	cache = NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		if fail {
			return nil, boom
		}
		return []api.Schema{{ID: "22222222-2222-4222-8222-222222222222", Slug: "article"}}, nil
	}, time.Minute)
	cache.now = func() time.Time { return now }
	if _, err := cache.Resolve(context.Background(), "article"); err != nil {
		t.Fatalf("warm-up resolve: %v", err)
	}
	fail = true
	now = now.Add(2 * time.Minute)
	id, err := cache.Resolve(context.Background(), "article")
	if err != nil {
		t.Fatalf("stale hit should be used as a fallback, got %v", err)
	}
	if id.String() != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("unexpected fallback id: %s", id)
	}
}

func TestSchemaCacheNilLoaderAndNilCache(t *testing.T) {
	cache := NewSchemaCache(nil, 0)
	if cache.TTL() != DefaultSchemaCacheTTL {
		t.Fatalf("ttl=%v, want %v", cache.TTL(), DefaultSchemaCacheTTL)
	}
	if _, err := cache.Resolve(context.Background(), "article"); err == nil ||
		!strings.Contains(err.Error(), "no loader configured") {
		t.Fatalf("want loader error, got %v", err)
	}

	var nilCache *SchemaCache
	if _, err := nilCache.Resolve(context.Background(), "article"); err == nil {
		t.Fatal("want error from nil cache")
	}
	nilCache.Prime([]api.Schema{{ID: "22222222-2222-4222-8222-222222222222"}}) // 不该 panic
}

// 缓存里是脏值（非 UUID）时要报 unknown schema，不能把脏值当 id 发出去。
func TestSchemaCacheRejectsNonUUIDID(t *testing.T) {
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		return []api.Schema{{ID: "not-a-uuid", Slug: "article"}}, nil
	}, time.Minute)
	_, err := cache.Resolve(context.Background(), "article")
	if err == nil || !errors.Is(err, ErrUnknownSchema) {
		t.Fatalf("want ErrUnknownSchema for a non-UUID id, got %v", err)
	}
	if !strings.Contains(err.Error(), "non-UUID schema id") {
		t.Fatalf("message = %q", err.Error())
	}
}

// 并发读写 Prime/Resolve 不该触发 race（配合 -race 跑）。
func TestSchemaCacheConcurrentPrimeAndResolve(t *testing.T) {
	cache := NewSchemaCache(func(context.Context) ([]api.Schema, error) {
		return []api.Schema{{ID: "22222222-2222-4222-8222-222222222222", Slug: "article"}}, nil
	}, time.Minute)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			cache.Prime([]api.Schema{{ID: fmt.Sprintf("22222222-2222-4222-8222-2222222222%02d", 0), Slug: "article"}})
		}()
		go func() {
			defer wg.Done()
			_, _ = cache.Resolve(context.Background(), "article")
		}()
	}
	wg.Wait()
}
