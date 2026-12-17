// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/contful/contful/admin/internal/audit"
	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"gorm.io/gorm"
)

// SchemaService 内容模型服务
type SchemaService struct {
	csRepo    *repository.SchemaRepository
	fieldRepo *repository.FieldRepository
	logger    zerolog.Logger
}

// NewSchemaService 新建服务
func NewSchemaService(
	csRepo *repository.SchemaRepository,
	fieldRepo *repository.FieldRepository,
	logger zerolog.Logger,
) *SchemaService {
	return &SchemaService{
		csRepo:    csRepo,
		fieldRepo: fieldRepo,
		logger:    logger,
	}
}

// 创建内容模型错误
var (
	ErrContentSchemaNotFound = errors.New("content type not found")
	ErrSlugAlreadyExists   = errors.New("slug already exists")
	ErrInvalidSlug         = errors.New("invalid slug format")
	ErrCannotChangeKind    = errors.New("cannot change content type kind after creation")

	// ErrInvalidFieldType 字段类型不在白名单内（v1.8.0：password 已从白名单移除）。
	// handler 映射为 400。DTO 的 `binding:"oneof=…"` 是主闸门，这里是纵深防线
	// （种子数据 / 企业版 / 直调服务层可绕过 DTO —— F19）。
	ErrInvalidFieldType = errors.New("invalid field type")
)

// slug 正则：只允许字母、数字、连字符
var slugRegex = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Create 创建内容模型
func (s *SchemaService) Create(ctx context.Context, siteID uuid.UUID, userID *uuid.UUID, req *model.ContentSchemaCreate) (*model.ContentSchemaResponse, error) {
	// 验证 slug 格式
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if !slugRegex.MatchString(slug) {
		return nil, ErrInvalidSlug
	}

	// 检查 slug 是否已存在
	exists, err := s.csRepo.ExistsSlug(ctx, siteID, slug, nil)
	if err != nil {
		s.logger.Error().Err(err).Msg("check slug exists failed")
		return nil, err
	}
	if exists {
		return nil, ErrSlugAlreadyExists
	}

	// 创建内容模型
	ct := &model.ContentSchema{
		ID:                   uuid.New(),
		SiteID:               siteID,
		Name:                 strings.TrimSpace(req.Name),
		Slug:                 slug,
		Description:          req.Description,
		Kind:                 req.Kind,
		VersioningEnabled:    req.VersioningEnabled,
		DraftAutosaveInterval: req.DraftAutosaveInterval,
		IsActive:             true,
		SortOrder:            req.SortOrder,
		CreatedBy:            userID,
	}

	if err := s.csRepo.Create(ctx, ct); err != nil {
		s.logger.Error().Err(err).Msg("create content schema failed")
		return nil, err
	}

	s.logger.Info().
		Str("content_schema", ct.Name).
		Str("slug", ct.Slug).
		Str("kind", string(ct.Kind)).
		Msg("content schema created")

	result, err := s.csRepo.GetByIDWithFields(ctx, ct.ID)
	if err != nil {
		return nil, err
	}
	resp := result.ToResponse()
	return &resp, nil
}

// Get 获取内容模型
func (s *SchemaService) Get(ctx context.Context, siteID uuid.UUID, id uuid.UUID) (*model.ContentSchemaResponse, error) {
	ct, err := s.csRepo.GetByIDWithFields(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentSchemaNotFound
		}
		return nil, err
	}

	// 验证站点 ID
	if ct.SiteID != siteID {
		return nil, ErrContentSchemaNotFound
	}

	resp := ct.ToResponse()
	return &resp, nil
}

// List 列出内容模型
func (s *SchemaService) List(ctx context.Context, siteID uuid.UUID, page, pageSize int) (*model.ContentSchemaListResponse, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	cts, total, err := s.csRepo.ListBySite(ctx, siteID, page, pageSize)
	if err != nil {
		return nil, err
	}

	items := make([]model.ContentSchemaResponse, len(cts))
	for i, ct := range cts {
		items[i] = ct.ToResponse()
	}

	return &model.ContentSchemaListResponse{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

// Update 更新内容模型
func (s *SchemaService) Update(ctx context.Context, siteID uuid.UUID, id uuid.UUID, req *model.ContentSchemaUpdate) (*model.ContentSchemaResponse, error) {
	ct, err := s.csRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentSchemaNotFound
		}
		return nil, err
	}

	// 验证站点 ID
	if ct.SiteID != siteID {
		return nil, ErrContentSchemaNotFound
	}

	// 不能修改 kind
	if req.Kind != nil && *req.Kind != ct.Kind {
		return nil, ErrCannotChangeKind
	}
	req.Kind = nil

	// 检查 slug 冲突
	if req.Slug != nil {
		slug := strings.ToLower(strings.TrimSpace(*req.Slug))
		if !slugRegex.MatchString(slug) {
			return nil, ErrInvalidSlug
		}
		exists, err := s.csRepo.ExistsSlug(ctx, siteID, slug, &id)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, ErrSlugAlreadyExists
		}
		ct.Slug = slug
	}

	// 更新字段
	if req.Name != nil {
		ct.Name = strings.TrimSpace(*req.Name)
	}
	if req.Description != nil {
		ct.Description = *req.Description
	}
	if req.VersioningEnabled != nil {
		ct.VersioningEnabled = *req.VersioningEnabled
	}
	// Optional[int] 三态（v1.9.3）：
	//   IsSet()==false         → 不改
	//   IsSet() && IsNull()    → Ptr()==nil → 落 NULL（列 `draft_autosave_interval INT` 可空）
	//   IsSet() && 有值        → 落该值（**0 是合法值**，不代表清空）
	if req.DraftAutosaveInterval.IsSet() {
		ct.DraftAutosaveInterval = req.DraftAutosaveInterval.Ptr()
	}
	if req.IsActive != nil {
		ct.IsActive = *req.IsActive
	}
	if req.SortOrder != nil {
		ct.SortOrder = *req.SortOrder
	}

	if err := s.csRepo.Update(ctx, ct); err != nil {
		return nil, err
	}

	// 获取完整信息
	result, err := s.csRepo.GetByIDWithFields(ctx, id)
	if err != nil {
		return nil, err
	}

	resp := result.ToResponse()
	return &resp, nil
}

// Delete 删除内容模型
func (s *SchemaService) Delete(ctx context.Context, siteID uuid.UUID, id uuid.UUID) error {
	ct, err := s.csRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrContentSchemaNotFound
		}
		return err
	}

	// 验证站点 ID
	if ct.SiteID != siteID {
		return ErrContentSchemaNotFound
	}

	// 删除内容模型（字段会自动级联删除）
	if err := s.csRepo.Delete(ctx, id); err != nil {
		return err
	}

	s.logger.Info().
		Str("content_schema", ct.Name).
		Str("id", id.String()).
		Msg("content schema deleted")

	return nil
}

// ============ Field 操作 ============

// CreateField 创建字段
func (s *SchemaService) CreateField(ctx context.Context, siteID uuid.UUID, contentTypeID uuid.UUID, req *model.FieldCreate) (*model.FieldResponse, error) {
	// 验证内容模型存在且属于该站点
	ct, err := s.csRepo.GetByID(ctx, contentTypeID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentSchemaNotFound
		}
		return nil, err
	}
	if ct.SiteID != siteID {
		return nil, ErrContentSchemaNotFound
	}

	// 字段类型白名单（纵深防线：DTO 的 oneof 之外的第二道闸门，F19）
	if !model.IsAllowedFieldType(req.FieldType) {
		return nil, ErrInvalidFieldType
	}

	// 验证字段名格式（只能字母、数字、下划线）
	name := strings.TrimSpace(req.Name)
	if !isValidFieldName(name) {
		return nil, errors.New("invalid field name format")
	}

	// 检查字段名是否已存在
	exists, err := s.fieldRepo.ExistsName(ctx, contentTypeID, name, nil)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, errors.New("field name already exists")
	}

	// 获取最大排序号
	maxOrder, _ := s.fieldRepo.GetMaxSortOrder(ctx, contentTypeID)
	sortOrder := req.SortOrder
	if sortOrder == 0 {
		sortOrder = maxOrder + 1
	}

	field := &model.Field{
		ID:                 uuid.New(),
		ContentSchemaID:    contentTypeID,
		Name:               name,
		Label:              strings.TrimSpace(req.Label),
		Description:        req.Description,
		FieldType:          req.FieldType,
		Config:             req.Config,
		Validation:         req.Validation,
		Display:            req.Display,
		DefaultValue:       req.DefaultValue,
		SortOrder:          sortOrder,
		ConditionalDisplay: req.ConditionalDisplay,
	}

	if err := s.fieldRepo.Create(ctx, field); err != nil {
		return nil, err
	}

	s.logger.Info().
		Str("field", field.Name).
		Str("type", field.FieldType).
		Str("content_schema", ct.Name).
		Msg("field created")

	resp := field.ToResponse()
	return &resp, nil
}

// ListFields 列出字段
func (s *SchemaService) ListFields(ctx context.Context, siteID uuid.UUID, contentTypeID uuid.UUID) ([]model.FieldResponse, error) {
	// 验证内容模型
	ct, err := s.csRepo.GetByID(ctx, contentTypeID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContentSchemaNotFound
		}
		return nil, err
	}
	if ct.SiteID != siteID {
		return nil, ErrContentSchemaNotFound
	}

	fields, err := s.fieldRepo.ListByContentSchema(ctx, contentTypeID)
	if err != nil {
		return nil, err
	}

	responses := make([]model.FieldResponse, len(fields))
	for i, f := range fields {
		responses[i] = f.ToResponse()
	}
	return responses, nil
}

// UpdateField 更新字段
func (s *SchemaService) UpdateField(ctx context.Context, siteID uuid.UUID, fieldID uuid.UUID, req *model.FieldUpdate) (*model.FieldResponse, error) {
	field, err := s.fieldRepo.GetByID(ctx, fieldID)
	if err != nil {
		return nil, err
	}

	// 验证内容模型
	ct, err := s.csRepo.GetByID(ctx, field.ContentSchemaID)
	if err != nil {
		return nil, ErrContentSchemaNotFound
	}
	if ct.SiteID != siteID {
		return nil, ErrContentSchemaNotFound
	}

	// 检查字段名冲突
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if !isValidFieldName(name) {
			return nil, errors.New("invalid field name format")
		}
		exists, err := s.fieldRepo.ExistsName(ctx, field.ContentSchemaID, name, &fieldID)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, errors.New("field name already exists")
		}
		field.Name = name
	}

	// 更新字段
	if req.Label != nil {
		field.Label = strings.TrimSpace(*req.Label)
	}
	if req.Description != nil {
		field.Description = *req.Description
	}
	if req.FieldType != nil {
		// 字段类型白名单（纵深防线，与 CreateField 同一判定 —— F19）
		if !model.IsAllowedFieldType(*req.FieldType) {
			return nil, ErrInvalidFieldType
		}
		field.FieldType = *req.FieldType
	}
	// 以下 5 个是 Optional[JSONB]（v1.9.3 / 方案 B），三态语义见 clearableJSONB / nullableJSONB：
	//   IsSet()==false → 不改；IsSet() && IsNull() → 清空；有值 → 覆盖
	if req.Config.IsSet() {
		field.Config = clearableJSONB(req.Config)
	}
	if req.Validation.IsSet() {
		field.Validation = clearableJSONB(req.Validation)
	}
	if req.Display.IsSet() {
		field.Display = clearableJSONB(req.Display)
	}
	if req.DefaultValue.IsSet() {
		field.DefaultValue = nullableJSONB(req.DefaultValue)
	}
	if req.SortOrder != nil {
		field.SortOrder = *req.SortOrder
	}
	if req.ConditionalDisplay.IsSet() {
		field.ConditionalDisplay = nullableJSONB(req.ConditionalDisplay)
	}

	if err := s.fieldRepo.Update(ctx, field); err != nil {
		return nil, err
	}

	resp := field.ToResponse()
	return &resp, nil
}

// DeleteField 删除字段
func (s *SchemaService) DeleteField(ctx context.Context, siteID uuid.UUID, fieldID uuid.UUID) error {
	field, err := s.fieldRepo.GetByID(ctx, fieldID)
	if err != nil {
		return err
	}

	// 验证内容模型
	ct, err := s.csRepo.GetByID(ctx, field.ContentSchemaID)
	if err != nil {
		return ErrContentSchemaNotFound
	}
	if ct.SiteID != siteID {
		return ErrContentSchemaNotFound
	}

	return s.fieldRepo.Delete(ctx, fieldID)
}

// ReorderFields 重新排序字段
func (s *SchemaService) ReorderFields(ctx context.Context, siteID uuid.UUID, contentTypeID uuid.UUID, orders map[uuid.UUID]int) error {
	// 验证内容模型
	ct, err := s.csRepo.GetByID(ctx, contentTypeID)
	if err != nil {
		return ErrContentSchemaNotFound
	}
	if ct.SiteID != siteID {
		return ErrContentSchemaNotFound
	}

	return s.fieldRepo.ReorderFields(ctx, orders)
}

// clearableJSONB 把 `Optional[JSONB]` 的「清空」翻译成 config / validation / display
// 三列可接受的落库形态。
//
// 这三列是 `JSONB NOT NULL DEFAULT '{}'`（db/init_pg.sql:475-477）—— 落 NULL 会撞
// NOT NULL 约束直接 500。所以「清空」= 落**空对象 `{}`**；显式传 `{}` 得到同一个结果。
//
// 只有 `IsSet()` 成立（即调用方真的给了值或 `null`）时才该调用本函数。
func clearableJSONB(o model.Optional[model.JSONB]) model.JSONB {
	if v, ok := o.Get(); ok {
		return v
	}
	// 显式 null（清空）→ 空对象
	return model.JSONB{}
}

// nullableJSONB 把 `Optional[JSONB]` 的「清空」翻译成可空列的落库形态。
//
// `default_value` / `conditional_display` 两列可空（db/init_pg.sql:478、481）——
// 「清空」= 落 **NULL**（`nil`）。
func nullableJSONB(o model.Optional[model.JSONB]) *model.JSONB {
	if v, ok := o.Get(); ok {
		return &v
	}
	return nil
}

// isValidFieldName 验证字段名格式
func isValidFieldName(name string) bool {
	if len(name) == 0 || len(name) > 100 {
		return false
	}
	// 必须是字母开头，只能包含字母、数字、下划线
	validName := regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)
	return validName.MatchString(name)
}

// VerifySchemaResult 内容模型验签结果
type VerifySchemaResult struct {
	Valid     bool   `json:"valid"`
	Algorithm string `json:"algorithm"`
	Signature string `json:"signature"`
	Payload   string `json:"payload"`
	Reason    string `json:"reason,omitempty"`
}

// SignSchema 对内容模型数据重新签名
func (s *SchemaService) SignSchema(ctx context.Context, id uuid.UUID) error {
	ct, err := s.csRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}

	signer := audit.GetSigner(ctx)
	if signer == nil {
		return errors.New("数据签名器未启用")
	}

	payload := CanonicalSchemaPayload(ct.Name, ct.Slug, ct.Description, string(ct.Kind), ct.VersioningEnabled)
	sig, err := signer.Sign("schemas", ct.ID, payload)
	if err != nil {
		return fmt.Errorf("签名失败: %w", err)
	}

	ct.DataSignature = sig
	return s.csRepo.Update(ctx, ct)
}

// VerifySchema 验签内容模型数据
func (s *SchemaService) VerifySchema(ctx context.Context, id uuid.UUID) (*VerifySchemaResult, error) {
	ct, err := s.csRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	signer := audit.GetSigner(ctx)
	if signer == nil {
		return &VerifySchemaResult{Valid: false, Reason: "数据签名器未启用"}, nil
	}

	payload := CanonicalSchemaPayload(ct.Name, ct.Slug, ct.Description, string(ct.Kind), ct.VersioningEnabled)

	valid, err := signer.Verify("schemas", ct.ID, payload, ct.DataSignature)
	if err != nil {
		return nil, fmt.Errorf("验签失败: %w", err)
	}

	result := &VerifySchemaResult{
		Valid:     valid,
		Algorithm: signer.Algorithm(),
		Signature: ct.DataSignature,
		Payload:   payload,
	}
	if !valid {
		result.Reason = "数据签名不匹配，数据可能已被篡改"
	}
	return result, nil
}

