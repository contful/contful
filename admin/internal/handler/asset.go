// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/contful/contful/admin/internal/middleware"
	"github.com/contful/contful/admin/internal/model"
	"github.com/contful/contful/admin/internal/service"
)

// AssetHandler 资源处理器
type AssetHandler struct {
	assetService *service.AssetService
}

// NewAssetHandler 新建处理器
func NewAssetHandler(assetService *service.AssetService) *AssetHandler {
	return &AssetHandler{assetService: assetService}
}

// RegisterRoutes 注册路由
func (h *AssetHandler) RegisterRoutes(rg *gin.RouterGroup) {
	assets := rg.Group("/assets")
	{
		assets.POST("", h.Upload)
		assets.GET("", h.List)
		assets.GET("/:id", h.Get)
		assets.PUT("/:id", h.Update)
		assets.DELETE("/:id", h.Delete)
		assets.DELETE("/batch", h.BatchDelete)

		// 文件夹
		assets.POST("/folders", h.CreateFolder)
		assets.GET("/folders/tree", h.GetFolderTree)
		assets.GET("/folders", h.ListFolders)
		assets.GET("/folders/:id", h.GetFolder)
		assets.PUT("/folders/:id", h.UpdateFolder)
		assets.DELETE("/folders/:id", h.DeleteFolder)
	}
}

// 注（v1.9）：本文件原有一个局部 getUserID(c) (uuid.UUID, error)，取不到就 401。
// 它无法表达「Token 通道没有责任人」这一合法状态（created_by 可为 NULL），
// 已收敛到 middleware.GetActorUserID(c) *uuid.UUID —— 见 arch §5.5 第 5 条。

// getSiteID 从上下文获取站点 ID（通过 middleware.GetSiteID）
func getSiteID(c *gin.Context) (uuid.UUID, error) {
	siteID := middleware.GetSiteID(c)
	if siteID == uuid.Nil {
		return uuid.Nil, errors.New("site_id not found in context, X-Site-ID header required")
	}
	return siteID, nil
}

// maxAssetIDs ids 模式单次回查上限（对称 maxOptionIDs = 100，与前端 MAX_IDS_PER_REQUEST 对齐）
const maxAssetIDs = 100

// parseAssetIDs 解析 GET /assets?ids= 参数（逗号分隔的 asset UUID，v1.8.0 批量回查）。
//
// 规则（对称 options?ids=，唯一差别是**空串忽略**而不是报错 —— 见 §5.6「空 → 忽略」）：
//  1. 空 / 全空白 / 全空段 → (nil, nil)：等价于"未指定 ids"，调用方走常规过滤；
//  2. 逗号分隔、逐项 TrimSpace、空段忽略；
//  3. 非法 UUID → 报错 "invalid ids: <项>"（400，不静默丢弃）；
//  4. 重复去重（重复项不占上限）；
//  5. 去重后 > maxAssetIDs → 报错 "too many ids (max 100, got N)"（不静默截断）。
//
// 纯函数：不依赖 DB / gin.Context，便于表驱动单测（asset_ids_test.go）。
func parseAssetIDs(raw string) ([]uuid.UUID, error) {
	parts := strings.Split(raw, ",")
	ids := make([]uuid.UUID, 0, len(parts))
	seen := make(map[uuid.UUID]struct{}, len(parts))

	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue // 规则 2：空段忽略
		}
		id, err := uuid.Parse(p)
		if err != nil {
			return nil, fmt.Errorf("invalid ids: %s", p) // 规则 3
		}
		if _, ok := seen[id]; ok {
			continue // 规则 4：去重（重复段不占上限）
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}

	if len(ids) == 0 {
		return nil, nil // 规则 1：等同于未指定 ids
	}
	if len(ids) > maxAssetIDs {
		return nil, fmt.Errorf("too many ids (max %d, got %d)", maxAssetIDs, len(ids)) // 规则 5
	}
	return ids, nil
}

// forceRequested 解析删除的 ?force= 逃生阀（true / 1 视为强制删除）。
//
// 语义（共享知识第 21 条）：force 只跳过「被引用」这一道保护，不跳过站点归属校验
// （跨站/不存在一律 404，连 force 也删不掉别人的资源）。
func forceRequested(c *gin.Context) bool {
	v := c.Query("force")
	return v == "true" || v == "1"
}

// handleAssetError 资源相关错误的统一映射（v1.8.0 删除保护）。
//
// 形态与 entry 的 ReferencedError 同源（F32 / 共享知识第 21 条）：
//   - 409 ErrAssetInUse → {code:409, msg:"资源正被 N 处内容引用，无法删除", data:{blocked:[{asset_id,name,used_count}]}}；
//     文件夹删除被拦时 data 给 folder_id + blocked_count（不列 blocked[]）；
//   - 404 ErrAssetNotFound / ErrAssetFolderNotFound → 不存在或跨站，**同一响应**（不泄露存在性）；
//   - 其余 → 500。
func (h *AssetHandler) handleAssetError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrAssetInUse):
		var inUse *service.AssetInUseError
		if errors.As(err, &inUse) {
			data := gin.H{}
			if len(inUse.Blocked) > 0 {
				data["blocked"] = inUse.Blocked
			}
			if inUse.FolderID != nil {
				data["folder_id"] = *inUse.FolderID
				data["blocked_count"] = inUse.FolderBlockedCount
			}
			c.JSON(http.StatusConflict, model.Response{
				Code: http.StatusConflict,
				Msg:  inUse.Error(),
				Data: data,
			})
			return
		}
		middleware.Conflict(c, err.Error())
	case errors.Is(err, service.ErrAssetNotFound), errors.Is(err, service.ErrAssetFolderNotFound):
		middleware.NotFound(c, err.Error())
	default:
		middleware.InternalError(c, err.Error())
	}
}

// Upload 上传资源
func (h *AssetHandler) Upload(c *gin.Context) {
	// v1.9：责任人（JWT→claims.UserID；Token→token.created_by，可 nil → created_by 落库 NULL）
	userID := middleware.GetActorUserID(c)

	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	// 获取上传文件
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "请选择要上传的文件"))
		return
	}

	// 获取其他参数
	folderIDStr := c.PostForm("folder_id")
	var folderID *uuid.UUID
	if folderIDStr != "" {
		id, err := uuid.Parse(folderIDStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "无效的 folder_id"))
			return
		}
		folderID = &id
	}

	alt := c.PostForm("alt")
	title := c.PostForm("title")

	asset, err := h.assetService.Upload(c.Request.Context(), siteID, userID, file, folderID, alt, title)
	if err != nil {
		c.JSON(http.StatusInternalServerError, model.NewErrorResponse(model.CodeInternalError, err.Error()))
		return
	}

	c.JSON(http.StatusCreated, model.NewSuccessResponse(asset.ToResponse()))
}

// List 列出资源
//
// v1.8.0 新增 ids 模式：?ids=<uuid[,uuid]> 按 ID 批量回查（前端 media 摘要的回填路径，
// 对称 relation 的 options?ids=）。空 ids 忽略、非法 UUID / 超 100 报 400（见 parseAssetIDs）。
func (h *AssetHandler) List(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	// 解析查询参数
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	// 记录调用方是否显式给了 page_size：ids 模式下的默认取满整批要用到（见下）
	pageSizeProvided := c.Query("page_size") != ""

	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	// 构建过滤条件
	filter := &model.AssetListFilter{}

	// ids 模式（v1.8.0）：?ids=<uuid[,uuid]> 批量回查 —— 前端 media 摘要的回填路径，
	// 对称 relation 的 options?ids=。出现该参数即优先走 ids（仓库层忽略其它过滤，
	// total = 命中数，排序仍按 created_time DESC，前端按 asset_ids 顺序重排）。
	if raw, hasIDs := c.GetQuery("ids"); hasIDs {
		ids, err := parseAssetIDs(raw)
		if err != nil {
			middleware.BadRequest(c, err.Error())
			return
		}
		if len(ids) > 0 {
			filter.IDs = ids
			// ids 模式默认取满整批（≤ maxAssetIDs = 100）：批量回查不传 page_size 时若沿用
			// 20 的默认分页，31 个 id 只会回来 20 条 —— **静默丢数据**。
			// 调用方显式传了 page_size 则完全按它来（既有分页语义不变）。
			if !pageSizeProvided && pageSize < len(ids) {
				pageSize = len(ids)
			}
		}
	}

	if folderIDStr := c.Query("folder_id"); folderIDStr != "" {
		id, err := uuid.Parse(folderIDStr)
		if err == nil {
			filter.FolderID = &id
		}
	}

	if typeStr := c.Query("type"); typeStr != "" {
		t := model.AssetType(typeStr)
		filter.Type = &t
	}

	if ext := c.Query("extension"); ext != "" {
		filter.Extension = &ext
	}

	if tag := c.Query("tag"); tag != "" {
		filter.Tag = &tag
	}

	if keyword := c.Query("keyword"); keyword != "" {
		filter.Keyword = &keyword
	}

	result, err := h.assetService.List(c.Request.Context(), siteID, filter, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, model.NewErrorResponse(model.CodeInternalError, err.Error()))
		return
	}

	c.JSON(http.StatusOK, model.NewSuccessResponse(result))
}

// Get 获取资源（v1.9.2 A3：站点归属校验 + 统一错误映射）
//
// F9 同源：v1.9.1 之前没有 getSiteID(c)，assetService.Get 也只按 id 查 → 跨站可读。
// 现在跨站 / 不存在 / 已软删一律 404 且**同一响应**（handleAssetError → ErrAssetNotFound）。
func (h *AssetHandler) Get(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "无效的资源 ID"))
		return
	}

	asset, err := h.assetService.Get(c.Request.Context(), siteID, id)
	if err != nil {
		h.handleAssetError(c, err) // 404（不存在 / 跨站 / 软删）/ 500
		return
	}

	c.JSON(http.StatusOK, model.NewSuccessResponse(asset.ToResponse()))
}

// Update 更新资源（v1.9.2 A3：站点归属校验 + 统一错误映射）
//
// v1.9.1 之前：没有 getSiteID(c)、service.Update 只按 id 查（跨站可改），
// 且这里把**所有** error 一律当 500 —— service 现在会返回 ErrAssetNotFound，必须走
// handleAssetError 才能正确映射 404（跨站 / 不存在）/ 409 / 500。
func (h *AssetHandler) Update(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "无效的资源 ID"))
		return
	}

	var req model.AssetUpdate
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "请求参数错误"))
		return
	}

	asset, err := h.assetService.Update(c.Request.Context(), siteID, id, &req)
	if err != nil {
		h.handleAssetError(c, err) // 404（不存在 / 跨站 / 软删）/ 500
		return
	}

	c.JSON(http.StatusOK, model.NewSuccessResponse(asset.ToResponse()))
}

// Delete 删除资源（v1.8.0：站点归属校验 + 引用保护 + ?force= 逃生阀）
//
// F9：v1.7.x 只做 uuid.Parse 后直接删，存在跨站删除面 —— siteID 必须取自上下文并传给 service。
func (h *AssetHandler) Delete(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "无效的资源 ID"))
		return
	}

	if err := h.assetService.Delete(c.Request.Context(), siteID, id, forceRequested(c)); err != nil {
		h.handleAssetError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// ServeFile 提供静态文件服务（支持 /uploads/* 路径访问媒体文件）
// 该路由需要在 router 注册时放在 /assets/* 之前，因为 /uploads 是独立的路径
func (h *AssetHandler) ServeFile(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	// 获取文件路径（从 URL 参数 uploads/* 获取）
	filePath := c.Param("filePath")
	if filePath == "" {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "缺少文件路径"))
		return
	}

	// 防止路径遍历攻击
	filePath = sanitizeFilePath(filePath)

	// 调用服务层获取文件
	reader, mimeType, err := h.assetService.ServeFile(c.Request.Context(), siteID, filePath)
	if err != nil {
		c.JSON(http.StatusNotFound, model.NewErrorResponse(model.CodeNotFound, "文件不存在或无法访问"))
		return
	}
	defer reader.Close()

	// 设置响应头
	c.Header("Content-Type", mimeType)
	c.Header("Cache-Control", "public, max-age=31536000") // 缓存 1 年

	// 流式传输文件
	c.DataFromReader(http.StatusOK, -1, mimeType, reader, nil)
}

// sanitizeFilePath 清理文件路径，防止路径遍历攻击
func sanitizeFilePath(path string) string {
	// 移除开头的 /
	path = strings.TrimPrefix(path, "/")

	// 移除潜在的路径遍历字符
	path = strings.ReplaceAll(path, "..", "")
	path = strings.ReplaceAll(path, "\\", "")

	return path
}

// BatchDelete 批量删除（v1.8.0：站点归属校验 + 整批引用保护 + ?force= 逃生阀）
//
// 整批拒绝而非部分成功：删文件不可回滚（见 service.BatchDelete 注释）。
func (h *AssetHandler) BatchDelete(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	var req struct {
		IDs []uuid.UUID `json:"ids" binding:"required,min=1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "请提供要删除的资源 ID 列表"))
		return
	}

	if err := h.assetService.BatchDelete(c.Request.Context(), siteID, req.IDs, forceRequested(c)); err != nil {
		h.handleAssetError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// ============ Folder Handlers ============

// CreateFolder 创建文件夹
func (h *AssetHandler) CreateFolder(c *gin.Context) {
	// v1.9：责任人（同上，Token 通道可 nil）
	userID := middleware.GetActorUserID(c)

	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	var req model.FolderCreate
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "请求参数错误"))
		return
	}

	folder, err := h.assetService.CreateFolder(c.Request.Context(), siteID, userID, &req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, model.NewErrorResponse(model.CodeInternalError, err.Error()))
		return
	}

	c.JSON(http.StatusCreated, model.NewSuccessResponse(folder.ToFolderResponse()))
}

// GetFolderTree 获取文件夹树
func (h *AssetHandler) GetFolderTree(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	folders, err := h.assetService.GetFolderTree(c.Request.Context(), siteID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, model.NewErrorResponse(model.CodeInternalError, err.Error()))
		return
	}

	c.JSON(http.StatusOK, model.NewSuccessResponse(folders))
}

// ListFolders 列出文件夹
func (h *AssetHandler) ListFolders(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	var parentID *uuid.UUID
	if parentIDStr := c.Query("parent_id"); parentIDStr != "" {
		id, err := uuid.Parse(parentIDStr)
		if err == nil {
			parentID = &id
		}
	}

	folders, err := h.assetService.ListFolders(c.Request.Context(), siteID, parentID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, model.NewErrorResponse(model.CodeInternalError, err.Error()))
		return
	}

	c.JSON(http.StatusOK, model.NewSuccessResponse(folders))
}

// GetFolder 获取文件夹
func (h *AssetHandler) GetFolder(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "无效的文件夹 ID"))
		return
	}

	folder, err := h.assetService.GetFolder(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusNotFound, model.NewErrorResponse(model.CodeNotFound, "文件夹不存在"))
		return
	}

	c.JSON(http.StatusOK, model.NewSuccessResponse(folder.ToFolderResponse()))
}

// UpdateFolder 更新文件夹
func (h *AssetHandler) UpdateFolder(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "无效的文件夹 ID"))
		return
	}

	var req model.FolderUpdate
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "请求参数错误"))
		return
	}

	folder, err := h.assetService.UpdateFolder(c.Request.Context(), id, &req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, model.NewErrorResponse(model.CodeInternalError, err.Error()))
		return
	}

	c.JSON(http.StatusOK, model.NewSuccessResponse(folder.ToFolderResponse()))
}

// DeleteFolder 删除文件夹（v1.8.0：站点归属校验 + 文件夹内引用保护 + ?force= 逃生阀）
func (h *AssetHandler) DeleteFolder(c *gin.Context) {
	siteID, err := getSiteID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, model.NewErrorResponse(model.CodeUnauthorized, "unauthorized"))
		return
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, model.NewErrorResponse(model.CodeBadRequest, "无效的文件夹 ID"))
		return
	}

	if err := h.assetService.DeleteFolder(c.Request.Context(), siteID, id, forceRequested(c)); err != nil {
		h.handleAssetError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}
