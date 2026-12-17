// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

export type AuditLevel = 'debug' | 'info' | 'warn' | 'error'

export type AuditType = 'auth' | 'content' | 'media' | 'settings' | 'user' | 'system'

/** 操作主体类型（v1.9，arch D6）：用户 / API Token。历史行缺省视为 user。 */
export type AuditActorType = 'user' | 'token'

export interface AuditLog {
  id: string
  site_id?: string
  /** 责任人（v1.9 起语义为「责任人」，操作主体看 actor_type / actor_id）。 */
  user_id?: string
  /** 操作主体类型（v1.9）。历史行由列默认值语义等价为 'user'。 */
  actor_type?: AuditActorType
  /** 操作主体 ID（v1.9）：user→用户 id；token→token id。历史行为 NULL。 */
  actor_id?: string
  action: string
  resource_type?: string
  resource_id?: string
  level: AuditLevel
  category: AuditType
  details?: string
  ip_address?: string
  user_agent?: string
  created_time: string
  data_signature?: string
}

export interface AuditLogListResponse {
  items: AuditLog[]
  total: number
  page: number
  page_size: number
}
