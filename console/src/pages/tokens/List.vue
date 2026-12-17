<script setup lang="ts">

// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import { ref, computed, onMounted, reactive, h, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { DialogPlugin, MessagePlugin } from 'tdesign-vue-next'
import {
  listApiTokens,
  createApiToken,
  updateApiToken,
  deleteApiToken,
  regenerateApiToken,
  revokeApiToken,
  exportApiToken,
  BASIC_SCOPES,
  SCOPE_ORDER,
  SCOPE_PRESETS,
  SCHEMA_WRITE_SCOPES,
  hasWriteScope,
  isHighRiskScope,
  normalizeScopes,
  type ApiToken,
  type ScopePreset,
  type TokenScope,
  type TokenStatus,
} from '@/api/token'
import { showError } from '@/utils/request'

function handleError(err: unknown) {
  if (err instanceof Error) {
    showError(err.message)
  } else {
    showError(String(err))
  }
}
import PageHeader from '@/components/PageHeader.vue'

const { t } = useI18n()

const loading = ref(false)
const tokens = ref<ApiToken[]>([])
const pagination = reactive({
  current: 1,
  pageSize: 20,
  total: 0,
})
// 创建/编辑/显示新 Token 弹窗
const showModal = ref(false)
const editingToken = ref<ApiToken | null>(null)
const newToken = ref('')
const submitting = ref(false)

// 表单数据
const formData = ref({
  name: '',
  description: '',
  expires_in_days: 365,
  // 权限范围（v1.9）。新建默认只勾 read —— 最小权限默认（arch D3）。
  scopes: ['read'] as TokenScope[],
})

// ============ Scope 区块（v1.9，arch §3.1 / §10） ============

/** 已知 scope 集合（用于把服务端返回的 string[] 收窄成 TokenScope[]）。 */
const SCOPE_SET = new Set<string>(SCOPE_ORDER)

/** 基础 scope（4 个，直接铺开） + 高级 scope（schema_write，收进折叠区）。 */
const basicScopeOptions = BASIC_SCOPES
const advancedScopeOptions = SCHEMA_WRITE_SCOPES

/** 把 string[] 收窄成 TokenScope[]（未知值丢弃：UI 渲染不了，不静默改写语义）。 */
function toTokenScopes(raw: string[] | null | undefined): TokenScope[] {
  return (raw || []).filter((s): s is TokenScope => SCOPE_SET.has(s))
}

/** 是否含写类 scope → `read` 自动勾选 + 置灰 + 提示「写类权限已含读取」。 */
const readImplied = computed(() => hasWriteScope(formData.value.scopes))

/** 某个 scope 当前是否选中。 */
function isScopeChecked(scope: TokenScope): boolean {
  return formData.value.scopes.includes(scope)
}

/** 加一个 scope（走本地规范化：写类补 read + 按 SCOPE_ORDER 排序）。 */
function addScope(scope: TokenScope) {
  formData.value.scopes = normalizeScopes([...formData.value.scopes, scope])
}

/** 去掉一个 scope（若剩余含写类，规范化会把 read 补回来 —— 与服务端一致）。 */
function removeScope(scope: TokenScope) {
  formData.value.scopes = normalizeScopes(
    formData.value.scopes.filter((s) => s !== scope)
  )
}

/**
 * 勾选/取消一个 scope。
 *
 * 高危 scope（delete / schema_write）**勾选时**先二次确认（arch §10 ④）；
 * 取消勾选不需确认（降权是安全方向）。
 */
function toggleScope(scope: TokenScope, checked: boolean) {
  if (!checked) {
    removeScope(scope)
    return
  }
  if (!isHighRiskScope(scope)) {
    addScope(scope)
    return
  }
  const dlg = DialogPlugin.confirm({
    header: t('apiTokens.scopeHighRisk'),
    body: `${t(`apiTokens.scope.${scope}.label`)} — ${t('apiTokens.scopeHighRiskConfirm')}`,
    theme: 'warning',
    onConfirm: () => {
      addScope(scope)
      dlg.destroy()
    },
  })
}

/** 应用预设（只读 / 自动化 / 内容编辑）。预设集合已规范化，直接赋值。 */
function applyPreset(preset: ScopePreset) {
  formData.value.scopes = normalizeScopes([...preset.scopes])
}

/**
 * 保存成功后**以服务端响应为准**回显（arch §10 ⑤）。
 *
 * 为什么不能只信本地：服务端会做 scope 规范化（写类补 read、排序、去重），
 * 本地集合只是「用户意图」，响应里的 `scopes` 才是权威值。
 */
function applyServerScopes(serverScopes: string[] | null | undefined) {
  const echoed = toTokenScopes(serverScopes)
  formData.value.scopes = echoed
  // 同步列表行，避免用户看到「保存后还是旧权限」
  if (editingToken.value) {
    const idx = tokens.value.findIndex((x) => x.id === editingToken.value?.id)
    if (idx >= 0) {
      tokens.value[idx] = { ...tokens.value[idx], scopes: [...echoed] }
    }
  }
}

/** scope 展示用 label（列表 Tag / 复选框共用）。 */
function scopeLabel(scope: string): string {
  return SCOPE_SET.has(scope) ? t(`apiTokens.scope.${scope}.label`) : scope
}

/** 列表 Tag 的配色：read 不高亮（默认），其余 scope 高亮（高危用红色）。 */
function scopeTagTheme(scope: string): 'default' | 'primary' | 'warning' | 'danger' {
  if (scope === 'read') return 'default'
  if (isHighRiskScope(scope as TokenScope)) return 'danger'
  return 'primary'
}

// 搜索和筛选
const searchKeyword = ref('')
const statusFilter = ref<TokenStatus | ''>('')
const debouncedKeyword = ref('')

// 搜索防抖：watch searchKeyword，300ms 无输入后触发实际搜索
let debounceTimer: ReturnType<typeof setTimeout> | null = null
watch(searchKeyword, (val) => {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => {
    debouncedKeyword.value = val
    pagination.current = 1
    loadTokens()
  }, 300)
})

const handleSearch = () => {
  // 立即执行（点击搜索按钮时清除防抖）
  if (debounceTimer) clearTimeout(debounceTimer)
  debouncedKeyword.value = searchKeyword.value
  pagination.current = 1
  loadTokens()
}

// 加载 Token 列表
const loadTokens = async () => {
  loading.value = true
  try {
    const res = await listApiTokens({
      page: pagination.current,
      page_size: pagination.pageSize,
      filter: {
        name: debouncedKeyword.value || undefined,
        status: statusFilter.value || undefined,
      },
    })
    tokens.value = res?.items || []
    pagination.total = res?.total || 0
  } catch (error) {
    handleError(error)
  } finally {
    loading.value = false
  }
}

// 分页变化
const onPageChange = ({ current, pageSize }: { current: number; pageSize: number }) => {
  pagination.current = current
  pagination.pageSize = pageSize
  loadTokens()
}

// ============ 有效期（v1.9.1 ①） ============

/** 「过期时间」下拉的可选天数（与模板里的 options 一一对应；0 = 永久）。 */
const EXPIRES_DAY_OPTIONS = [30, 90, 180, 365] as const

/**
 * 由服务端返回的 `expires_time` 反推下拉里的「有效期（天）」。
 *
 * ⚠️ 响应里**没有** expires_in_days（服务端只存绝对值 expires_time）。
 * 以前的写法 `tok.expires_in_days || 365` 恒等于 365 —— 编辑弹窗一打开就显示「1 年」，
 * 与实际有效期毫无关系（v1.9.1 ① 的修法就是这里 + 服务端真正认 expires_in_days）。
 *
 * 规则：
 *  - expires_time 为空 → 0（永久）；
 *  - 否则按「剩余天数」就近匹配 30 / 90 / 180 / 365；
 *  - 已过期（剩余 ≤ 0）→ 最小档 30（下拉里没有「已过期」项，这里只决定显示，不改变事实）。
 *
 * 注意：这个值只用于**显示**（回填下拉）。提交时若用户没改过它，就不会发
 * expires_in_days —— 否则「打开弹窗改个名字」会把绝对到期时间抹成「从今天起 N 天」。
 */
function expiresInDaysFromTime(expiresTime?: string | null): number {
  if (!expiresTime) return 0
  const end = new Date(expiresTime).getTime()
  if (Number.isNaN(end)) return 0
  const remainingDays = Math.ceil((end - Date.now()) / 86400000)
  if (remainingDays <= 0) return EXPIRES_DAY_OPTIONS[0]
  let best: number = EXPIRES_DAY_OPTIONS[0]
  for (const option of EXPIRES_DAY_OPTIONS) {
    if (Math.abs(option - remainingDays) < Math.abs(best - remainingDays)) best = option
  }
  return best
}

/** 编辑弹窗里下拉的初始值（用于判断用户是否改动过有效期）。 */
const originalExpiresInDays = ref<number | null>(null)

// 打开创建弹窗
const openCreateModal = () => {
  editingToken.value = null
  originalExpiresInDays.value = null
  formData.value = {
    name: '',
    description: '',
    expires_in_days: 365,
    scopes: ['read'] as TokenScope[],
  }
  newToken.value = ''
  showModal.value = true
}

// 打开编辑弹窗
const openEditModal = (token: ApiToken) => {
  editingToken.value = token
  const derivedExpiresInDays = expiresInDaysFromTime(token.expires_time)
  originalExpiresInDays.value = derivedExpiresInDays
  formData.value = {
    name: token.name,
    description: token.description || '',
    expires_in_days: derivedExpiresInDays,
    // ⚠️ 服务端响应里的**显式空数组**是「真实状态」（该 Token 没有任何 scope，
    // 所有门禁一律拒绝 —— 见 admin/internal/model/token_dto.go 的 scopesOf 注释），
    // **绝不能**在这里兜底成 ['read']：那等于编辑弹窗一打开就静默给 Token 升权。
    // 只有字段完全缺失（v1.8 老响应 / 历史数据）才按服务端同一口径回落 ['read']。
    scopes: Array.isArray(token.scopes)
      ? toTokenScopes(token.scopes)
      : (['read'] as TokenScope[]),
  }
  newToken.value = ''
  showModal.value = true
}

// 提交表单
const handleSubmit = async () => {
  // 空 scope → 服务端会 400（"scopes must not be empty…"），前端先拦一次
  const scopes = normalizeScopes(formData.value.scopes)
  if (scopes.length === 0) {
    MessagePlugin.warning(t('apiTokens.scopeEmpty'))
    return
  }

  submitting.value = true
  try {
    if (editingToken.value) {
      const payload: Parameters<typeof updateApiToken>[1] = {
        name: formData.value.name,
        description: formData.value.description,
        scopes,
      }
      // 只在用户**真的改了**有效期下拉时才发 expires_in_days：
      // 下拉的初值是按 expires_time 就近反推的（有损），无条件回发会把绝对到期时间
      // 抹成「从今天起 N 天」—— 打开弹窗改个名字就把有效期改了是更糟的 bug。
      if (formData.value.expires_in_days !== originalExpiresInDays.value) {
        payload.expires_in_days = formData.value.expires_in_days
      }
      const res = await updateApiToken(editingToken.value.id, payload)
      // 以服务端响应回显（规范化结果）
      applyServerScopes(res.scopes)
      MessagePlugin.success(t('apiTokens.updateSuccess') || 'Token updated')
      showModal.value = false
    } else {
      const res = await createApiToken({
        name: formData.value.name,
        description: formData.value.description,
        expires_in_days: formData.value.expires_in_days,
        scopes,
      })
      // 以服务端响应回显（规范化结果）
      applyServerScopes(res.scopes)
      newToken.value = res.token || ''
      MessagePlugin.success(t('apiTokens.createSuccess'))
    }
    await loadTokens()
  } catch (error) {
    handleError(error)
  } finally {
    submitting.value = false
  }
}

// 关闭弹窗
const closeModal = () => {
  showModal.value = false
  newToken.value = ''
}

// 格式化日期
const formatDate = (date: string | null | undefined) => {
  if (!date) return t('apiTokens.permanent')
  const d = new Date(date)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

// 判断 Token 是否过期
const isExpired = (expiresAt: string | null | undefined) => {
  if (!expiresAt) return false
  return new Date(expiresAt) < new Date()
}

// Token 是否仍可用（active 且未过期）。不可用的 Token 编辑入口置灰（arch §10 ⑦）。
const isTokenUsable = (token: ApiToken) =>
  token.status === 'active' && !isExpired(token.expires_time)

// 删除确认 → DialogPlugin.confirm
const handleDeleteConfirm = (token: ApiToken) => {
  const dlg = DialogPlugin.confirm({
    header: t('common.confirmDelete'),
    body: t('apiTokens.deleteMsg'),
    theme: 'warning',
    onConfirm: async () => {
      try {
        await deleteApiToken(token.id)
        MessagePlugin.success(t('apiTokens.deleteSuccess'))
        await loadTokens()
        dlg.destroy()
      } catch (error) {
        handleError(error)
      }
    },
  })
}

// 重新生成确认 → DialogPlugin.confirm
const handleRegenerateConfirm = (token: ApiToken) => {
  const dlg = DialogPlugin.confirm({
    header: t('apiTokens.regenerateConfirm'),
    body: () => h('div', [
      h('p', t('apiTokens.regenerateMsg')),
      h('p', { style: { color: 'var(--color-error)', marginTop: '8px' } }, t('apiTokens.regenerateWarning')),
    ]),
    theme: 'warning',
    onConfirm: async () => {
      try {
        const res = await regenerateApiToken(token.id)
        newToken.value = res.token || ''
        editingToken.value = null
        formData.value = { name: '', description: '', expires_in_days: 365, scopes: ['read'] as TokenScope[] }
        showModal.value = true
        await loadTokens()
        dlg.destroy()
      } catch (error) {
        handleError(error)
      }
    },
  })
}

// 撤销 Token
const handleRevoke = (token: ApiToken) => {
  const dlg = DialogPlugin.confirm({
    header: t('apiTokens.revoke'),
    body: t('apiTokens.revokeWarning'),
    theme: 'warning',
    onConfirm: async () => {
      try {
        await revokeApiToken(token.id)
        MessagePlugin.success(t('apiTokens.revokeSuccess'))
        await loadTokens()
        dlg.destroy()
      } catch (error) {
        handleError(error)
      }
    },
  })
}

// 导出/查看详情 → DialogPlugin.confirm
const handleExportConfirm = (token: ApiToken) => {
  const dlg = DialogPlugin.confirm({
    header: t('apiTokens.exportConfirm'),
    body: () => h('div', [
      h('p', t('apiTokens.exportMsg')),
      h('p', { style: { color: 'var(--color-error)', marginTop: '8px' } }, t('apiTokens.exportWarningDetail')),
    ]),
    theme: 'info',
    confirmBtn: t('common.confirm') || 'Confirm',
    onConfirm: async () => {
      try {
        const res = await exportApiToken(token.id)
        newToken.value = res.token || ''
        editingToken.value = null
        formData.value = { name: '', description: '', expires_in_days: 365, scopes: ['read'] as TokenScope[] }
        showModal.value = true
        dlg.destroy()
      } catch (error) {
        handleError(error)
      }
    },
  })
}

// 复制 Token（带反馈）
const copyToken = async (token: string) => {
  try {
    await navigator.clipboard.writeText(token)
    MessagePlugin.success(t('common.copied') || 'Copied to clipboard')
  } catch {
    // fallback: 旧浏览器不支持 clipboard API 时静默失败
  }
}

// t-table columns 定义
const columns = computed(() => [
  {
    colKey: 'name',
    title: t('apiTokens.tableName'),
    width: 160,
  },
  {
    colKey: 'description',
    title: t('apiTokens.description'),
    cell: (_h: any, { row }: { row: ApiToken }) => row.description || '-',
  },
  {
    colKey: 'scopes',
    title: t('apiTokens.tableScopes'),
    width: 220,
  },
  {
    colKey: 'expires_time',
    title: t('apiTokens.tableExpires'),
    width: 190,
    cell: (_h: any, { row }: { row: ApiToken }) => formatDate(row.expires_time),
  },
  {
    colKey: 'status',
    title: t('apiTokens.tableStatus'),
    width: 90,
  },
  {
    colKey: 'last_used_time',
    title: t('apiTokens.lastUsedTime'),
    cell: (_h: any, { row }: { row: ApiToken }) => {
      const tok = row as unknown as Record<string, any>
      const time = tok.last_used_time
      if (!time) return h('span', { style: 'color: var(--color-text-placeholder)' }, '—')
      return formatDate(time)
    },
  },
  {
    colKey: 'created_time',
    title: t('common.createdAt'),
    width: 190,
    cell: (_h: any, { row }: { row: ApiToken }) => formatDate(row.created_time),
  },
  {
    colKey: 'operations',
    title: t('common.actions'),
    width: 420,
  },
])

onMounted(() => {
  loadTokens()
})
</script>

<template>
    <PageHeader
      :title="t('apiTokens.title')"
      :subtitle="t('apiTokens.subtitle')"
      :show-refresh="true"
      @refresh="loadTokens"
    >
      <template #primary-action>
        <t-button theme="primary" @click="openCreateModal">
          <template #icon><t-icon name="add" /></template>
          {{ t('apiTokens.createToken') }}
        </t-button>
      </template>
    </PageHeader>

    <!-- 搜索栏 -->
    <div class="tokens-toolbar">
      <t-input
        v-model="searchKeyword"
        :placeholder="t('common.searchPlaceholder')"
        clearable
        style="width: 280px"
      >
        <template #prefix-icon>
          <t-icon name="search" />
        </template>
      </t-input>
      <t-select
        v-model="statusFilter"
        :placeholder="t('apiTokens.tableStatus')"
        clearable
        style="width: 140px"
        :options="[
          { label: t('apiTokens.active'), value: 'active' },
          { label: t('apiTokens.expired'), value: 'expired' },
          { label: t('apiTokens.revoked'), value: 'revoked' },
        ]"
        @change="handleSearch"
      />
    </div>

    <!-- Token 列表 — t-table -->
    <t-table
      :data="tokens"
      :columns="(columns as any)"
      :loading="loading"
      :pagination="{ current: pagination.current, total: pagination.total, pageSize: pagination.pageSize, showPageSize: false }"
      row-key="id"
      table-layout="fixed"
      @page-change="onPageChange"
      :empty="() => h('div', { class: 'token-empty' }, [
        h('div', { class: 'empty-icon' }, [
          h('t-icon', { name: 'lock-on', size: '48px', style: { color: 'var(--color-text-placeholder)', opacity: 0.5 } }),
        ]),
        h('p', { class: 'empty-title' }, t('apiTokens.noTokens')),
        h('p', { class: 'empty-desc' }, t('apiTokens.noTokensHint')),
        h('t-button', {
          theme: 'primary',
          onClick: openCreateModal,
        }, () => t('apiTokens.createToken')),
      ])"
      hover
      stripe
      size="medium"
    >
      <template #status="{ row }">
        <t-tag :theme="row.status === 'active' ? 'success' : row.status === 'expired' ? 'warning' : 'danger'" variant="light" size="small">
          {{ row.status === 'active' ? t('apiTokens.active') : row.status === 'revoked' ? t('apiTokens.revoked') : t('apiTokens.expired') }}
        </t-tag>
      </template>
      <!-- v1.9：scopes 列。read 不高亮，写类 / 高危高亮（高危用红色） -->
      <template #scopes="{ row }">
        <t-space v-if="(row.scopes || []).length" size="small" break-line>
          <t-tag
            v-for="scope in row.scopes"
            :key="scope"
            :theme="scopeTagTheme(scope)"
            variant="light"
            size="small"
          >
            {{ scopeLabel(scope) }}
          </t-tag>
        </t-space>
        <span v-else style="color: var(--color-text-placeholder)">—</span>
      </template>
      <template #operations="{ row }">
        <t-space size="small">
          <template v-if="isTokenUsable(row)">
            <t-button variant="outline" size="small" @click="openEditModal(row)">{{ t('common.edit') }}</t-button>
            <t-button variant="outline" size="small" @click="handleExportConfirm(row)">{{ t('apiTokens.viewDetail') }}</t-button>
            <t-button variant="outline" size="small" @click="handleRegenerateConfirm(row)">{{ t('apiTokens.regenerate') }}</t-button>
          </template>
          <!-- arch §10 ⑦：已失效（非 active 或已过期）→ 编辑入口置灰 + 提示 -->
          <t-tooltip v-else :content="t('apiTokens.scopeInactive')">
            <t-button variant="outline" size="small" disabled>{{ t('common.edit') }}</t-button>
          </t-tooltip>
          <t-button v-if="row.status !== 'revoked'" variant="outline" size="small" @click="handleRevoke(row)">{{ t('apiTokens.revoke') }}</t-button>
          <t-button theme="danger" variant="outline" size="small" @click="handleDeleteConfirm(row)">{{ t('common.delete') }}</t-button>
        </t-space>
      </template>
    </t-table>

    <!-- 创建/编辑/显示新Token — 统一使用 t-dialog -->
    <t-dialog
      v-model:visible="showModal"
      :header="newToken ? t('apiTokens.tokenShownOnce') : (editingToken ? t('apiTokens.editTitle') : t('apiTokens.createTitle'))"
      :width="newToken ? 520 : 620"
      :confirm-btn="newToken ? { content: t('common.close'), theme: 'default', variant: 'outline' as const } : { content: editingToken ? t('common.save') : t('common.create'), theme: 'primary' as const, loading: submitting }"
      :cancel-btn="newToken ? null : t('common.cancel')"
      @confirm="newToken ? closeModal() : handleSubmit()"
      @close="closeModal"
    >
      <!-- 新 Token 显示区 -->
      <div v-if="newToken" class="new-token-display">
        <div class="new-token-value">
          <code>{{ newToken }}</code>
          <t-button variant="outline" size="small" @click="copyToken(newToken)">
            <template #icon><t-icon name="copy" /></template>
            {{ t('common.copy') || 'Copy' }}
          </t-button>
        </div>
        <t-alert theme="warning" :message="t('apiTokens.onlyShowOnce')" />
      </div>

      <!-- 表单区 -->
      <t-form v-else :data="formData" label-align="left" :label-width="120">
        <t-form-item :label="t('apiTokens.tableName')" required>
          <t-input
            v-model="formData.name"
            :placeholder="t('apiTokens.tokenNamePlaceholder')"
            clearable
          />
        </t-form-item>

        <t-form-item :label="t('apiTokens.description')">
          <t-input
            v-model="formData.description"
            :placeholder="t('apiTokens.descriptionPlaceholder')"
            clearable
          />
        </t-form-item>

        <t-form-item :label="t('apiTokens.expiresAt')">
          <t-select v-model="formData.expires_in_days" :options="[
            { label: t('apiTokens.expiredDays', { days: 30 }), value: 30 },
            { label: t('apiTokens.expiredDays', { days: 90 }), value: 90 },
            { label: t('apiTokens.expiredDays', { days: 180 }), value: 180 },
            { label: `1 ${t('settings.year')}`, value: 365 },
            { label: t('apiTokens.permanent'), value: 0 },
          ]" />
        </t-form-item>

        <!-- ===== 权限范围（v1.9，arch §10） ===== -->
        <t-form-item :label="t('apiTokens.scopes')" required>
          <div class="scope-block">
            <!-- ① 三枚预设按钮：只读 / 自动化 / 内容编辑 -->
            <div class="scope-presets">
              <span class="scope-presets-label">{{ t('apiTokens.preset.label') }}</span>
              <t-space size="small">
                <t-button
                  v-for="preset in SCOPE_PRESETS"
                  :key="preset.key"
                  size="small"
                  variant="outline"
                  @click="applyPreset(preset)"
                >
                  {{ t(`apiTokens.preset.${preset.key}`) }}
                </t-button>
              </t-space>
            </div>

            <!-- ② 4 个基础 scope 复选框 -->
            <div class="scope-list">
              <t-checkbox
                v-for="scope in basicScopeOptions"
                :key="scope"
                :checked="isScopeChecked(scope)"
                :disabled="scope === 'read' && readImplied"
                @change="(checked: boolean) => toggleScope(scope, checked)"
              >
                <span class="scope-item">
                  <span class="scope-item-label">{{ t(`apiTokens.scope.${scope}.label`) }}</span>
                  <t-tag v-if="isHighRiskScope(scope)" theme="danger" variant="light" size="small">
                    {{ t('apiTokens.scopeHighRisk') }}
                  </t-tag>
                  <span class="scope-item-desc">{{ t(`apiTokens.scope.${scope}.desc`) }}</span>
                </span>
              </t-checkbox>
            </div>

            <!-- ③ read 被写类 scope 蕴含时的提示（对齐 §3.1 规范化） -->
            <t-alert
              v-if="readImplied"
              theme="info"
              :message="t('apiTokens.scopeReadImplied')"
              class="scope-hint"
            />

            <!-- ④ 高级 scope（schema_write）收进折叠区 -->
            <t-collapse class="scope-advanced" expand-icon-placement="left">
              <t-collapse-panel value="advanced" :header="t('apiTokens.scopeAdvanced')">
                <div class="scope-list">
                  <t-checkbox
                    v-for="scope in advancedScopeOptions"
                    :key="scope"
                    :checked="isScopeChecked(scope)"
                    @change="(checked: boolean) => toggleScope(scope, checked)"
                  >
                    <span class="scope-item">
                      <span class="scope-item-label">{{ t(`apiTokens.scope.${scope}.label`) }}</span>
                      <t-tag v-if="isHighRiskScope(scope)" theme="danger" variant="light" size="small">
                        {{ t('apiTokens.scopeHighRisk') }}
                      </t-tag>
                      <span class="scope-item-desc">{{ t(`apiTokens.scope.${scope}.desc`) }}</span>
                    </span>
                  </t-checkbox>
                </div>
              </t-collapse-panel>
            </t-collapse>
          </div>
        </t-form-item>
      </t-form>
    </t-dialog>
</template>

<style scoped>
/* 页面特有样式：Token 列表 */
.tokens-toolbar {
  display: flex;
  gap: 12px;
  margin-bottom: 16px;
}

.token-info {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.token-name {
  font-weight: 500;
  color: var(--color-text);
}

.token-desc {
  font-size: 12px;
  color: var(--color-text-secondary);
}

/* === Permissions badge === */
.permissions {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}

.perm-badge {
  font-size: 11px;
  padding: 2px 6px;
  background: var(--color-primary-light);
  color: var(--color-primary);
  border-radius: 4px;
}

.perm-more {
  font-size: 12px;
  color: var(--color-text-secondary);
}

/* === Action buttons — 已提取到 common.css === */

/* === Empty state === */
.token-empty {
  text-align: center;
  padding: 48px 20px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
}

.empty-icon {
  margin-bottom: 8px;
}

.empty-title {
  font-size: 16px;
  font-weight: 500;
  color: var(--color-text);
  margin: 0;
}

.empty-desc {
  font-size: 14px;
  color: var(--color-text-secondary);
  margin: 0;
}

/* === New token display === */
.new-token-display {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.new-token-value {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px;
  background: var(--color-hover);
  border-radius: 8px;
}

.new-token-value code {
  flex: 1;
  font-size: 13px;
  font-family: monospace;
  word-break: break-all;
  color: var(--color-text);
}

/* === Scope 区块（v1.9） === */
.scope-block {
  display: flex;
  flex-direction: column;
  gap: 12px;
  width: 100%;
}

.scope-presets {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.scope-presets-label {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.scope-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.scope-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.scope-item-label {
  font-weight: 500;
  color: var(--color-text);
}

.scope-item-desc {
  font-size: 12px;
  color: var(--color-text-secondary);
}

.scope-hint {
  margin: 0;
}

.scope-advanced {
  background: transparent;
  border: 1px solid var(--color-border, #e7e7e7);
  border-radius: 6px;
}
</style>
