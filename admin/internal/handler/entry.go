// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

// EntryHandler 条目处理器
type EntryHandler struct {
	entryService  *service.EntryService
	configService *service.ConfigService
	rbacService   *service.RBACService  // R4：PUT 时的 entry:publish 判定
	auditService  *service.AuditService // R3：内容域审计
	cacheService  *service.CacheService // R5：内容变更后失效 OpenAPI 内容缓存（允许 nil）
}

// NewEntryHandler 新建处理器
//
// rbacService 用于判断调用方是否具备 entry:publish（决定 PUT 能否跨越 published 边界）；
// auditService 用于写内容域审计日志；cacheService 用于内容变更后失效 OpenAPI 缓存。
// 三者都允许为 nil（未注入时 rbac 走 fail-closed、audit 跳过写入、缓存失效跳过），
// 见 canPublish / invalidateOpenAPICache 与各审计调用点的 nil 判断。
func NewEntryHandler(
	entryService *service.EntryService,
	configService *service.ConfigService,
	rbacService *service.RBACService,
	auditService *service.AuditService,
	cacheService *service.CacheService,
) *EntryHandler {
	return &EntryHandler{
		entryService:  entryService,
		configService: configService,
		rbacService:   rbacService,
		auditService:  auditService,
		cacheService:  cacheService,
	}
}

// invalidateOpenAPICache 内容变更后失效该站点的 OpenAPI 内容缓存（R5）。
//
// 为什么内容写入要清内容缓存：populate 把「被引用条目的 title/slug」嵌进了投递响应并进缓存，
// 改了作者名后文章的列表缓存里仍是旧名字。清的是 contful:content:{site}:*，SCAN 通配天然
// 覆盖 populate 追加的 :p=<hash> 段（段在 key 末尾，失效逻辑零改动）。
//
// 调用约定：
//   - 必须在响应写出**之后**调用（清缓存失败不得改变响应）；
//   - 失败只记日志，不回滚业务（与审计 / webhook 同口径）；
//   - cacheService 未注入（单测 / 未启用 Redis 的部署）时静默跳过。
func (h *EntryHandler) invalidateOpenAPICache(ctx context.Context, siteID uuid.UUID) {
	if h.cacheService == nil {
		return
	}
	if _, err := h.cacheService.InvalidateSite(ctx, siteID.String()); err != nil {
		log.Warn().Err(err).Str("site_id", siteID.String()).Msg("invalidate openapi cache failed")
	}
}

// canPublish 调用方是否具备 entry:publish 权限。
//
// 语义与 middleware.RequirePermission 完全一致（超管直接放行 +
// HasPermission(ctx, userID, isSuperAdmin, perm)），否则超管会被自己的 403 挡住。
// fail-closed：未注入 rbacService、或拿不到 claims 时一律返回 false。
//
// v1.9：Token 通道**直接看 scope，不查 RBAC**（arch §5.6）。
// 为什么必须单独分支：Token 的 userID 是"责任人"不是"调用者"，
// HasPermission(责任人, …) 与"这张 token 被授予了什么"无关，会必然返回 false →
// fail-closed 会把带 publish scope 的 Token 也挡成 403。
func (h *EntryHandler) canPublish(c *gin.Context) bool {
	// ── v1.9：Token 分支（0 SQL，纯内存判定）──
	if tc := middleware.GetTokenContext(c); tc != nil {
		return tc.HasScope(model.ScopePublish)
	}

	// ── 以下 JWT 路径一字未改 ──
	if h.rbacService == nil {
		return false
	}
	claims, ok := middleware.GetClaims(c)
	if !ok || claims == nil {
		return false
	}
	if claims.IsSuperAdmin {
		return true
	}
	allowed, err := h.rbacService.HasPermission(c.Request.Context(), claims.UserID, claims.IsSuperAdmin, "entry:publish")
	return err == nil && allowed
}

// getIntegrityService 获取站点的签名服务
func (h *EntryHandler) getIntegrityService(ctx context.Context, siteID uuid.UUID) *service.IntegrityService {
	if h.configService == nil {
		return nil
	}
	signingKey, _ := h.configService.GetAuditSigningKey()
	alg := "HMAC-SHA256" // 默认算法
	svc, _ := service.NewIntegrityService(siteID, signingKey, alg)
	return svc
}

// RegisterRoutes 注册路由
func (h *EntryHandler) RegisterRoutes(rg *gin.RouterGroup) {
	entries := rg.Group("/content/entries")
	{
		entries.GET("", h.List)
		entries.GET("/options", h.GetOptions)
		entries.POST("", h.Create)
		entries.GET("/:id", h.Get)
		entries.PUT("/:id", h.Update)
		entries.DELETE("/:id", h.Delete)
		entries.POST("/:id/publish", h.Publish)
		entries.POST("/:id/unpublish", h.Unpublish)
		entries.GET("/:id/versions", h.GetVersions)
		// 批量操作
		entries.POST("/batch-delete", h.BatchDelete)
		entries.POST("/batch-publish", h.BatchPublish)
		entries.POST("/batch-unpublish", h.BatchUnpublish)
	}
}

// Create 创建条目
func (h *EntryHandler) Create(c *gin.Context) {
	siteID := middleware.GetSiteID(c)
	if siteID == uuid.Nil {
		middleware.BadRequest(c, "X-Site-ID header is required")
		return
	}
	userID := middleware.GetActorUserID(c)

	var req model.EntryCreate
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}

	entry, err := h.entryService.Create(c.Request.Context(), siteID, userID, &req, h.getIntegrityService(c.Request.Context(), siteID))
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.Created(c, entry.ToResponse())

	if h.auditService != nil {
		_ = h.auditService.LogContentFromGin(c, "entry:create", siteID, entry.ContentSchemaID, entry.ID,
			service.WithDetails(fmt.Sprintf("schema_id=%s;status=%s;version=%d;values=%d",
				entry.ContentSchemaID, entry.Status, entry.Version, len(entry.Values))))
	}

	EmitWebhookEvent(siteID, "content.created", entry.ToResponse(), nil)
}

// Get 获取条目
func (h *EntryHandler) Get(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	entry, err := h.entryService.GetByID(c.Request.Context(), siteID, id)
	if err != nil {
		h.handleError(c, err)
		return
	}

	resp := entry.ToResponse()

	// 支持 ?populate=field1,field2 展开关联（v1.7.0：1 跳上限 / 字段数 ≤5 / 名字白名单，见 populate_param.go）
	populateFields, err := parsePopulate(c.Query("populate"))
	if err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}
	if len(populateFields) > 0 {
		resolved, err := h.entryService.PopulateRelations(c.Request.Context(), siteID, []*model.Entry{entry}, populateFields)
		if err != nil {
			h.handleError(c, err)
			return
		}
		// 解析不到任何引用时 resolved 为 nil / 无该 entry 键 → resp.Resolved 保持 nil，
		// _resolved 键不出现（AC1：不传 populate 与传了但无引用时都不改变响应形状）
		if rd, ok := resolved[entry.ID.String()]; ok {
			resp.Resolved = rd
		}
	}

	middleware.OK(c, resp)
}

// List 列出条目
func (h *EntryHandler) List(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	// 解析分页参数
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))

	// 解析过滤参数
	filter := &model.EntryListFilter{}
	if ctID := c.Query("schema_id"); ctID != "" {
		if id, err := uuid.Parse(ctID); err == nil {
			filter.ContentSchemaID = &id
		}
	}
	if status := c.Query("status"); status != "" {
		s := model.EntryStatus(status)
		filter.Status = &s
	}
	if locale := c.Query("locale"); locale != "" {
		filter.Locale = &locale
	}
	if keyword := c.Query("keyword"); keyword != "" {
		filter.Keyword = &keyword
	}
	// 解析 filter[field_name.id]=xxx 格式的 relation 反向过滤
	relationFilters := make(map[string]string)
	for key, values := range c.Request.URL.Query() {
		// 匹配 filter[*.id] 格式
		if strings.HasPrefix(key, "filter[") && strings.HasSuffix(key, ".id]") {
			fieldName := key[7 : len(key)-4] // 提取 "filter[" 和 ".id]" 之间的字段名
			if fieldName != "" && len(values) > 0 && values[0] != "" {
				relationFilters[fieldName] = values[0]
			}
		}
	}
	if len(relationFilters) > 0 {
		filter.RelationFilters = relationFilters
	}
	// 排序参数
	filter.SortField = c.DefaultQuery("sort_field", "updated_time")
	filter.SortOrder = c.DefaultQuery("sort_order", "desc")

	// populate 参数（v1.7.0 新增）：空 → nil（等价于未请求，响应不得改变）
	populateFields, err := parsePopulate(c.Query("populate"))
	if err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}
	// WithValues 只在带 populate 时置位：不带 schema_id 的 ListBySite 必须先预载
	// Values(+Field) 才能拿到 relation refs；置位会让 SQL 从 3 条变 6 条，
	// 所以不传 populate 时必须保持 false（AC3 的回归基线）。
	filter.WithValues = len(populateFields) > 0

	entries, total, err := h.entryService.List(c.Request.Context(), siteID, filter, page, pageSize)
	if err != nil {
		h.handleError(c, err)
		return
	}

	// 转换为响应（包含 ContentSchema 信息）
	items := make([]model.EntryResponseWithType, len(entries))
	for i, e := range entries {
		items[i] = e.ToResponseWithType()
	}

	// 展开 relation 引用：结果写进 items[i].Resolved（_resolved，omitempty）
	// 整页只解析一次（PopulateRelations 内部把全页 ref 合并成 1 条 IN 查询，与 ref 数无关）
	if len(populateFields) > 0 {
		// service.List 返回 []model.Entry（值切片），PopulateRelations 收 []*model.Entry
		entryPtrs := make([]*model.Entry, len(entries))
		for i := range entries {
			entryPtrs[i] = &entries[i]
		}
		resolved, err := h.entryService.PopulateRelations(c.Request.Context(), siteID, entryPtrs, populateFields)
		if err != nil {
			h.handleError(c, err)
			return
		}
		for i, e := range entries {
			if rd, ok := resolved[e.ID.String()]; ok {
				items[i].Resolved = rd
			}
		}
	}

	middleware.OK(c, model.EntryListResponse{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	})
}

// maxOptionIDs ids 模式单次回查上限（与前端 MAX_IDS_PER_REQUEST 对齐）
const maxOptionIDs = 100

// parseOptionIDs 解析 ids= 参数（逗号分隔的 entry UUID）
// 规则：空段忽略、重复去重、非法 UUID 报错、解析后为空报错、超过 maxOptionIDs 报错（不静默截断）。
// 纯函数，不依赖 DB / gin.Context，便于单测。
func parseOptionIDs(raw string) ([]uuid.UUID, error) {
	parts := strings.Split(raw, ",")
	ids := make([]uuid.UUID, 0, len(parts))
	seen := make(map[uuid.UUID]struct{}, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		id, err := uuid.Parse(p)
		if err != nil {
			return nil, fmt.Errorf("invalid ids: %s", p)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("ids is empty")
	}
	if len(ids) > maxOptionIDs {
		return nil, fmt.Errorf("too many ids (max %d)", maxOptionIDs)
	}
	return ids, nil
}

// GetOptions 获取关联字段可选条目列表
// 两种模式：
//   - ids 模式：ids=<uuid[,uuid]>，按条目 ID 批量回查（relation 标签回填），忽略 search 与分页，schema_id 可省略
//   - 搜索模式：schema_id=<id[,id]>&search=&page=&page_size=（v1.6.9 行为，未改动）
func (h *EntryHandler) GetOptions(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	// ids 模式：出现 ids 参数即进入回查模式（空串同样进入，由 parseOptionIDs 报 "ids is empty"）
	if raw, hasIDs := c.GetQuery("ids"); hasIDs {
		ids, err := parseOptionIDs(raw)
		if err != nil {
			middleware.BadRequest(c, err.Error())
			return
		}
		resp, err := h.entryService.GetOptionsByIDs(c.Request.Context(), siteID, ids)
		if err != nil {
			h.handleError(c, err)
			return
		}
		middleware.OK(c, resp)
		return
	}

	// ---- 以下为搜索模式（v1.6.9 逻辑，保持不变） ----

	// 解析 schema_id（逗号分隔，可多值）
	schemaIDStr := c.Query("schema_id")
	if schemaIDStr == "" {
		middleware.BadRequest(c, "schema_id is required")
		return
	}

	schemaIDParts := strings.Split(schemaIDStr, ",")
	schemaIDs := make([]uuid.UUID, 0, len(schemaIDParts))
	for _, p := range schemaIDParts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		id, err := uuid.Parse(p)
		if err != nil {
			middleware.BadRequest(c, "invalid schema_id: "+p)
			return
		}
		schemaIDs = append(schemaIDs, id)
	}

	if len(schemaIDs) == 0 {
		middleware.BadRequest(c, "schema_id is required")
		return
	}

	search := c.Query("search")
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))

	resp, err := h.entryService.GetOptions(c.Request.Context(), siteID, schemaIDs, search, page, pageSize)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, resp)
}

// Update 更新条目
func (h *EntryHandler) Update(c *gin.Context) {
	siteID := middleware.GetSiteID(c)
	userID := middleware.GetActorUserID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	var req model.EntryUpdate
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}

	// 权限判定在 handler 层完成，service 只接受一个 bool 开关（见 service.UpdateOptions）
	entry, transition, err := h.entryService.Update(c.Request.Context(), siteID, userID, id, &req,
		h.getIntegrityService(c.Request.Context(), siteID),
		service.UpdateOptions{AllowPublish: h.canPublish(c)})
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, entry.ToResponse())

	if h.auditService != nil {
		// action 由状态流转决定：跨 published 边界时记 entry:publish / entry:unpublish，
		// 与专用端点同名（便于按 action 一次性审计出所有发布行为）；一次变更只记 1 条。
		_ = h.auditService.LogContentFromGin(c, entryAuditActionForUpdate(transition), siteID,
			entry.ContentSchemaID, entry.ID,
			service.WithDetails(fmt.Sprintf("schema_id=%s;status=%s->%s;version=%d",
				entry.ContentSchemaID, transition.From, transition.To, entry.Version)))
	}

	EmitWebhookEvent(siteID, "content.updated", entry.ToResponse(), nil)

	// R5：跨 published 边界才影响投递面（只改 draft 不打 SCAN）
	if transition.From == model.EntryStatusPublished || transition.To == model.EntryStatusPublished {
		h.invalidateOpenAPICache(c.Request.Context(), siteID)
	}
}

// Delete 删除条目
func (h *EntryHandler) Delete(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	if err := h.entryService.Delete(c.Request.Context(), siteID, id); err != nil {
		h.handleError(c, err)
		return
	}

	c.Status(http.StatusNoContent)

	if h.auditService != nil {
		// EntryService.Delete 只返回 error，拿不到 schema_id：不伪造，也不为此多查一次库。
		// 删除属破坏性操作 → warn 级别。
		_ = h.auditService.LogFromGin(c, model.AuditLevelWarn, model.AuditTypeContent, "entry:delete",
			service.WithAuditSiteID(siteID), service.WithResource("entry", id))
	}

	EmitWebhookEvent(siteID, "content.deleted", gin.H{"id": id.String()}, nil)

	// R5：拿不到被删条目的原状态（service.Delete 只返回 error），删除本身低频 → 总是清
	h.invalidateOpenAPICache(c.Request.Context(), siteID)
}

// Publish 发布条目
func (h *EntryHandler) Publish(c *gin.Context) {
	siteID := middleware.GetSiteID(c)
	userID := middleware.GetActorUserID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	var req model.EntryPublish
	if err := c.ShouldBindJSON(&req); err != nil {
		// 允许空 body
		req = model.EntryPublish{}
	}

	entry, err := h.entryService.Publish(c.Request.Context(), siteID, userID, id, &req, h.getIntegrityService(c.Request.Context(), siteID))
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, entry.ToResponse())

	if h.auditService != nil {
		_ = h.auditService.LogContentFromGin(c, "entry:publish", siteID, entry.ContentSchemaID, entry.ID,
			service.WithDetails(fmt.Sprintf("schema_id=%s;version=%d;change_summary=%s",
				entry.ContentSchemaID, entry.Version,
				truncateForAudit(req.ChangeSummary, auditChangeSummaryMaxLen))))
	}

	EmitWebhookEvent(siteID, "content.published", entry.ToResponse(), nil)

	// R5：刚发布 → 投递面必然变化
	h.invalidateOpenAPICache(c.Request.Context(), siteID)
}

// Unpublish 取消发布
func (h *EntryHandler) Unpublish(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	entry, err := h.entryService.Unpublish(c.Request.Context(), siteID, id)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, entry.ToResponse())

	if h.auditService != nil {
		_ = h.auditService.LogContentFromGin(c, "entry:unpublish", siteID, entry.ContentSchemaID, entry.ID,
			service.WithDetails(fmt.Sprintf("schema_id=%s;status=published->draft;version=%d",
				entry.ContentSchemaID, entry.Version)))
	}

	EmitWebhookEvent(siteID, "content.unpublished", entry.ToResponse(), nil)

	// R5：刚撤销发布 → 投递面必然变化
	h.invalidateOpenAPICache(c.Request.Context(), siteID)
}

// GetVersions 获取版本历史
func (h *EntryHandler) GetVersions(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	versions, err := h.entryService.GetVersions(c.Request.Context(), siteID, id)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, versions)
}

// GetReferences 查询引用了本条目的条目摘要（反向引用，只读展示）。
//
// 契约：
//   - 空结果返回 `[]`（不是 `null`）—— 控制台据此判定"整块不渲染"；
//   - 条目不存在或不属于本站 → 404（沿用 ErrEntryNotFound，防跨站探测）；
//   - 引用者摘要带 schema_name / title / updated_at（无 title 字段时兜底 "Untitled"）；
//   - 站点隔离与 LIMIT 200 都在 SQL 里（service.GetReferencingEntries → repo.FindReferencingEntries）。
func (h *EntryHandler) GetReferences(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	refs, err := h.entryService.GetReferencingEntries(c.Request.Context(), siteID, id)
	if err != nil {
		h.handleError(c, err)
		return
	}
	if refs == nil {
		// service 已保证返回空切片，这里再兜一层：JSON 里必须是 [] 而不是 null
		refs = []model.ReferencingEntry{}
	}

	middleware.OK(c, refs)
}

// ============ 批量操作 ============

// BatchDelete 批量删除
func (h *EntryHandler) BatchDelete(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	var req model.BatchDeleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}

	result, err := h.entryService.BatchDelete(c.Request.Context(), siteID, req.IDs)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, result)

	if h.auditService != nil {
		// 批量操作：一次请求只记 1 条汇总日志（不记每一条，避免 N 条噪声），
		// 且没有单一 resource_id，因此只设 resource_type。
		_ = h.auditService.LogFromGin(c, model.AuditLevelWarn, model.AuditTypeContent, "entry:batch_delete",
			service.WithAuditSiteID(siteID), service.WithResourceType("entry"),
			service.WithDetails(batchAuditDetails(len(req.IDs), result)))
	}

	// R5：全失败时投递面没变，不必清
	if result != nil && result.SuccessCount > 0 {
		h.invalidateOpenAPICache(c.Request.Context(), siteID)
	}
}

// BatchPublish 批量发布
func (h *EntryHandler) BatchPublish(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	var req model.BatchPublishRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}

	result, err := h.entryService.BatchPublish(c.Request.Context(), siteID, req.IDs)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, result)

	if h.auditService != nil {
		// 批量操作：一次请求只记 1 条汇总日志，只设 resource_type（无单一 resource_id）
		_ = h.auditService.LogFromGin(c, model.AuditLevelInfo, model.AuditTypeContent, "entry:batch_publish",
			service.WithAuditSiteID(siteID), service.WithResourceType("entry"),
			service.WithDetails(batchAuditDetails(len(req.IDs), result)))
	}

	// R5：全失败时投递面没变，不必清
	if result != nil && result.SuccessCount > 0 {
		h.invalidateOpenAPICache(c.Request.Context(), siteID)
	}
}

// BatchUnpublish 批量取消发布
func (h *EntryHandler) BatchUnpublish(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	var req model.BatchPublishRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}

	result, err := h.entryService.BatchUnpublish(c.Request.Context(), siteID, req.IDs)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, result)

	if h.auditService != nil {
		// 批量操作：一次请求只记 1 条汇总日志，只设 resource_type（无单一 resource_id）
		_ = h.auditService.LogFromGin(c, model.AuditLevelInfo, model.AuditTypeContent, "entry:batch_unpublish",
			service.WithAuditSiteID(siteID), service.WithResourceType("entry"),
			service.WithDetails(batchAuditDetails(len(req.IDs), result)))
	}

	// R5：全失败时投递面没变，不必清
	if result != nil && result.SuccessCount > 0 {
		h.invalidateOpenAPICache(c.Request.Context(), siteID)
	}
}

// ============ 审计辅助（R3） ============

// auditChangeSummaryMaxLen 审计 details 中 change_summary 的最大长度（rune 数）。
// 约定：details 控制在 ~200 字符内，避免审计表膨胀。
const auditChangeSummaryMaxLen = 200

// entryAuditActionForUpdate 由更新操作的状态流转结果决定审计 action。
//
// 跨 published 边界时沿用 entry:publish / entry:unpublish（与专用端点同名），
// 否则为 entry:update。这样「通过 PUT 发布」与「通过 POST /publish 发布」在审计
// 日志里是同一个 action，可按 action 一次性审计出所有发布行为。
func entryAuditActionForUpdate(transition service.EntryStatusTransition) string {
	if !transition.RequiresPublishPerm {
		return "entry:update"
	}
	if transition.To == model.EntryStatusPublished {
		return "entry:publish"
	}
	return "entry:unpublish"
}

// batchAuditDetails 组装批量操作的审计 details：只记数量，不记具体 id。
func batchAuditDetails(requested int, result *model.BatchResponse) string {
	success, failed := 0, 0
	if result != nil {
		success = result.SuccessCount
		failed = result.FailedCount
	}
	return fmt.Sprintf("ids=%d;success=%d;failed=%d", requested, success, failed)
}

// truncateForAudit 按 rune 截断字符串，超长时以 "..." 结尾（结果不超过 max 个 rune）。
func truncateForAudit(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

// handleError 处理错误
func (h *EntryHandler) handleError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrEntryNotFound):
		middleware.NotFound(c, "entry not found")
	case errors.Is(err, service.ErrContentSchemaNotFound):
		middleware.BadRequest(c, "content type not found")
	case errors.Is(err, service.ErrInvalidEntryStatus):
		middleware.BadRequest(c, "invalid status: must be one of draft|published|archived")
	case errors.Is(err, service.ErrEntryStatusForbidden):
		middleware.Forbidden(c, "permission denied: entry:publish")
	case errors.Is(err, service.ErrPopulateTooManyRefs):
		// AC9：populate 的 ref 总数超限 → 400，文案自带 "max 200"（不静默截断）
		middleware.BadRequest(c, err.Error())
	case errors.Is(err, service.ErrInvalidFieldValue):
		// F8：字段值非法一律 400（media 的 8 条规则 + relation 的既有校验，文案自带字段名）
		middleware.BadRequest(c, err.Error())
	case errors.Is(err, service.ErrEntryReferenced):
		var refErr *service.ReferencedError
		if errors.As(err, &refErr) {
			c.JSON(http.StatusConflict, model.Response{
				Code: http.StatusConflict,
				Msg:  "条目被引用，无法删除",
				Data: gin.H{
					"referencing_entries": refErr.Refs,
				},
			})
		} else {
			middleware.Conflict(c, "条目被引用，无法删除")
		}
	default:
		middleware.InternalError(c, err.Error())
	}
}

// SetSchedule 设置条目排期
func (h *EntryHandler) SetSchedule(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	var req model.ScheduleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequest(c, err.Error())
		return
	}

	entry, err := h.entryService.SetSchedule(c.Request.Context(), siteID, id, &req)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, entry.ToResponse())
}

// ClearSchedule 清除条目排期
func (h *EntryHandler) ClearSchedule(c *gin.Context) {
	siteID := middleware.GetSiteID(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		middleware.BadRequest(c, "invalid entry id")
		return
	}

	entry, err := h.entryService.ClearSchedule(c.Request.Context(), siteID, id)
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, entry.ToResponse())
}
