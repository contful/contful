// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package repository

import (
	"context"
	"sort"

	"github.com/contful/contful/admin/internal/model"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// AssetRepository 资源仓储
type AssetRepository struct {
	db *gorm.DB
}

// NewAssetRepository 新建仓储
func NewAssetRepository(db *gorm.DB) *AssetRepository {
	return &AssetRepository{db: db}
}

// Create 创建资源
func (r *AssetRepository) Create(ctx context.Context, asset *model.Asset) error {
	return r.db.WithContext(ctx).Create(asset).Error
}

// GetByID 根据 ID 获取
func (r *AssetRepository) GetByID(ctx context.Context, id uuid.UUID) (*model.Asset, error) {
	var asset model.Asset
	err := r.db.WithContext(ctx).
		Where("id = ?", id).
		First(&asset).Error
	if err != nil {
		return nil, err
	}
	return &asset, nil
}

// GetByUUID 根据 UUID 获取
func (r *AssetRepository) GetByUUID(ctx context.Context, uuid string) (*model.Asset, error) {
	var asset model.Asset
	err := r.db.WithContext(ctx).
		Where("uuid = ?", uuid).
		First(&asset).Error
	if err != nil {
		return nil, err
	}
	return &asset, nil
}

// GetByFileHash 根据文件哈希获取
func (r *AssetRepository) GetByFileHash(ctx context.Context, siteID uuid.UUID, hash string) (*model.Asset, error) {
	var asset model.Asset
	err := r.db.WithContext(ctx).
		Where("site_id = ? AND file_hash = ?", siteID, hash).
		First(&asset).Error
	if err != nil {
		return nil, err
	}
	return &asset, nil
}

// List 列出资源
func (r *AssetRepository) List(ctx context.Context, siteID uuid.UUID, filter *model.AssetListFilter, page, pageSize int) ([]model.Asset, int64, error) {
	var assets []model.Asset
	var total int64

	query := r.db.WithContext(ctx).Model(&model.Asset{}).Where("site_id = ?", siteID)

	// 应用过滤条件
	if filter != nil {
		// ids 模式优先（v1.8.0）：按 ID 批量回查时忽略 keyword / folder 等其它过滤，
		// 语义与 options?ids= 一致 —— total = 命中数，排序仍按 created_time DESC
		// （前端按请求里的 asset_ids 顺序重排，见 §5.6）。
		if len(filter.IDs) > 0 {
			query = query.Where("id IN ?", filter.IDs)
		} else {
			if filter.FolderID != nil {
				query = query.Where("folder_id = ?", *filter.FolderID)
			}
			if filter.Type != nil {
				query = query.Where("type = ?", *filter.Type)
			}
			if filter.Extension != nil {
				query = query.Where("extension = ?", *filter.Extension)
			}
			if filter.Tag != nil {
				query = query.Where("? = ANY(tags)", *filter.Tag)
			}
			if filter.Keyword != nil && *filter.Keyword != "" {
				query = query.Where("name ILIKE ?", "%"+*filter.Keyword+"%")
			}
		}
	}

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * pageSize
	err := query.
		Order("created_time DESC").
		Offset(offset).
		Limit(pageSize).
		Find(&assets).Error
	if err != nil {
		return nil, 0, err
	}

	return assets, total, nil
}

// ListByFolder 列出文件夹中的资源
func (r *AssetRepository) ListByFolder(ctx context.Context, siteID uuid.UUID, folderID *uuid.UUID, page, pageSize int) ([]model.Asset, int64, error) {
	var assets []model.Asset
	var total int64

	query := r.db.WithContext(ctx).Model(&model.Asset{}).Where("site_id = ?", siteID)

	if folderID != nil {
		query = query.Where("folder_id = ?", *folderID)
	} else {
		query = query.Where("folder_id IS NULL")
	}

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * pageSize
	err := query.
		Order("name ASC").
		Offset(offset).
		Limit(pageSize).
		Find(&assets).Error
	if err != nil {
		return nil, 0, err
	}

	return assets, total, nil
}

// Update 更新资源
func (r *AssetRepository) Update(ctx context.Context, asset *model.Asset) error {
	return r.db.WithContext(ctx).Save(asset).Error
}

// Delete 删除资源（软删除）
func (r *AssetRepository) Delete(ctx context.Context, id uuid.UUID) error {
	return r.db.WithContext(ctx).Delete(&model.Asset{}, "id = ?", id).Error
}

// BatchDelete 批量删除
func (r *AssetRepository) BatchDelete(ctx context.Context, ids []uuid.UUID) error {
	return r.db.WithContext(ctx).Delete(&model.Asset{}, "id IN ?", ids).Error
}

// GetByIDsAndSite 按 ID 批量取资源（**强制站点隔离 + 软删过滤**）。
//
// 读侧解析（ResolveAssetRefs）与写侧校验（validateMediaValue）共用这唯一入口（1 条 SQL）：
//
//	WHERE id IN ? AND site_id = ? AND deleted_time IS NULL
//
// 跨站 / 软删 / 不存在的 id 一律静默不命中（不泄露存在性）：写侧据此报 400，读侧据此跳过。
// ⚠️ 不要另写「只按 id 查」的变体 —— 那会把别的站点的资源带进来（v1.7.0 的 N2 教训）。
func (r *AssetRepository) GetByIDsAndSite(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID) ([]model.Asset, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var assets []model.Asset
	err := r.db.WithContext(ctx).
		Where("id IN ? AND site_id = ? AND deleted_time IS NULL", ids, siteID).
		Find(&assets).Error
	if err != nil {
		return nil, err
	}
	return assets, nil
}

// AdjustUsedCounts 按差值批量调整引用计数（正数加、负数减，GREATEST(...,0) 兜底）。
//
// deltas 为空 / 值为 0 的键直接跳过（不产生 SQL）。**调用方负责把这一串更新包在同一个事务里**
// （v1.8.0 U1：条目写入与 used_count 记账共用 EntryRepository 的 tx，见
// service.EntryService.adjustMediaUsedCounts），所以这里不再自行开事务（避免 savepoint 噪音）。
//
// 口径（共享知识第 20 条）：used_count = 引用该资源的 (entry, field) 对数，
// 差值的计算见 service.mediaDeltas / newValuesMediaDeltas / mediaDeltaDiff。
// 按 id 排序后逐条更新：固定加锁顺序，避免并发事务互相等待。
func (r *AssetRepository) AdjustUsedCounts(ctx context.Context, deltas map[uuid.UUID]int) error {
	if len(deltas) == 0 {
		return nil
	}

	ids := make([]uuid.UUID, 0, len(deltas))
	for id, delta := range deltas {
		if delta == 0 {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })

	db := r.db.WithContext(ctx)
	for _, id := range ids {
		if err := db.Model(&model.Asset{}).
			Where("id = ?", id).
			UpdateColumn("used_count", gorm.Expr("GREATEST(used_count + ?, 0)", deltas[id])).Error; err != nil {
			return err
		}
	}
	return nil
}

// CountReferencedInFolder 统计某文件夹（含其子孙文件夹）中被内容引用的资源数（used_count > 0）。
//
// 文件夹删除保护用（T03 的 DeleteFolder）：> 0 且未 force → 409，不部分成功。
// 递归 CTE 覆盖子孙文件夹（DeleteFolder 是递归删除）；全局 1 条 SQL，与文件夹深度无关。
func (r *AssetRepository) CountReferencedInFolder(ctx context.Context, siteID, folderID uuid.UUID) (int64, error) {
	const sqlText = `
		WITH RECURSIVE folder_tree AS (
			SELECT f.id FROM contful_asset_folders f
			WHERE f.id = ? AND f.site_id = ? AND f.deleted_time IS NULL
			UNION ALL
			SELECT c.id FROM contful_asset_folders c
			JOIN folder_tree t ON c.parent_id = t.id
			WHERE c.site_id = ? AND c.deleted_time IS NULL
		)
		SELECT COUNT(*) FROM contful_assets a
		JOIN folder_tree t ON a.folder_id = t.id
		WHERE a.site_id = ? AND a.deleted_time IS NULL AND a.used_count > 0`

	var count int64
	if err := r.db.WithContext(ctx).Raw(sqlText, folderID, siteID, siteID, siteID).Row().Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// GetByIDs 根据 ID 列表获取
func (r *AssetRepository) GetByIDs(ctx context.Context, ids []uuid.UUID) ([]model.Asset, error) {
	var assets []model.Asset
	err := r.db.WithContext(ctx).
		Where("id IN ?", ids).
		Find(&assets).Error
	return assets, err
}

// ============ Folder 操作 ============

// CreateFolder 创建文件夹
func (r *AssetRepository) CreateFolder(ctx context.Context, folder *model.AssetFolder) error {
	return r.db.WithContext(ctx).Create(folder).Error
}

// GetFolderByID 获取文件夹
func (r *AssetRepository) GetFolderByID(ctx context.Context, id uuid.UUID) (*model.AssetFolder, error) {
	var folder model.AssetFolder
	err := r.db.WithContext(ctx).
		Where("id = ?", id).
		First(&folder).Error
	if err != nil {
		return nil, err
	}
	return &folder, nil
}

// ListFolders 列出文件夹
func (r *AssetRepository) ListFolders(ctx context.Context, siteID uuid.UUID, parentID *uuid.UUID) ([]model.AssetFolder, error) {
	var folders []model.AssetFolder
	query := r.db.WithContext(ctx).Model(&model.AssetFolder{}).Where("site_id = ?", siteID)

	if parentID != nil {
		query = query.Where("parent_id = ?", *parentID)
	} else {
		query = query.Where("parent_id IS NULL")
	}

	err := query.Order("sort_order ASC, name ASC").Find(&folders).Error
	return folders, err
}

// GetFolderTree 获取完整文件夹树
func (r *AssetRepository) GetFolderTree(ctx context.Context, siteID uuid.UUID) ([]model.AssetFolder, error) {
	var folders []model.AssetFolder
	err := r.db.WithContext(ctx).
		Preload("Children").
		Where("site_id = ?", siteID).
		Where("parent_id IS NULL").
		Order("sort_order ASC, name ASC").
		Find(&folders).Error
	return folders, err
}

// UpdateFolder 更新文件夹
func (r *AssetRepository) UpdateFolder(ctx context.Context, folder *model.AssetFolder) error {
	return r.db.WithContext(ctx).Save(folder).Error
}

// deleteFolderTreeAssetsSQL 软删「某文件夹 + 它的全部子孙文件夹」下的所有资源。
//
// 递归 CTE 的形状与 CountReferencedInFolder 保持一致（同一个 folder_tree）：
// 删除范围与「引用拦截范围」必须覆盖同一棵树，否则又会回到「拦得比删得多」的错位。
// 站点从根行向下继承（c.site_id = t.site_id），即使 parent_id 串成脏数据也不会跨站删；
// 资源侧再加一道 `site_id = ?`（v1.9.2 M2/L6）：`folder_id` 指向本树但自身 `site_id` 属于
// 别的站点的脏数据不会被误删 —— 与 CountReferencedInFolder 的 `a.site_id = ?` 同口径。
// 占位符 2 个：根文件夹 id + siteID。
const deleteFolderTreeAssetsSQL = `
	WITH RECURSIVE folder_tree AS (
		SELECT f.id, f.site_id FROM contful_asset_folders f
		WHERE f.id = ? AND f.deleted_time IS NULL
		UNION ALL
		SELECT c.id, c.site_id FROM contful_asset_folders c
		JOIN folder_tree t ON c.parent_id = t.id
		WHERE c.site_id = t.site_id AND c.deleted_time IS NULL
	)
	UPDATE contful_assets SET deleted_time = now()
	WHERE deleted_time IS NULL
		AND site_id = ?
		AND folder_id IN (SELECT id FROM folder_tree)`

// deleteFolderTreeSQL 软删文件夹树本身（根 + 全部子孙）。
//
// 占位符 1 个：根文件夹 id（`id` 是主键，站点已在 CTE 里向下继承，无需再传 siteID）。
const deleteFolderTreeSQL = `
	WITH RECURSIVE folder_tree AS (
		SELECT f.id, f.site_id FROM contful_asset_folders f
		WHERE f.id = ? AND f.deleted_time IS NULL
		UNION ALL
		SELECT c.id, c.site_id FROM contful_asset_folders c
		JOIN folder_tree t ON c.parent_id = t.id
		WHERE c.site_id = t.site_id AND c.deleted_time IS NULL
	)
	UPDATE contful_asset_folders SET deleted_time = now()
	WHERE deleted_time IS NULL AND id IN (SELECT id FROM folder_tree)`

// DeleteFolder 删除文件夹（递归删除**任意深度**的子孙文件夹与其中的全部资源）。
//
// v1.9.2（A2）：此前只递归一层 —— 查 `parent_id = id` 的直接子文件夹逐个删，再删
// `folder_id = id` 的直属资源，孙级（及更深）的子文件夹与其中的资源会**残留**（孤儿数据，
// 且这些资源仍占着 used_count）。改为递归 CTE：一棵 folder_tree 覆盖任意深度，两条 UPDATE
// （资源 → 文件夹）在同一个事务里，任一步失败整体回滚。
//
// 语义与既有实现保持一致：
//   - 软删（`deleted_time = now()`，等价于 gorm.DeletedAt 的 Delete）——不硬删文件行；
//   - 引用保护不在这里（由 service.DeleteFolder 先用 CountReferencedInFolder 拦）；
//   - 站点归属校验也不在这里（同上，service 先校验 folder.SiteID），但 siteID 仍下传：
//     资源侧 UPDATE 带 `site_id = ?`（与 CountReferencedInFolder 同口径，v1.9.2 L6）。
func (r *AssetRepository) DeleteFolder(ctx context.Context, siteID uuid.UUID, id uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 先删树内资源（含子孙文件夹下的），再删文件夹树
		if err := tx.Exec(deleteFolderTreeAssetsSQL, id, siteID).Error; err != nil {
			return err
		}

		// 2. 删文件夹树本身（根 + 全部子孙）
		return tx.Exec(deleteFolderTreeSQL, id).Error
	})
}

// CountGlobal 统计全局资源总数（不限定站点）
func (r *AssetRepository) CountGlobal(ctx context.Context) (int64, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&model.Asset{}).Count(&count).Error
	return count, err
}

// WithTransaction 执行事务
func (r *AssetRepository) WithTransaction(fn func(repo *AssetRepository) error) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		repo := &AssetRepository{db: tx}
		return fn(repo)
	})
}

// WithTx 返回绑定到给定 *gorm.DB（通常是别人的事务）的仓储副本。
//
// v1.8.0 U1：条目写入（EntryRepository 的 tx）与 used_count 记账必须在**同一个事务**里，
// 但 tx 只由 EntryRepository.WithTransaction 的回调暴露。这里给出跨仓储复用同一 tx 的唯一
// 入口 —— 调用方把 txRepo.Tx() 传进来即可，两个仓储共享同一 *gorm.DB，原子性由外层事务保证。
//
// tx 为 nil 时返回原仓储（降级为非事务，仅用于不该发生的调用场景，不改变外部行为）。
func (r *AssetRepository) WithTx(tx *gorm.DB) *AssetRepository {
	if tx == nil {
		return r
	}
	return &AssetRepository{db: tx}
}
