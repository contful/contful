// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * media 字段资源标签解析层（v1.8.0）
 *
 * media 字段的值形态固定为：
 *   { "asset_ids": [ "<asset UUID>" ] }   // P0 单选也是数组（长度 ≤ 1）
 *
 * 编辑态 / 列表态只有 asset id，没有名字与缩略图。本模块把「标签从哪来」从组件里抽出来，
 * 统一走 `GET /assets?ids=a,b,c`（一次回查一批，语义对称 relation 的 `options?ids=`）：
 * - 模块级缓存 `assetMap`（键 = asset id），任意组件读取都会建立响应式依赖；
 * - in-flight 去重，同一批 id 并发触发只发 1 个请求；
 * - 单次请求上限 100 个 id（`MAX_ASSET_IDS_PER_REQUEST`），超出自动分片；
 * - **静默失败**：标签是装饰性信息，接口异常不弹错，降级展示 id 前 8 位；
 * - `prewarmAssets` 用后端 `_resolved` 预热同一份缓存（**0 请求**）。
 *
 * ⚠️ 与 relation 的关键差别（F28 / AC9）：`ensureAssets` 的**调用方**（`MediaSummary.vue`）必须用
 * 「是否已请求过 populate」作为回退判据，**不能**用 `resolved?.length` —— asset 被删时
 * `_resolved` 为空是合法结果，用长度判断会误回退、白白打出一次 `/assets?ids=` 请求。
 *
 * 使用方：`MediaInput.vue`（编辑态回填）、`MediaSummary.vue`（列表列摘要）、
 * `MediaPicker.vue`（选中即写缓存）。
 */

import { ref } from 'vue'
import { getAssetsByIds, MAX_ASSET_IDS_PER_REQUEST } from '@/api/asset'
import type { EntryResolvedAsset } from '@/api/entry'

/** media 字段值（P0 单选也是数组） */
export interface MediaValue {
  asset_ids?: string[] | null
}

/** 单次回查的 id 上限，与后端 `/assets?ids=` 的上限保持一致 */
const MAX_IDS_PER_REQUEST = MAX_ASSET_IDS_PER_REQUEST

/** 未 resolve 时的兜底长度（前端唯一兜底规则，与 relation 一致） */
const FALLBACK_ID_LENGTH = 8

/** UUID 形态守卫：不合法 id 不发请求（后端解析 ids 时同样会跳过） */
const UUID_RE = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/

/** 模块级共享缓存：键 = asset id */
const assetMap = ref<Record<string, EntryResolvedAsset>>({})

/** 正在请求中的 asset id（并发去重） */
const inflight = new Set<string>()

/**
 * 未 resolve 时的兜底展示文本（id 前 8 位）
 * @param id asset id
 */
export function fallbackAssetName(id: string): string {
  return (id ?? '').slice(0, FALLBACK_ID_LENGTH)
}

/**
 * 资源展示名：name → original_name → title → id 前 8 位
 * @param asset 资源摘要（可为 null/undefined）
 * @returns 用于展示的名称（永不返回 undefined）
 */
export function assetDisplayName(asset: EntryResolvedAsset | null | undefined): string {
  if (!asset) return '-'
  const name = asset.name || asset.original_name || asset.title || ''
  return name || fallbackAssetName(asset.id)
}

/**
 * 读取已缓存的资源摘要
 * @param id asset id
 * @returns 命中返回摘要，未命中返回 undefined
 */
export function getAssetLabel(id: string): EntryResolvedAsset | undefined {
  if (!id) return undefined
  return assetMap.value[id]
}

/**
 * 写入资源摘要缓存（选中/回查/预热三条路径共用，避免多处各写一份）
 * @param item 资源摘要（可为 null/undefined，脏数据直接跳过）
 */
export function setAssetLabel(item: EntryResolvedAsset | null | undefined): void {
  if (!item?.id) return
  assetMap.value[item.id] = {
    id: item.id,
    type: item.type ?? '',
    name: item.name ?? '',
    original_name: item.original_name,
    url: item.url ?? '',
    thumbnail_url: item.thumbnail_url,
    mime_type: item.mime_type ?? '',
    size: item.size,
    width: item.width,
    height: item.height,
    alt: item.alt,
    title: item.title,
  }
}

/**
 * 用后端已解析的摘要预热共享缓存（**0 请求**）
 *
 * `GET /content/entries?populate=字段名` 的响应条目带 `_resolved[fieldName]`，
 * 元素就是 `AssetSummaryItem`。把它直接灌进 `assetMap`：键仍是 asset id，
 * 因此 `MediaSummary` 的文本/缩略图计算与 `MediaInput` 的编辑态回填**都不需要改动**，
 * 读取侧自动命中，也不会再发 `/assets?ids=` 请求（AC9）。
 *
 * 同步、无网络、不抛错。
 *
 * @param items 后端 `_resolved[fieldName]`（可为 null/undefined，表示未解析）
 */
export function prewarmAssets(items: EntryResolvedAsset[] | null | undefined): void {
  if (!Array.isArray(items)) return
  for (const item of items) setAssetLabel(item)
}

/**
 * 从 media 字段值里取出 asset id 序列（**读侧容错**，与后端逐条一致）。
 *
 * 兼容形态（与 admin `mediaAssetIDsOf` / openapi `ExtractAssetIDs` 同规则）：
 *  1. `{"asset_ids":["a","b"]}`             ← 主路径（写侧唯一落库形态）
 *  2. `{"value":{"asset_ids":["a","b"]}}`   ← 带壳（历史 / 手工数据）
 *  3. `{"value":"{\"asset_ids\":[\"a\"]}"}` ← 带壳 JSON 字符串
 *
 * 形态不符（无 asset_ids / 非数组 / 非法 JSON / 元素非字符串）一律逐项跳过，
 * 不抛错。返回顺序 = asset_ids 写入顺序；**不去重**（去重由后端写侧负责）。
 *
 * ⚠️ 这里只是**读**兼容（展示用）；写侧只落 `{"asset_ids":[…]}` 一种形态，前端不写别的形态。
 *
 * @param value media 字段值
 * @returns asset id 序列（无有效 id 时返回空数组）
 */
export function mediaAssetIdsOf(value: unknown): string[] {
  if (!value || typeof value !== 'object') return []

  const obj = value as Record<string, unknown>
  let raw: unknown = obj['asset_ids']

  if (raw === undefined || raw === null) {
    // 主路径没有 asset_ids 时再看 {"value": …} 外壳（对象 / JSON 字符串两种形态）
    const inner = mediaInnerObjectOf(obj['value'])
    if (!inner) return []
    raw = inner['asset_ids']
  }

  if (!Array.isArray(raw)) return []

  const out: string[] = []
  for (const item of raw) {
    if (typeof item !== 'string') continue
    const id = item.trim()
    if (id !== '') out.push(id)
  }
  return out
}

/**
 * 取 `{"value": …}` 外壳里的内层对象（对象 / JSON 字符串两种形态）
 * @param inner 外壳值
 * @returns 内层对象，形态不符返回 null
 */
function mediaInnerObjectOf(inner: unknown): Record<string, unknown> | null {
  if (!inner) return null
  if (typeof inner === 'object' && !Array.isArray(inner)) return inner as Record<string, unknown>
  if (typeof inner === 'string') {
    try {
      const parsed: unknown = JSON.parse(inner)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed as Record<string, unknown>
      }
    } catch {
      return null
    }
  }
  return null
}

/**
 * 按需回填资源摘要
 *
 * 流程：过滤已缓存 / in-flight / 非法 id → 批内去重 → 按 100 分片 → 一次请求一批。
 *
 * 失败时静默降级（不 showError），`inflight` 在 finally 中清空，下次调用可重试。
 *
 * ⚠️ 调用方必须自行确认「该不该回退请求」（AC9：populate 已请求过时不要调用本函数）。
 *
 * @param ids 需要回填的 asset id 列表
 */
export async function ensureAssets(ids: string[]): Promise<void> {
  if (!Array.isArray(ids) || ids.length === 0) return

  const pending: string[] = []
  const seen = new Set<string>()

  for (const raw of ids) {
    if (typeof raw !== 'string') continue
    const id = raw.trim()
    // 非 UUID 形态 → 不发请求（后端也会跳过，避免整批 400）
    if (!UUID_RE.test(id)) continue
    // 已缓存 → 跳过；已发起请求 → 跳过；本批重复 → 跳过
    if (assetMap.value[id] || inflight.has(id) || seen.has(id)) continue
    seen.add(id)
    inflight.add(id)
    pending.push(id)
  }

  if (pending.length === 0) return

  try {
    for (let i = 0; i < pending.length; i += MAX_IDS_PER_REQUEST) {
      const chunk = pending.slice(i, i + MAX_IDS_PER_REQUEST)
      const res = await getAssetsByIds(chunk)
      const items = res?.data?.items ?? []
      for (const item of items) setAssetLabel(item)
    }
  } catch {
    // 静默失败：标签是装饰性信息，降级为 id 前 8 位展示，不打断用户操作
  } finally {
    for (const id of seen) inflight.delete(id)
  }
}

/**
 * 资源名列表 → 摘要文本（格式化规则的唯一实现点）
 *
 * 单条 → 名称；多条 → 前 `max` 条 + ` +N`；空 → `-`
 *
 * @param names 资源展示名列表
 * @param max 最多展示几条，默认 1
 */
export function formatAssetNames(names: string[], max = 1): string {
  const list = (names ?? []).filter((n) => typeof n === 'string' && n !== '')
  if (list.length === 0) return '-'
  const limit = max > 0 ? max : 1
  return list.length <= limit
    ? list.join(', ')
    : `${list.slice(0, limit).join(', ')} +${list.length - limit}`
}

/**
 * media 值 → 摘要文本（无组件场景：导出、日志、详情页纯文本）
 *
 * 只读**缓存**（不触发请求）：命中缓存用资源名，未命中降级 id 前 8 位。
 *
 * @param value 条目字段值（`{ asset_ids: [...] }`）
 * @param max 最多展示几条，默认 1
 */
export function summarizeMediaValue(value: unknown, max = 1): string {
  const ids = mediaAssetIdsOf(value)
  if (ids.length === 0) return '-'
  const names = ids.map((id) => {
    const hit = getAssetLabel(id)
    return hit ? assetDisplayName(hit) : fallbackAssetName(id)
  })
  return formatAssetNames(names, max)
}
