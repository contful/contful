// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import request from '@/utils/request'

// ============ Types ============

export type TokenStatus = 'active' | 'expired' | 'revoked'

export type ApiToken = APITokenResponse

// ============ Scope（v1.9，arch §3.1 契约的唯一事实源在 admin/internal/model/scope.go） ============
//
// ⚠️ SCOPE_LOGIC_BEGIN / SCOPE_LOGIC_END 之间的区块是**自包含纯逻辑**（无 import、
// 无副作用），`console/scripts/check-scope-logic.mjs` 会原样抽出这段单独编译并断言。
// 往里加东西时不要引入 import（否则 CI 的门禁脚本取不到依赖）—— 需要外部依赖的
// 就放到 END 之后。
//
// scope 契约在仓库里有三份副本（物理上无法互相 import）：admin（事实源）、
// openapi（scope_parity_test.go 守）、本文件（check-scope-logic.mjs 守）。

// ==== SCOPE_LOGIC_BEGIN ====
/** 权限范围枚举。顺序即服务端规范化后的固定排序（ScopeOrder）。 */
export type TokenScope =
  | 'read'
  | 'write_draft'
  | 'publish'
  | 'delete'
  | 'schema_write'

/** 规范化的固定排序（与 admin model.ScopeOrder 一致）。 */
export const SCOPE_ORDER: TokenScope[] = [
  'read',
  'write_draft',
  'publish',
  'delete',
  'schema_write',
]

/** 4 个基础 scope（展示在 scope 区块，`schema_write` 除外）。 */
export const BASIC_SCOPES: TokenScope[] = ['read', 'write_draft', 'publish', 'delete']

/** 写类 scope：含任一个都自动补 `read`（服务端规范化 + 前端 UI 同步，arch §3.1）。 */
export const WRITE_SCOPES: TokenScope[] = ['write_draft', 'publish', 'delete', 'schema_write']

/** 高危 scope：勾选前需二次确认（`delete` / `schema_write`）。 */
export const HIGH_RISK_SCOPES: TokenScope[] = ['delete', 'schema_write']

/** 高级 scope：收进「高级」折叠区，避免日常误勾。 */
export const SCHEMA_WRITE_SCOPES: TokenScope[] = ['schema_write']

/** scope 预设（arch §10 ②：只读 / 自动化 / 内容编辑）。 */
export type ScopePresetKey = 'readOnly' | 'automation' | 'contentEditor'

export interface ScopePreset {
  key: ScopePresetKey
  scopes: TokenScope[]
}

export const SCOPE_PRESETS: ScopePreset[] = [
  { key: 'readOnly', scopes: ['read'] },
  { key: 'automation', scopes: ['read', 'write_draft'] },
  { key: 'contentEditor', scopes: ['read', 'write_draft', 'publish'] },
]

/**
 * 本地规范化 scope 集合（与服务端 model.NormalizeScopes 同语义）。
 *
 * 规则：去重 → 含写类则补 `read` → 按 SCOPE_ORDER 排序。
 * 用途：预设按钮 / 复选框的即时回显；**最终结果仍以服务端响应为准**。
 */
export function normalizeScopes(scopes: TokenScope[]): TokenScope[] {
  const set = new Set<TokenScope>(scopes)
  if (WRITE_SCOPES.some((s) => set.has(s))) {
    set.add('read')
  }
  return SCOPE_ORDER.filter((s) => set.has(s))
}

/** 是否含写类 scope（决定 `read` 是否置灰勾选）。 */
export function hasWriteScope(scopes: TokenScope[]): boolean {
  return WRITE_SCOPES.some((s) => scopes.includes(s))
}

/** scope 是否高危（勾选需二次确认）。 */
export function isHighRiskScope(scope: TokenScope): boolean {
  return HIGH_RISK_SCOPES.includes(scope)
}
// ==== SCOPE_LOGIC_END ====

export interface APITokenResponse {
  id: string
  site_id: string
  name: string
  description?: string
  token_prefix: string
  expires_time?: string
  status: TokenStatus
  last_used_time?: string
  last_used_ip?: string
  created_by?: string
  /** 权限范围（v1.9）。服务端规范化后的权威值，永不为 null（nil 回落 ["read"]）。 */
  scopes: string[]
  created_time: string
  updated_time: string
}

export interface APITokenCreateResponse extends APITokenResponse {
  token: string
}

export interface APITokenCreate {
  name: string
  description?: string
  expires_in_days?: number
  expires_time?: string
  /** 不传 → 服务端按最小权限创建为 ["read"]；空数组 → 400；未知值 → 400。 */
  scopes?: string[]
}

export interface APITokenUpdate {
  name?: string
  description?: string
  expires_time?: string
  /**
   * 相对有效期（天，v1.9.1）。不传 → 有效期不动；0 → 清空（切成永久）；
   * > 0 → 从现在起重新计算 N 天（会覆盖原来的 expires_time）。< 0 → 400。
   */
  expires_in_days?: number
  status?: TokenStatus
  /** 不传 → 保持原值不动；空数组 → 400；未知值 → 400。 */
  scopes?: string[]
}

export interface APITokenListFilter {
  status?: TokenStatus
  name?: string
}

export interface APITokenListResponse {
  items: APITokenResponse[]
  total: number
  page: number
  page_size: number
}

// ============ API ============

export const apiTokenApi = {
  create: async (data: APITokenCreate): Promise<APITokenCreateResponse> => {
    const response = await request.post<{ data: APITokenCreateResponse }>(
      '/tokens',
      data
    )
    return response.data.data
  },

  list: async (params?: {
    page?: number
    page_size?: number
    filter?: APITokenListFilter
  }): Promise<APITokenListResponse> => {
    const { page = 1, page_size = 20, filter } = params || {}
    const queryParams = new URLSearchParams()
    queryParams.append('page', String(page))
    queryParams.append('page_size', String(page_size))
    if (filter?.status) queryParams.append('status', filter.status)
    if (filter?.name) queryParams.append('name', filter.name)
    const response = await request.get<{ data: APITokenListResponse }>(
      `/tokens?${queryParams.toString()}`
    )
    return response.data.data
  },

  get: async (id: string): Promise<APITokenResponse> => {
    const response = await request.get<{ data: APITokenResponse }>(`/tokens/${id}`)
    return response.data.data
  },

  update: async (id: string, data: APITokenUpdate): Promise<APITokenResponse> => {
    const response = await request.put<{ data: APITokenResponse }>(
      `/tokens/${id}`,
      data
    )
    return response.data.data
  },

  delete: async (id: string): Promise<void> => {
    await request.delete(`/tokens/${id}`)
  },

  regenerate: async (id: string): Promise<APITokenCreateResponse> => {
    const response = await request.post<{ data: APITokenCreateResponse }>(
      `/tokens/${id}/regenerate`
    )
    return response.data.data
  },

  revoke: async (id: string): Promise<void> => {
    await request.post(`/tokens/${id}/revoke`)
  },

  export: async (id: string): Promise<APITokenCreateResponse> => {
    const response = await request.post<{ data: APITokenCreateResponse }>(
      `/tokens/${id}/export`
    )
    return response.data.data
  },
}

// 便捷导出
export const {
  create: createApiToken,
  list: listApiTokens,
  get: getApiToken,
  update: updateApiToken,
  delete: deleteApiToken,
  regenerate: regenerateApiToken,
  revoke: revokeApiToken,
  export: exportApiToken,
} = {
  create: apiTokenApi.create.bind(apiTokenApi),
  list: apiTokenApi.list.bind(apiTokenApi),
  get: apiTokenApi.get.bind(apiTokenApi),
  update: apiTokenApi.update.bind(apiTokenApi),
  delete: apiTokenApi.delete.bind(apiTokenApi),
  regenerate: apiTokenApi.regenerate.bind(apiTokenApi),
  revoke: apiTokenApi.revoke.bind(apiTokenApi),
  export: apiTokenApi.export.bind(apiTokenApi),
}

export default apiTokenApi
