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
  /**
   * populate 的关联摘要（后端 `model/entry_dto.go` 的 `json:"_resolved,omitempty"`）。
   *
   * 契约（v1.7.0 起收紧，v1.8.0 扩展到 media）：
   * - relation 字段 → `EntryResolvedItem[]`（与 options 接口同款摘要
   *   `{id, schema_id, schema_name, title, updated_at}`）；
   * - media 字段 → `EntryResolvedAsset[]`（`AssetSummaryItem`：`{id, type, name, …}`）。
   *
   * 两者共用一个命名空间，值**恒为数组**（media 单选也是 1 元素数组，共享知识第 18 条），
   * 数组顺序与字段值里的 refs / asset_ids 一致；**不是**完整 Entry。
   * 未传 `?populate=` 或解析不到引用时该键不出现（undefined）。
   *
   * ⚠️ 类型是联合：按 `field.field_type` 用 `resolvedRelations()` / `resolvedAssets()` 取，
   * **不要**直接下标取值再当某一种用（会拿到另一种的字段）。
   */
  _resolved?: Record<string, EntryResolvedValue>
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
  /** 排序字段（后端默认 updated_time） */
  sort_field?: string
  /** 排序方向（后端默认 desc） */
  sort_order?: 'asc' | 'desc'
  /**
   * 展开关联字段：逗号分隔的字段名（1 跳、≤5 个字段、名字须属于该内容模型）。
   * 命中时响应条目带 `_resolved[fieldName]`；超限/多跳后端返回 400。留空即与 v1.6.11 请求一致。
   */
  populate?: string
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
/**
 * 获取条目详情。
 *
 * @param id 条目 ID
 * @param populate 逗号分隔的字段名（1 跳、≤5 个；不传则响应形状与 v1.6.11 完全一致）
 */
export function getEntry(id: string, populate?: string) {
  return get<Entry>(`/content/entries/${id}`, populate ? { params: { populate } } : undefined)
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

/**
 * `_resolved` 的元素契约（v1.7.0）：与 options 接口的条目摘要同款（5 个字段）。
 *
 * 复用 `EntryOptionItem` 而不是另立接口：这样 `prewarmRelationLabels` 可以原样
 * 交给 `setRelationLabel`，标签缓存的键（`${schema_id}:${entry_id}`）与读取方零改动。
 */
export type EntryResolvedItem = EntryOptionItem

/**
 * media 字段 populate 后的资源摘要（后端 `model.AssetSummaryItem`，v1.8.0）。
 *
 * 字段与后端 DTO 逐条对应：`id / type / name / original_name / url / thumbnail_url /
 * mime_type / width / height / alt / title`。`url` 直接用上传时落库的绝对地址，
 * 读侧不重拼；`thumbnail_url` 仅图片类资源有值，缺省时前端自行回落到 `url`。
 *
 * 注意后端字段名是 `original_name`（不是 filename）—— 摘要的「文件名」用它。
 */
export interface EntryResolvedAsset {
  id: string
  /** asset.type（image / video / audio / document / file） */
  type: string
  /** 资源显示名（用户在媒体库改过的名字） */
  name: string
  /** 原始文件名（上传时） */
  original_name?: string
  url: string
  thumbnail_url?: string
  mime_type: string
  size?: number
  width?: number
  height?: number
  alt?: string
  title?: string
}

/**
 * `_resolved[fieldName]` 的值类型：relation → `EntryResolvedItem[]`；media → `EntryResolvedAsset[]`。
 * 两者**恒为数组**（media 单选也是 1 元素数组）。
 */
export type EntryResolvedValue = EntryResolvedItem[] | EntryResolvedAsset[]

/** 可携带 `_resolved` 的最小形状（`Entry` 与 `getEntry` 的返回值都满足） */
type ResolvedCarrier = { _resolved?: Record<string, EntryResolvedValue> } | null | undefined

/**
 * 取 relation 字段的 `_resolved[fieldName]`。
 *
 * 返回 `undefined`（而不是空数组）表示「该字段没有已解析摘要」—— 调用方据此决定是否回退
 * 到 `options?ids=` 回查，同时保持 prop 身份稳定（避免每帧新数组触发无谓的 watcher）。
 *
 * @param entry 条目（列表项或详情）
 * @param fieldName 字段名
 * @returns 校验过的条目摘要数组，或 undefined
 */
export function resolvedRelations(
  entry: ResolvedCarrier,
  fieldName: string,
): EntryResolvedItem[] | undefined {
  const raw = entry?._resolved?.[fieldName]
  if (!Array.isArray(raw)) return undefined
  const list = (raw as EntryResolvedItem[]).filter((item) => Boolean(item?.id))
  return list.length > 0 ? list : undefined
}

/**
 * 取 media 字段的 `_resolved[fieldName]`（`AssetSummaryItem[]`）。
 *
 * 返回 `undefined`（而不是空数组）表示「没有已解析摘要」。⚠️ **不要**用
 * `resolved?.length` 去判断「是否需要回退请求」—— asset 被删时 `_resolved` 为空是**合法结果**，
 * 用长度判断会误触发 `/assets?ids=` 回查（违反 AC9）。回退判据只看「是否已请求过 populate」。
 *
 * @param entry 条目（列表项或详情）
 * @param fieldName 字段名
 * @returns 校验过的资源摘要数组，或 undefined
 */
export function resolvedAssets(
  entry: ResolvedCarrier,
  fieldName: string,
): EntryResolvedAsset[] | undefined {
  const raw = entry?._resolved?.[fieldName]
  if (!Array.isArray(raw)) return undefined
  const list = (raw as EntryResolvedAsset[]).filter((item) => Boolean(item?.id))
  return list.length > 0 ? list : undefined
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

// ============ 反向引用 API（v1.7.0） ============

/**
 * 引用了某条目的条目摘要（`GET /content/entries/:id/references`）。
 *
 * 字段全部由后端给出（`model.ReferencingEntry`）：`entry_id` 恒有；
 * 其余 4 个是 v1.7.0 追加（只增字段，向后兼容），因此 TS 侧标为可选。
 */
export interface ReferencingEntry {
  /** 引用方条目 ID */
  entry_id: string
  /** 引用方所属内容模型 ID */
  schema_id?: string
  /** 引用方内容模型名称（可能为 "Untitled" 兜底值之外的模型名） */
  schema_name: string
  /** 引用方内容模型 slug（后端同名字段的语义，非条目 slug） */
  schema_slug?: string
  /** 引用方条目标题（无 title/name 字段时后端兜底 "Untitled"） */
  title?: string
  /** 引用方条目更新时间（RFC3339 字符串） */
  updated_at?: string
}

/**
 * 查询引用了该条目的条目摘要（反向引用，只读）。
 *
 * 契约：空结果是 `[]`（不是 null）；条目不存在或不属于本站返回 404。
 *
 * @param id 被引用的条目 ID
 */
export function getEntryReferences(id: string) {
  return get<ReferencingEntry[]>(`/content/entries/${id}/references`)
}
