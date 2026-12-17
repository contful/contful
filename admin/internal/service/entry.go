// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/repository"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// RelationConfig relation 字段配置
type RelationConfig struct {
	TargetSchemas []string `json:"target_schemas"`
	Multiple      bool     `json:"multiple"`
}

// EntryService 条目服务
//
// v1.8.0：assetRepo 是 media 字段的资源仓储，写侧校验（validateMediaValue）与
// used_count 记账（adjustMediaUsedCounts）共用；F11 显式注入，不在 service 内部 new。
type EntryService struct {
	entryRepo       *repository.EntryRepository
	contentSchemaRepo *repository.SchemaRepository
	fieldRepo       *repository.FieldRepository
	assetRepo       *repository.AssetRepository
}

// NewEntryService 新建服务
func NewEntryService(
	entryRepo *repository.EntryRepository,
	contentSchemaRepo *repository.SchemaRepository,
	fieldRepo *repository.FieldRepository,
	assetRepo *repository.AssetRepository,
) *EntryService {
	return &EntryService{
		entryRepo:       entryRepo,
		contentSchemaRepo: contentSchemaRepo,
		fieldRepo:       fieldRepo,
		assetRepo:       assetRepo,
	}
}

// Create 创建条目
func (s *EntryService) Create(ctx context.Context, siteID uuid.UUID, userID *uuid.UUID, req *model.EntryCreate, integritySvc *IntegrityService) (*model.Entry, error) {
	// 验证内容模型存在
	contentSchema, err := s.contentSchemaRepo.GetByIDWithFields(ctx, req.ContentSchemaID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentSchemaNotFound
		}
		return nil, err
	}

	// 设置默认值
	locale := req.Locale
	if locale == "" {
		locale = "zh-CN"
	}

	// 创建条目
	entry := &model.Entry{
		ID:             uuid.New(),
		ContentSchemaID:  req.ContentSchemaID,
		SiteID:         siteID,
		Locale:         locale,
		Status:         model.EntryStatusDraft,
		Version:        1,
		VersionHistory: model.JSONArray{},
		SortWeight:     req.SortWeight,
		CreatedBy:      userID,
		ContentSchema:    contentSchema,
		ScheduledPublishTime:   req.ScheduledPublishTime,
		ScheduledUnpublishTime: req.ScheduledUnpublishTime,
	}

	// 设置 SEO
	if req.SEOTitle != "" {
		entry.SEOTitle = req.SEOTitle
	}
	if req.SEODescription != "" {
		entry.SEODescription = req.SEODescription
	}
	if len(req.SEOKeywords) > 0 {
		entry.SEOKeywords = req.SEOKeywords
	}

	// 事务: 创建条目 + 字段值 + 签名 + used_count 记账
	err = s.entryRepo.WithTransaction(func(txRepo *repository.EntryRepository) error {
		// 创建条目
		if err := txRepo.Create(ctx, entry); err != nil {
			return err
		}

		// 解析并验证字段值
		if len(req.Values) > 0 {
			values, err := s.parseAndValidateValues(ctx, siteID, contentSchema.Fields, entry.ID, req.Values)
			if err != nil {
				return err
			}
			if err := txRepo.CreateValues(ctx, values); err != nil {
				return err
			}
			// media 引用记账（+）：与条目写入同一事务（U1）
			deltas := newValuesMediaDeltas(contentSchema.Fields, values)
			if err := s.adjustMediaUsedCounts(ctx, txRepo, deltas); err != nil {
				return err
			}
			entry.Values = values
		}

		// 数据签名
		if integritySvc != nil {
			if err := integritySvc.SignEntry(entry, entry.Values); err != nil {
				return err
			}
			if err := txRepo.Update(ctx, entry); err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	return entry, nil
}

// GetByID 获取条目
func (s *EntryService) GetByID(ctx context.Context, siteID uuid.UUID, id uuid.UUID) (*model.Entry, error) {
	entry, err := s.entryRepo.GetByIDWithType(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}

	// 验证站点权限
	if entry.SiteID != siteID {
		return nil, ErrEntryNotFound
	}

	return entry, nil
}

// List 列出条目
func (s *EntryService) List(ctx context.Context, siteID uuid.UUID, filter *model.EntryListFilter, page, pageSize int) ([]model.Entry, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	var entries []model.Entry
	var total int64
	var err error

	if filter != nil && filter.ContentSchemaID != nil {
		entries, total, err = s.entryRepo.ListByContentSchema(ctx, siteID, *filter.ContentSchemaID, filter, page, pageSize)
	} else {
		entries, total, err = s.entryRepo.ListBySite(ctx, siteID, filter, page, pageSize)
	}

	return entries, total, err
}

// Update 更新条目
//
// 关于 status（Issue #115 / R4）：
// 状态流转不在服务层绕过权限直写，而是先经 ResolveEntryStatusTransition 解析，
// 跨 published 边界时要求 opts.AllowPublish（= 调用方具备 entry:publish），
// 并补齐与 Publish / Unpublish 完全等价的副作用（见 applyPublishState / applyUnpublishState）。
// 返回的 EntryStatusTransition 供 handler 决定审计 action（entry:update / entry:publish / entry:unpublish）。
//
// 关于 values（v1.9.1 ⑤）：req.Values 的 nil / 非 nil 是**两种不同的请求**——
//   - nil（JSON 里没传 values）：不动字段值；
//   - 非 nil（含显式 `"values": {}`）：全量替换，空对象 = 清空该条目的全部字段值。
//
// 关于 version（v1.9.1 ④）：内容真的变了才递增（见 applyEntryContentFields），
// 发布态的 ++ 仍然只发生在 applyPublishState（同一请求内不重复加）。
func (s *EntryService) Update(ctx context.Context, siteID uuid.UUID, userID *uuid.UUID, id uuid.UUID, req *model.EntryUpdate, integritySvc *IntegrityService, opts UpdateOptions) (*model.Entry, EntryStatusTransition, error) {
	entry, err := s.entryRepo.GetByIDWithValues(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, EntryStatusTransition{}, ErrEntryNotFound
		}
		return nil, EntryStatusTransition{}, err
	}

	// 未发生状态流转时的默认返回值（未传 status 即保持原状态）
	transition := EntryStatusTransition{From: entry.Status, To: entry.Status}

	// 验证站点权限
	if entry.SiteID != siteID {
		return nil, transition, ErrEntryNotFound
	}

	// 获取内容模型
	contentSchema, err := s.contentSchemaRepo.GetByIDWithFields(ctx, entry.ContentSchemaID)
	if err != nil {
		return nil, transition, err
	}

	// 状态流转 + 内容字段 + 版本号（纯函数，校验必须早于事务：非法请求不开事务、
	// 不会删 entry_values）。抽出去是为了能脱离 DB 单测（见 entry_update_version_test.go）。
	transition, err = prepareEntryUpdate(entry, req, userID, opts)
	if err != nil {
		return nil, transition, err
	}

	// 事务: 更新条目 + 字段值 + 重新签名
	err = s.entryRepo.WithTransaction(func(txRepo *repository.EntryRepository) error {
		// 更新条目
		if err := txRepo.Update(ctx, entry); err != nil {
			return err
		}

		// 更新字段值（v1.9.1 ⑤：判 req.Values != nil 而不是 len > 0 ——
		// 显式 `"values": {}` 表示「清空全部字段值」，len 判定会让它变成 no-op）
		if req.Values != nil {
			// 旧值的 media 引用：必须在 DeleteValues 之前取。
			// entry.Values 来自 GetByIDWithValues 的 Preload("Field")，mediaDeltas 依赖
			// ev.Field 判定字段类型（没有 Field 会被跳过）。
			oldDeltas := mediaDeltas(entry.Values)

			// 删除旧值
			if err := txRepo.DeleteValues(ctx, entry.ID); err != nil {
				return err
			}

			// 解析并验证新值（空 values → 空切片 → CreateValues no-op → 旧值不回填）
			values, err := s.parseAndValidateValues(ctx, siteID, contentSchema.Fields, entry.ID, req.Values)
			if err != nil {
				return err
			}
			if err := txRepo.CreateValues(ctx, values); err != nil {
				return err
			}

			// media 引用差分记账（new − old）：值未变 → 差值为空 → 不产生 UPDATE（U1，同一事务）
			newDeltas := newValuesMediaDeltas(contentSchema.Fields, values)
			if err := s.adjustMediaUsedCounts(ctx, txRepo, mediaDeltaDiff(oldDeltas, newDeltas)); err != nil {
				return err
			}
			entry.Values = values
		}

		// 重新签名（签名载荷含 version → 必须在这里、version 已定之后签）
		if integritySvc != nil {
			if err := integritySvc.SignEntry(entry, entry.Values); err != nil {
				return err
			}
			if err := txRepo.Update(ctx, entry); err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		return nil, transition, err
	}

	return entry, transition, nil
}

// prepareEntryUpdate 把一次 PUT 请求里**所有非 DB 的副作用**应用到 entry 上：状态流转、
// 内容字段、版本号。返回解析出的状态流转（供 handler 选审计 action）。
//
// 抽成纯函数（不碰 DB / gin.Context）的两个理由：
//   - 状态流转的权限校验必须早于事务（非法请求不开事务）；
//   - 「内容更新也让 version 递增」（v1.9.1 ④）是纯内存判定，只有抽出来才测得动
//     （本包没有 DB 测试夹具，service 层的测试一律是纯函数测试）。
//
// version 的递增规则（v1.9.1 ④ 的唯一口径）：
//
//	进入 published（applyPublishState）→ version++ 且追加 version_history（既有行为）
//	其余状态流转（draft<->archived、published→draft）→ 不动 version
//	内容字段发生实际变更（values/seo/sort_weight/locale）→ version++，**不**写 version_history
//	同一请求里既有状态流转（进 published）又有内容变更 → 只 +1（发布副作用已经加过）
//
// 为什么内容变更不写 version_history：version_history 目前是「发布流水」（
// applyPublishState 是它唯一的写入点，回归测试守着这一点）。把它扩成内容流水会改变
// 该字段的含义与体积（每次改一个字段记一条），超出本次修复范围。
func prepareEntryUpdate(entry *model.Entry, req *model.EntryUpdate, userID *uuid.UUID, opts UpdateOptions) (EntryStatusTransition, error) {
	transition := EntryStatusTransition{From: entry.Status, To: entry.Status}
	if entry == nil || req == nil {
		return transition, nil
	}

	// 状态流转：校验必须早于任何写入
	publishedByStatusTransition := false
	if req.Status != nil {
		tr, err := ResolveEntryStatusTransition(entry.Status, *req.Status)
		if err != nil {
			return transition, err // ErrInvalidEntryStatus → 400
		}
		if tr.RequiresPublishPerm && !opts.AllowPublish {
			return transition, ErrEntryStatusForbidden // → 403
		}
		if tr.Changed {
			now := time.Now()
			switch {
			case tr.To == model.EntryStatusPublished:
				// 进入已发布态：与 POST /:id/publish 完全等价（version++、published_*、version_history）
				applyPublishState(entry, userID, req.ChangeSummary, now)
				publishedByStatusTransition = true
			case tr.From == model.EntryStatusPublished:
				// 离开已发布态：先按取消发布语义清空 published_*，再按需覆盖为 archived
				applyUnpublishState(entry)
				entry.Status = tr.To
			default:
				// draft <-> archived 内部态切换：只改 status
				entry.Status = tr.To
			}
		}
		transition = tr
	}

	// 内容字段（不含 status）
	if applyEntryContentFields(entry, req) && !publishedByStatusTransition {
		entry.Version++
	}

	// 排期时间：不是内容（不影响投递内容），不动 version
	if req.ScheduledPublishTime != nil {
		entry.ScheduledPublishTime = req.ScheduledPublishTime
	}
	if req.ScheduledUnpublishTime != nil {
		entry.ScheduledUnpublishTime = req.ScheduledUnpublishTime
	}

	return transition, nil
}

// applyEntryContentFields 把 EntryUpdate 里的**内容字段**写到 entry 上，并报告内容是否真的变了。
//
// 「内容变更」的口径（v1.9.1 ④，写死这一处）：
//
//	values       → req.Values != nil 即算变更（见下）
//	locale       → *req.Locale != entry.Locale
//	seo_title    → 值不同
//	seo_description → 值不同
//	seo_keywords → 切片不相等
//	sort_weight  → 值不同
//
// 为什么 values 用「传了就算」而不做逐字段 diff：
//   - PUT 的 values 是**全量替换**语义，客户端本来就要把所有字段值发上来；
//   - 落库形态与入参形态并不总是逐字节相等（media 归一化成 {"asset_ids":[…]}、
//     字符串化的 JSON 会被解析成对象、清空字段根本不落行），做 diff 得先跑一遍
//     parseAndValidateValues —— 那已经是事务里的活了，而 version 必须在签名之前定；
//   - 显式 `"values": {}`（清空全部字段）必须算变更，否则「清空最后一个字段」不会涨版本。
//
// 由此带来的已知代价：客户端重复提交完全相同的 values 也会涨 version
// （CLI 的 --merge 路径已经做了 EqualValues 比对，不会重复发；Console 的保存按钮
// 是用户显式动作，涨一个 version 可以接受）。
func applyEntryContentFields(entry *model.Entry, req *model.EntryUpdate) bool {
	if entry == nil || req == nil {
		return false
	}
	changed := false

	if req.Locale != nil {
		if *req.Locale != entry.Locale {
			changed = true
		}
		entry.Locale = *req.Locale
	}
	if req.SEOTitle != nil {
		if *req.SEOTitle != entry.SEOTitle {
			changed = true
		}
		entry.SEOTitle = *req.SEOTitle
	}
	if req.SEODescription != nil {
		if *req.SEODescription != entry.SEODescription {
			changed = true
		}
		entry.SEODescription = *req.SEODescription
	}
	if req.SEOKeywords != nil {
		if !sameStringSlice(req.SEOKeywords, entry.SEOKeywords) {
			changed = true
		}
		entry.SEOKeywords = req.SEOKeywords
	}
	if req.SortWeight != nil {
		if *req.SortWeight != entry.SortWeight {
			changed = true
		}
		entry.SortWeight = *req.SortWeight
	}
	// values 是全量替换：只要请求带了 values（含显式空对象 = 清空全部字段），就算内容变更
	if req.Values != nil {
		changed = true
	}

	return changed
}

// sameStringSlice 判断两个字符串切片是否**逐元素相同**（顺序敏感；nil 与空切片视为相同）。
func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// checkEntryReferences 检查条目是否被其他条目的 relation 字段引用（级联删除保护用）
//
// siteID 必传：反向引用查询本身带站点过滤（跨站引用者不参与本站的删除保护判定）。
func (s *EntryService) checkEntryReferences(ctx context.Context, siteID uuid.UUID, entryID uuid.UUID) ([]model.ReferencingEntry, error) {
	refs, err := s.entryRepo.FindReferencingEntries(ctx, siteID, entryID.String())
	if err != nil {
		return nil, err
	}
	if refs == nil {
		return []model.ReferencingEntry{}, nil
	}
	return refs, nil
}

// GetReferencingEntries 查询引用了指定条目的其他条目（反向引用只读 API，P1-3）。
//
// 先校验条目归属本站（与 GetByID 的站点校验语义一致，防跨站探测），
// 再走带站点过滤的反向引用查询。空结果返回**空切片**（不是 nil），
// 以保证 handler 输出 [] 而不是 null。
func (s *EntryService) GetReferencingEntries(ctx context.Context, siteID uuid.UUID, id uuid.UUID) ([]model.ReferencingEntry, error) {
	// 归属校验：复用 repo.GetByID（不取 GetByIDWithType 的 3 次 Preload，展示接口不需要字段值）
	entry, err := s.entryRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}
	if entry.SiteID != siteID {
		return nil, ErrEntryNotFound
	}

	refs, err := s.entryRepo.FindReferencingEntries(ctx, siteID, id.String())
	if err != nil {
		return nil, err
	}
	if refs == nil {
		return []model.ReferencingEntry{}, nil
	}
	return refs, nil
}

// Delete 删除条目
func (s *EntryService) Delete(ctx context.Context, siteID uuid.UUID, id uuid.UUID) error {
	entry, err := s.entryRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrEntryNotFound
		}
		return err
	}

	// 验证站点权限
	if entry.SiteID != siteID {
		return ErrEntryNotFound
	}

	// 级联删除保护：检查是否被其他条目引用
	refs, err := s.checkEntryReferences(ctx, siteID, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return &ReferencedError{Refs: refs}
	}

	// 事务: 取该条目的 media 引用 + 删除条目 + 扣减 used_count（U1：同一事务）
	return s.entryRepo.WithTransaction(func(txRepo *repository.EntryRepository) error {
		// 删除前先取引用（1 条 SQL），避免逐条 GetByIDWithValues 读值
		refs, err := txRepo.MediaAssetRefsByEntryIDs(ctx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		if err := txRepo.Delete(ctx, id); err != nil {
			return err
		}
		return s.adjustMediaUsedCounts(ctx, txRepo, negatedDeltas(refs))
	})
}

// Publish 发布条目
func (s *EntryService) Publish(ctx context.Context, siteID uuid.UUID, userID *uuid.UUID, id uuid.UUID, req *model.EntryPublish, integritySvc *IntegrityService) (*model.Entry, error) {
	entry, err := s.entryRepo.GetByIDWithValues(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}

	// 验证站点权限
	if entry.SiteID != siteID {
		return nil, ErrEntryNotFound
	}

	// 获取内容模型（用于签名检查）
	contentSchema, err := s.contentSchemaRepo.GetByIDWithFields(ctx, entry.ContentSchemaID)
	if err != nil {
		return nil, err
	}
	entry.ContentSchema = contentSchema

	// 发布语义：写 version_history / status / version++ / published_time / published_by
	// 与 PUT /content/entries/:id 带 status=published 共用同一实现
	applyPublishState(entry, userID, req.ChangeSummary, time.Now())

	if err := s.entryRepo.Update(ctx, entry); err != nil {
		return nil, err
	}

	// 发布时重新签名
	if integritySvc != nil {
		if err := integritySvc.SignEntry(entry, entry.Values); err != nil {
			log.Warn().Err(err).Interface("entry_id", entry.ID).Msg("failed to sign entry")
		}
		if err := s.entryRepo.Update(ctx, entry); err != nil {
			log.Warn().Err(err).Interface("entry_id", entry.ID).Msg("failed to update signed entry")
		}
	}

	return entry, nil
}

// ============ 发布状态副作用（唯一实现，三处共用） ============

// applyPublishState 发布语义：Publish 与 Update(status=published) 共用。
//
// 副作用与 POST /content/entries/:id/publish 完全等价：
//   - version_history 追加一条（version 记录发布前的版本号，key 名为既有约定 created_time）
//   - status = published
//   - version++（每次发布递增）
//   - published_time = now
//   - published_by = userID
//
// 注意：version_history 的 key 名 created_time 是既有落库格式，不要改名，
// 否则会破坏历史 version_history 的读取一致性（model.EntryResponse.ToResponse 按名解析）。
func applyPublishState(entry *model.Entry, userID *uuid.UUID, changeSummary string, now time.Time) {
	if entry == nil {
		return
	}
	entry.VersionHistory = append(entry.VersionHistory, map[string]interface{}{
		"version":        entry.Version,
		"created_time":   now.Format(time.RFC3339),
		"change_summary": changeSummary,
	})
	entry.Status = model.EntryStatusPublished
	entry.Version++
	publishedAt := now
	entry.PublishedTime = &publishedAt
	entry.PublishedBy = userID
}

// applyUnpublishState 取消发布语义：Unpublish 与 Update(published → 非 published) 共用。
//
// 清空 status / published_time / published_by，回到 draft。
// 调用方（Update）可在其后把 status 覆盖为 archived，此时 published_* 已被清空。
func applyUnpublishState(entry *model.Entry) {
	if entry == nil {
		return
	}
	entry.Status = model.EntryStatusDraft
	entry.PublishedTime = nil
	entry.PublishedBy = nil
}

// Unpublish 取消发布
func (s *EntryService) Unpublish(ctx context.Context, siteID uuid.UUID, id uuid.UUID) (*model.Entry, error) {
	entry, err := s.entryRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}

	// 验证站点权限
	if entry.SiteID != siteID {
		return nil, ErrEntryNotFound
	}

	// 取消发布语义（与 PUT status=draft 共用同一实现）
	applyUnpublishState(entry)

	if err := s.entryRepo.Update(ctx, entry); err != nil {
		return nil, err
	}

	return entry, nil
}

// GetVersions 获取版本历史
func (s *EntryService) GetVersions(ctx context.Context, siteID uuid.UUID, id uuid.UUID) ([]model.EntryVersion, error) {
	entry, err := s.entryRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}

	// 验证站点权限
	if entry.SiteID != siteID {
		return nil, ErrEntryNotFound
	}

	return s.entryRepo.GetVersions(ctx, id)
}

// SetSchedule 设置排期时间
func (s *EntryService) SetSchedule(ctx context.Context, siteID uuid.UUID, id uuid.UUID, req *model.ScheduleRequest) (*model.Entry, error) {
	entry, err := s.entryRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}

	if entry.SiteID != siteID {
		return nil, ErrEntryNotFound
	}

	entry.ScheduledPublishTime = req.ScheduledPublishTime
	entry.ScheduledUnpublishTime = req.ScheduledUnpublishTime

	if err := s.entryRepo.Update(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

// ClearSchedule 清除排期时间
func (s *EntryService) ClearSchedule(ctx context.Context, siteID uuid.UUID, id uuid.UUID) (*model.Entry, error) {
	entry, err := s.entryRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}

	if entry.SiteID != siteID {
		return nil, ErrEntryNotFound
	}

	entry.ScheduledPublishTime = nil
	entry.ScheduledUnpublishTime = nil

	if err := s.entryRepo.Update(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

// ============ 批量操作 ============

// BatchDelete 批量删除
func (s *EntryService) BatchDelete(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID) (*model.BatchResponse, error) {
	// 验证站点权限并检查引用
	var validIDs []uuid.UUID
	var referencedIDs []uuid.UUID
	for _, id := range ids {
		entry, err := s.entryRepo.GetByID(ctx, id)
		if err != nil {
			continue // 跳过不存在的
		}
		if entry.SiteID != siteID {
			continue
		}
		// 级联删除保护
		refs, err := s.checkEntryReferences(ctx, siteID, id)
		if err != nil {
			continue // 查询失败则跳过
		}
		if len(refs) > 0 {
			referencedIDs = append(referencedIDs, id)
			continue
		}
		validIDs = append(validIDs, id)
	}

	failedCount := len(ids) - len(validIDs)
	if len(validIDs) == 0 {
		return &model.BatchResponse{SuccessCount: 0, FailedCount: failedCount}, nil
	}

	// 事务: 取这批条目的 media 引用 + 批量删除 + 扣减 used_count（U1：同一事务，1 条 SQL 取引用）
	var count int64
	err := s.entryRepo.WithTransaction(func(txRepo *repository.EntryRepository) error {
		refs, err := txRepo.MediaAssetRefsByEntryIDs(ctx, validIDs)
		if err != nil {
			return err
		}
		deleted, err := txRepo.BatchDelete(ctx, validIDs)
		if err != nil {
			return err
		}
		count = deleted
		return s.adjustMediaUsedCounts(ctx, txRepo, negatedDeltas(refs))
	})
	if err != nil {
		return nil, err
	}

	return &model.BatchResponse{
		SuccessCount: int(count),
		FailedCount:  len(ids) - int(count),
	}, nil
}

// BatchPublish 批量发布
func (s *EntryService) BatchPublish(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID) (*model.BatchResponse, error) {
	// 验证站点权限
	var validIDs []uuid.UUID
	for _, id := range ids {
		entry, err := s.entryRepo.GetByID(ctx, id)
		if err != nil {
			continue
		}
		if entry.SiteID == siteID {
			validIDs = append(validIDs, id)
		}
	}

	if len(validIDs) == 0 {
		return &model.BatchResponse{SuccessCount: 0, FailedCount: len(ids)}, nil
	}

	count, err := s.entryRepo.BatchPublish(ctx, validIDs)
	if err != nil {
		return nil, err
	}

	return &model.BatchResponse{
		SuccessCount: int(count),
		FailedCount:  len(ids) - int(count),
	}, nil
}

// BatchUnpublish 批量取消发布
func (s *EntryService) BatchUnpublish(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID) (*model.BatchResponse, error) {
	// 验证站点权限
	var validIDs []uuid.UUID
	for _, id := range ids {
		entry, err := s.entryRepo.GetByID(ctx, id)
		if err != nil {
			continue
		}
		if entry.SiteID == siteID {
			validIDs = append(validIDs, id)
		}
	}

	if len(validIDs) == 0 {
		return &model.BatchResponse{SuccessCount: 0, FailedCount: len(ids)}, nil
	}

	count, err := s.entryRepo.BatchUnpublish(ctx, validIDs)
	if err != nil {
		return nil, err
	}

	return &model.BatchResponse{
		SuccessCount: int(count),
		FailedCount:  len(ids) - int(count),
	}, nil
}

// ============ 辅助方法 ============

// parseAndValidateValues 解析并验证字段值。
//
// v1.8.0 的五处改动：
//  1. 签名加 siteID（F12）：media 校验要做站点隔离（asset 必须属于当前站点）；
//  2. media 走 validateMediaValue 校验 + **用归一化结果覆盖** entryValue.Value，
//     保证落库形态唯一（`{"asset_ids":[…]}`），脏形态不进 DB；
//  3. setAuxiliaryValue 的调用点移到 media/relation 校验之后 —— 这样 media 的
//     text_value 拿到的是归一化后的第一个 id（relation 的语义不变：原始值首个 ref id）；
//  4. **清空不产生 entry_values 行**（见下方 cleared 判定）：`contful_entry_values.value`
//     是 JSONB NOT NULL（db/init_pg.sql），落 nil 会触发 SQLSTATE 23502 → 500。
//     对齐 release-arch-v1.8.0 §2.1「未填 / 清空 → 值不存在（不写 entry_values 行）」；
//  5. 字符串分支判 `jsonValue != nil`：用户输入的字面量 "null" 是**文本**，存成
//     {"value":"null"}，既不是 NULL 行也不是把文案丢掉（`json.Unmarshal("null", &map)`
//     返回 err == nil 但 map 是 typed nil —— 这是同一处 23502 的第二个入口）。
//
// 返回值可能为空切片（本次提交的字段全被清空）：调用方 CreateValues / newValuesMediaDeltas /
// computeValuesHash 对空切片均已安全（分别是直接返回 / 返回 nil / 返回空对象哈希），
// Update 路径的 DeleteValues 已先删旧值，因此「不写行」恰好等于「字段值被清掉」。
func (s *EntryService) parseAndValidateValues(ctx context.Context, siteID uuid.UUID, fields []model.Field, entryID uuid.UUID, values map[string]interface{}) ([]model.EntryValue, error) {
	result := make([]model.EntryValue, 0, len(values))

	// 构建字段映射
	fieldMap := make(map[string]model.Field)
	for _, f := range fields {
		fieldMap[f.Name] = f
	}

	for name, value := range values {
		field, ok := fieldMap[name]
		if !ok {
			continue // 忽略未知字段
		}

		entryValue := model.EntryValue{
			ID:      uuid.New(),
			EntryID: entryID,
			FieldID: field.ID,
		}

		// cleared 表示「该字段本次被清空」——最终不产生 entry_values 行。
		// 两条清空路径：① value == nil（所有字段类型通用）② media 归一化结果为 nil
		// （rawValue 为 nil / asset_ids 缺省或 null / 空数组）。
		// ⚠️ cleared 只影响「是否落行」，**不影响** relation/media 校验：非法值该 400 还得 400，
		// 所以下面的校验先跑完，再在末尾用 cleared 决定是否 append。
		cleared := value == nil

		// 设置 JSONB 值：直接存储原始值，不再包装为 { "value": ... }
		// value == nil 时保持 entryValue.Value = nil 且不产生行（见末尾 cleared 判定）。
		if value != nil {
			if str, ok := value.(string); ok {
				// 如果是 JSON 字符串，尝试解析后直接存储。
				// ⚠️ 必须判 `jsonValue != nil`：json.Unmarshal("null", &map) 返回 err == nil
				// 但把 map 置为 typed nil —— 此时 Value 会是 JSONB(nil) → JSONB.Value() 返回
				// SQL NULL → value JSONB NOT NULL 违约（23502 → 500）。
				// 用户真的输入了 "null" 这四个字母时，按普通文本存 {"value":"null"}，不丢文案。
				var jsonValue map[string]interface{}
				if err := json.Unmarshal([]byte(str), &jsonValue); err == nil && jsonValue != nil {
					entryValue.Value = jsonValue
				} else {
					// 无法解析为 JSON（含 JSON 字面量 null），包装为 JSONB
					entryValue.Value = map[string]interface{}{"value": str}
				}
			} else if v, ok := value.(map[string]interface{}); ok {
				// number/bool/array/object 等非 string 类型，object 直接落、其余包装为 JSONB
				if v != nil {
					entryValue.Value = v
				}
			} else {
				entryValue.Value = map[string]interface{}{"value": value}
			}
		}

		// relation 类型值校验（失败 → *FieldValueError → 400，F8：原先是裸 error 变成 500）
		if field.FieldType == "relation" {
			if err := s.validateRelationValue(field, value); err != nil {
				return nil, err
			}
		}

		// media：校验 + 归一化覆盖（落库形态唯一，共享知识第 15 条）
		auxValue := value
		if field.FieldType == "media" {
			normalized, err := s.validateMediaValue(ctx, siteID, field, value)
			if err != nil {
				return nil, err
			}
			if normalized == nil {
				// 清空：不落行（value 是 NOT NULL），也不写 text_value
				cleared = true
				entryValue.Value = nil
				auxValue = nil
			} else {
				entryValue.Value = model.JSONB(normalized)
			}
		}

		// 清空 → 不 append（不写 entry_values 行）。放这里是因为必须晚于 relation/media 校验。
		//
		// `entryValue.Value == nil` 是防御性兜底（同一处 23502 的最后一道闸）：
		// 正常输入不会走到（字符串分支已判 jsonValue != nil，所以 "null" 文案会存成
		// {"value":"null"} 而不是被丢掉；其余分支要么包装成对象、要么置 cleared）；
		// 只有进程内直接传 typed nil map 这类畸形入参会让 Value 停在 nil —— 那时
		// 「不落行」优于「写 SQL NULL 撞 NOT NULL → 500」。
		if cleared || entryValue.Value == nil {
			continue
		}

		// 设置辅助列（用于索引和查询）—— 必须在 media/relation 校验与归一化之后
		s.setAuxiliaryValue(&entryValue, &field, auxValue)

		result = append(result, entryValue)
	}

	return result, nil
}

// setAuxiliaryValue 设置辅助列值
func (s *EntryService) setAuxiliaryValue(entryValue *model.EntryValue, field *model.Field, value interface{}) {
	if value == nil {
		return
	}

	switch field.FieldType {
	case "text", "email", "url", "rich_text":
		if str, ok := value.(string); ok {
			entryValue.TextValue = &str
		}
	case "number":
		switch v := value.(type) {
		case float64:
			entryValue.NumberValue = &v
		case int:
			f := float64(v)
			entryValue.NumberValue = &f
		}
	case "boolean":
		if b, ok := value.(bool); ok {
			entryValue.BoolValue = &b
		}
	case "date":
		if str, ok := value.(string); ok {
			if t, err := time.Parse("2006-01-02", str); err == nil {
				entryValue.DateValue = &t
			}
		}
	case "datetime":
		if str, ok := value.(string); ok {
			if t, err := time.Parse(time.RFC3339, str); err == nil {
				entryValue.DatetimeValue = &t
			}
		}
	case "relation":
		// 存储第一个 ref 的 id 到 text_value，用于搜索索引
		if v, ok := value.(map[string]interface{}); ok {
			if refs, ok := v["refs"].([]interface{}); ok && len(refs) > 0 {
				if ref, ok := refs[0].(map[string]interface{}); ok {
					if id, ok := ref["id"].(string); ok {
						entryValue.TextValue = &id
					}
				}
			}
		}
	case "media":
		// 存储第一个 asset id 到 text_value，用于检索/反查（对齐 relation 的既有做法）。
		// 归一化后的值形态恒为 {"asset_ids":[…]}，P0 单选即 1 元素数组；
		// ⚠️ media 不参与关键词搜索（要写进文档，F9-评审）。
		if v, ok := value.(map[string]interface{}); ok {
			if ids, ok := v["asset_ids"].([]interface{}); ok && len(ids) > 0 {
				if id, ok := ids[0].(string); ok {
					entryValue.TextValue = &id
				}
			}
		}
	}
}

// ============ Relation 字段方法 ============

// validateRelationValue 校验 relation 字段值。
//
// v1.8.0（F8 / N-2）：所有失败一律返回 *FieldValueError（→ 400）。原先用裸 fmt.Errorf，
// handler 认不出来会落到 500 —— 「用户把字符串塞给 relation 字段」本是入参问题，不该 500。
// 文案保持原样（只把 "field X: " 前缀交给 FieldValueError.Error() 统一拼）。
func (s *EntryService) validateRelationValue(field model.Field, rawValue interface{}) error {
	// 从 field.Config 中提取 relation 配置
	cfgMap, ok := field.Config["relation"]
	if !ok {
		return newFieldValueError(field.Name, "relation config not found")
	}

	cfgJSON, err := json.Marshal(cfgMap)
	if err != nil {
		return newFieldValueError(field.Name, "failed to parse relation config")
	}

	var cfg RelationConfig
	if err := json.Unmarshal(cfgJSON, &cfg); err != nil {
		return newFieldValueError(field.Name, "invalid relation config")
	}

	// 空值允许
	if rawValue == nil {
		return nil
	}

	v, ok := rawValue.(map[string]interface{})
	if !ok {
		return newFieldValueError(field.Name, "relation value must be an object with refs")
	}

	refsRaw, hasRefs := v["refs"]
	if !hasRefs {
		return nil // 无 refs 允许
	}

	refs, ok := refsRaw.([]interface{})
	if !ok {
		return newFieldValueError(field.Name, "refs must be an array")
	}

	if len(refs) == 0 {
		return nil
	}

	// 校验 multiple 限制
	if !cfg.Multiple && len(refs) > 1 {
		return newFieldValueError(field.Name,
			fmt.Sprintf("single select only accepts 1 ref, got %d", len(refs)))
	}

	// 构建允许的 schema 集合
	allowedSchemas := make(map[string]bool)
	for _, s := range cfg.TargetSchemas {
		allowedSchemas[s] = true
	}

	for i, ref := range refs {
		r, ok := ref.(map[string]interface{})
		if !ok {
			return newFieldValueError(field.Name,
				fmt.Sprintf("refs[%d] must be an object with schema and id", i))
		}

		schema, _ := r["schema"].(string)
		if schema == "" {
			return newFieldValueError(field.Name, fmt.Sprintf("refs[%d].schema is required", i))
		}

		if !allowedSchemas[schema] {
			return newFieldValueError(field.Name,
				fmt.Sprintf("schema '%s' not allowed in refs[%d], allowed: %v", schema, i, cfg.TargetSchemas))
		}

		id, _ := r["id"].(string)
		if id == "" {
			return newFieldValueError(field.Name, fmt.Sprintf("refs[%d].id is required", i))
		}
	}

	return nil
}

// adjustMediaUsedCounts 在 entry 事务内调整 asset 的 used_count（v1.8.0 U1：同一事务）。
//
// txRepo 必须是 WithTransaction 回调里的 tx 版本：assetRepo.WithTx(txRepo.Tx()) 复用同一个
// *gorm.DB，因此「条目写入 + used_count 记账」要么都成功、要么都回滚，不会出现计数漂移。
// assetRepo 未注入（nil）/ 无差值 → 直接返回，0 条 SQL。
func (s *EntryService) adjustMediaUsedCounts(ctx context.Context, txRepo *repository.EntryRepository, deltas map[uuid.UUID]int) error {
	if s == nil || s.assetRepo == nil || txRepo == nil || len(deltas) == 0 {
		return nil
	}
	return s.assetRepo.WithTx(txRepo.Tx()).AdjustUsedCounts(ctx, deltas)
}

// GetOptions 获取关联字段可选条目列表
func (s *EntryService) GetOptions(ctx context.Context, siteID uuid.UUID, schemaIDs []uuid.UUID, search string, page, pageSize int) (*model.EntryOptionsResponse, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	items, total, err := s.entryRepo.GetEntryOptions(ctx, siteID, schemaIDs, search, page, pageSize)
	if err != nil {
		return nil, err
	}

	return &model.EntryOptionsResponse{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

// GetOptionsByIDs 按条目 ID 批量回查（options 的 ids 模式，供 relation 标签回填）
// 忽略 search 与分页：total = 实际命中条数，page 固定 1，page_size = 命中条数
func (s *EntryService) GetOptionsByIDs(ctx context.Context, siteID uuid.UUID, ids []uuid.UUID) (*model.EntryOptionsResponse, error) {
	items, err := s.entryRepo.GetEntryOptionsByIDs(ctx, siteID, ids)
	if err != nil {
		return nil, err
	}

	return &model.EntryOptionsResponse{
		Items:    items,
		Total:    int64(len(items)),
		Page:     1,
		PageSize: len(items),
	}, nil
}

// 错误定义
var (
	ErrEntryNotFound  = errors.New("entry not found")
	ErrEntryReferenced = errors.New("entry is referenced by other entries")
	// ErrInvalidFieldValue 字段值非法（v1.8.0，handler 映射 400，F8）
	ErrInvalidFieldValue = errors.New("invalid field value")
	// ErrContentSchemaNotFound 定义在 content_type.go 中
)

// FieldValueError 字段值非法（→ 400）。Field 是字段名，Reason 是可读原因。
//
// 用法：service 层任何「用户给的字段值不合法」的判定都用它（media 的 8 条规则、
// relation 的既有校验），Error() 统一拼成 "field <name>: <reason>"，handler 直接透传文案
// （US4：错误信息必须指明字段名）。
type FieldValueError struct {
	Field  string
	Reason string
}

// Error 实现 error 接口
func (e *FieldValueError) Error() string {
	return fmt.Sprintf("field %s: %s", e.Field, e.Reason)
}

// Is 让 errors.Is(err, ErrInvalidFieldValue) 成立（handler 的 400 分支唯一依据）
func (e *FieldValueError) Is(target error) bool {
	return target == ErrInvalidFieldValue
}

// newFieldValueError 构造 *FieldValueError（集中一处，避免各处字段名/前缀拼写漂移）
func newFieldValueError(fieldName, reason string) *FieldValueError {
	return &FieldValueError{Field: fieldName, Reason: reason}
}

// ReferencedError 条目被引用错误（携带引用详情）
type ReferencedError struct {
	Refs []model.ReferencingEntry
}

func (e *ReferencedError) Error() string {
	return "entry is referenced by other entries"
}

func (e *ReferencedError) Is(target error) bool {
	return target == ErrEntryReferenced
}
