#!/usr/bin/env node
// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0
//
// i18n key 一致性检查：以 zh-CN 为基准，比对全部 locale 的 key 集合。
//
// 规则（与 v1.6.10 架构设计 §4.2 对齐）：
//   1. en-US 缺 key            → fail（en-US 是 fallbackLocale，必须完整）
//   2. 任意 locale 出现多余 key → fail（基准 zh-CN 里不存在的 key，指向明确）
//   3. 其他 locale 缺 key       → warn（不阻塞发布，运行时回落 en-US）
//   4. --strict                 → 把第 3 类也升级为 fail
//   5. --list                   → 打印每个 locale 缺失的 key 及其 zh-CN 原文（供人工翻译）
//
// 零依赖，纯 node，无需安装任何包。

import { readFileSync, readdirSync, existsSync } from 'node:fs'
import { join, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

/** locale 文件所在目录（相对于本脚本）。 */
const localeDir = join(dirname(fileURLToPath(import.meta.url)), '../src/locales')

/** 基准 locale：所有其它 locale 的 key 集合以它为准。 */
const BASE_LOCALE = 'zh-CN'

/** 必须完整的 locale：任何缺失都直接 fail。 */
const REQUIRED_LOCALES = ['en-US']

/**
 * 把嵌套的 locale JSON 对象拍平成 `a.b.c` 形式的键值表。
 *
 * @param {Record<string, unknown>} obj 待拍平的对象
 * @param {string} prefix 递归累加的前缀
 * @returns {Record<string, unknown>} 拍平后的键值表
 */
const flatten = (obj, prefix = '') =>
  Object.entries(obj).reduce((acc, [key, value]) => {
    const path = prefix ? `${prefix}.${key}` : key
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      return Object.assign(acc, flatten(value, path))
    }
    return Object.assign(acc, { [path]: value })
  }, {})

/**
 * 读取并拍平一个 locale 文件。
 *
 * @param {string} name locale 名（不带 .json 后缀）
 * @returns {Record<string, unknown>} 拍平后的键值表
 */
const loadLocale = (name) => flatten(JSON.parse(readFileSync(join(localeDir, `${name}.json`), 'utf8')))

if (!existsSync(localeDir)) {
  console.error(`::error::找不到 locale 目录: ${localeDir}`)
  process.exit(1)
}

const locales = readdirSync(localeDir)
  .filter((file) => file.endsWith('.json'))
  .map((file) => file.replace(/\.json$/, ''))
  .sort()

if (!locales.includes(BASE_LOCALE)) {
  console.error(`::error::基准 locale ${BASE_LOCALE}.json 不存在`)
  process.exit(1)
}

const baseValues = loadLocale(BASE_LOCALE)
const baseKeys = new Set(Object.keys(baseValues))

const argv = new Set(process.argv.slice(2))
const strict = argv.has('--strict')
const list = argv.has('--list')

/** @type {string[]} 失败兜底信息（用于最终汇总）。 */
const failures = []
let failed = false

console.log(`i18n key 一致性检查 · 基准=${BASE_LOCALE}(${baseKeys.size} keys) · 共 ${locales.length} 个 locale${strict ? ' · STRICT' : ''}`)
console.log('')

for (const locale of locales) {
  if (locale === BASE_LOCALE) continue
  const values = loadLocale(locale)
  const missing = [...baseKeys].filter((key) => !(key in values)).sort()
  const extra = Object.keys(values)
    .filter((key) => !baseKeys.has(key))
    .sort()
  const ok = missing.length === 0 && extra.length === 0
  const label = ok ? 'OK  ' : 'DIFF'
  console.log(`[${label}] ${locale.padEnd(6)} total=${String(Object.keys(values).length).padStart(4)} missing=${String(missing.length).padStart(3)} extra=${String(extra.length).padStart(3)}`)

  if (list && missing.length) {
    for (const key of missing) {
      console.log(`    - ${key}  ::  ${String(baseValues[key])}`)
    }
  }

  if (extra.length) {
    console.log(`    extra: ${extra.join(', ')}`)
    if (locale === 'en-US') {
      console.log(`::error file=console/src/locales/${locale}.json::en-US 存在基准 ${BASE_LOCALE} 中不存在的 key: ${extra.join(', ')}`)
    } else {
      console.log(`::error file=console/src/locales/${locale}.json::${locale} 存在基准 ${BASE_LOCALE} 中不存在的 key: ${extra.join(', ')}`)
    }
    failed = true
    failures.push(`${locale}: ${extra.length} 个多余 key`)
  }

  if (missing.length) {
    if (REQUIRED_LOCALES.includes(locale)) {
      console.log(`::error file=console/src/locales/${locale}.json::${locale} 缺失 ${missing.length} 个 key（${locale} 是 fallbackLocale，必须补全）`)
      failed = true
      failures.push(`${locale}: 缺失 ${missing.length} 个 key（必须补全）`)
    } else {
      console.log(`::warning file=console/src/locales/${locale}.json::${locale} 缺失 ${missing.length} 个 key（运行时回落 en-US）`)
      failures.push(`${locale}: 缺失 ${missing.length} 个 key（回落 en-US）`)
      if (strict) failed = true
    }
  }
}

// 说明：曾尝试用行首缩进 + key 名的启发式正则检测"同层级重复 key"，
// 但不同父节点下的同名 key（如多个 "title"）会大面积误报（9 个 locale 各命中 100+ 条），
// 噪音过高无法作为门禁，因此 v1.6.10 只保留"key 集合对比"这一确定性检查。
// 重复 key 的静默覆盖问题由 JSON 合法性与 vue-tsc/构建环节兜底。

console.log('')
if (failures.length === 0) {
  console.log(`✅ 全部 locale key 集合一致（每个 locale ${baseKeys.size} 个 key）`)
} else {
  console.log(`${failed ? '❌ 检查未通过' : '⚠️  检查通过（存在警告）'}:`)
  for (const line of failures) console.log(`   - ${line}`)
}

process.exit(failed ? 1 : 0)
