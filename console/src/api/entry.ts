// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import { get, post, put, del } from '@/utils/request'

// ============ Entry API ============

export interface Entry {
  id: string
  schema_id: string
  site_id: string
  locale: string
  status: 'draft' | 'published' | 'archived'
  version: number
  version_history?: EntryVersion[]
  published_time?: string
  published_by?: string
  scheduled_publish_time?: string
  scheduled_unpublish_time?: string
  seo_title?: string
  seo_description?: string
  seo_keywords?: string[]
  sort_weight: number
  created_by?: string
  created_time: string
  updated_time: string
  values?: Record<string, any>
  /** populate 的关联条目（后端 model/entry_dto.go 的 `_resolved`，v1.6.10 起在 TS 侧可见） */
  _resolved?: Record<string, any>
}

export interface EntryVersion {
  version: number
  created_by?: string
  created_time: string
  change_summary?: string
}

export interface EntryCreate {
  schema_id: string
  locale?: string
  values?: Record<string, any>
  seo_title?: string
  seo_description?: string
  seo_keywords?: string[]
  sort_weight?: number
  scheduled_publish_time?: string
  scheduled_unpublish_time?: string
}

export interface EntryUpdate {
  locale?: string
  status?: 'draft' | 'published' | 'archived'
  values?: Record<string, any>
  seo_title?: string
  seo_description?: string
  seo_keywords?: string[]
  sort_weight?: number
  change_summary?: string
  scheduled_publish_time?: string | null
  scheduled_unpublish_time?: string | null
}

export interface EntryPublish {
  change_summary?: string
}

export interface EntryListFilter {
  schema_id?: string
  status?: 'draft' | 'published' | 'archived'
  locale?: string
  keyword?: string
  page?: number
  page_size?: number
}

export interface ListResponse<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

// 获取条目列表
export function getEntries(params?: EntryListFilter) {
  return get<ListResponse<Entry>>('/content/entries', { params })
}

// 获取条目详情
export function getEntry(id: string) {
  return get<Entry>(`/content/entries/${id}`)
}

// 创建条目
export function createEntry(data: EntryCreate) {
  return post<Entry>('/content/entries', data)
}

// 更新条目
export function updateEntry(id: string, data: EntryUpdate) {
  return put<Entry>(`/content/entries/${id}`, data)
}

// 删除条目
export function deleteEntry(id: string) {
  return del(`/content/entries/${id}`)
}

// 发布条目
export function publishEntry(id: string, data?: EntryPublish) {
  return post<Entry>(`/content/entries/${id}/publish`, data || {})
}

// 取消发布
export function unpublishEntry(id: string) {
  return post<Entry>(`/content/entries/${id}/unpublish`)
}

// 获取版本历史
export function getEntryVersions(id: string) {
  return get<EntryVersion[]>(`/content/entries/${id}/versions`)
}

// ============ 缓存 API ============

export interface CacheInvalidateResponse {
  message: string
  deleted: number
}

// 清除站点缓存
export function invalidateCache() {
  return post<CacheInvalidateResponse>('/cache/invalidate')
}

// 清除指定内容模型的缓存
export function invalidateSchemaCache(slug: string) {
  return post<CacheInvalidateResponse>(`/cache/invalidate/${slug}`)
}

// 批量删除
export function batchDeleteEntries(ids: string[]) {
  return post('/content/entries/batch-delete', { ids })
}

// 批量发布
export function batchPublishEntries(ids: string[]) {
  return post('/content/entries/batch-publish', { ids })
}

// 批量取消发布
export function batchUnpublishEntries(ids: string[]) {
  return post('/content/entries/batch-unpublish', { ids })
}

// 批量移动到归档
export function batchArchiveEntries(ids: string[]) {
  return post('/content/entries/batch-archive', { ids })
}

// ============ 排期 API ============

export interface ScheduleRequest {
  scheduled_publish_time?: string | null
  scheduled_unpublish_time?: string | null
}

export interface ScheduledEntryFilter {
  status?: 'pending_publish' | 'pending_unpublish' | 'all'
  from?: string
  to?: string
  page?: number
  page_size?: number
}

// 设置排期
export function setEntrySchedule(id: string, data: ScheduleRequest) {
  return put<Entry>(`/content/entries/${id}/schedule`, data)
}

// 清除排期
export function clearEntrySchedule(id: string) {
  return del(`/content/entries/${id}/schedule`)
}

// 获取排期条目列表
export function getScheduledEntries(params?: ScheduledEntryFilter) {
  return get<ListResponse<Entry>>('/content/entries/scheduled', { params })
}

// ============ 关联条目选项 API ============

export interface EntryOptionItem {
  id: string
  schema_id: string
  schema_name: string
  title: string
  updated_at: string
}

export interface EntryOptionsParams {
  /** 搜索模式必填（可逗号分隔多个 schema id）；ids 模式下可省略 */
  schema_id?: string
  /** 逗号分隔 entry id（≤100）。出现即进入 ids 回查模式，忽略 search/分页 */
  ids?: string
  search?: string
  page?: number
  page_size?: number
}

// 获取关联条目选项（用于 relation 字段的搜索下拉）
export function getEntryOptions(params: EntryOptionsParams) {
  return get<ListResponse<EntryOptionItem>>('/content/entries/options', { params })
}

/**
 * 按条目 ID 批量回查 options（relation 标签回填）
 *
 * 不传 schema_id：一次请求跨 schema 回查；单次上限 100 个 id（超限后端返回 400）。
 *
 * @param ids entry id 列表
 */
export function getEntryOptionsByIds(ids: string[]) {
  return get<ListResponse<EntryOptionItem>>('/content/entries/options', {
    params: { ids: ids.join(',') },
  })
}
