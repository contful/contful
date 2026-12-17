<script setup lang="ts">
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * media 字段摘要渲染（v1.8.0）
 *
 * media 字段的值形态为 `{ "asset_ids": [ "<asset UUID>" ] }`（P0 单选也是 1 元素数组），
 * 列表里直接 JSON.stringify 会显示成一坨原始结构。本组件把它渲染成缩略图 + 资源名：
 * - 命中摘要 → 小缩略图（图片类）+ 资源名
 * - 多条 → 「封面.jpg +2」（第 1 条 + 折叠数量），`max` 可配（P1 多选接入点）
 * - **asset 已删** → 降级占位（「资源已删除」），不空白、不报错
 * - 空值 → `-`（与 formatFieldValue 的 nullish 行为一致）
 *
 * ── 摘要从哪来（AC9 的关键）──────────────────────────────────────────────────
 * ① 调用方传了 `resolved`（后端 `_resolved[fieldName]`，`asset_ids` 对应的 `AssetSummaryItem[]`）
 *    → 直接 `prewarmAssets` 灌进共享缓存（同步、**0 请求**），并优先用 `resolved` 渲染。
 * ② 只有「**没请求过** populate」时才回退 `GET /assets?ids=` 补齐摘要。
 *
 * ⚠️ 判据是 `populateRequested`（调用方是否已把该字段放进 `?populate=`），
 * **不是** `resolved?.length` —— asset 被删时 `_resolved` 为空是**合法结果**（后端不写空键），
 * 用长度判断会误回退、对每一条已删资源的记录都打一次 `/assets?ids=`（F28 / AC9 反例）。
 * 这正是 `RelationSummary.vue` 的已知缺陷（N-5），media 侧**不照抄**。
 *
 * 注意：回填请求在 watch 中发起，**不在 render（computed/模板）里做副作用**。
 */

import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  assetDisplayName,
  ensureAssets,
  formatAssetNames,
  getAssetLabel,
  mediaAssetIdsOf,
  prewarmAssets,
  type MediaValue,
} from '@/composables/useAssetLabels'
import type { EntryResolvedAsset } from '@/api/entry'

const { t } = useI18n()

const props = withDefaults(
  defineProps<{
    /** media 字段值：`{ asset_ids: ["<uuid>"] }` */
    value?: MediaValue | null
    /** 后端 `_resolved[fieldName]`（`AssetSummaryItem[]`），有值即 0 请求 */
    resolved?: EntryResolvedAsset[] | null
    /**
     * 调用方是否**已经**把该字段放进 `?populate=`。
     * 为 true 时不再回退 `/assets?ids=`（AC9：额外请求数必须为 0）。
     */
    populateRequested?: boolean
    /** 最多展示几条资源名，其余折叠为 ` +N`（默认 1） */
    max?: number
  }>(),
  { value: null, resolved: null, populateRequested: false, max: 1 },
)

/** 值里的 asset id 序列（去空、保序，读侧容错三种值形态） */
const ids = computed<string[]>(() => mediaAssetIdsOf(props.value))

// ① 预热（同步、无网络）：后端已解析的摘要直接灌进共享缓存，
// 后续 MediaInput 打开编辑弹窗时自动命中，不会再打 /assets?ids=（0 请求）。
watch(
  () => props.resolved,
  (items) => {
    if (items?.length) prewarmAssets(items)
  },
  { immediate: true },
)

/**
 * 回退触发键：**只有未请求过 populate** 且值里有 id 时才非空。
 *
 * 用字符串（而不是数组）做 watch 源，避免每帧新数组的身份变化触发无谓重跑。
 */
const fallbackKey = computed<string>(() =>
  props.populateRequested ? '' : ids.value.join(','),
)

// ② 回退（仅「未请求过 populate」）：setup 阶段发起回填（不在 render 里发请求）。
// 已缓存 / in-flight 的 id 由 composable 内部跳过，重复渲染不会产生额外请求；
// 失败静默降级为 id 前 8 位（不弹错）。
watch(
  fallbackKey,
  (key) => {
    if (!key) return
    void ensureAssets(key.split(','))
  },
  { immediate: true },
)

/** 可渲染的资源摘要：优先用后端 `_resolved`（保序），否则读共享缓存（getAssetLabel 内部读模块级 ref，天然响应式） */
const items = computed<EntryResolvedAsset[]>(() => {
  if (props.resolved?.length) return props.resolved
  return ids.value
    .map((id) => getAssetLabel(id))
    .filter((asset): asset is EntryResolvedAsset => Boolean(asset))
})

/** 是否有摘要可渲染 */
const hasItems = computed<boolean>(() => items.value.length > 0)

/** 值里有 id 但拿不到摘要 → asset 已删（或跨站被过滤）→ 降级占位 */
const degraded = computed<boolean>(() => ids.value.length > 0 && items.value.length === 0)

/** 首条资源的缩略图地址（图片类才给 img，其它类型走文件图标） */
const thumbSrc = computed<string>(() => {
  const first = items.value[0]
  if (!first) return ''
  if (first.thumbnail_url) return first.thumbnail_url
  const isImage = first.type === 'image' || (first.mime_type ?? '').startsWith('image/')
  return isImage ? first.url : ''
})

/** 摘要文本（折叠规则复用 composable 的 formatAssetNames，与导出/日志同一套） */
const text = computed<string>(() =>
  formatAssetNames(items.value.map((a) => assetDisplayName(a)), props.max),
)

/** hover 提示：完整资源名列表 */
const tooltip = computed<string | undefined>(() =>
  hasItems.value ? items.value.map((a) => assetDisplayName(a)).join(', ') : undefined,
)
</script>

<template>
  <span class="media-summary" :title="tooltip">
    <template v-if="hasItems">
      <img v-if="thumbSrc" class="media-summary-thumb" :src="thumbSrc" alt="" />
      <t-icon v-else name="image" size="16px" class="media-summary-icon" />
      <span class="media-summary-text">{{ text }}</span>
    </template>
    <span v-else-if="degraded" class="media-summary-degraded">{{ t('mediaInput.assetDeleted') }}</span>
    <span v-else class="media-summary-empty">-</span>
  </span>
</template>

<style scoped>
.media-summary {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  vertical-align: bottom;
}

.media-summary-thumb {
  width: 24px;
  height: 24px;
  flex-shrink: 0;
  object-fit: cover;
  border-radius: 4px;
  background: var(--td-bg-color-container, #f3f3f3);
  border: 1px solid var(--td-component-stroke, #dcdcdc);
}

.media-summary-icon {
  flex-shrink: 0;
  color: var(--td-text-color-secondary, #999);
}

.media-summary-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.media-summary-degraded {
  color: var(--td-text-color-disabled, #bbb);
  font-style: italic;
}

.media-summary-empty {
  color: var(--td-text-color-placeholder, #bbb);
}
</style>
