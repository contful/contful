// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import { get, post, put, del } from '@/utils/request'

// ============ ContentSchema API ============

export interface ContentSchema {
  id: string
  site_id: string
  name: string
  slug: string
  description: string
  kind: 'collection' | 'single'
  versioning_enabled: boolean
  draft_autosave_interval: number | null
  is_active: boolean
  sort_order: number
  created_by: string | null
  created_time: string
  updated_time: string
  fields?: Field[]
}

export interface Field {
  id: string
  schema_id: string
  name: string
  label: string
  description: string
  field_type: FieldType
  config: Record<string, any>
  validation: Record<string, any>
  display: Record<string, any>
  default_value: any
  sort_order: number
  conditional_display: any
  created_time: string
  updated_time: string
}

/**
 * 字段类型（与后端白名单 `model.AllowedFieldTypes` 逐条一致 —— 唯一事实源在 Go 侧）。
 *
 * v1.8.0：新增 `media`（P0 单选闭环）；`password` 已从白名单移除（存量字段只读不报错），
 * 因此这里**不再**出现 password。
 */
export type FieldType =
  | 'text'
  | 'rich_text'
  | 'number'
  | 'boolean'
  | 'date'
  | 'datetime'
  | 'email'
  | 'url'
  | 'json'
  | 'enum'
  | 'relation'
  | 'media'

export const FIELD_TYPES: Record<FieldType, { labelKey: string; icon: string }> = {
  text: { labelKey: 'fieldTypes.text', icon: 'text' },
  rich_text: { labelKey: 'fieldTypes.richText', icon: 'richtext' },
  number: { labelKey: 'fieldTypes.number', icon: 'number' },
  boolean: { labelKey: 'fieldTypes.boolean', icon: 'boolean' },
  date: { labelKey: 'fieldTypes.date', icon: 'calendar' },
  datetime: { labelKey: 'fieldTypes.dateTime', icon: 'calendar' },
  email: { labelKey: 'fieldTypes.email', icon: 'mail' },
  url: { labelKey: 'fieldTypes.url', icon: 'link' },
  json: { labelKey: 'fieldTypes.json', icon: 'code' },
  enum: { labelKey: 'fieldTypes.enum', icon: 'list' },
  relation: { labelKey: 'fieldTypes.relation', icon: 'share' },
  media: { labelKey: 'fieldTypes.media', icon: 'image' },
}

/**
 * media 字段配置（`contful_fields.config.media`，v1.8.0）。
 *
 * 三个键**全部可选**，缺省即零值（multiple=false / 不限类型 / 不限数量）。
 * P0 恒按 `multiple=false` 处理：写侧硬限 1（`maxMediaAssetsP0`），写入 2 个 id 一律 400；
 * `multiple` 与 `max_count` 存但不用，是 P1 多选的接入点（届时数据结构零迁移）。
 */
export interface MediaConfig {
  /** 是否多选（P0 恒按 false 处理；为 true 时写侧仍拒绝 >1） */
  multiple: boolean
  /** 允许的 asset.type 白名单（空数组 / 缺省 = 不限类型） */
  asset_types?: string[]
  /** 最大数量（P1 生效；P0 恒为 1） */
  max_count?: number
}

/**
 * `?populate=` 支持的字段类型。
 *
 * 与 admin `populateKindOf` / openapi `populateKindOf` 的分派表一一对应：
 * 只有列在这里的类型会被请求 populate，其余类型（text / number / …）恒不展开
 * （否则 text 字段里合法出现的 UUID 会被当引用去查库）。
 */
export const POPULATE_FIELD_TYPES: readonly string[] = ['relation', 'media']

/**
 * 从字段 config 里取 media 配置（宽容解析，与 admin `mediaConfigOf` 同规则）。
 *
 * config 为空 / 缺 media 键 / 键形态不符 → 返回零值，不抛错（config 是历史 JSONB）。
 *
 * @param config 字段的 config 对象（`Field.config`）
 * @returns 归一化后的 media 配置（asset_types 恒为数组，max_count 恒为数字）
 */
export function mediaConfigOf(config: Record<string, any> | null | undefined): Required<MediaConfig> {
  const empty: Required<MediaConfig> = { multiple: false, asset_types: [], max_count: 0 }
  if (!config) return empty

  const raw = config['media']
  if (!raw) return empty

  // 历史数据可能把 config.media 存成 JSON 字符串
  let media: Record<string, any> | null = null
  if (typeof raw === 'string') {
    try {
      const parsed = JSON.parse(raw)
      media = parsed && typeof parsed === 'object' ? (parsed as Record<string, any>) : null
    } catch {
      media = null
    }
  } else if (typeof raw === 'object') {
    media = raw as Record<string, any>
  }
  if (!media) return empty

  const multiple = media['multiple'] === true

  const assetTypes: string[] = []
  const rawTypes = media['asset_types']
  if (Array.isArray(rawTypes)) {
    for (const item of rawTypes) {
      if (typeof item !== 'string') continue
      const trimmed = item.trim()
      if (trimmed) assetTypes.push(trimmed)
    }
  }

  const rawMax = media['max_count']
  const maxCount = typeof rawMax === 'number' && Number.isFinite(rawMax) ? Math.trunc(rawMax) : 0

  return { multiple, asset_types: assetTypes, max_count: maxCount }
}

export interface ContentSchemaCreate {
  name: string
  slug: string
  description?: string
  kind: 'collection' | 'single'
  versioning_enabled?: boolean
  draft_autosave_interval?: number
  sort_order?: number
}

export interface ContentSchemaUpdate {
  name?: string
  slug?: string
  description?: string
  kind?: 'collection' | 'single'
  versioning_enabled?: boolean
  /** v1.9.3：`null` = 清空（落 NULL）；缺省 = 不改；`0` 是合法值，不是清空 */
  draft_autosave_interval?: number | null
  is_active?: boolean
  sort_order?: number
}

export interface FieldCreate {
  name: string
  label: string
  description?: string
  field_type: FieldType
  config?: Record<string, any>
  validation?: Record<string, any>
  display?: Record<string, any>
  default_value?: any
  sort_order?: number
  conditional_display?: Record<string, any>
}

/**
 * 字段更新请求（v1.9.3 起 5 个 JSONB 字段支持 `null` = 清空）。
 *
 * 三态：`undefined`（键不出现）= 不改；`null` = 清空；有值 = 覆盖。
 * `config` / `validation` / `display` 清空后服务端落 `{}`（列 NOT NULL），
 * `default_value` / `conditional_display` 清空后落 NULL。
 */
export interface FieldUpdate {
  name?: string
  label?: string
  description?: string
  field_type?: FieldType
  config?: Record<string, any> | null
  validation?: Record<string, any> | null
  display?: Record<string, any> | null
  default_value?: any
  sort_order?: number
  conditional_display?: Record<string, any> | null
}

export interface ListResponse<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

// 创建内容模型
export function createContentSchema(data: ContentSchemaCreate) {
  return post<ContentSchema>('/content/schemas', data)
}

// 获取内容模型列表
export function getContentSchemas(params?: { page?: number; page_size?: number }) {
  return get<ListResponse<ContentSchema>>('/content/schemas', { params })
}

// 获取内容模型详情
export function getContentSchema(id: string) {
  return get<ContentSchema>(`/content/schemas/${id}`)
}

// 更新内容模型
export function updateContentSchema(id: string, data: ContentSchemaUpdate) {
  return put<ContentSchema>(`/content/schemas/${id}`, data)
}

// 删除内容模型
export function deleteContentSchema(id: string) {
  return del(`/content/schemas/${id}`)
}

// ============ Field API ============

// 创建字段
export function createField(schemaId: string, data: FieldCreate) {
  return post<Field>(`/content/schemas/${schemaId}/fields`, data)
}

// 获取字段列表
export function getFields(schemaId: string) {
  return get<{ items: Field[] }>(`/content/schemas/${schemaId}/fields`)
}

// 更新字段
export function updateField(schemaId: string, fieldId: string, data: FieldUpdate) {
  return put<Field>(`/content/schemas/${schemaId}/fields/${fieldId}`, data)
}

// 删除字段
export function deleteField(schemaId: string, fieldId: string) {
  return del(`/content/schemas/${schemaId}/fields/${fieldId}`)
}

// 重新排序字段
export function reorderFields(schemaId: string, orders: Record<string, number>) {
  return post(`/content/schemas/${schemaId}/fields/reorder`, { orders })
}

// 数据签名/验签
export interface SchemaVerifyResult {
  valid: boolean
  algorithm: string
  signature: string
  payload: string
  reason?: string
}

export function signSchema(id: string) {
  return post(`/content/schemas/${id}/sign`)
}

export function verifySchema(id: string) {
  return post<SchemaVerifyResult>(`/content/schemas/${id}/verify`)
}
