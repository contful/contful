<script setup lang="ts">
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * media 字段编辑器（v1.8.0）
 *
 * 值形态：`{ asset_ids: ["<asset UUID>"] }`（P0 单选也是数组，写侧硬限 1）。
 *
 * 职责：
 * - 展示已选资源（缩略图 / 文件图标 + 资源名 + 类型），数据来自共享缓存
 *   （`composables/useAssetLabels`）：编辑弹窗打开前列表已 populate / 已回查 → 0 请求命中；
 * - 「选择资源」按钮打开 `MediaPicker.vue`，选中即写缓存 + 回填 `asset_ids`；
 * - 可清空（值变成 `{ asset_ids: [] }`，非必填字段保存时后端按「清空」处理，AC2）；
 * - 值里有 id 但摘要拿不到（asset 已删 / 跨站）→ 降级占位，不空白也不报错（AC4）。
 *
 * 多选：`config.media.multiple` 已存但 P0 写侧硬限 1（后端 400），因此这里**恒按单选**渲染，
 * 并在配置为 multiple 时给出提示（避免用户以为能存多个却被后端拒绝）。
 */

import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { mediaConfigOf, type MediaConfig } from '@/api/schema'
import type { AssetResponse } from '@/api/asset'
import MediaPicker from '@/components/MediaPicker.vue'
import {
  assetDisplayName,
  ensureAssets,
  fallbackAssetName,
  getAssetLabel,
  mediaAssetIdsOf,
  setAssetLabel,
  type MediaValue,
} from '@/composables/useAssetLabels'

const { t } = useI18n()

const props = withDefaults(
  defineProps<{
    /** media 字段值：`{ asset_ids: ["<uuid>"] }` */
    modelValue?: MediaValue | null
    /** 字段对象（只读 `config.media`） */
    field?: { config?: Record<string, any> } | null
    /** 禁用态 */
    disabled?: boolean
  }>(),
  { modelValue: () => ({ asset_ids: [] }), field: null, disabled: false },
)

const emit = defineEmits<{
  'update:modelValue': [value: MediaValue]
}>()

/** media 字段配置（宽容解析，缺省即零值） */
const mediaConfig = computed<Required<MediaConfig>>(() =>
  mediaConfigOf(props.field?.config ?? null),
)

/** 允许的资源类型白名单（空 = 不限） */
const allowedTypes = computed<string[]>(() => mediaConfig.value.asset_types ?? [])

/** P0 恒单选：写侧硬限 1，多选配置只做提示（不放大可选数量） */
const multipleConfigOnly = computed<boolean>(() => mediaConfig.value.multiple === true)

/** 当前值里的 asset id（去空保序） */
const ids = computed<string[]>(() => mediaAssetIdsOf(props.modelValue))

/**
 * 已选资源摘要：读共享缓存（0 请求路径）；未命中时用 id 前 8 位占位。
 */
const selected = computed<Array<{ id: string; name: string; thumb: string; type: string }>>(() =>
  ids.value.map((id) => {
    const hit = getAssetLabel(id)
    if (!hit) {
      return { id, name: fallbackAssetName(id), thumb: '', type: '' }
    }
    const isImage = hit.type === 'image' || (hit.mime_type ?? '').startsWith('image/')
    const thumb = hit.thumbnail_url || (isImage ? hit.url : '')
    return { id, name: assetDisplayName(hit), thumb, type: hit.type }
  }),
)

/** 有 id 但拿不到摘要（asset 已删 / 跨站）→ 降级提示 */
const hasMissingAsset = computed<boolean>(() =>
  ids.value.some((id) => !getAssetLabel(id)),
)

// 编辑态回填：缓存未命中时按需回查（已缓存 / in-flight 由 composable 内部跳过）。
// 编辑弹窗若已带 `?populate=`，调用方会先 prewarmAssets → 这里 0 请求。
watch(
  ids,
  (list) => {
    if (list.length > 0) void ensureAssets(list)
  },
  { immediate: true },
)

// ── 选择器 ───────────────────────────────────────────────────────────────────

const pickerVisible = ref(false)

function openPicker(): void {
  if (props.disabled) return
  pickerVisible.value = true
}

/**
 * 选择器确认回调
 *
 * P0 单选：只取第 1 个（即便调用方打开了多选，也按单选落值，避免后端 400）。
 *
 * @param assets 选中的资源
 */
function handlePicked(assets: AssetResponse[]): void {
  const first = assets[0]
  if (!first?.id) return
  // 选中即写缓存：回填后立刻能渲染资源名/缩略图，且不再回查（0 请求）
  setAssetLabel({
    id: first.id,
    type: first.type,
    name: first.name,
    original_name: first.original_name,
    url: first.url,
    thumbnail_url: first.thumbnail_url,
    mime_type: first.mime_type,
    size: first.size,
    width: first.width,
    height: first.height,
    alt: first.alt,
    title: first.title,
  })
  pickerVisible.value = false
  emit('update:modelValue', { asset_ids: [first.id] })
}

/** 清空选择（非必填字段可保存，AC2） */
function clearSelection(): void {
  if (props.disabled) return
  emit('update:modelValue', { asset_ids: [] })
}
</script>

<template>
  <div class="media-input" :class="{ 'is-disabled': disabled }">
    <!-- 已选资源 -->
    <div v-if="selected.length > 0" class="media-input-selected">
      <div v-for="item in selected" :key="item.id" class="media-input-chip">
        <img v-if="item.thumb" class="media-input-thumb" :src="item.thumb" :alt="item.name" />
        <t-icon v-else name="image" size="18px" class="media-input-icon" />
        <span class="media-input-name" :title="item.name">{{ item.name }}</span>
        <t-button
          v-if="!disabled"
          variant="text"
          size="small"
          class="media-input-remove"
          :title="t('mediaInput.remove')"
          @click="clearSelection"
        >
          <t-icon name="close" size="14px" />
        </t-button>
      </div>
    </div>

    <!-- 空态 / 降级占位 -->
    <div v-else class="media-input-empty">
      {{ t('mediaInput.empty') }}
    </div>

    <div class="media-input-actions">
      <t-button size="small" variant="outline" :disabled="disabled" @click="openPicker">
        <template #icon><t-icon name="image" /></template>
        {{ ids.length > 0 ? t('mediaInput.change') : t('mediaInput.select') }}
      </t-button>
      <t-button
        v-if="ids.length > 0"
        size="small"
        variant="text"
        :disabled="disabled"
        @click="clearSelection"
      >
        {{ t('mediaInput.remove') }}
      </t-button>
      <span v-if="hasMissingAsset" class="media-input-warning">
        {{ t('mediaInput.assetDeleted') }}
      </span>
    </div>

    <!-- P0 单选提示（config.media.multiple=true 时说明当前只支持单选） -->
    <p v-if="multipleConfigOnly" class="media-input-hint">
      {{ t('mediaInput.notSupportedMultiple') }}
    </p>

    <MediaPicker
      v-model:visible="pickerVisible"
      :asset-types="allowedTypes"
      :multiple="false"
      :selected-ids="ids"
      @select="handlePicked"
    />
  </div>
</template>

<style scoped>
.media-input {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.media-input.is-disabled {
  opacity: 0.6;
  pointer-events: none;
}

.media-input-selected {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.media-input-chip {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: 100%;
  padding: 4px 8px;
  background: var(--td-bg-color-container, #f3f3f3);
  border: 1px solid var(--td-component-stroke, #dcdcdc);
  border-radius: var(--td-radius-default, 3px);
}

.media-input-thumb {
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  object-fit: cover;
  border-radius: 3px;
}

.media-input-icon {
  flex-shrink: 0;
  color: var(--td-text-color-secondary, #999);
}

.media-input-name {
  min-width: 0;
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 13px;
  color: var(--td-text-color-primary, #333);
}

.media-input-remove {
  flex-shrink: 0;
}

.media-input-empty {
  padding: 8px 10px;
  border: 1px dashed var(--td-component-stroke, #dcdcdc);
  border-radius: var(--td-radius-default, 3px);
  font-size: 13px;
  color: var(--td-text-color-placeholder, #bbb);
}

.media-input-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.media-input-warning {
  font-size: 12px;
  color: var(--td-warning-color, #e37318);
}

.media-input-hint {
  margin: 0;
  font-size: 12px;
  color: var(--td-text-color-secondary, #999);
}
</style>
