// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import request, { get } from '@/utils/request'
import type { AxiosProgressEvent } from 'axios'

// ============ Types ============

export type AssetType = 'image' | 'video' | 'audio' | 'document' | 'file'

/**
 * 全部 asset.type 取值（顺序即 UI 展示顺序）。
 *
 * 与后端 `model.AssetType` 常量一致：media 字段的 `config.media.asset_types`
 * 白名单、MediaPicker 的类型过滤都从这里取，避免多处硬编码导致漂移。
 */
export const ASSET_TYPES: readonly AssetType[] = ['image', 'video', 'audio', 'document', 'file']

export type AssetVisibility = 'public' | 'private'

export interface AssetResponse {
  id: string
  site_id: string
  folder_id?: string
  uuid: string
  name: string
  original_name: string
  slug: string
  type: AssetType
  mime_type: string
  extension: string
  size: number
  width?: number
  height?: number
  duration?: number
  path: string
  url: string
  thumbnail_url?: string
  alt?: string
  title?: string
  caption?: string
  alt_text?: string
  description?: string
  tags?: string[]
  visibility: AssetVisibility
  file_hash: string
  disk: string
  download_count: number
  used_count: number
  created_by?: string
  created_time: string
  updated_time: string
}

export interface AssetListFilter {
  folder_id?: string
  type?: AssetType
  extension?: string
  tag?: string
  keyword?: string
}

export interface AssetListResponse {
  items: AssetResponse[]
  total: number
  page: number
  page_size: number
}

export interface AssetUpdate {
  folder_id?: string
  name?: string
  alt?: string
  title?: string
  caption?: string
  alt_text?: string
  description?: string
  tags?: string[]
  visibility?: AssetVisibility
}

export interface FolderResponse {
  id: string
  site_id: string
  parent_id?: string
  name: string
  slug: string
  path: string
  sort_order: number
  children?: FolderResponse[]
  assets?: AssetResponse[]
  created_by?: string
  created_time: string
  updated_time: string
}

export interface FolderCreate {
  parent_id?: string
  name: string
  sort_order?: number
}

export interface FolderUpdate {
  parent_id?: string
  name?: string
  sort_order?: number
}

// ============ Asset API ============

export const assetApi = {
  /**
   * 上传资源
   */
  upload: async (
    file: File,
    options?: {
      folder_id?: string
      alt?: string
      title?: string
      onProgress?: (event: AxiosProgressEvent) => void
    }
  ): Promise<AssetResponse> => {
    const formData = new FormData()
    formData.append('file', file)

    if (options?.folder_id) {
      formData.append('folder_id', options.folder_id)
    }
    if (options?.alt) {
      formData.append('alt', options.alt)
    }
    if (options?.title) {
      formData.append('title', options.title)
    }

    const response = await request.post<AssetResponse>('/assets', formData, {
      headers: {
        'Content-Type': 'multipart/form-data',
      },
      onUploadProgress: options?.onProgress,
    })

    return response.data
  },

  /**
   * 批量上传资源
   */
  uploadMultiple: async (
    files: File[],
    options?: {
      folder_id?: string
      alt?: string
      onProgress?: (event: AxiosProgressEvent) => void
    }
  ): Promise<AssetResponse[]> => {
    const results: AssetResponse[] = []

    for (const file of files) {
      const result = await assetApi.upload(file, options)
      results.push(result)
    }

    return results
  },

  /**
   * 获取资源列表
   */
  list: async (params?: {
    page?: number
    page_size?: number
    filter?: AssetListFilter
  }): Promise<AssetListResponse> => {
    const { page = 1, page_size = 20, filter } = params || {}

    const queryParams = new URLSearchParams()
    queryParams.append('page', String(page))
    queryParams.append('page_size', String(page_size))

    if (filter) {
      if (filter.folder_id) queryParams.append('folder_id', filter.folder_id)
      if (filter.type) queryParams.append('type', filter.type)
      if (filter.extension) queryParams.append('extension', filter.extension)
      if (filter.tag) queryParams.append('tag', filter.tag)
      if (filter.keyword) queryParams.append('keyword', filter.keyword)
    }

    const response = await request.get<AssetListResponse>(
      `/assets?${queryParams.toString()}`
    )

    return response.data
  },

  /**
   * 获取资源详情
   */
  get: async (id: string): Promise<AssetResponse> => {
    const response = await request.get<AssetResponse>(`/assets/${id}`)
    return response.data
  },

  /**
   * 更新资源
   */
  update: async (id: string, data: AssetUpdate): Promise<AssetResponse> => {
    const response = await request.put<AssetResponse>(`/assets/${id}`, data)
    return response.data
  },

  /**
   * 删除资源
   */
  delete: async (id: string): Promise<void> => {
    await request.delete(`/assets/${id}`)
  },

  /**
   * 批量删除资源
   */
  batchDelete: async (ids: string[]): Promise<void> => {
    await request.delete('/assets/batch-delete', { data: { ids } })
  },
}

// ============ v1.8.0：信封化列表查询 + 按 ID 回查 ============

/**
 * `GET /assets` 的查询参数（本模块内部使用）。
 *
 * 注意：与 `AssetListFilter`（`assetApi.list` 用的嵌套 filter）不同，这里的字段是**查询串**
 * 语义（`ids` 必须是逗号分隔字符串），因此单列一个类型，避免两种形态混用。
 */
export interface AssetListParams {
  page?: number
  page_size?: number
  folder_id?: string
  type?: AssetType
  keyword?: string
  /** 逗号分隔的 asset id（v1.8.0；出现即进入 ids 回查模式，忽略其它过滤条件） */
  ids?: string
}

/**
 * 单次 ids 回查的 id 上限（与后端 `/assets?ids=` 的上限对齐，超出由调用方分片）。
 */
export const MAX_ASSET_IDS_PER_REQUEST = 100

/**
 * 过滤并保序去重 id 列表（空串 / 非字符串一律丢弃）。
 *
 * @param ids 原始 id 列表（可能含空值或重复）
 * @returns 去重保序后的 id 列表
 */
function dedupeIds(ids: unknown): string[] {
  if (!Array.isArray(ids)) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of ids) {
    if (typeof raw !== 'string') continue
    const id = raw.trim()
    if (id === '' || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

/**
 * 资源列表 / 搜索（MediaPicker 用）。
 *
 * 返回**完整信封** `API.Response<AssetListResponse>`（与 `api/schema.ts`、`api/entry.ts`
 * 的约定一致：调用方读 `res.code === 200` + `res.data.items`）。
 *
 * @param params 查询参数（分页 / 文件夹 / 类型 / 关键词 / ids）
 */
export function listAssets(params?: AssetListParams) {
  return get<AssetListResponse>('/assets', params ? { params } : undefined)
}

/**
 * 按 ID 批量回查资源（`GET /assets?ids=a,b,c`，v1.8.0，语义对称 `options?ids=`）。
 *
 * 用途：media 字段摘要在**没有** `?populate=` 结果时（例如未请求 populate 的老路径、
 * 或关系摘要的历史回退）一次性补齐资源名/缩略图，而不是每条记录打一次 `/assets/:id`。
 *
 * ids 为空数组时**不发请求**直接返回空结果（避免 `ids=` 空串被后端当成「无过滤」，
 * 反而返回一整页不相关的资源）；id 去重保序，上限 `MAX_ASSET_IDS_PER_REQUEST`
 * 由调用方分片（本函数不做分片，一次请求只发一批）。
 *
 * @param ids asset id 列表
 */
export function getAssetsByIds(ids: string[]) {
  const list = dedupeIds(ids)
  if (list.length === 0) {
    const empty: API.Response<AssetListResponse> = {
      code: 200,
      message: 'empty',
      data: { items: [], total: 0, page: 1, page_size: 0 },
    }
    return Promise.resolve(empty)
  }
  return get<AssetListResponse>('/assets', { params: { ids: list.join(',') } })
}

// ============ Folder API ============

export const folderApi = {
  /**
   * 创建文件夹
   */
  create: async (data: FolderCreate): Promise<FolderResponse> => {
    const response = await request.post<FolderResponse>('/assets/folders', data)
    return response.data
  },

  /**
   * 获取文件夹树
   */
  getTree: async (): Promise<FolderResponse[]> => {
    const response = await request.get<{ data: FolderResponse[] }>('/assets/folders/tree')
    // API 返回 { code, message, data: [...] }，需要取 response.data.data
    return response.data.data || []
  },

  /**
   * 获取文件夹列表
   */
  list: async (parentId?: string): Promise<FolderResponse[]> => {
    const params = parentId ? { parent_id: parentId } : {}
    const response = await request.get<{ data: FolderResponse[] }>('/assets/folders', { params })
    // API 返回 { code, message, data: [...] }，需要取 response.data.data
    return response.data.data || []
  },

  /**
   * 获取文件夹详情
   */
  get: async (id: string): Promise<FolderResponse> => {
    const response = await request.get<FolderResponse>(`/assets/folders/${id}`)
    return response.data
  },

  /**
   * 更新文件夹
   */
  update: async (id: string, data: FolderUpdate): Promise<FolderResponse> => {
    const response = await request.put<FolderResponse>(`/assets/folders/${id}`, data)
    return response.data
  },

  /**
   * 删除文件夹
   */
  delete: async (id: string): Promise<void> => {
    await request.delete(`/assets/folders/${id}`)
  },
}

// 便捷导出
export default assetApi

// ============ 便捷函数导出 ============
// 与 media/List.vue 兼容的导出

/**
 * 资源列表（便捷函数，供 `pages/media/List.vue` 使用）。
 *
 * ⚠️ 返回**完整信封** `API.Response<AssetListResponse>` —— 调用方读
 * `res.code === 200` + `res.data.items` / `res.data.total`。
 *
 * v1.8.0 修复：原先委托 `assetApi.list()`，而后者把 axios 的 `response.data`（即**整个信封**
 * `{code, msg, data}`）标注成了 `AssetListResponse`，调用方读 `res.items` 永远 undefined
 * → 媒体库页恒渲染空列表。现改为委托 `listAssets()`（信封形态与其它 api 模块一致），
 * 类型与运行时一致。
 */
export const getAssets = (params?: { page?: number; page_size?: number; folder_id?: string; type?: AssetType; keyword?: string }) => {
  return listAssets(
    params
      ? {
          page: params.page,
          page_size: params.page_size,
          folder_id: params.folder_id,
          type: params.type,
          keyword: params.keyword,
        }
      : undefined,
  )
}

export const getAsset = (id: string) => {
  return assetApi.get(id)
}

export const createAsset = (data: { file: File; folder_id?: string; alt?: string; title?: string }) => {
  return assetApi.upload(data.file, { folder_id: data.folder_id, alt: data.alt, title: data.title })
}

export const updateAsset = (id: string, data: AssetUpdate) => {
  return assetApi.update(id, data)
}

export const deleteAsset = (id: string) => {
  return assetApi.delete(id)
}

export const batchDeleteAssets = (ids: string[]) => {
  return assetApi.batchDelete(ids)
}

// 文件夹相关
export const getAssetFolders = () => {
  return folderApi.getTree()
}

export const createFolder = (data: FolderCreate) => {
  return folderApi.create(data)
}

export const updateFolder = (id: string, data: FolderUpdate) => {
  return folderApi.update(id, data)
}

export const deleteFolder = (id: string) => {
  return folderApi.delete(id)
}

// 导出类型
export type { Asset, Folder } from './asset-types'
