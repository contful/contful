#!/usr/bin/env node
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
//
// 「删除资源被引用保护拦下（409）」解析逻辑的门禁（v1.9.2 A4）。
//
// 背景：后端 409 的 data 有两种形态（admin/internal/handler/asset.go handleAssetError）：
//   资源删除被拦 → data.blocked = [{asset_id, name, used_count}]
//   文件夹被拦   → data.folder_id + data.blocked_count（没有 blocked[]）
// 前端 v1.9.2 之前只 showError(msg)，看不到「被哪几条内容引用」。
// extractBlocked() 就是把这两种形态解析出来的纯逻辑 —— 它错了只会「提示不对」，
// 不会报错，所以必须有门禁钉住。
//
// 做法与 scripts/check-scope-logic.mjs 同款：把 src/utils/asset-blocked.ts（自包含、
// 无 import）用 tsc 编译到临时目录，再 require 进来断言。
//
// 零额外依赖：只用 node 内置模块 + console 既有 typescript。

import { mkdtempSync, rmSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, dirname } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'
import { execFileSync } from 'node:child_process'

const here = dirname(fileURLToPath(import.meta.url))
const consoleDir = join(here, '..')
const srcPath = join(consoleDir, 'src', 'utils', 'asset-blocked.ts')

/**
 * 编译并加载 asset-blocked.ts（整文件自包含，无需抽块）。
 * @returns {Record<string, unknown>}
 */
function compileAndLoad() {
  const workDir = mkdtempSync(join(tmpdir(), 'contful-blocked-logic-'))
  const outDir = join(workDir, 'out')

  const tscBin = join(consoleDir, 'node_modules', '.bin', 'tsc')
  if (!existsSync(tscBin)) {
    rmSync(workDir, { recursive: true, force: true })
    throw new Error(`找不到 tsc（${tscBin}）—— 请先在 console/ 里 yarn install`)
  }

  try {
    execFileSync(
      tscBin,
      [
        srcPath,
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
    throw new Error(`asset-blocked.ts 编译失败：\n${detail}`)
  }

  const require = createRequire(pathToFileURL(join(consoleDir, 'package.json')).href)
  const mod = require(join(outDir, 'asset-blocked.js'))
  rmSync(workDir, { recursive: true, force: true })
  return mod
}

// ── 迷你断言器 ────────────────────────────────────────────────────────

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

/** 断言为真。 */
function ok(label, cond) {
  total += 1
  if (!cond) failures.push(label)
}

// ── 断言 ──────────────────────────────────────────────────────────────

function runAssertions(m) {
  const { extractBlocked } = m

  // ---- A. 资源形态：409 + data.blocked[] ----
  const assetErr = {
    response: {
      status: 409,
      data: {
        code: 409,
        msg: '资源正被 3 处内容引用，无法删除',
        data: { blocked: [{ asset_id: 'a1', name: 'cover.png', used_count: 3 }] },
      },
    },
  }
  eq('资源 409：解析出 blocked[]', extractBlocked(assetErr), {
    kind: 'assets',
    blocked: [{ asset_id: 'a1', name: 'cover.png', used_count: 3 }],
    blockedCount: 1,
    folderId: null,
    message: '资源正被 3 处内容引用，无法删除',
  })

  // 多条 + 顺序保持（后端已按 used_count 降序，前端不许重排）
  const multiErr = {
    response: {
      status: 409,
      data: {
        code: 409,
        msg: '2 个资源正被内容引用，无法删除',
        data: {
          blocked: [
            { asset_id: 'a1', name: 'x', used_count: 5 },
            { asset_id: 'a2', name: 'y', used_count: 2 },
          ],
        },
      },
    },
  }
  const multi = extractBlocked(multiErr)
  eq('多条 blocked：条数', multi.blockedCount, 2)
  eq('多条 blocked：顺序保持（5 → 2）', multi.blocked.map((b) => b.used_count), [5, 2])
  eq('多条 blocked：kind', multi.kind, 'assets')

  // ---- B. 文件夹形态：409 + data.blocked_count（没有 blocked[]）----
  const folderErr = {
    response: {
      status: 409,
      data: {
        code: 409,
        msg: '文件夹内有 7 个资源正被内容引用，无法删除',
        data: { folder_id: 'f1', blocked_count: 7 },
      },
    },
  }
  eq('文件夹 409：只有数量', extractBlocked(folderErr), {
    kind: 'folder',
    blocked: [],
    blockedCount: 7,
    folderId: 'f1',
    message: '文件夹内有 7 个资源正被内容引用，无法删除',
  })

  // ---- C. 非 409 一律 null（回落通用报错）----
  eq('500 → null', extractBlocked({ response: { status: 500, data: { code: 500, msg: 'x' } } }), null)
  eq('404 → null', extractBlocked({ response: { status: 404, data: { code: 404, msg: 'x' } } }), null)
  eq('401 → null', extractBlocked({ response: { status: 401, data: { code: 401, msg: 'x' } } }), null)

  // ---- D. 409 但没有可展示信息 → null（不让 UI 弹空弹窗）----
  eq('409 且 data 为空对象 → null',
    extractBlocked({ response: { status: 409, data: { code: 409, msg: 'm', data: {} } } }), null)
  eq('409 且 data 缺失 → null',
    extractBlocked({ response: { status: 409, data: { code: 409, msg: 'm' } } }), null)
  eq('409 且 blocked=[] 且无 blocked_count → null',
    extractBlocked({ response: { status: 409, data: { code: 409, msg: 'm', data: { blocked: [] } } } }), null)
  eq('409 且 blocked_count=0 → null',
    extractBlocked({ response: { status: 409, data: { code: 409, msg: 'm', data: { blocked_count: 0 } } } }), null)

  // ---- E. 响应体 code=409 但 status 缺失（axios 封装差异）也认 ----
  const noStatus = {
    response: {
      data: { code: 409, msg: 'm', data: { blocked: [{ asset_id: 'a1', name: 'n', used_count: 1 }] } },
    },
  }
  eq('status 缺失但 code=409 → 仍解析', extractBlocked(noStatus).kind, 'assets')

  // ---- F. 脏数据容错（不抛异常、不产生 NaN）----
  eq('blocked 里混入非对象 → 过滤掉', extractBlocked({
    response: { status: 409, data: { code: 409, msg: 'm', data: { blocked: [null, 'x', { asset_id: 'a1' }] } } },
  }).blocked, [{ asset_id: 'a1', name: 'a1', used_count: 0 }])
  eq('used_count 非法 → 0', extractBlocked({
    response: { status: 409, data: { code: 409, msg: 'm', data: { blocked: [{ asset_id: 'a', name: 'n', used_count: 'x' }] } } },
  }).blocked[0].used_count, 0)
  eq('name 缺失 → 回落 asset_id', extractBlocked({
    response: { status: 409, data: { code: 409, msg: 'm', data: { blocked: [{ asset_id: 'a9', used_count: 1 }] } } },
  }).blocked[0].name, 'a9')
  eq('blocked_count 为字符串 → null（不是数量形态）', extractBlocked({
    response: { status: 409, data: { code: 409, msg: 'm', data: { blocked_count: '7' } } },
  }), null)
  eq('folder_id 缺失 → null', extractBlocked({
    response: { status: 409, data: { code: 409, msg: 'm', data: { blocked_count: 2 } } },
  }).folderId, null)

  // ---- G. 完全不是 axios 错误 → null（不炸）----
  eq('null → null', extractBlocked(null), null)
  eq('undefined → null', extractBlocked(undefined), null)
  eq('字符串 → null', extractBlocked('boom'), null)
  eq('Error 实例（无 response）→ null', extractBlocked(new Error('boom')), null)
  eq('数组 → null', extractBlocked([]), null)
  ok('extractBlocked 对任意输入都不抛异常', (() => {
    const probes = [0, '', false, { response: null }, { response: { data: null } }, { response: { status: 409, data: 'x' } }]
    return probes.every((p) => {
      try { extractBlocked(p); return true } catch { return false }
    })
  })())
}

// ── main ──────────────────────────────────────────────────────────────

const mod = compileAndLoad()
runAssertions(mod)

if (failures.length > 0) {
  console.error(`\n❌ blocked 解析逻辑断言失败（${failures.length}/${total}）:\n`)
  failures.forEach((f) => console.error('  - ' + f))
  process.exit(1)
}
console.log(`✅ blocked 解析逻辑全部通过（${total} 条断言）`)
