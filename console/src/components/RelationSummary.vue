<script setup lang="ts">
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * relation 字段摘要渲染（v1.6.10）
 *
 * relation 字段的值形态为 `{ "refs": [ { "schema": "<schema UUID>", "id": "<entry UUID>" } ] }`，
 * 列表里直接 JSON.stringify 会显示成一坨原始结构，用户不可读。本组件把它渲染成：
 * - 单条 → 标题（未回填时降级 id 前 8 位）
 * - 多条 → 「作者A +2」（第 1 条 + 折叠数量），`max` 可配
 * - 空 → `-`（与 formatFieldValue 的 nullish 行为一致）
 * - hover 的 `title` 承载完整列表
 *
 * 标签来自模块级共享缓存（`composables/useRelationLabels`，与 `RelationInput.vue` 同一份）：
 * 列表已回填的 ref 在编辑弹窗里直接命中，0 请求。
 *
 * v1.7.0：调用方传入后端 `_resolved[fieldName]`（`resolved` prop）时，本组件直接用它
 * **预热**缓存（`prewarmRelationLabels`，同步、0 请求），完全不发起 `options?ids=` 回查；
 * 只有拿不到 `_resolved`（未请求 populate / 老响应 / 解析失败）才回退到回查路径。
 *
 * 注意：回填请求在 setup/watch 中发起，**不在 render（computed/模板）里做副作用**。
 */

import { computed, watch } from 'vue'
import {
  ensureRelationLabels,
  prewarmRelationLabels,
  summarizeRelationValue,
  type RelationRef,
} from '@/composables/useRelationLabels'
import type { EntryResolvedItem } from '@/api/entry'

/** relation 字段值 */
interface RelationValue {
  refs?: RelationRef[]
}

const props = withDefaults(
  defineProps<{
    /** relation 字段值：`{ refs: [{ schema, id }] }` */
    value?: RelationValue | null
    /**
     * 后端 `_resolved[fieldName]`（v1.7.0 契约，`EntryOptionItem[]`）。
     * 有值 → 0 请求（预热缓存）；无值/空数组 → 回退 `options?ids=`（老响应兼容）。
     */
    resolved?: EntryResolvedItem[] | null
    /** 最多展示几条标题，其余折叠为 ` +N`（默认 1：3 条即「作者A +2」） */
    max?: number
  }>(),
  { value: null, resolved: null, max: 1 },
)

/** 有效 ref（过滤脏数据），同时作为回填请求的输入 */
const refs = computed<RelationRef[]>(() =>
  (props.value?.refs ?? []).filter((r) => Boolean(r?.id)),
)

// ① 预热（同步、无网络）：后端已解析的摘要直接灌进共享缓存，
// 后续 summarizeRelationValue 读 labelMap 时自动命中 —— 文本计算与 RelationInput 零改动。
// 必须先于 ② 注册：immediate 的回调按注册顺序同步执行。
watch(
  () => props.resolved,
  (items) => {
    if (items?.length) prewarmRelationLabels(items)
  },
  { immediate: true, deep: true },
)

// ② 回退（仅在拿不到 `_resolved` 时）：setup 阶段发起回填（不在 render 里发请求）。
// 已缓存 / in-flight 的 ref 由 composable 内部跳过，重复渲染不会产生额外请求；
// 失败静默降级为 id 前 8 位（不弹错）。
//
// 判据刻意用 `props.resolved?.length` 而不是「labelMap 是否命中」：
// 这样「解析失败 / 跨站被过滤」的 ref 不会再去打一个必然空手而归的请求
// （同时让 AC4 的 options 请求计数稳定为 0）。
watch(
  refs,
  (list) => {
    if (!props.resolved?.length && list.length > 0) void ensureRelationLabels(list)
  },
  { immediate: true, deep: true },
)

/** 折叠后的摘要文本（复用 composable 的 summarizeRelationValue，保证与导出/日志同一套规则） */
const text = computed<string>(() => summarizeRelationValue(props.value, props.max))

/** 完整列表（hover 提示）：把上限放大到 refs 总数即得全部标题 */
const fullText = computed<string>(() =>
  summarizeRelationValue(props.value, Math.max(refs.value.length, 1)),
)

/** 空值不挂 title，避免出现无意义的 `title="-"` */
const hasRefs = computed<boolean>(() => refs.value.length > 0)
</script>

<template>
  <span class="relation-summary" :title="hasRefs ? fullText : undefined">{{ text }}</span>
</template>

<style scoped>
.relation-summary {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}
</style>
