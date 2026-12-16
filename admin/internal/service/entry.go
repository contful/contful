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
type EntryService struct {
	entryRepo       *repository.EntryRepository
	contentSchemaRepo *repository.SchemaRepository
	fieldRepo       *repository.FieldRepository
}

// NewEntryService 新建服务
func NewEntryService(
	entryRepo *repository.EntryRepository,
	contentSchemaRepo *repository.SchemaRepository,
	fieldRepo *repository.FieldRepository,
) *EntryService {
	return &EntryService{
		entryRepo:       entryRepo,
		contentSchemaRepo: contentSchemaRepo,
		fieldRepo:       fieldRepo,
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

	// 事务: 创建条目 + 字段值 + 签名
	err = s.entryRepo.WithTransaction(func(txRepo *repository.EntryRepository) error {
		// 创建条目
		if err := txRepo.Create(ctx, entry); err != nil {
			return err
		}

		// 解析并验证字段值
		if len(req.Values) > 0 {
			values, err := s.parseAndValidateValues(ctx, contentSchema.Fields, entry.ID, req.Values)
			if err != nil {
				return err
			}
			if err := txRepo.CreateValues(ctx, values); err != nil {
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

	// 更新基础字段
	if req.Locale != nil {
		entry.Locale = *req.Locale
	}
	// 状态流转：校验必须早于事务（非法请求不开事务、不会删 entry_values）
	if req.Status != nil {
		tr, err := ResolveEntryStatusTransition(entry.Status, *req.Status)
		if err != nil {
			return nil, transition, err // ErrInvalidEntryStatus → 400
		}
		if tr.RequiresPublishPerm && !opts.AllowPublish {
			return nil, transition, ErrEntryStatusForbidden // → 403
		}
		if tr.Changed {
			now := time.Now()
			switch {
			case tr.To == model.EntryStatusPublished:
				// 进入已发布态：与 POST /:id/publish 完全等价（version++、published_*、version_history）
				applyPublishState(entry, userID, req.ChangeSummary, now)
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
	if req.SEOTitle != nil {
		entry.SEOTitle = *req.SEOTitle
	}
	if req.SEODescription != nil {
		entry.SEODescription = *req.SEODescription
	}
	if req.SEOKeywords != nil {
		entry.SEOKeywords = req.SEOKeywords
	}
	if req.SortWeight != nil {
		entry.SortWeight = *req.SortWeight
	}
	if req.ScheduledPublishTime != nil {
		entry.ScheduledPublishTime = req.ScheduledPublishTime
	}
	if req.ScheduledUnpublishTime != nil {
		entry.ScheduledUnpublishTime = req.ScheduledUnpublishTime
	}

	// 事务: 更新条目 + 字段值 + 重新签名
	err = s.entryRepo.WithTransaction(func(txRepo *repository.EntryRepository) error {
		// 更新条目
		if err := txRepo.Update(ctx, entry); err != nil {
			return err
		}

		// 更新字段值
		if len(req.Values) > 0 {
			// 删除旧值
			if err := txRepo.DeleteValues(ctx, entry.ID); err != nil {
				return err
			}

			// 解析并验证新值
			values, err := s.parseAndValidateValues(ctx, contentSchema.Fields, entry.ID, req.Values)
			if err != nil {
				return err
			}
			if err := txRepo.CreateValues(ctx, values); err != nil {
				return err
			}
			entry.Values = values
		}

		// 重新签名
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

// checkEntryReferences 检查条目是否被其他条目的 relation 字段引用
func (s *EntryService) checkEntryReferences(ctx context.Context, entryID uuid.UUID) ([]model.ReferencingEntry, error) {
	return s.entryRepo.FindReferencingEntries(ctx, entryID.String())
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
	refs, err := s.checkEntryReferences(ctx, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return &ReferencedError{Refs: refs}
	}

	return s.entryRepo.Delete(ctx, id)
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
		refs, err := s.checkEntryReferences(ctx, id)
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

	count, err := s.entryRepo.BatchDelete(ctx, validIDs)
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

// parseAndValidateValues 解析并验证字段值
func (s *EntryService) parseAndValidateValues(ctx context.Context, fields []model.Field, entryID uuid.UUID, values map[string]interface{}) ([]model.EntryValue, error) {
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

		// 设置 JSONB 值：直接存储原始值，不再包装为 { "value": ... }
		if value == nil {
			entryValue.Value = nil
		} else if str, ok := value.(string); ok {
			// 如果是 JSON 字符串，尝试解析后直接存储
			var jsonValue map[string]interface{}
			if err := json.Unmarshal([]byte(str), &jsonValue); err == nil {
				entryValue.Value = jsonValue
			} else {
				// 无法解析为 JSON，包装为 JSONB
				entryValue.Value = map[string]interface{}{"value": str}
			}
		} else {
			// number/bool/array/object 等非 string 类型，包装为 JSONB
			if v, ok := value.(map[string]interface{}); ok {
				entryValue.Value = v
			} else {
				entryValue.Value = map[string]interface{}{"value": value}
			}
		}

		// 设置辅助列（用于索引和查询）
		s.setAuxiliaryValue(&entryValue, &field, value)

		// relation 类型值校验
		if field.FieldType == "relation" {
			if err := s.validateRelationValue(field, value); err != nil {
				return nil, err
			}
		}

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
	}
}

// ============ Relation 字段方法 ============

// validateRelationValue 校验 relation 字段值
func (s *EntryService) validateRelationValue(field model.Field, rawValue interface{}) error {
	// 从 field.Config 中提取 relation 配置
	cfgMap, ok := field.Config["relation"]
	if !ok {
		return fmt.Errorf("field %s: relation config not found", field.Name)
	}

	cfgJSON, err := json.Marshal(cfgMap)
	if err != nil {
		return fmt.Errorf("field %s: failed to parse relation config", field.Name)
	}

	var cfg RelationConfig
	if err := json.Unmarshal(cfgJSON, &cfg); err != nil {
		return fmt.Errorf("field %s: invalid relation config", field.Name)
	}

	// 空值允许
	if rawValue == nil {
		return nil
	}

	v, ok := rawValue.(map[string]interface{})
	if !ok {
		return fmt.Errorf("field %s: relation value must be an object with refs", field.Name)
	}

	refsRaw, hasRefs := v["refs"]
	if !hasRefs {
		return nil // 无 refs 允许
	}

	refs, ok := refsRaw.([]interface{})
	if !ok {
		return fmt.Errorf("field %s: refs must be an array", field.Name)
	}

	if len(refs) == 0 {
		return nil
	}

	// 校验 multiple 限制
	if !cfg.Multiple && len(refs) > 1 {
		return fmt.Errorf("field %s: single select only accepts 1 ref, got %d", field.Name, len(refs))
	}

	// 构建允许的 schema 集合
	allowedSchemas := make(map[string]bool)
	for _, s := range cfg.TargetSchemas {
		allowedSchemas[s] = true
	}

	for i, ref := range refs {
		r, ok := ref.(map[string]interface{})
		if !ok {
			return fmt.Errorf("field %s: refs[%d] must be an object with schema and id", field.Name, i)
		}

		schema, _ := r["schema"].(string)
		if schema == "" {
			return fmt.Errorf("field %s: refs[%d].schema is required", field.Name, i)
		}

		if !allowedSchemas[schema] {
			return fmt.Errorf("field %s: schema '%s' not allowed in refs[%d], allowed: %v", field.Name, schema, i, cfg.TargetSchemas)
		}

		id, _ := r["id"].(string)
		if id == "" {
			return fmt.Errorf("field %s: refs[%d].id is required", field.Name, i)
		}
	}

	return nil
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

// PopulateRelations 展开 relation 字段引用，获取被引用条目的基本信息
// 返回 map[entryID]map[fieldName]resolvedEntries
func (s *EntryService) PopulateRelations(ctx context.Context, entries []*model.Entry, populateFields []string) (map[string]map[string]interface{}, error) {
	if len(entries) == 0 || len(populateFields) == 0 {
		return nil, nil
	}

	// 构建需要 populate 的字段集合
	populateSet := make(map[string]bool)
	for _, f := range populateFields {
		populateSet[f] = true
	}

	// 收集所有需要查询的 ref: map[entryID]map[refID]bool
	type refKey struct {
		Schema string
		ID     string
	}
	entryRefs := make(map[string][]refKey)       // entryID -> refs for that entry
	fieldRefMap := make(map[string]map[refKey][]string) // entryID -> refKey -> fieldNames
	allRefs := make(map[refKey]bool)

	for _, entry := range entries {
		entryIDStr := entry.ID.String()
		for _, ev := range entry.Values {
			if ev.Field == nil {
				continue
			}
			fieldName := ev.Field.Name
			if !populateSet[fieldName] {
				continue
			}
			if ev.Field.FieldType != "relation" {
				continue
			}

			// 解析 value 中的 refs
			refsRaw, ok := ev.Value["refs"]
			if !ok {
				continue
			}
			refs, ok := refsRaw.([]interface{})
			if !ok {
				continue
			}

			for _, r := range refs {
				ref, ok := r.(map[string]interface{})
				if !ok {
					continue
				}
				schema, _ := ref["schema"].(string)
				id, _ := ref["id"].(string)
				if schema == "" || id == "" {
					continue
				}

				rk := refKey{Schema: schema, ID: id}
				allRefs[rk] = true
				entryRefs[entryIDStr] = append(entryRefs[entryIDStr], rk)

				if fieldRefMap[entryIDStr] == nil {
					fieldRefMap[entryIDStr] = make(map[refKey][]string)
				}
				fieldRefMap[entryIDStr][rk] = append(fieldRefMap[entryIDStr][rk], fieldName)
			}
		}
	}

	if len(allRefs) == 0 {
		return nil, nil
	}

	// 批量查询被引用的条目
	refIDs := make([]string, 0, len(allRefs))
	for rk := range allRefs {
		refIDs = append(refIDs, rk.ID)
	}

	refEntries, err := s.entryRepo.GetByIDsWithValues(ctx, refIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch referenced entries: %w", err)
	}

	// 构建 refID -> entry 的映射
	refEntryMap := make(map[string]*model.Entry)
	for i := range refEntries {
		refEntryMap[refEntries[i].ID.String()] = &refEntries[i]
	}

	// 构建返回结果: map[entryID]map[fieldName][]resolvedEntry
	result := make(map[string]map[string]interface{})
	for entryIDStr, refs := range entryRefs {
		fieldResolved := make(map[string]interface{})
		seen := make(map[string]map[string]bool) // fieldName -> entryID -> seen

		for _, rk := range refs {
			refEntry, ok := refEntryMap[rk.ID]
			if !ok {
				continue
			}

			fieldNames := fieldRefMap[entryIDStr][rk]
			for _, fn := range fieldNames {
				if seen[fn] == nil {
					seen[fn] = make(map[string]bool)
				}
				if seen[fn][rk.ID] {
					continue
				}
				seen[fn][rk.ID] = true

				existing, _ := fieldResolved[fn].([]interface{})
				fieldResolved[fn] = append(existing, refEntry.ToResponse())
			}
		}

		if len(fieldResolved) > 0 {
			result[entryIDStr] = fieldResolved
		}
	}

	return result, nil
}

// applyRelationFilter 为查询添加 relation 反向过滤条件
// 使用 PostgreSQL JSONB @> 操作符进行包含查询
func applyRelationFilter(query *gorm.DB, fieldName string, refID string) *gorm.DB {
	jsonbValue := fmt.Sprintf(`{"refs":[{"id":"%s"}]}`, refID)
	return query.Where(`EXISTS (
		SELECT 1 FROM contful_entry_values ev
		JOIN contful_fields f ON f.id = ev.field_id
		WHERE ev.entry_id = contful_entries.id
		AND f.name = ? AND f.field_type = ?
		AND ev.value @> ?::jsonb
	)`, fieldName, "relation", jsonbValue)
}

// 错误定义
var (
	ErrEntryNotFound  = errors.New("entry not found")
	ErrEntryReferenced = errors.New("entry is referenced by other entries")
	// ErrContentSchemaNotFound 定义在 content_type.go 中
)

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
