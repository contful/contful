// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * 资源删除被「引用保护」拦下（409）时的响应解析 —— **纯逻辑，无任何 import**。
 *
 * 后端契约（admin/internal/handler/asset.go handleAssetError → 409）：
 *
 *   资源删除被拦：{ code: 409, msg: "资源正被 N 处内容引用，无法删除",
 *                   data: { blocked: [{ asset_id, name, used_count }] } }
 *   文件夹被拦：  { code: 409, msg: "文件夹内有 N 个资源正被内容引用，无法删除",
 *                   data: { folder_id, blocked_count } }   ← 没有 blocked[]（数量可能很大）
 *
 * v1.9.2（A4）之前：media/List.vue 的删除 catch 只 showError(err.message) —— 只看到
 * 「无法删除」这一句，看不到**被哪几条内容引用**（用户无法自救）。这里把 409 的
 * data 解析出来交给 UI 展示。
 *
 * 为什么单独一个文件：本文件被 scripts/check-blocked-logic.mjs 用 tsc 单独编译后
 * require 进来做纯逻辑断言（与 scripts/check-scope-logic.mjs 同款）。**不要在这里加
 * import**（`@/utils/request` 之类的依赖链会把这个门禁拖脆）。
 */

/** 被内容引用的单个资源（后端 409 data.blocked[] 的一项） */
export interface BlockedRef {
  asset_id: string
  name: string
  used_count: number
}

/** 409 引用保护的解析结果 */
export interface BlockedInfo {
  /** 'assets' = 资源删除被拦（带 blocked[] 明细）；'folder' = 文件夹被拦（只有数量） */
  kind: 'assets' | 'folder'
  /** 被引用的资源明细（folder 形态下为空数组） */
  blocked: BlockedRef[]
  /** 文件夹形态下的被引用资源数（assets 形态下为 blocked 的条数） */
  blockedCount: number
  /** 文件夹形态下的 folder_id，其余为 null */
  folderId: string | null
  /** 后端给的可读文案（已含数量），前端直接展示 */
  message: string
}

/** isRecord 对象判定（排除 null / 数组） */
function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/** asString 非字符串一律回落到默认值 */
function asString(v: unknown, fallback = ''): string {
  return typeof v === 'string' ? v : fallback
}

/** asCount 非数字（或负数 / NaN）一律回落 0 */
function asCount(v: unknown): number {
  return typeof v === 'number' && Number.isFinite(v) && v > 0 ? v : 0
}

/**
 * 从 axios 错误里解析「引用保护 409」。
 *
 * @param err 任意被 catch 到的东西（通常是 AxiosError）
 * @returns 409 且带可展示信息时返回 BlockedInfo；其余一律 null（调用方回落通用报错）
 */
export function extractBlocked(err: unknown): BlockedInfo | null {
  if (!isRecord(err)) return null

  const response = err.response
  if (!isRecord(response)) return null

  const body = response.data
  if (!isRecord(body)) return null

  // 状态码双认：HTTP 409 或响应体 code=409（axios 的 status 在某些封装下会缺）
  const status = typeof response.status === 'number' ? response.status : 0
  const code = typeof body.code === 'number' ? body.code : 0
  if (status !== 409 && code !== 409) return null

  const payload = body.data
  if (!isRecord(payload)) return null

  const message = asString(body.msg) || asString(body.message)

  // 形态一：资源删除被拦 —— blocked[] 有明细
  const rawBlocked = payload.blocked
  if (Array.isArray(rawBlocked) && rawBlocked.length > 0) {
    const blocked: BlockedRef[] = rawBlocked.filter(isRecord).map((item) => ({
      asset_id: asString(item.asset_id),
      name: asString(item.name) || asString(item.asset_id),
      used_count: asCount(item.used_count),
    }))
    if (blocked.length > 0) {
      return {
        kind: 'assets',
        blocked,
        blockedCount: blocked.length,
        folderId: null,
        message,
      }
    }
  }

  // 形态二：文件夹删除被拦 —— 只有数量（不逐个列 blocked[]）
  const blockedCount = asCount(payload.blocked_count)
  if (blockedCount > 0) {
    return {
      kind: 'folder',
      blocked: [],
      blockedCount,
      folderId: asString(payload.folder_id) || null,
      message,
    }
  }

  // 409 但既没 blocked[] 也没 blocked_count：不是引用保护（或后端结构变了）→ 回落到通用报错
  return null
}
