// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"context"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Asset 媒体资源（openapi 投递侧的**只读最小投影**，v1.8.0 §7.1）。
//
// 与 admin 的 model.Asset 有意不同：admin 是写侧全量模型（folder / visibility /
// file_hash / used_count / data_signature 等内部列），投递侧只投影外部消费者真正需要的
// 14 列；openapi 没有任何资源写入路径，因此这里没有 Create / Update / Delete。
//
// URL 直接用上传时落库的 asset.url（`{storage.base_url}/{key}`，评审 F17）——
// 读侧**不重新拼 URL**：换 CDN 域名只改运维配置，投递层代码不动。
type Asset struct {
	ID           uuid.UUID `gorm:"column:id;type:uuid;primaryKey"`
	SiteID       uuid.UUID `gorm:"column:site_id;type:uuid"`
	Type         string    `gorm:"column:type"`
	Name         string    `gorm:"column:name"`
	OriginalName string    `gorm:"column:original_name"`
	MimeType     string    `gorm:"column:mime_type"`
	Size         int64     `gorm:"column:size"`
	Width        *int      `gorm:"column:width"`
	Height       *int      `gorm:"column:height"`
	Duration     *float64  `gorm:"column:duration"`
	URL          string    `gorm:"column:url"`
	ThumbnailURL *string   `gorm:"column:thumbnail_url"`
	Alt          string    `gorm:"column:alt"`
	Title        string    `gorm:"column:title"`
}

// TableName 表名。**必须带 contful_ 前缀**（共享知识第 24 条；
// openapi/internal/repository/table_prefix_test.go 是运行期 + 静态双重守卫）。
func (Asset) TableName() string {
	return "contful_assets"
}

// AssetRepository 媒体资源数据访问层（只读）
type AssetRepository struct {
	db *gorm.DB
}

// NewAssetRepository 创建 Asset Repository
func NewAssetRepository(db *gorm.DB) *AssetRepository {
	return &AssetRepository{db: db}
}

// assetResolveSQL 批量解析资源的 SQL。
//
// 抽成常量（而不是内联在方法里）是为了让单测能对 SQL 字面量做静态断言
// （与 buildRefSummarySQL 的既有做法一致，见 entry_ref_sql_test.go）：
//   - `site_id = ?`：站点隔离（评审 F15 / R-1，唯一读取入口，绝不跨站解析）；
//   - `deleted_time IS NULL`：软删过滤（资源被删后读侧静默降级，不返回半残对象）；
//   - 表名硬编码 contful_ 前缀（禁止裸表名，见 table_prefix_test.go）。
//
// 两个占位符依次是 ids（由 gorm 展开成 IN (?,?,…)）与 siteID；SQL 内无任何拼接输入。
const assetResolveSQL = `
	SELECT id, site_id, type, name, original_name, mime_type, size,
	       width, height, duration, url, thumbnail_url, alt, title
	FROM contful_assets
	WHERE id IN ? AND site_id = ? AND deleted_time IS NULL`

// ResolveAssets 批量解析媒体资源（1 跳，REST populate 与 GraphQL media 字段共用的唯一入口）。
//
//   - 无 id → (nil, nil)，**不发 SQL**（不传 populate / 无 media 字段的 schema 查询 SQL 条数为 0）；
//   - 只用 1 条 SQL，与 ids 数量无关；
//   - 不存在的 id 不报错、也不出现在结果里（跨站 / 软删 / 不存在 → 读侧静默降级，共享知识第 22 条）；
//   - 返回顺序是 SQL 的返回顺序，**不要**依赖它：摘要数组顺序由调用方按 asset_ids 写入顺序重排。
func (r *AssetRepository) ResolveAssets(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID) ([]Asset, error) {
	if len(ids) == 0 {
		return nil, nil // 无 id → 不发 SQL
	}

	var rows []Asset
	if err := r.db.WithContext(ctx).Raw(assetResolveSQL, ids, siteID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
