// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/repository"
)

// AuditService 审计日志服务
type AuditService struct {
	auditRepo *repository.AuditRepository
	configSvc *ConfigService
}

func NewAuditService(auditRepo *repository.AuditRepository, configSvc *ConfigService) *AuditService {
	return &AuditService{
		auditRepo: auditRepo,
		configSvc: configSvc,
	}
}

// LogOption 审计日志记录选项
type LogOption func(*model.AuditLog)

// WithAuditSiteID 设置站点 ID
func WithAuditSiteID(siteID uuid.UUID) LogOption {
	return func(a *model.AuditLog) {
		a.SiteID = &siteID
	}
}

// WithResource 设置资源类型和资源 ID
func WithResource(resourceType string, resourceID uuid.UUID) LogOption {
	return func(a *model.AuditLog) {
		a.ResourceType = resourceType
		a.ResourceID = &resourceID
	}
}

// WithResourceType 仅设置资源类型，不设置资源 ID。
//
// 用于批量操作等「一次请求对应多个资源」的场景：没有单一 resource_id，
// 但仍希望审计记录能标明资源类型（如 entry）。
func WithResourceType(resourceType string) LogOption {
	return func(a *model.AuditLog) {
		a.ResourceType = resourceType
	}
}

// WithDetails 设置详细信息
func WithDetails(details string) LogOption {
	return func(a *model.AuditLog) {
		a.Details = details
	}
}

// WithIPAddress 设置 IP 地址
func WithIPAddress(ip string) LogOption {
	return func(a *model.AuditLog) {
		a.IPAddress = ip
	}
}

// WithUserAgent 设置 User-Agent
func WithUserAgent(ua string) LogOption {
	return func(a *model.AuditLog) {
		a.UserAgent = ua
	}
}

// WithActor 显式指定操作主体（v1.9 / arch §7）。
//
// 不传时由 WithActorFromGin 语义（LogFromGin / LogContentFromGin 内部的 actorFromGin）决定。
// t 为空串时按 "user" 处理（与 DB 列默认值一致）。
func WithActor(t model.ActorType, id uuid.UUID) LogOption {
	actorType := t
	if actorType == "" {
		actorType = model.ActorUser
	}
	actorID := id
	return func(a *model.AuditLog) {
		a.ActorType = actorType
		a.ActorID = &actorID
	}
}

// applyLogOptions 按传入顺序应用审计选项。
//
// 顺序即优先级：后应用的选项会覆盖先应用的选项（例如两个 WithDetails 只有后者生效）。
func applyLogOptions(auditLog *model.AuditLog, opts []LogOption) {
	for _, opt := range opts {
		opt(auditLog)
	}
}

// signAndCreate 落库一条审计行（含签名密钥获取）。
// 是 Log / logAsActor 的共同尾部，保证「加签 + 降级」两处行为一致。
func (s *AuditService) signAndCreate(ctx context.Context, auditLog *model.AuditLog) error {
	signingKey, err := s.configSvc.GetAuditSigningKey()
	if err != nil {
		log.Warn().Err(err).Msg("Failed to get audit signing key, logging without signature")
		return s.auditRepo.Create(ctx, auditLog)
	}

	return s.auditRepo.CreateWithSigningKey(ctx, auditLog, signingKey)
}

// Log 记录审计日志（高层接口）
func (s *AuditService) Log(ctx context.Context, userID uuid.UUID, level model.AuditLevel, category model.AuditType, action string, opts ...LogOption) error {
	auditLog := &model.AuditLog{
		UserID:    &userID,
		ActorType: model.ActorUser, // v1.9：人操作 → actor_type=user / actor_id=user_id（与历史行读取语义一致）
		ActorID:   &userID,
		Action:    action,
		Level:     level,
		Category:  category,
	}

	// 应用选项（WithActor 可覆盖上面推定的主体）
	applyLogOptions(auditLog, opts)

	return s.signAndCreate(ctx, auditLog)
}

// appendActorSuffix 在 details **末尾**追加 Token 主体标识（arch §7：`;actor=token:<name>`）。
//
// 必须在 applyLogOptions 之后调用：applyLogOptions 是"后者覆盖前者"，
// 若提前追加，调用方的 WithDetails(...) / contentLogOptions 的默认 details 会把它整段覆盖掉。
func appendActorSuffix(details, tokenName string) string {
	suffix := ";actor=token:" + tokenName
	if details == "" {
		return strings.TrimPrefix(suffix, ";")
	}
	return details + suffix
}

// buildAuditLog 按操作主体装配一条待落库的审计行（不含 DB 依赖 → 可直接单测）。
//
// 主体 → 列的映射（arch §7）：
//
//	JWT 用户            → actor_type=user,  actor_id=claims.UserID,  user_id=claims.UserID（与 v1.8.0 逐字一致）
//	Token（有责任人）    → actor_type=token, actor_id=token.ID,      user_id=token.created_by
//	Token（无责任人）    → actor_type=token, actor_id=token.ID,      user_id=NULL   ← 仍然写行（§5.7 不变量 4）
func buildAuditLog(actor model.Actor, level model.AuditLevel, category model.AuditType, action string, opts ...LogOption) *model.AuditLog {
	actorType := actor.Type
	if actorType == "" {
		actorType = model.ActorUser
	}
	actorID := actor.ID

	auditLog := &model.AuditLog{
		UserID:    actor.EffectiveUserID(), // 责任人；Token 无责任人时为 nil → 落库 NULL
		ActorType: actorType,
		ActorID:   &actorID,
		Action:    action,
		Level:     level,
		Category:  category,
	}

	applyLogOptions(auditLog, opts)

	// Token 主体：在最终 details 之后补主体标识（人操作不追加，保持 v1.8.0 逐字一致）
	if actorType == model.ActorToken {
		auditLog.Details = appendActorSuffix(auditLog.Details, actor.Name)
	}

	return auditLog
}

// logAsActor 以给定操作主体写一条审计行（v1.9：JWT / Token 两条通道共用）。
func (s *AuditService) logAsActor(ctx context.Context, actor model.Actor, level model.AuditLevel,
	category model.AuditType, action string, opts ...LogOption) error {
	return s.signAndCreate(ctx, buildAuditLog(actor, level, category, action, opts...))
}

// LogFromGin 从 Gin 上下文记录审计日志（自动提取操作主体 / IP / UA）。
//
// v1.9 起取主体改走 actorFromGin：Token 通道也能写审计行
// （"执行成功但无审计"是明确禁止的 —— arch §17.1 R5）。
func (s *AuditService) LogFromGin(c *gin.Context, level model.AuditLevel, category model.AuditType, action string, opts ...LogOption) error {
	actor, ok := actorFromGin(c)
	if !ok {
		// 中间件没跑 = 编程错误，不该发生；打 Error 便于定位，但不阻断业务
		log.Error().Str("action", action).Msg("actor not found in gin context, skipping audit log")
		return nil
	}

	// 自动提取 IP 和 User-Agent
	opts = append(opts, WithIPAddress(c.ClientIP()), WithUserAgent(c.GetHeader("User-Agent")))

	return s.logAsActor(c.Request.Context(), actor, level, category, action, opts...)
}

// actorFromGin 从 Gin 上下文取操作主体 —— 审计写入**唯一**的 actor 来源（v1.9 / arch §7）。
//
//	Token 通道 → Actor{token, token.ID, created_by(可 nil), token.name}
//	JWT 通道   → Actor{user, userID, &userID}（与 v1.8.0 的 c.Get("user") 同源同值）
func actorFromGin(c *gin.Context) (model.Actor, bool) {
	return middleware.GetActor(c)
}

// LogAuth 记录认证相关审计日志
func (s *AuditService) LogAuth(ctx context.Context, userID uuid.UUID, action string, ipAddress string, userAgent string, success bool) error {
	level := model.AuditLevelInfo
	details := "success"
	if !success {
		level = model.AuditLevelWarn
		details = "failed"
	}

	return s.Log(ctx, userID, level, model.AuditTypeAuth, action,
		WithIPAddress(ipAddress),
		WithUserAgent(userAgent),
		WithDetails(details),
	)
}

// LogUser 记录用户管理相关审计日志
func (s *AuditService) LogUser(ctx context.Context, operatorID uuid.UUID, action string, targetUserID uuid.UUID, opts ...LogOption) error {
	opts = append(opts, WithResource("user", targetUserID))
	return s.Log(ctx, operatorID, model.AuditLevelInfo, model.AuditTypeUser, action, opts...)
}

// LogRole 记录角色管理相关审计日志
func (s *AuditService) LogRole(ctx context.Context, operatorID uuid.UUID, action string, targetRoleID uuid.UUID, opts ...LogOption) error {
	opts = append(opts, WithResource("role", targetRoleID))
	return s.Log(ctx, operatorID, model.AuditLevelInfo, model.AuditTypeUser, action, opts...)
}

// LogSite 记录站点管理相关审计日志
func (s *AuditService) LogSite(ctx context.Context, operatorID uuid.UUID, action string, targetSiteID uuid.UUID, opts ...LogOption) error {
	opts = append(opts, WithResource("site", targetSiteID))
	return s.Log(ctx, operatorID, model.AuditLevelInfo, model.AuditTypeSetting, action, opts...)
}

// LogToken 记录 Token 管理相关审计日志
func (s *AuditService) LogToken(ctx context.Context, operatorID uuid.UUID, action string, targetTokenID uuid.UUID, opts ...LogOption) error {
	opts = append(opts, WithResource("token", targetTokenID))
	return s.Log(ctx, operatorID, model.AuditLevelInfo, model.AuditTypeSystem, action, opts...)
}

// contentLogOptions 组装内容域审计的完整选项序列。
//
// **顺序约定：基础选项在前、调用方选项在后。** applyLogOptions 是按顺序应用、
// 后应用的覆盖先应用的，所以调用方传入的 WithDetails(...) 会完整替换默认的
// "schema_id=<uuid>"。调用方若自定义 details，需要自己带上 schema_id=...。
func contentLogOptions(siteID, schemaID, entryID uuid.UUID, opts ...LogOption) []LogOption {
	all := make([]LogOption, 0, 3+len(opts))
	all = append(all, WithAuditSiteID(siteID))
	all = append(all, WithResource("entry", entryID))
	all = append(all, WithDetails("schema_id="+schemaID.String()))
	all = append(all, opts...)
	return all
}

// LogContent 记录内容管理相关审计日志
func (s *AuditService) LogContent(ctx context.Context, operatorID uuid.UUID, action string, siteID uuid.UUID, schemaID uuid.UUID, entryID uuid.UUID, opts ...LogOption) error {
	return s.Log(ctx, operatorID, model.AuditLevelInfo, model.AuditTypeContent, action,
		contentLogOptions(siteID, schemaID, entryID, opts...)...)
}

// LogContentFromGin 从 Gin 上下文记录内容域审计日志（自动带操作主体 / IP / UA）。
//
// 与 LogFromGin 对称：v1.9 起取主体走 actorFromGin，因此
//   - JWT 通道：与 v1.8.0 行为逐字一致；
//   - Token 通道：**必写**审计行（`created_by IS NULL` 的 Token 也写，user_id=NULL，
//     actor_type='token' / actor_id=token.id）—— 不允许「执行成功但无审计」（R5）。
func (s *AuditService) LogContentFromGin(c *gin.Context, action string, siteID, schemaID, entryID uuid.UUID, opts ...LogOption) error {
	actor, ok := actorFromGin(c)
	if !ok {
		log.Error().Str("action", action).Msg("actor not found in gin context, skipping content audit log")
		return nil
	}

	// 自动提取 IP 和 User-Agent
	opts = append(opts, WithIPAddress(c.ClientIP()), WithUserAgent(c.GetHeader("User-Agent")))

	return s.logAsActor(c.Request.Context(), actor, model.AuditLevelInfo, model.AuditTypeContent, action,
		contentLogOptions(siteID, schemaID, entryID, opts...)...)
}

// ginOperatorID 从 Gin 上下文取出操作人 ID（中间件存入 key="user"，类型 uuid.UUID）。
//
// 取不到或类型不符时记录 warn 日志并返回 false。
//
// v1.9 起**写入路径已改走 actorFromGin**（Token 通道的"责任人"可以为 nil，
// 用 (uuid.UUID, bool) 表达不了 NULL）。本函数保留原语义不变，供既有单测与
// 需要「必须有一个人操作」的调用方使用。
func ginOperatorID(c *gin.Context) (uuid.UUID, bool) {
	userIDVal, exists := c.Get("user")
	if !exists {
		log.Warn().Msg("user_id not found in gin context, skipping audit log")
		return uuid.Nil, false
	}

	userID, ok := userIDVal.(uuid.UUID)
	if !ok {
		log.Warn().Msg("invalid user_id type in gin context, skipping audit log")
		return uuid.Nil, false
	}

	return userID, true
}

// LogError 记录错误审计日志
func (s *AuditService) LogError(ctx context.Context, userID uuid.UUID, category model.AuditType, action string, err error, opts ...LogOption) error {
	opts = append(opts, WithDetails("error="+err.Error()))
	return s.Log(ctx, userID, model.AuditLevelError, category, action, opts...)
}

// List 查询审计日志列表（支持筛选和分页）
func (s *AuditService) List(ctx context.Context, filter *model.AuditLogFilter, page, pageSize int) ([]model.AuditLog, int64, error) {
	return s.auditRepo.List(ctx, filter, page, pageSize)
}

// GetByID 根据 ID 获取审计日志详情
func (s *AuditService) GetByID(ctx context.Context, id uuid.UUID) (*model.AuditLog, error) {
	return s.auditRepo.GetByID(ctx, id)
}

// GetSigningKey 获取签名密钥（供其他服务使用）
func (s *AuditService) GetSigningKey(ctx context.Context) (string, error) {
	return s.configSvc.GetAuditSigningKey()
}

// Helper: 从 HTTP 请求中提取 IP 和 User-Agent
func getClientInfo(r *http.Request) (string, string) {
	ip := r.Header.Get("X-Forwarded-For")
	if ip == "" {
		ip = r.Header.Get("X-Real-IP")
	}
	if ip == "" {
		ip = r.RemoteAddr
	}

	ua := r.Header.Get("User-Agent")
	return ip, ua
}
