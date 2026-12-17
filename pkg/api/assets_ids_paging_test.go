// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"testing"
)

// ============================================================================
// QA 补充守卫（v1.9 E3 验收）
// ============================================================================

// TestAssetsListIDsBatchNotTruncated 守「ids 批量回查不被默认分页静默截断」。
//
// 服务端契约（admin/internal/handler/asset.go:228-238）：
//
//	ids 模式默认取满整批（≤ maxAssetIDs=100）—— 只有当请求**没有显式带 page_size**
//	时才生效；一旦带了 page_size 就完全按它来。
//
// 因此客户端在「调用方只给 ids、没表达任何分页意图」时不能再注入 page_size=20，
// 否则 31 个 id 只会回来 20 条（服务端注释明确称之为「静默丢数据」）。
func TestAssetsListIDsBatchNotTruncated(t *testing.T) {
	const n = 31

	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		okData(w, `{"items":[],"total":0,"page":1,"page_size":20}`)
	})
	c := newClientFor(ts, nil)

	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ids = append(ids, fmt.Sprintf("a%02d", i))
	}
	if _, err := c.Assets.List(context.Background(), ListAssetsQuery{IDs: ids}); err != nil {
		t.Fatalf("List 失败：%v", err)
	}

	q := ts.last(t).Query
	if !q.Has("page_size") {
		return // 未带 page_size → 服务端取满整批，正确
	}
	size, err := strconv.Atoi(q.Get("page_size"))
	if err != nil {
		t.Fatalf("page_size 不是数字：%q", q.Get("page_size"))
	}
	if size < len(ids) {
		t.Errorf("ids 批量回查被默认分页截断：请求了 %d 个 id，却只带 page_size=%d（服务端 Limit(pageSize) 会静默丢 %d 条）",
			len(ids), size, len(ids)-size)
	}
}

// 说明：ApiError 谓词（含 IsSiteConflict 的 403 前缀判定、nil 接收者安全、状态码矩阵）
// 的覆盖统一放在 predicates_test.go，本文件只负责上面这条 ids×分页的专属守卫，
// 避免两处重复断言同一契约。
