#!/usr/bin/env node
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
//
// scope 纯逻辑门禁（v1.9，arch §3.1 / §10）。
//
// 背景：scope 契约在仓库里有三份副本（物理上无法互相 import）：
//   ① admin/internal/model/scope.go   ← 唯一事实源
//   ② openapi/internal/model/scope.go ← openapi/internal/model/scope_parity_test.go 守
//   ③ console/src/api/token.ts        ← 本脚本守（④ pkg/api/types.go 由 pkg/api/scope_parity_test.go 守）
//
// 前端这一份是「用户意图的即时回显」（预设按钮 / 复选框 / read 置灰），
// 漂了会让 UI 显示与服务端规范化结果不一致 —— 用户勾了看到 A，落库却是 B。
//
// 做法：把 token.ts 里 `SCOPE_LOGIC_BEGIN` / `SCOPE_LOGIC_END` 之间的自包含区块
// （无 import、无副作用）原样抽出来，用 tsc 编译到临时目录，再 require 进来断言。
// **不整文件编译**：token.ts 顶部 import 了 '@/utils/request'（axios + 路径别名），
// 那个依赖链与本脚本要验的纯逻辑无关，拉进来只会让门禁变脆。
//
// 零额外依赖：只用 node 内置模块 + console 既有 typescript。

import { readFileSync, mkdtempSync, writeFileSync, rmSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, dirname } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'
import { execFileSync } from 'node:child_process'

const here = dirname(fileURLToPath(import.meta.url))
const consoleDir = join(here, '..')
const tokenTsPath = join(consoleDir, 'src', 'api', 'token.ts')

// 标记行必须带 `// ==== ` 前缀整行匹配 —— 文件头的说明注释里也提到了这两个词，
// 只搜词会命中注释而不是标记行。
const BEGIN = '// ==== SCOPE_LOGIC_BEGIN ===='
const END = '// ==== SCOPE_LOGIC_END ===='

// ── 1. 抽取纯逻辑区块 ────────────────────────────────────────────────

/** @returns {string} 抽出的 TypeScript 源码（自包含，无 import） */
function extractScopeLogic(source) {
  const beginIdx = source.indexOf(BEGIN)
  const endIdx = source.indexOf(END)
  if (beginIdx < 0 || endIdx < 0) {
    throw new Error(`token.ts 缺少 ${BEGIN} / ${END} 标记，无法抽取 scope 纯逻辑区块`)
  }
  if (endIdx < beginIdx) {
    throw new Error(`${END} 出现在 ${BEGIN} 之前，标记顺序反了`)
  }
  // 标记所在的两个注释行本身不参与编译：从 BEGIN 那行的行尾之后开始，
  // 到 END 那行的行首之前结束。
  const afterBegin = source.indexOf('\n', beginIdx)
  const beforeEnd = source.lastIndexOf('\n', endIdx)
  const code = source.slice(afterBegin + 1, beforeEnd)
  if (!/\bexport\b/.test(code)) {
    throw new Error('抽出的 scope 区块里没有任何 export —— 标记位置可能错了')
  }
  return code
}

// ── 2. 编译并加载 ────────────────────────────────────────────────────

/**
 * 编译抽出的 TS 并 require 回来。
 * @returns {Record<string, unknown>}
 */
function compileAndLoad(code) {
  const workDir = mkdtempSync(join(tmpdir(), 'contful-scope-logic-'))
  const srcFile = join(workDir, 'scope-logic.ts')
  const outDir = join(workDir, 'out')
  writeFileSync(srcFile, code, 'utf8')

  const tscBin = join(consoleDir, 'node_modules', '.bin', 'tsc')
  if (!existsSync(tscBin)) {
    rmSync(workDir, { recursive: true, force: true })
    throw new Error(`找不到 tsc（${tscBin}）—— 请先在 console/ 里 yarn install`)
  }

  try {
    execFileSync(
      tscBin,
      [
        srcFile,
        '--ignoreConfig', // TS 6：显式给文件时默认不加载 tsconfig.json，必须表态
        '--target', 'es2020',
        '--module', 'commonjs',
        '--strict',
        '--skipLibCheck',
        '--outDir', outDir,
      ],
      { cwd: consoleDir, stdio: 'pipe', encoding: 'utf8' },
    )
  } catch (err) {
    const detail = err.stdout || err.stderr || String(err)
    rmSync(workDir, { recursive: true, force: true })
    throw new Error(`scope 纯逻辑区块编译失败：\n${detail}`)
  }

  const require = createRequire(pathToFileURL(join(consoleDir, 'package.json')).href)
  const mod = require(join(outDir, 'scope-logic.js'))
  // 加载完就可以清了（模块已进 require 缓存）
  rmSync(workDir, { recursive: true, force: true })
  return mod
}

// ── 3. 迷你断言器 ────────────────────────────────────────────────────

let total = 0
const failures = []

/** 断言两个值（JSON 序列化后）相等。 */
function eq(label, got, want) {
  total += 1
  const g = JSON.stringify(got)
  const w = JSON.stringify(want)
  if (g !== w) {
    failures.push(`${label}\n      got:  ${g}\n      want: ${w}`)
  }
}

const sorted = (arr) => [...arr].sort()

// ── 4. 断言 ──────────────────────────────────────────────────────────

function runAssertions(m) {
  const {
    SCOPE_ORDER,
    BASIC_SCOPES,
    WRITE_SCOPES,
    HIGH_RISK_SCOPES,
    SCHEMA_WRITE_SCOPES,
    SCOPE_PRESETS,
    normalizeScopes,
    hasWriteScope,
    isHighRiskScope,
  } = m

  // ---- A. 常量与顺序（必须与 admin/internal/model/scope.go 逐字对齐）----
  eq('SCOPE_ORDER 恰好 5 个', SCOPE_ORDER.length, 5)
  eq('SCOPE_ORDER 顺序 = admin ScopeOrder', SCOPE_ORDER, [
    'read', 'write_draft', 'publish', 'delete', 'schema_write',
  ])
  eq('BASIC_SCOPES = 除 schema_write 外的 4 个', BASIC_SCOPES, [
    'read', 'write_draft', 'publish', 'delete',
  ])
  eq('WRITE_SCOPES = 4 个写类（不含 read）', sorted(WRITE_SCOPES), [
    'delete', 'publish', 'schema_write', 'write_draft',
  ])
  eq('HIGH_RISK_SCOPES = delete + schema_write', sorted(HIGH_RISK_SCOPES), [
    'delete', 'schema_write',
  ])
  eq('SCHEMA_WRITE_SCOPES = 仅 schema_write（收进「高级」折叠）', SCHEMA_WRITE_SCOPES, [
    'schema_write',
  ])
  eq('BASIC + 高级 覆盖 SCOPE_ORDER 全集', sorted([...BASIC_SCOPES, ...SCHEMA_WRITE_SCOPES]), sorted(SCOPE_ORDER))

  // ---- B. 3 个预设（arch §10 ②）----
  eq('SCOPE_PRESETS 恰好 3 个', SCOPE_PRESETS.length, 3)
  eq('预设 key = readOnly / automation / contentEditor', SCOPE_PRESETS.map((p) => p.key), [
    'readOnly', 'automation', 'contentEditor',
  ])
  eq('预设 · 只读 = [read]', SCOPE_PRESETS[0].scopes, ['read'])
  eq('预设 · 自动化 = [read, write_draft]', SCOPE_PRESETS[1].scopes, ['read', 'write_draft'])
  eq('预设 · 内容编辑 = [read, write_draft, publish]', SCOPE_PRESETS[2].scopes, [
    'read', 'write_draft', 'publish',
  ])
  // 预设本身必须已经是规范形态（否则点一下预设就等于「发了一个非规范请求」）
  eq('每个预设都已是规范形态',
    SCOPE_PRESETS.map((p) => normalizeScopes(p.scopes)),
    SCOPE_PRESETS.map((p) => p.scopes))

  // ---- C. normalizeScopes（与服务端 model.NormalizeScopes 同语义）----
  eq('normalize: 空集合 → 空集合', normalizeScopes([]), [])
  eq('normalize: [read] 原样', normalizeScopes(['read']), ['read'])
  eq('normalize: 写类自动补 read（write_draft）', normalizeScopes(['write_draft']), [
    'read', 'write_draft',
  ])
  eq('normalize: 写类自动补 read（delete）', normalizeScopes(['delete']), ['read', 'delete'])
  eq('normalize: 写类自动补 read（schema_write）', normalizeScopes(['schema_write']), [
    'read', 'schema_write',
  ])
  eq('normalize: 去重', normalizeScopes(['read', 'read']), ['read'])
  eq('normalize: 按 SCOPE_ORDER 排序', normalizeScopes(['publish', 'read']), ['read', 'publish'])
  eq('normalize: 乱序全集 → 规范顺序', normalizeScopes([
    'schema_write', 'delete', 'write_draft', 'read', 'publish',
  ]), ['read', 'write_draft', 'publish', 'delete', 'schema_write'])
  eq('normalize: 幂等', normalizeScopes(normalizeScopes(['publish', 'write_draft'])),
    normalizeScopes(['publish', 'write_draft']))
  eq('normalize: 不认识的 scope 值被丢弃', normalizeScopes(['read', 'super']), ['read'])

  // ---- D. hasWriteScope（决定 read 是否置灰 + 提示）----
  eq('hasWriteScope: [read] → false', hasWriteScope(['read']), false)
  eq('hasWriteScope: [read, write_draft] → true', hasWriteScope(['read', 'write_draft']), true)
  eq('hasWriteScope: [schema_write] → true', hasWriteScope(['schema_write']), true)
  eq('hasWriteScope: 空 → false', hasWriteScope([]), false)

  // ---- E. isHighRiskScope（决定「高危」Tag + 二次确认）----
  eq('isHighRiskScope: delete → true', isHighRiskScope('delete'), true)
  eq('isHighRiskScope: schema_write → true', isHighRiskScope('schema_write'), true)
  eq('isHighRiskScope: read → false', isHighRiskScope('read'), false)
  eq('isHighRiskScope: write_draft → false', isHighRiskScope('write_draft'), false)
  eq('isHighRiskScope: publish → false', isHighRiskScope('publish'), false)
  // 高危 ⊆ 写类（高危但不蕴含 read 会破坏「read 自动置灰」的不变量）
  eq('HIGH_RISK_SCOPES ⊆ WRITE_SCOPES',
    HIGH_RISK_SCOPES.every((s) => WRITE_SCOPES.includes(s)), true)

  // ---- F. 预设/写类/high-risk 的交叉不变量 ----
  eq('3 个预设都不含高危 scope（点预设不会绕过二次确认）',
    SCOPE_PRESETS.every((p) => p.scopes.every((s) => !isHighRiskScope(s))), true)
  eq('每个 scope 都有对应顺序位（SCOPE_ORDER 全覆盖）',
    [...BASIC_SCOPES, ...SCHEMA_WRITE_SCOPES].every((s) => SCOPE_ORDER.includes(s)), true)
}

// ── 5. main ──────────────────────────────────────────────────────────

try {
  const source = readFileSync(tokenTsPath, 'utf8')
  const code = extractScopeLogic(source)
  const mod = compileAndLoad(code)
  runAssertions(mod)

  console.log(`scope 纯逻辑门禁 · console/src/api/token.ts（抽出 ${code.split('\n').length} 行自包含区块）`)
  console.log('')
  if (failures.length === 0) {
    console.log(`✅ ${total} 条断言全部通过`)
  } else {
    for (const line of failures) {
      console.log(`  ❌ ${line}`)
      console.log(`::error file=console/src/api/token.ts::${line.split('\n')[0]}`)
    }
    console.log('')
    console.log(`❌ ${failures.length}/${total} 条断言失败`)
    process.exit(1)
  }
} catch (err) {
  console.error(`::error file=console/src/api/token.ts::${err.message}`)
  console.error(`❌ scope 纯逻辑门禁无法执行：${err.message}`)
  process.exit(1)
}
