#!/usr/bin/env node
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
//
// 密码强度 5 格分段逻辑门禁。
// 镜像后端 isPasswordStrong 的口径：长度 ≥8、含大写、含小写、含数字为强密码必要条件，
// 特殊字符作为加分项。前端仅做即时回显，最终以服务端校验为准。

import { readFileSync, mkdtempSync, writeFileSync, rmSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, dirname } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'
import { execFileSync } from 'node:child_process'

const here = dirname(fileURLToPath(import.meta.url))
const consoleDir = join(here, '..')
const srcPath = join(consoleDir, 'src', 'utils', 'password-strength.ts')

const workDir = mkdtempSync(join(tmpdir(), 'contful-pwd-strength-'))
const outDir = join(workDir, 'out')
const tscBin = join(consoleDir, 'node_modules', '.bin', 'tsc')

let mod
try {
  execFileSync(
    tscBin,
    [srcPath, '--ignoreConfig', '--target', 'es2020', '--module', 'commonjs', '--strict', '--skipLibCheck', '--outDir', outDir],
    { cwd: consoleDir, stdio: 'pipe', encoding: 'utf8' },
  )
  const require = createRequire(pathToFileURL(join(consoleDir, 'package.json')).href)
  mod = require(join(outDir, 'password-strength.js'))
} catch (err) {
  const detail = err.stdout || err.stderr || String(err)
  rmSync(workDir, { recursive: true, force: true })
  throw new Error(`密码强度纯逻辑编译失败：\n${detail}`)
}
rmSync(workDir, { recursive: true, force: true })

const { evaluatePasswordStrength, PASSWORD_STRENGTH_SEGMENTS } = mod

let total = 0
const failures = []
function eq(label, got, want) {
  total += 1
  const g = JSON.stringify(got)
  const w = JSON.stringify(want)
  if (g !== w) failures.push(`${label}\n      got:  ${g}\n      want: ${w}`)
}

eq('空密码 → 0 格', evaluatePasswordStrength(''), { level: '', score: 0 })
eq('短且单一 → 弱 0 格', evaluatePasswordStrength('abc'), { level: 'weak', score: 0 })
eq('8 位但仅小写 → 弱 1 格', evaluatePasswordStrength('abcdefgh'), { level: 'weak', score: 1 })
eq('8 位小写+数字 → 中 2 格', evaluatePasswordStrength('abcdefg1'), { level: 'medium', score: 2 })
eq('8 位大小写数字 → 中 3 格', evaluatePasswordStrength('Abcdefg1'), { level: 'medium', score: 3 })
eq('8 位大小写数字符号 → 强 4 格', evaluatePasswordStrength('Abcdefg!1'), { level: 'strong', score: 4 })
eq('12 位大小写数字 → 强 4 格', evaluatePasswordStrength('Abcdefg12345'), { level: 'strong', score: 4 })
eq('12 位大小写数字符号 → 强 5 格', evaluatePasswordStrength('Abcdefg1234!'), { level: 'strong', score: 5 })
eq('固定 5 格', PASSWORD_STRENGTH_SEGMENTS, 5)

if (failures.length) {
  console.error(`\n❌ 密码强度断言失败 ${failures.length}/${total}：\n  - ${failures.join('\n  - ')}`)
  process.exit(1)
}
console.log(`✅ password strength 纯逻辑全部通过（${total} 条断言，5 格分段）`)
