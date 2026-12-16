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
)

// EntryHandler 条目处理器
type EntryHandler struct {
	entryService   *service.EntryService
	configService *service.ConfigService
}

// NewEntryHandler 新建处理器
func NewEntryHandler(entryService *service.EntryService, configService *service.ConfigService) *EntryHandler {
	return &EntryHandler{entryService: entryService, configService: configService}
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
	userID, _ := middleware.GetUserID(c)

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

	// 支持 ?populate=field1,field2 展开关联
	populateStr := c.Query("populate")
	if populateStr != "" {
		populateFields := strings.Split(populateStr, ",")
		// trim whitespace
		for i := range populateFields {
			populateFields[i] = strings.TrimSpace(populateFields[i])
		}
		resolved, err := h.entryService.PopulateRelations(c.Request.Context(), []*model.Entry{entry}, populateFields)
		if err != nil {
			h.handleError(c, err)
			return
		}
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
	userID, _ := middleware.GetUserID(c)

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

	entry, err := h.entryService.Update(c.Request.Context(), siteID, userID, id, &req, h.getIntegrityService(c.Request.Context(), siteID))
	if err != nil {
		h.handleError(c, err)
		return
	}

	middleware.OK(c, entry.ToResponse())
	EmitWebhookEvent(siteID, "content.updated", entry.ToResponse(), nil)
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
	EmitWebhookEvent(siteID, "content.deleted", gin.H{"id": id.String()}, nil)
}

// Publish 发布条目
func (h *EntryHandler) Publish(c *gin.Context) {
	siteID := middleware.GetSiteID(c)
	userID, _ := middleware.GetUserID(c)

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
	EmitWebhookEvent(siteID, "content.published", entry.ToResponse(), nil)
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
	EmitWebhookEvent(siteID, "content.unpublished", entry.ToResponse(), nil)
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
}

// handleError 处理错误
func (h *EntryHandler) handleError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrEntryNotFound):
		middleware.NotFound(c, "entry not found")
	case errors.Is(err, service.ErrContentSchemaNotFound):
		middleware.BadRequest(c, "content type not found")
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
