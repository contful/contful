// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"strings"
	"testing"
)

// 本文件是 v1.9.2 A2（DeleteFolder 只递归一层子文件夹）的**SQL 字面量静态断言**（不连 DB）。
//
// 与 media_used_count_sql_test.go 同款约定：admin 模块没有 DB fixture，递归删除只能钉在 SQL 层。
//
//	① DeleteFolder 必须走递归 CTE（不是「parent_id = 直接子文件夹」的一层查询）→ 否则孙级残留；
//	② 资源与文件夹两条 UPDATE 覆盖**同一棵** folder_tree，且顺序是先资源后文件夹；
//	③ 覆盖范围必须与引用拦截用的 CountReferencedInFolder 同一形状（同递归项 + site 继承）——
//	   拦得比删得深是 v1.9.1 的既有错位（U5 / N-1），修删除范围才是根治；
//	④ 仍是软删（deleted_time = now()），且只动未软删的行（deleted_time IS NULL）；
//	⑤ 资源侧带 `site_id = ?`（v1.9.2 L6，与 CountReferencedInFolder 同口径）→ 占位符 2 个。

// sliceBetween 切出 src 里 [begin, end) 之间的片段（begin/end 都按字面量匹配）。
func sliceBetween(src, begin, end string) (string, bool) {
	i := strings.Index(src, begin)
	if i < 0 {
		return "", false
	}
	rest := src[i+len(begin):]
	if j := strings.Index(rest, end); j >= 0 {
		return rest[:j], true
	}
	return rest, true
}

// TestDeleteFolderUsesRecursiveCTE 删除入口必须是递归 CTE，而不是「查直接子文件夹再循环删」。
func TestDeleteFolderUsesRecursiveCTE(t *testing.T) {
	src := assetRepoSource(t)

	body, ok := repoMethodBody(src, "func (r *AssetRepository) DeleteFolder(")
	if !ok {
		t.Fatal("未找到 AssetRepository.DeleteFolder（文件夹删除的唯一入口）")
	}

	for _, want := range []string{
		".Transaction(",             // 资源 + 文件夹必须原子
		"deleteFolderTreeAssetsSQL", // 先删资源
		"deleteFolderTreeSQL",       // 再删文件夹树
		"tx.Exec(",                  // 递归 CTE 只能走 Raw/Exec（gorm 的 Delete 表达不了）
	} {
		if !strings.Contains(body, want) {
			t.Errorf("DeleteFolder 缺少 %q", want)
		}
	}

	// 一层查询的两个特征必须已经消失
	for _, gone := range []string{
		`Where("parent_id = ?", id)`, // v1.9.1：只查直接子文件夹
		`Pluck("id", &childIDs)`,     // v1.9.1：只有一层 childIDs
		`Where("folder_id = ?", id)`, // v1.9.1：只删直属资源
	} {
		if strings.Contains(body, gone) {
			t.Errorf("DeleteFolder 仍含一层递归的旧写法 %q —— 孙级文件夹与资源会残留", gone)
		}
	}

	// 先资源后文件夹：先删文件夹会让「folder_tree 反查」失去意义（也便于失败时回滚语义统一）
	if strings.Index(body, "deleteFolderTreeAssetsSQL") > strings.Index(body, "deleteFolderTreeSQL") {
		t.Error("必须先删资源（deleteFolderTreeAssetsSQL）再删文件夹树（deleteFolderTreeSQL）")
	}
}

// TestDeleteFolderTreeSQLCoversAllDescendants 两条 UPDATE 都必须用递归 CTE 覆盖任意深度。
func TestDeleteFolderTreeSQLCoversAllDescendants(t *testing.T) {
	src := assetRepoSource(t)

	assetsSQL, ok := sliceBetween(src, "const deleteFolderTreeAssetsSQL = `", "`")
	if !ok {
		t.Fatal("未找到 const deleteFolderTreeAssetsSQL（文件夹树内资源的软删 SQL）")
	}
	foldersSQL, ok := sliceBetween(src, "const deleteFolderTreeSQL = `", "`")
	if !ok {
		t.Fatal("未找到 const deleteFolderTreeSQL（文件夹树的软删 SQL）")
	}

	checks := []struct {
		name   string
		sql    string
		update string // 该条 UPDATE 的目标表
		scope  string // 「树 → 待删行」的判定
		// wantPlaceholders 占位符个数：资源侧 2（根 id + siteID），文件夹侧 1（根 id）
		wantPlaceholders int
		// wantSiteFilter 该条 UPDATE 是否带 `site_id = ?`（v1.9.2 L6：只有资源侧带）
		wantSiteFilter bool
	}{
		{
			name:             "deleteFolderTreeAssetsSQL",
			sql:              assetsSQL,
			update:           "UPDATE contful_assets SET deleted_time = now()",
			scope:            "folder_id IN (SELECT id FROM folder_tree)",
			wantPlaceholders: 2,
			wantSiteFilter:   true,
		},
		{
			name:             "deleteFolderTreeSQL",
			sql:              foldersSQL,
			update:           "UPDATE contful_asset_folders SET deleted_time = now()",
			scope:            "id IN (SELECT id FROM folder_tree)",
			wantPlaceholders: 1,
			wantSiteFilter:   false,
		},
	}

	// 递归项必须落在任意深度上（ancestor → child 的自连接），这是「不止一层」的唯一依据
	const recursiveTerm = "JOIN folder_tree t ON c.parent_id = t.id"

	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			for _, want := range []string{
				"WITH RECURSIVE folder_tree AS (",
				"UNION ALL",             // 递归 CTE 的标志
				recursiveTerm,           // 递归项：任意深度
				"c.site_id = t.site_id", // 站点从根向下继承，脏 parent_id 也不跨站
				"deleted_time IS NULL",  // 只动未软删的行
				c.update,                // 软删（不是硬删），与既有 gorm 软删语义一致
				c.scope,                 // 覆盖范围 = 整棵树
			} {
				if !strings.Contains(c.sql, want) {
					t.Errorf("%s 缺少 %q", c.name, want)
				}
			}

			// 占位符个数必须与 Exec 传参一一对应（多出来的说明有人把变量拼进了 SQL）
			if got := strings.Count(c.sql, "?"); got != c.wantPlaceholders {
				t.Errorf("%s 占位符数量 = %d, want %d", c.name, got, c.wantPlaceholders)
			}

			// L6：资源侧必须有 `site_id = ?`（与 CountReferencedInFolder 的 `a.site_id = ?`
			// 同口径 —— folder_id 指向本树但 site_id 属于别站的脏数据不许被删）。
			// 文件夹侧不带：`id` 是主键，站点已在 CTE 里从根向下继承（c.site_id = t.site_id）。
			hasSiteFilter := strings.Contains(c.sql, "AND site_id = ?")
			if hasSiteFilter != c.wantSiteFilter {
				t.Errorf("%s 的 site_id 过滤 = %v, want %v", c.name, hasSiteFilter, c.wantSiteFilter)
			}

			// 覆盖范围必须覆盖「根自己」—— 只删子孙不删根等于没删
			if !strings.Contains(c.sql, "WHERE f.id = ? AND f.deleted_time IS NULL") {
				t.Errorf("%s 的非递归项必须锚在根文件夹（f.id = ?）", c.name)
			}

			// 不许硬删
			if strings.Contains(strings.ToUpper(c.sql), "DELETE FROM") {
				t.Errorf("%s 必须软删（deleted_time = now()），不能 DELETE FROM", c.name)
			}
		})
	}
}

// TestDeleteFolderTreeMatchesReferencedCountShape 删除范围与引用拦截范围必须是同一棵树。
//
// v1.9.1 的 U5 / N-1：CountReferencedInFolder 用递归 CTE（覆盖子孙），DeleteFolder 只删一层 ——
// 「拦得比删得深」。现在两边递推项必须一致，否则同样的错位会以另一种形式回来。
func TestDeleteFolderTreeMatchesReferencedCountShape(t *testing.T) {
	src := assetRepoSource(t)

	const recursiveTerm = "JOIN folder_tree t ON c.parent_id = t.id"

	countBody, ok := repoMethodBody(src, "func (r *AssetRepository) CountReferencedInFolder(")
	if !ok {
		t.Fatal("未找到 CountReferencedInFolder")
	}
	if !strings.Contains(countBody, recursiveTerm) {
		t.Fatalf("CountReferencedInFolder 的递归项变了（期望含 %q）—— 两边的树形状已漂", recursiveTerm)
	}

	assetsSQL, ok := sliceBetween(src, "const deleteFolderTreeAssetsSQL = `", "`")
	if !ok {
		t.Fatal("未找到 const deleteFolderTreeAssetsSQL")
	}
	if !strings.Contains(assetsSQL, recursiveTerm) {
		t.Errorf("deleteFolderTreeAssetsSQL 的递归项与 CountReferencedInFolder 不一致（%q）", recursiveTerm)
	}
	if !strings.Contains(countBody, "folder_id") || !strings.Contains(assetsSQL, "folder_id IN (SELECT id FROM folder_tree)") {
		t.Error("删除范围必须仍是「树内文件夹下的资源」（folder_id ∈ folder_tree）")
	}
}
