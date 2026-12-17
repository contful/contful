// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * relation 字段标签解析层（v1.6.10）
 *
 * relation 字段的值形态固定为：
 *   { "refs": [ { "schema": "<schema UUID>", "id": "<entry UUID>" } ] }
 *
 * 编辑态 / 列表态只有 ref（schema id + entry id），没有标题。本模块把「标签从哪来」
 * 从组件里抽出来，统一走 `GET /content/entries/options?ids=a,b,c`（跨 schema 一次回查）：
 * - 模块级缓存 `labelMap`（键 `${schema_id}:${entry_id}`），任意组件读取都会建立响应式依赖；
 * - in-flight 去重，同一批 id 并发触发只发 1 个请求；
 * - 单次请求上限 100 个 id（与后端 `maxOptionIDs` 一致），超出自动分片；
 * - **静默失败**：标签是装饰性信息，接口异常不弹错，降级展示 id 前 8 位；
 * - v1.7.0：新增 `prewarmRelationLabels`，用列表响应里的 `_resolved` 预热同一份缓存（**0 请求**），
 *   列表页因此不再对每条 relation 打一次 options 回查（消除 N+1）。
 *
 * 使用方：`RelationInput.vue`（编辑态回填）、`RelationSummary.vue`（列表列摘要）。
 */

import { ref } from 'vue'
import { getEntryOptionsByIds, type EntryOptionItem } from '@/api/entry'

/** relation ref：schema 为 schema UUID（不是 slug/name），id 为 entry UUID */
export interface RelationRef {
  schema: string
  id: string
}

/** 解析后的标签（缓存值） */
export interface RelationLabel {
  schema_id: string
  schema_name: string
  title: string
}

/** 单次回查的 id 上限，与后端 handler 的 maxOptionIDs 保持一致 */
const MAX_IDS_PER_REQUEST = 100

/** 未 resolve 时的兜底长度（前端唯一兜底规则） */
const FALLBACK_ID_LENGTH = 8

/** 模块级共享缓存：键 `${schema_id}:${entry_id}` */
const labelMap = ref<Record<string, RelationLabel>>({})

/** 正在请求中的缓存键（并发去重） */
const inflight = new Set<string>()

/**
 * 生成缓存键
 * @param ref relation ref
 * @returns `${schema}:${id}`
 */
export function relationKey(ref: RelationRef): string {
  return `${ref.schema}:${ref.id}`
}

/**
 * 未 resolve 时的兜底展示文本（id 前 8 位）
 * @param ref relation ref
 */
export function fallbackLabel(ref: RelationRef): string {
  const id = ref?.id ?? ''
  return id.slice(0, FALLBACK_ID_LENGTH)
}

/**
 * 读取已缓存的标签
 * @param ref relation ref
 * @returns 命中返回标签，未命中返回 undefined
 */
export function getRelationLabel(ref: RelationRef): RelationLabel | undefined {
  if (!ref?.schema || !ref?.id) return undefined
  return labelMap.value[relationKey(ref)]
}

/**
 * 写入标签缓存（搜索选中时直接复用返回值，避免二次请求）
 * @param item options 接口返回的条目
 */
export function setRelationLabel(item: EntryOptionItem): void {
  if (!item?.schema_id || !item?.id) return
  labelMap.value[`${item.schema_id}:${item.id}`] = {
    schema_id: item.schema_id,
    schema_name: item.schema_name,
    title: item.title,
  }
}

/**
 * 用后端已解析的摘要预热共享缓存（v1.7.0，**0 请求**）
 *
 * `GET /content/entries?populate=字段名` 的响应条目带 `_resolved[fieldName]`，
 * 元素就是 options 接口同款的 `EntryOptionItem`。把它直接灌进 `labelMap`：
 * 键仍是 `${schema_id}:${entry_id}`，因此 `RelationSummary` 的文本计算与
 * `RelationInput` 的编辑态回填**都不需要改动**，读取侧自动命中。
 *
 * 同步、无网络、不抛错（`setRelationLabel` 内部对脏数据有守卫）。
 *
 * @param items 后端 `_resolved[fieldName]`（可为 null/undefined，表示未解析）
 */
export function prewarmRelationLabels(items: EntryOptionItem[] | null | undefined): void {
  if (!Array.isArray(items)) return
  for (const item of items) setRelationLabel(item)
}

/**
 * 按需回填标签
 *
 * 流程：过滤已缓存 / in-flight / 非法 ref → 批内去重 → 按 100 分片 → 跨 schema 一次回查
 * （不传 schema_id，服务端按当前站点过滤）。
 *
 * 失败时静默降级（不 showError），`inflight` 在 finally 中清空，下次调用可重试。
 *
 * @param refs 需要回填标签的 relation ref 列表
 */
export async function ensureRelationLabels(refs: RelationRef[]): Promise<void> {
  if (!Array.isArray(refs) || refs.length === 0) return

  const pending: RelationRef[] = []
  const seen = new Set<string>()

  for (const r of refs) {
    if (!r?.schema || !r?.id) continue
    const key = relationKey(r)
    // 已缓存 → 跳过；已发起请求 → 跳过；本批重复 → 跳过
    if (labelMap.value[key] || inflight.has(key) || seen.has(key)) continue
    seen.add(key)
    inflight.add(key)
    pending.push(r)
  }

  if (pending.length === 0) return

  try {
    for (let i = 0; i < pending.length; i += MAX_IDS_PER_REQUEST) {
      const chunk = pending.slice(i, i + MAX_IDS_PER_REQUEST)
      const res = await getEntryOptionsByIds(chunk.map((r) => r.id))
      const items = res?.data?.items ?? []
      for (const item of items) setRelationLabel(item)
    }
  } catch {
    // 静默失败：标签是装饰性信息，降级为 id 前 8 位展示，不打断用户操作
  } finally {
    for (const key of seen) inflight.delete(key)
  }
}

/**
 * 关联值 → 摘要文本（无组件场景：导出、日志、详情页纯文本）
 *
 * 单条 → 标题；多条 → 前 `max` 条 + ` +N`；空 → `-`
 *
 * @param value 条目字段值（`{ refs: [...] }`）
 * @param max 最多展示几条标题，默认 1
 */
export function summarizeRelationValue(value: unknown, max = 1): string {
  const refs = (value as { refs?: RelationRef[] } | null)?.refs ?? []
  const valid = refs.filter((r) => r?.id)
  if (valid.length === 0) return '-'
  const names = valid.map((r) => getRelationLabel(r)?.title ?? fallbackLabel(r))
  const limit = max > 0 ? max : 1
  return names.length <= limit
    ? names.join(', ')
    : `${names.slice(0, limit).join(', ')} +${names.length - limit}`
}
