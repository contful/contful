// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

/**
 * 密码强度评估（5 格分段）。
 *
 * 口径与后端 `isPasswordStrong`（admin/internal/service/user.go）保持一致：
 *   长度 ≥ 8、含大写、含小写、含数字 为强密码必要条件；
 *   特殊字符作为加分项，用于区分「满足策略」与「很强」。
 *
 * 评分（每项 1 分，满分 5）：
 *   1. 长度 ≥ 8
 *   2. 长度 ≥ 12
 *   3. 同时含小写 + 大写（大小写混合）
 *   4. 含数字
 *   5. 含特殊字符
 *
 * 展示格数（0-5）= min(score, 5)：
 *   0-1 分 → weak（1 格）
 *   2-3 分 → medium（2-3 格）
 *   4-5 分 → strong（4-5 格）
 *   空密码 → 0 格
 */

export type PasswordStrengthLevel = 'weak' | 'medium' | 'strong'

export interface PasswordStrength {
  level: PasswordStrengthLevel | ''
  /** 0-5，前端固定 5 格 */
  score: number
}

export const PASSWORD_STRENGTH_SEGMENTS = 5

export function evaluatePasswordStrength(pwd: string): PasswordStrength {
  if (!pwd) return { level: '', score: 0 }

  let score = 0
  if (pwd.length >= 8) score++
  if (pwd.length >= 12) score++
  if (/[a-z]/.test(pwd) && /[A-Z]/.test(pwd)) score++
  if (/[0-9]/.test(pwd)) score++
  if (/[^a-zA-Z0-9]/.test(pwd)) score++

  const filled = Math.min(score, PASSWORD_STRENGTH_SEGMENTS)
  // level 按基础得分判定（未截断前），score 为点亮格数（≤5）
  const level: PasswordStrengthLevel = score <= 1 ? 'weak' : score <= 3 ? 'medium' : 'strong'
  return { level, score: filled }
}
