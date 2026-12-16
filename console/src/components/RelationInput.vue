<script setup lang="ts">
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import { ref, watch, computed, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { getEntryOptions, type EntryOptionItem } from '@/api/entry'
import {
  ensureRelationLabels,
  fallbackLabel,
  getRelationLabel,
  relationKey,
  setRelationLabel,
  type RelationRef,
} from '@/composables/useRelationLabels'

const { t } = useI18n()

// ── Types ────────────────────────────────────────────────────────────────────

interface RelationConfig {
  target_schemas: string[]
  multiple: boolean
}

interface Props {
  modelValue: Array<{ schema: string; id: string }>
  field: { config?: { relation?: RelationConfig } }
  disabled?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  modelValue: () => [],
  disabled: false,
})

const emit = defineEmits<{
  'update:modelValue': [value: Array<{ schema: string; id: string }>]
}>()

// ── Config ───────────────────────────────────────────────────────────────────

const relationConfig = computed<RelationConfig>(() => {
  return props.field?.config?.relation || { target_schemas: [], multiple: false }
})

const targetSchemas = computed(() => relationConfig.value.target_schemas || [])
const multiple = computed(() => relationConfig.value.multiple || false)

// ── Schema Colors ────────────────────────────────────────────────────────────

const schemaColors = ['primary', 'success', 'warning', 'danger', 'purple', 'cyan']

function getSchemaColor(schemaId: string): string {
  const idx = targetSchemas.value.indexOf(schemaId)
  if (idx < 0) return 'default'
  return schemaColors[idx % schemaColors.length]
}

// ── Selected Entry Labels ────────────────────────────────────────────────────
// 标签来自模块级共享缓存（composables/useRelationLabels）：
// - 搜索选中时由 setRelationLabel 写入（零额外请求）；
// - 编辑态已有的 refs 由下方 watch 触发批量回查（跨 schema 一次请求）；
// - 未 resolve 时降级展示 id 前 8 位（不显示完整 UUID）。

function getSelectedDisplay(ref: RelationRef): { schema_name: string; title: string } {
  const hit = getRelationLabel(ref)
  return hit
    ? { schema_name: hit.schema_name, title: hit.title }
    : { schema_name: '', title: fallbackLabel(ref) }
}

// 挂载即回填（编辑态：已有 modelValue 的 refs）；deep 覆盖「外部重置表单」场景
watch(
  () => props.modelValue,
  (refs) => {
    if (refs?.length) void ensureRelationLabels(refs as RelationRef[])
  },
  { immediate: true, deep: true },
)

// ── Search State ─────────────────────────────────────────────────────────────

const keyword = ref('')
const options = ref<EntryOptionItem[]>([])
const searching = ref(false)
const popupVisible = ref(false)
let debounceTimer: ReturnType<typeof setTimeout> | null = null

function doSearch(): void {
  if (debounceTimer) clearTimeout(debounceTimer)

  if (!keyword.value.trim()) {
    options.value = []
    popupVisible.value = false
    return
  }

  debounceTimer = setTimeout(async () => {
    const term = keyword.value.trim()
    if (!term) return

    searching.value = true
    try {
      const res = await getEntryOptions({
        schema_id: targetSchemas.value.join(','),
        search: term,
      })
      options.value = res.data?.items || []
      // Show popup if there are results (or keep it open while searching)
      popupVisible.value = options.value.length > 0
    } catch {
      options.value = []
      popupVisible.value = false
    } finally {
      searching.value = false
    }
  }, 300)
}

watch(keyword, () => {
  doSearch()
})

// ── Selection Logic ──────────────────────────────────────────────────────────

function isSelected(item: EntryOptionItem): boolean {
  return props.modelValue.some(
    (v) => v.schema === item.schema_id && v.id === item.id,
  )
}

function selectOption(item: EntryOptionItem): void {
  setRelationLabel(item)
  const ref = { schema: item.schema_id, id: item.id }

  if (multiple.value) {
    if (isSelected(item)) {
      // Deselect: remove from modelValue
      emit(
        'update:modelValue',
        props.modelValue.filter(
          (v) => !(v.schema === item.schema_id && v.id === item.id),
        ),
      )
    } else {
      // Select: append to modelValue
      emit('update:modelValue', [...props.modelValue, ref])
    }
    // Keep popup open for multi-select
  } else {
    // Single select: replace modelValue and close popup
    emit('update:modelValue', [ref])
    closePopup()
  }
}

function removeOption(ref: { schema: string; id: string }): void {
  emit(
    'update:modelValue',
    props.modelValue.filter(
      (v) => !(v.schema === ref.schema && v.id === ref.id),
    ),
  )
}

// ── Popup Control ────────────────────────────────────────────────────────────

function openPopup(): void {
  if (props.disabled) return
  if (keyword.value.trim() && options.value.length > 0) {
    popupVisible.value = true
  }
}

function closePopup(): void {
  popupVisible.value = false
  keyword.value = ''
}

// ── Grouped Options (for rendering in popup) ─────────────────────────────────

interface GroupedOption {
  schema_id: string
  title: string
  items: EntryOptionItem[]
}

const groupedOptions = computed<GroupedOption[]>(() => {
  const groups = new Map<string, EntryOptionItem[]>()

  // For multi-select, hide already selected items from the list
  let filtered = options.value
  if (multiple.value) {
    filtered = options.value.filter((item) => !isSelected(item))
  }

  for (const item of filtered) {
    const key = item.schema_id
    if (!groups.has(key)) {
      groups.set(key, [])
    }
    groups.get(key)!.push(item)
  }

  return Array.from(groups.entries()).map(([schema_id, items]) => ({
    schema_id,
    title: items[0]?.schema_name || schema_id,
    items,
  }))
})

// ── Cleanup ──────────────────────────────────────────────────────────────────

onUnmounted(() => {
  if (debounceTimer) clearTimeout(debounceTimer)
})
</script>

<template>
  <t-popup
    v-model:visible="popupVisible"
    trigger="click"
    placement="bottom-left"
    :overlay-style="{ padding: 0 }"
    :disabled="disabled"
    :destroy-on-close="false"
  >
    <div class="relation-input" :class="{ 'is-disabled': disabled }">
      <!-- Selected items display area -->
      <div v-if="props.modelValue.length > 0" class="selected-area">
        <!-- Single-select: one chip -->
        <template v-if="!multiple">
          <t-tag
            theme="primary"
            variant="light"
            :closable="!disabled"
            @close="removeOption(props.modelValue[0])"
          >
            <template v-if="getSelectedDisplay(props.modelValue[0]).schema_name">
              [{{ getSelectedDisplay(props.modelValue[0]).schema_name }}]
            </template>
            {{ getSelectedDisplay(props.modelValue[0]).title }}
          </t-tag>
        </template>

        <!-- Multi-select: tag list -->
        <template v-else>
          <t-tag
            v-for="ref in props.modelValue"
            :key="relationKey(ref)"
            :theme="(getSchemaColor(ref.schema) as any)"
            variant="light"
            :closable="!disabled"
            @close="removeOption(ref)"
          >
            <template v-if="getSelectedDisplay(ref).schema_name">
              [{{ getSelectedDisplay(ref).schema_name }}]
            </template>
            {{ getSelectedDisplay(ref).title }}
          </t-tag>
        </template>
      </div>

      <!-- Search input -->
      <t-input
        v-model="keyword"
        :placeholder="t('fields.searchEntries')"
        :disabled="disabled"
        clearable
        class="relation-search-input"
        @focus="openPopup"
        @clear="closePopup"
      >
        <template #prefix-icon>
          <t-icon name="search" />
        </template>
      </t-input>
    </div>

    <template #content>
      <div class="relation-popup-content">
        <!-- Loading state -->
        <div v-if="searching" class="popup-status">
          <t-loading size="small" />
          <span class="popup-status-text">{{ t('common.loading') }}</span>
        </div>

        <!-- Empty state -->
        <div
          v-else-if="groupedOptions.length === 0 && keyword.trim()"
          class="popup-status"
        >
          <span class="popup-empty-text">{{ t('fields.noMatch') }}</span>
        </div>

        <!-- Options grouped by schema -->
        <div v-else class="popup-options">
          <div
            v-for="group in groupedOptions"
            :key="group.schema_id"
            class="option-group"
          >
            <div class="group-header">
              <t-tag
                :theme="(getSchemaColor(group.schema_id) as any)"
                size="small"
                variant="light"
              >
                {{ group.title }}
              </t-tag>
            </div>
            <div
              v-for="item in group.items"
              :key="item.id"
              class="option-item"
              :class="{ 'is-selected': isSelected(item) }"
              @mousedown.prevent="selectOption(item)"
            >
              <span class="option-title">{{ item.title }}</span>
              <t-icon
                v-if="isSelected(item)"
                name="check"
                size="16px"
                class="option-check"
              />
            </div>
          </div>
        </div>
      </div>
    </template>
  </t-popup>
</template>

<style scoped>
.relation-input {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.relation-input.is-disabled {
  opacity: 0.6;
  pointer-events: none;
}

/* ── Selected area ────────────────────────────────────────── */

.selected-area {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
  padding: 4px 8px;
  background: var(--td-bg-color-container, #f3f3f3);
  border-radius: var(--td-radius-default, 3px);
  border: 1px solid var(--td-component-stroke, #dcdcdc);
  min-height: 32px;
}

/* ── Popup Content ────────────────────────────────────────── */

.relation-popup-content {
  max-height: 320px;
  overflow-y: auto;
  background: var(--td-bg-color-container, #fff);
  border-radius: var(--td-radius-medium, 6px);
  box-shadow: var(--td-shadow-2, 0 4px 12px rgba(0, 0, 0, 0.1));
  min-width: 260px;
}

.popup-status {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 16px 12px;
  color: var(--td-text-color-secondary, #999);
  font-size: 13px;
}

.popup-empty-text {
  color: var(--td-text-color-placeholder, #bbb);
}

.popup-options {
  padding: 4px 0;
}

/* ── Option Groups ────────────────────────────────────────── */

.option-group {
  border-bottom: 1px solid var(--td-component-stroke, #eee);
}

.option-group:last-child {
  border-bottom: none;
}

.group-header {
  padding: 6px 12px 2px;
}

/* ── Option Items ─────────────────────────────────────────── */

.option-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 12px;
  cursor: pointer;
  transition: background 0.15s;
  font-size: 14px;
  color: var(--td-text-color-primary, #333);
}

.option-item:hover {
  background: var(--td-bg-color-container-hover, #f0f0f0);
}

.option-item.is-selected {
  background: var(--td-brand-color-light, #ecf2fe);
  color: var(--td-brand-color, #0052d9);
}

.option-title {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.option-check {
  color: var(--td-brand-color, #0052d9);
  flex-shrink: 0;
  margin-left: 8px;
}
</style>
