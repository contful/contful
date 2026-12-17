// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"strings"
	"testing"
)

// 本文件是 v1.9.2 A3（GET/PUT /assets/:id 无站点归属校验）的**源码级接线守卫**（不连 DB）。
//
// 真实的跨站/软删判定依赖 PostgreSQL（GetByIDsAndSite 的 site_id + deleted_time），
// 属联调验收；admin 模块没有 DB fixture，所以这里只钉「接线有没有接上」：
//
//	① Get / Update 的签名必须带 siteID（漏参数等于调用方可以不传 → 跨站面又开）；
//	② 两者都必须经 getAssetInSite（唯一单资源取数入口）→ 落到 GetByIDsAndSite；
//	③ 两者都不得再用遗留的 assetRepo.GetByID（只按 id 查，跨站可读可改）；
//	④ 查不到必须是 ErrAssetNotFound（handler 404 且跨站/不存在同一响应）。
//
// 与 media_populate_test.go 的 TestAssetDeleteProtectionWiring 同款（删除侧的 v1.8.0 守卫）。

// TestAssetGetAndUpdateRequireSiteID Get / Update 必须带 siteID 入参并走站点隔离的取数入口。
func TestAssetGetAndUpdateRequireSiteID(t *testing.T) {
	src := deleteProtectionSource(t)

	for _, method := range []string{"Get", "Update"} {
		t.Run(method, func(t *testing.T) {
			body, ok := deleteProtectionBody(src, method)
			if !ok {
				t.Fatalf("未找到 AssetService.%s", method)
			}

			sig := strings.SplitN(body, "\n", 2)[0]
			if !strings.Contains(sig, "siteID uuid.UUID") {
				t.Errorf("AssetService.%s 的签名必须带 siteID（A3）：%s", method, sig)
			}

			if !strings.Contains(body, "getAssetInSite(") {
				t.Errorf("AssetService.%s 必须经 getAssetInSite 取资源（唯一单资源入口）", method)
			}
			if strings.Contains(body, "assetRepo.GetByID(") {
				t.Errorf("AssetService.%s 不得再用 assetRepo.GetByID（无 site_id，A3 的跨站面）", method)
			}
		})
	}
}

// TestAssetSingleReadGoesThroughGetByIDsAndSite 单资源取数入口必须落到 GetByIDsAndSite 并抛 404 语义。
func TestAssetSingleReadGoesThroughGetByIDsAndSite(t *testing.T) {
	src := deleteProtectionSource(t)

	body, ok := deleteProtectionBody(src, "getAssetInSite")
	if !ok {
		t.Fatal("未找到 getAssetInSite（单资源读写的唯一取数入口）")
	}

	for _, want := range []string{
		"siteID uuid.UUID",           // 站点必传
		"assetRepo.GetByIDsAndSite(", // 强制站点隔离 + 软删过滤的唯一入口
		"[]uuid.UUID{id}",            // 单条
		"len(assets) == 0",           // 查不到
		"ErrAssetNotFound",           // → handler 404（跨站 / 不存在同一响应）
	} {
		if !strings.Contains(body, want) {
			t.Errorf("getAssetInSite 缺少 %q", want)
		}
	}

	if strings.Contains(body, "assetRepo.GetByID(") {
		t.Error("getAssetInSite 不得退回 assetRepo.GetByID（无 site_id）")
	}
	if strings.Contains(body, "GetByIDs(") {
		t.Error("getAssetInSite 不得用遗留的 GetByIDs（只按 id 查）")
	}
}

// TestNoUnscopedSingleAssetRead 单资源读路径不许再出现「只按 id 查」的取数（A3 回归守卫）。
//
// service/asset.go 里任何 `assetRepo.GetByID(` 都必须已经消失 —— v1.9.1 的 Get / Update
// 就是从这里漏出跨站读写的。
func TestNoUnscopedSingleAssetRead(t *testing.T) {
	src := deleteProtectionSource(t)

	if n := strings.Count(src, "assetRepo.GetByID("); n != 0 {
		t.Errorf("service/asset.go 仍有 %d 处 assetRepo.GetByID(（无站点过滤，A3 回归）", n)
	}
}

// TestDeleteFolderNoLongerDocumentsOneLevelRecursion A2 的注释同步守卫。
//
// v1.9.1 的 DeleteFolder 注释里写着「只递归一层子文件夹……本期不修」，修完之后这句话
// 必须翻面 —— 留着会误导下一位读者以为缺陷还在。
// 注意：doc 注释在 `func` 之前，所以这里对**整份源码**断言，而不是方法体切片。
func TestDeleteFolderNoLongerDocumentsOneLevelRecursion(t *testing.T) {
	src := deleteProtectionSource(t)

	if _, ok := deleteProtectionBody(src, "DeleteFolder"); !ok {
		t.Fatal("未找到 AssetService.DeleteFolder")
	}

	stale := "只递归一层子文件夹"
	if strings.Contains(src, stale) {
		t.Errorf("service/asset.go 仍写着 %q —— A2 已修，注释要同步翻面", stale)
	}
	if !strings.Contains(src, "递归 CTE") {
		t.Error("DeleteFolder 的注释必须说明删除范围已是递归 CTE（与 CountReferencedInFolder 同范围）")
	}

	body, _ := deleteProtectionBody(src, "DeleteFolder")
	if !strings.Contains(body, "CountReferencedInFolder(") {
		t.Error("DeleteFolder 必须先经 CountReferencedInFolder 拦引用（F16）")
	}
}
