<script setup lang="ts">
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * 媒体选择器（v1.8.0）
 *
 * 从媒体库（`GET /assets`）挑一个（P0 单选）资源回填给 `MediaInput.vue`。
 *
 * 契约：
 * - **不新增后端接口**：列表复用 `GET /assets`（分页 / keyword / type 过滤），选中即把
 *   `AssetResponse` 交给调用方（调用方负责 `setAssetLabel` 写缓存，避免二次请求）；
 * - 类型白名单来自字段配置 `config.media.asset_types`（空 = 不限），映射成 `type` 查询参数
 *   （单个时直接传，多个时后端只支持单值 → 本地过滤，见 `visibleAssets`）；
 * - **403 显式提示**（`mediaPicker.noPermission`）：能填条目但没有 `asset:read` 权限时
 *   不能静默空白（R-10）；
 * - 其它异常 → `mediaPicker.loadFailed` + 可重试。
 */

import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ASSET_TYPES, listAssets, type AssetResponse, type AssetType } from '@/api/asset'

const { t } = useI18n()

const props = withDefaults(
  defineProps<{
    /** 是否可见（`v-model:visible`） */
    visible: boolean
    /** 允许的资源类型白名单（空数组 = 不限） */
    assetTypes?: string[]
    /** 是否多选（P0 恒 false；为 true 时多选呈勾选态并批量确认） */
    multiple?: boolean
    /** 已选中的 asset id（用于高亮） */
    selectedIds?: string[]
  }>(),
  { assetTypes: () => [], multiple: false, selectedIds: () => [] },
)

const emit = defineEmits<{
  'update:visible': [value: boolean]
  select: [assets: AssetResponse[]]
}>()

/** 每页条数（弹窗内网格，12 条一屏） */
const PAGE_SIZE = 12

// ── 查询状态 ─────────────────────────────────────────────────────────────────

const keyword = ref('')
const typeFilter = ref<string>('')
const page = ref(1)
const total = ref(0)
const assets = ref<AssetResponse[]>([])
const loading = ref(false)
const forbidden = ref(false)
const loadFailed = ref(false)

/** 多选态的勾选集合（单选态不用） */
const picked = ref<Record<string, AssetResponse>>({})

/** 白名单（过滤掉非法取值，只认 ASSET_TYPES 里的） */
const allowedTypes = computed<AssetType[]>(() =>
  props.assetTypes.filter((item): item is AssetType =>
    (ASSET_TYPES as readonly string[]).includes(item),
  ),
)

/** 类型下拉选项：白名单有值时只列白名单，否则列全部 */
const typeOptions = computed<AssetType[]>(() =>
  allowedTypes.value.length > 0 ? allowedTypes.value : [...ASSET_TYPES],
)

/**
 * 传给后端的 `type` 过滤（后端只支持单值）：
 * - 用户在下拉里选了类型 → 用选中的（下拉只列白名单内的值，必然合规）；
 * - 白名单恰好只有 1 个类型 → 直接用白名单那一个（此时下拉不渲染）；
 * - 否则不传，由 `visibleAssets` 本地按白名单过滤。
 */
const serverTypeParam = computed<AssetType | undefined>(() => {
  if (typeFilter.value) return typeFilter.value as AssetType
  return allowedTypes.value.length === 1 ? allowedTypes.value[0] : undefined
})

/**
 * 可见资源：白名单 >1 个类型时做本地过滤（后端不传 type，分页仍是后端总数），
 * 其余情况与后端结果一致。
 */
const visibleAssets = computed<AssetResponse[]>(() => {
  if (allowedTypes.value.length <= 1) return assets.value
  const allowed = new Set<string>(allowedTypes.value)
  return assets.value.filter((asset) => allowed.has(asset.type))
})

const totalPages = computed<number>(() =>
  Math.max(1, Math.ceil(total.value / PAGE_SIZE)),
)

const pickedCount = computed<number>(() => Object.keys(picked.value).length)

/** 资源是否为图片（决定缩略图 vs 文件图标） */
function isImageAsset(asset: AssetResponse): boolean {
  return asset.type === 'image' || (asset.mime_type ?? '').startsWith('image/')
}

/** 资源预览图地址：缩略图优先，图片类回落原图 */
function previewSrc(asset: AssetResponse): string {
  if (asset.thumbnail_url) return asset.thumbnail_url
  return isImageAsset(asset) ? asset.url : ''
}

/** 是否已在选集中（高亮 + 勾选态） */
function isPicked(asset: AssetResponse): boolean {
  if (picked.value[asset.id]) return true
  return props.selectedIds.includes(asset.id)
}

// ── 数据加载 ─────────────────────────────────────────────────────────────────

/**
 * 加载资源列表（静默吞错：403 与其它错误分别落到 forbidden / loadFailed）
 */
async function loadAssets(): Promise<void> {
  loading.value = true
  forbidden.value = false
  loadFailed.value = false
  try {
    const res = await listAssets({
      page: page.value,
      page_size: PAGE_SIZE,
      keyword: keyword.value.trim() || undefined,
      type: serverTypeParam.value,
    })
    assets.value = res?.data?.items ?? []
    total.value = res?.data?.total ?? 0
  } catch (error) {
    const status = (error as { response?: { status?: number } })?.response?.status
    if (status === 403) {
      forbidden.value = true
    } else {
      loadFailed.value = true
    }
    assets.value = []
    total.value = 0
  } finally {
    loading.value = false
  }
}

/** 重新加载（搜索 / 切页 / 重试） */
function reload(): void {
  void loadAssets()
}

function prevPage(): void {
  if (page.value <= 1) return
  page.value -= 1
  reload()
}

function nextPage(): void {
  if (page.value >= totalPages.value) return
  page.value += 1
  reload()
}

/** 关键词搜索：回到第 1 页再查 */
function search(): void {
  page.value = 1
  reload()
}

// ── 选择逻辑 ─────────────────────────────────────────────────────────────────

/**
 * 点击资源卡片
 * @param asset 被点击的资源
 */
function togglePick(asset: AssetResponse): void {
  if (props.multiple) {
    const next = { ...picked.value }
    if (next[asset.id]) {
      delete next[asset.id]
    } else {
      next[asset.id] = asset
    }
    picked.value = next
    return
  }
  // 单选：立即确认并关闭
  emit('select', [asset])
  close()
}

/** 确认选择（仅多选态走这里） */
function confirm(): void {
  emit('select', Object.values(picked.value))
  close()
}

/** 关闭弹窗（清掉多选勾选态，避免下次打开还带着上次的选择） */
function close(): void {
  picked.value = {}
  emit('update:visible', false)
}

// ── 生命周期 ─────────────────────────────────────────────────────────────────

// 打开即加载（每次打开都刷新，避免刚上传的资源看不到）；关闭时清理勾选态
watch(
  () => props.visible,
  (open) => {
    if (!open) {
      picked.value = {}
      return
    }
    page.value = 1
    keyword.value = ''
    typeFilter.value = ''
    reload()
  },
)

// 白名单只剩 1 个类型时，类型下拉无意义 → 同步成该类型（后端已按它过滤）
watch(
  allowedTypes,
  (types) => {
    if (types.length === 1) typeFilter.value = ''
  },
  { immediate: true },
)
</script>

<template>
  <t-dialog
    :visible="visible"
    :header="t('mediaPicker.title')"
    :width="720"
    :close-on-overlay-click="true"
    :destroy-on-close="false"
    :footer="false"
    @close="close"
  >
    <div class="media-picker">
      <!-- 工具栏 -->
      <div class="picker-toolbar">
        <t-input
          v-model="keyword"
          :placeholder="t('mediaPicker.searchPlaceholder')"
          size="small"
          clearable
          class="picker-search"
          @enter="search"
          @clear="search"
        >
          <template #prefixIcon><t-icon name="search" /></template>
        </t-input>

        <t-select
          v-if="typeOptions.length > 1"
          v-model="typeFilter"
          size="small"
          clearable
          class="picker-type"
          :placeholder="t('media.allTypes')"
          @change="search"
        >
          <t-option value="" :label="t('media.allTypes')" />
          <t-option
            v-for="type in typeOptions"
            :key="type"
            :value="type"
            :label="t(`mediaInput.assetTypes.${type}`)"
          />
        </t-select>

        <t-button size="small" variant="outline" :loading="loading" @click="search">
          {{ t('media.searchBtn') }}
        </t-button>
      </div>

      <!-- 403：无媒体库读权限（不静默空白） -->
      <t-alert
        v-if="forbidden"
        theme="warning"
        :message="t('mediaPicker.noPermission')"
        class="picker-alert"
      />

      <!-- 其它加载失败 -->
      <t-alert
        v-else-if="loadFailed"
        theme="error"
        :message="t('mediaPicker.loadFailed')"
        class="picker-alert"
      >
        <template #operation>
          <t-button size="small" variant="text" @click="reload">{{ t('common.refresh') }}</t-button>
        </template>
      </t-alert>

      <!-- 资源网格 -->
      <div class="picker-body">
        <div v-if="loading" class="picker-status">
          <t-loading size="small" />
          <span>{{ t('common.loading') }}</span>
        </div>

        <div v-else-if="forbidden || loadFailed" class="picker-status picker-status--empty">
          <!-- 错误信息已在上方 alert 展示，这里只占位保持弹窗高度稳定 -->
        </div>

        <div v-else-if="visibleAssets.length === 0" class="picker-status picker-status--empty">
          <t-icon name="image" size="32px" style="opacity: 0.3" />
          <span>{{ keyword.trim() ? t('mediaPicker.empty') : t('mediaPicker.noAssets') }}</span>
        </div>

        <div v-else class="picker-grid">
          <div
            v-for="asset in visibleAssets"
            :key="asset.id"
            class="picker-card"
            :class="{ 'is-picked': isPicked(asset) }"
            :title="asset.name"
            @click="togglePick(asset)"
          >
            <div class="picker-preview">
              <img v-if="previewSrc(asset)" :src="previewSrc(asset)" :alt="asset.name" />
              <t-icon v-else name="file" size="28px" class="picker-file-icon" />
            </div>
            <div class="picker-meta">
              <span class="picker-name">{{ asset.name }}</span>
              <span class="picker-type-label">{{ t(`mediaInput.assetTypes.${asset.type}`) }}</span>
            </div>
            <div v-if="isPicked(asset)" class="picker-badge">
              <t-icon name="check" size="14px" />
            </div>
          </div>
        </div>
      </div>

      <!-- 底部分页 + 确认 -->
      <div class="picker-footer">
        <div class="picker-pager">
          <t-button
            size="small"
            variant="text"
            :disabled="page <= 1 || loading"
            @click="prevPage"
          >
            {{ t('media.prevPage') }}
          </t-button>
          <span class="picker-page-info">{{ t('media.pageOf', { total }) }}</span>
          <t-button
            size="small"
            variant="text"
            :disabled="page >= totalPages || loading"
            @click="nextPage"
          >
            {{ t('media.nextPage') }}
          </t-button>
        </div>

        <div class="picker-actions">
          <span v-if="multiple" class="picker-picked-count">
            {{ t('mediaPicker.selectedCount', { count: pickedCount }) }}
          </span>
          <t-button size="small" @click="close">{{ t('common.cancel') }}</t-button>
          <t-button v-if="multiple" size="small" theme="primary" @click="confirm">
            {{ t('common.confirm') }}
          </t-button>
        </div>
      </div>
    </div>
  </t-dialog>
</template>

<style scoped>
.media-picker {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.picker-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
}

.picker-search {
  flex: 1;
  min-width: 180px;
}

.picker-type {
  width: 140px;
}

.picker-alert {
  margin: 0;
}

.picker-body {
  min-height: 260px;
}

.picker-status {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 48px 0;
  color: var(--td-text-color-secondary, #999);
  font-size: 13px;
}

.picker-status--empty {
  min-height: 220px;
}

.picker-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  max-height: 340px;
  overflow-y: auto;
  padding: 2px;
}

.picker-card {
  position: relative;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--td-component-stroke, #dcdcdc);
  border-radius: 8px;
  overflow: hidden;
  cursor: pointer;
  background: var(--td-bg-color-container, #fff);
  transition: border-color 0.15s, box-shadow 0.15s;
}

.picker-card:hover {
  border-color: var(--td-brand-color, #0052d9);
  box-shadow: var(--td-shadow-1, 0 2px 8px rgba(0, 0, 0, 0.08));
}

.picker-card.is-picked {
  border-color: var(--td-brand-color, #0052d9);
  box-shadow: 0 0 0 1px var(--td-brand-color, #0052d9) inset;
}

.picker-preview {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 84px;
  background: var(--td-bg-color-secondarycontainer, #f3f3f3);
}

.picker-preview img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.picker-file-icon {
  color: var(--td-text-color-secondary, #999);
}

.picker-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
}

.picker-name {
  font-size: 12px;
  color: var(--td-text-color-primary, #333);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.picker-type-label {
  font-size: 11px;
  color: var(--td-text-color-secondary, #999);
}

.picker-badge {
  position: absolute;
  top: 6px;
  right: 6px;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border-radius: 50%;
  background: var(--td-brand-color, #0052d9);
  color: #fff;
}

.picker-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding-top: 8px;
  border-top: 1px solid var(--td-component-stroke, #eee);
}

.picker-pager {
  display: flex;
  align-items: center;
  gap: 4px;
}

.picker-page-info {
  font-size: 12px;
  color: var(--td-text-color-secondary, #999);
}

.picker-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.picker-picked-count {
  font-size: 12px;
  color: var(--td-text-color-secondary, #999);
}
</style>
