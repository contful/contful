// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// CacheTTL 内容缓存 TTL（30 分钟）
// 平衡数据新鲜度和数据库压力
const CacheTTL = 30 * time.Minute

// CacheKeyPrefix 缓存键前缀（Admin 与 OpenAPI 共用规范）
// 列表 8/9 段: contful:content:{siteID}:{slug}:{locale}:{sort}:{order}:{page}:{size}[:p=<hash>]
// 详情 4/5 段: contful:content:{siteID}:{slug}:{entryID}[:p=<hash>]
// 列表与详情通过冒号分隔的段数区分（段数 = 冒号分隔部分数 − 1，去掉最前面的 "contful"）；
// v1.7.0 起末尾可能多一段 `:p=<sha1[:8]>`（populate 的 canonical 段，空 populate 不加段）。
const CacheKeyPrefix = "contful:content:"

// CacheService Redis 缓存服务
type CacheService struct {
	rdb *redis.Client
}

// NewCacheService 创建 CacheService
func NewCacheService(rdb *redis.Client) *CacheService {
	return &CacheService{rdb: rdb}
}

// PopulateHash 把 populate 字段集压成 canonical 短哈希段。
//
//   - 空输入 → ""，**不加段**：老 key 100% 保留，上线零冷启动（AC1 的缓存侧等价物）；
//   - 规范化：丢弃空名 → sort → 去重 → "," join → sha1 → hex[:8]；
//     因此 `?populate=a,b` 与 `?populate=b,a` 命中同一个 key（AC10）；
//   - 固定 8 字符（+ `:p=` = 10 字符），不随字段名长度或字段数增长（R4）。
func PopulateHash(fields []string) string {
	names := make([]string, 0, len(fields))
	for _, name := range fields {
		if name == "" {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}

	sort.Strings(names) // 排序后才能用 Compact 做真正的去重
	names = slices.Compact(names)
	sum := sha1.Sum([]byte(strings.Join(names, ",")))
	return hex.EncodeToString(sum[:])[:8]
}

// appendPopulateSegment 在缓存 key 末尾追加 `:p=<hash>` 段；hash 为空时原样返回（不加段）。
//
// 段位固定在末尾：`{site}:*` / `{site}:{slug}:*` 的 SCAN 通配继续匹配，
// 因此失效逻辑（InvalidateSite / InvalidateContentSchema）零改动（F16）。
func appendPopulateSegment(key, populateHash string) string {
	if populateHash == "" {
		return key
	}
	return key + ":p=" + populateHash
}

// GetEntryListKey 生成内容列表缓存键
// 格式: contful:content:{siteID}:{slug}:{locale}:{sort}:{order}:{page}:{size}[:p=<hash>]
func (s *CacheService) GetEntryListKey(siteID uuid.UUID, slug, locale, sortField, sortOrder string, page, pageSize int, populateHash string) string {
	key := fmt.Sprintf("%s%s:%s:%s:%s:%s:%d:%d",
		CacheKeyPrefix, siteID.String(), slug, locale, sortField, sortOrder, page, pageSize)
	return appendPopulateSegment(key, populateHash)
}

// GetEntryDetailKey 生成内容详情缓存键
// 格式: contful:content:{siteID}:{slug}:{entryID}[:p=<hash>]
func (s *CacheService) GetEntryDetailKey(siteID uuid.UUID, slug string, entryID uuid.UUID, populateHash string) string {
	key := fmt.Sprintf("%s%s:%s:%s", CacheKeyPrefix, siteID.String(), slug, entryID.String())
	return appendPopulateSegment(key, populateHash)
}

// GetSitePattern 生成站点内容缓存匹配模式（用于清除该站点所有内容缓存）
func (s *CacheService) GetSitePattern(siteID uuid.UUID) string {
	return fmt.Sprintf("%s%s:*", CacheKeyPrefix, siteID.String())
}

// Get 获取缓存
func (s *CacheService) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := s.rdb.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil // 缓存未命中
	}
	if err != nil {
		return nil, fmt.Errorf("redis get failed: %w", err)
	}
	return data, nil
}

// Set 设置缓存
func (s *CacheService) Set(ctx context.Context, key string, data interface{}) error {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("json marshal failed: %w", err)
	}
	if err := s.rdb.Set(ctx, key, jsonData, CacheTTL).Err(); err != nil {
		return fmt.Errorf("redis set failed: %w", err)
	}
	return nil
}

// Delete 删除指定缓存
func (s *CacheService) Delete(ctx context.Context, key string) error {
	if err := s.rdb.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("redis del failed: %w", err)
	}
	return nil
}

// InvalidateSite 清除指定站点的所有内容缓存
// 当内容发布/取消发布时调用
func (s *CacheService) InvalidateSite(ctx context.Context, siteID uuid.UUID) (int64, error) {
	pattern := s.GetSitePattern(siteID)
	
	var cursor uint64
	var deletedCount int64
	
	for {
		keys, nextCursor, err := s.rdb.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return deletedCount, fmt.Errorf("redis scan failed: %w", err)
		}
		
		if len(keys) > 0 {
			deleted, err := s.rdb.Del(ctx, keys...).Result()
			if err != nil {
				return deletedCount, fmt.Errorf("redis del failed: %w", err)
			}
			deletedCount += deleted
		}
		
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
	
	return deletedCount, nil
}

// InvalidateContentSchema 清除指定内容模型的所有缓存
func (s *CacheService) InvalidateContentSchema(ctx context.Context, siteID uuid.UUID, slug string) (int64, error) {
	pattern := fmt.Sprintf("%s%s:%s:*", CacheKeyPrefix, siteID.String(), slug)
	
	var cursor uint64
	var deletedCount int64
	
	for {
		keys, nextCursor, err := s.rdb.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return deletedCount, fmt.Errorf("redis scan failed: %w", err)
		}
		
		if len(keys) > 0 {
			deleted, err := s.rdb.Del(ctx, keys...).Result()
			if err != nil {
				return deletedCount, fmt.Errorf("redis del failed: %w", err)
			}
			deletedCount += deleted
		}
		
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
	
	return deletedCount, nil
}
