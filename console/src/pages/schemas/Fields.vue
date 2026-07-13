<script setup lang="ts">

// Copyright © 2026-present reepu.com
// SPDX-License-Identifier: Apache-2.0

import { ref, computed, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Space,
  Button,
  Card,
  Form,
  FormItem,
  Input,
  Textarea,
  Select,
  Option,
  MessagePlugin,
  Tooltip,
  Popconfirm,
  Alert,
  Dialog,
  Checkbox,
  CheckboxGroup,
  Radio,
  RadioGroup,
} from 'tdesign-vue-next'
import {
  getContentSchema,
  getContentSchemas,
  getFields,
  createField,
  updateField,
  deleteField,
  type ContentSchema,
  type Field,
  type FieldCreate,
  type FieldUpdate,
  FIELD_TYPES,
} from '@/api/schema'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

// 状态
const loading = ref(false)
const schema = ref<ContentSchema | null>(null)
const fields = ref<Field[]>([])
const total = ref(0)

// 编辑对话框
const dialogVisible = ref(false)
const dialogTitle = computed(() => isEditing.value ? t('fields.editField') : t('fields.addField'))
const isEditing = ref(false)
const editingId = ref('')

const formData = ref<FieldCreate>({
  name: '',
  label: '',
  description: '',
  field_type: 'text',
  config: {},
  validation: {},
  display: {},
})

// 关联字段 — 可选的内容模型列表
const schemaList = ref<ContentSchema[]>([])

const loadSchemaList = async () => {
  try {
    const res = await getContentSchemas({ page: 1, page_size: 100 })
    if (res.code === 200) {
      const currentSchemaId = route.params.id as string
      schemaList.value = (res.data?.items || []).filter(s => s.id !== currentSchemaId)
    }
  } catch {
    // 静默失败，不影响主流程
  }
}

// 枚举选项输入
const enumOptionInput = ref('')

const addEnumOption = () => {
  const val = enumOptionInput.value.trim()
  if (val && !formData.value.config?.options?.includes(val)) {
    if (!formData.value.config) formData.value.config = {}
    if (!formData.value.config.options) formData.value.config.options = []
    formData.value.config.options.push(val)
  }
  enumOptionInput.value = ''
}

const removeEnumOption = (idx: number) => {
  formData.value.config?.options?.splice(idx, 1)
}

// 表单规则
const formRules = {
  name: [
    { required: true, message: t('fields.nameRequired'), trigger: 'blur' as const },
    { pattern: /^[a-zA-Z][a-zA-Z0-9_]*$/, message: t('fields.nameFormat'), trigger: 'blur' as const },
  ],
  label: [{ required: true, message: t('fields.displayNameRequired'), trigger: 'blur' as const }],
  field_type: [{ required: true, message: t('fields.typeRequired'), trigger: 'change' as const }],
}

// 字段类型选项（带 i18n label）
const fieldTypeOptions = computed(() =>
  Object.entries(FIELD_TYPES).map(([key, info]) => ({
    value: key,
    label: t(info.labelKey),
  }))
)

// 自动生成 label
const generateLabel = () => {
  if (formData.value.name && !isEditing.value) {
    formData.value.label = formData.value.name
      .replace(/_/g, ' ')
      .replace(/([A-Z])/g, ' $1')
      .trim()
  }
}

// 加载内容类型详情
const loadContentSchema = async (silent = false) => {
  try {
    const id = route.params.id as string
    const res = await getContentSchema(id)
    if (res.code === 200) {
      schema.value = res.data
    }
  } catch {
    if (!silent) MessagePlugin.error(t('contentSchemas.loadFailed'))
  }
}

// 加载字段列表
const loadFields = async (silent = false) => {
  loading.value = true
  try {
    const id = route.params.id as string
    const res = await getFields(id)
    if (res.code === 200) {
      fields.value = res.data?.items || []
      total.value = res.data?.items?.length || 0
    }
  } catch {
    if (!silent) MessagePlugin.error(t('fields.loadFailed'))
  } finally {
    loading.value = false
  }
}

// 打开添加对话框
const openCreateDialog = () => {
  isEditing.value = false
  editingId.value = ''
  formData.value = {
    name: '',
    label: '',
    description: '',
    field_type: 'text',
    config: {},
    validation: {},
    display: {},
  }
  // 重置关联字段 UI 数据
  ;(formData.value as any).relation_target_schemas = []
  ;(formData.value as any).relation_multiple = false
  loadSchemaList()
  dialogVisible.value = true
}

// 打开编辑对话框
const openEditDialog = (field: Field) => {
  isEditing.value = true
  editingId.value = field.id
  formData.value = {
    name: field.name,
    label: field.label,
    description: field.description,
    field_type: field.field_type,
    config: field.config || {},
    validation: field.validation,
    display: field.display,
  }
  // 从 config.relation 恢复关联字段 UI 数据
  ;(formData.value as any).relation_target_schemas = field.config?.relation?.target_schemas || []
  ;(formData.value as any).relation_multiple = field.config?.relation?.multiple ?? false
  loadSchemaList()
  dialogVisible.value = true
}

// 提交表单
const submitForm = async () => {
  try {
    const contentTypeId = route.params.id as string
    // 当字段类型为 relation 时，将 UI 数据转为 config.relation
    if (formData.value.field_type === 'relation') {
      const fd = formData.value as any
      formData.value.config = {
        relation: {
          target_schemas: fd.relation_target_schemas || [],
          multiple: fd.relation_multiple ?? false,
        },
      }
    }
    if (isEditing.value) {
      await updateField(contentTypeId, editingId.value, formData.value as FieldUpdate)
      MessagePlugin.success(t('fields.updateSuccess'))
    } else {
      await createField(contentTypeId, formData.value)
      MessagePlugin.success(t('fields.createSuccess'))
    }
    dialogVisible.value = false
    loadFields()
  } catch (e: any) {
    MessagePlugin.error(e?.response?.data?.msg || t('fields.deleteFailed'))
  }
}

// 删除字段
const handleDelete = async (field: Field) => {
  try {
    const contentTypeId = route.params.id as string
    await deleteField(contentTypeId, field.id)
    MessagePlugin.success(t('fields.deleteSuccess'))
    loadFields()
  } catch (e: any) {
    MessagePlugin.error(e?.response?.data?.msg || t('fields.deleteFailed'))
  }
}

// 获取字段类型标签（通过 i18n key）
const getFieldTypeLabel = (type: string) => {
  const info = FIELD_TYPES[type as keyof typeof FIELD_TYPES]
  return info ? t(info.labelKey) : type
}

// 返回列表
const goBack = () => {
  router.push('/content/schemas')
}

onMounted(() => {
  loadContentSchema(true)
  loadFields(true)
})

// 监听路由变化
watch(() => route.params.id, () => {
  if (route.params.id) {
    loadContentSchema()
    loadFields()
  }
})
</script>

<template>
    <!-- 页面标题 -->
    <div class="page-header">
      <div class="title-section">
        <Button theme="default" variant="text" @click="goBack">
          <template #icon><Icon name="arrow-left" /></template>
          {{ t('common.back') }}
        </Button>
        <div class="title-info">
          <h1>{{ schema?.name || t('common.loading') }}</h1>
          <p class="subtitle">
            <span class="slug">{{ schema?.slug }}</span>
            <span class="kind">{{ schema?.kind === 'collection' ? t('contentSchemas.kindCollection') : t('contentSchemas.kindSingle') }}</span>
          </p>
        </div>
      </div>
      <Button theme="primary" @click="openCreateDialog">
        <template #icon><Icon name="add" /></template>
        {{ t('fields.addField') }}
      </Button>
    </div>

    <!-- 字段列表 -->
    <Card>
      <template #header>
        <div class="card-header">
          <span>{{ t('fields.fieldList') }}</span>
          <span class="field-count">{{ t('fields.totalFields', { count: total }) }}</span>
        </div>
      </template>

      <div v-if="loading" class="loading">{{ t('common.loading') }}</div>

      <div v-else-if="fields.length === 0" class="empty">
        <Alert theme="info" :message="t('fields.noFields')" />
        <Button theme="primary" style="margin-top: 16px" @click="openCreateDialog">
          <template #icon><Icon name="add" /></template>
          {{ t('fields.addFirstField') }}
        </Button>
      </div>

      <div v-else class="fields-list">
        <div
          v-for="(field, index) in fields"
          :key="field.id"
          class="field-item"
        >
          <div class="field-drag">
            <Tooltip :content="t('fields.dragToSort')">
              <Icon name="drag" />
            </Tooltip>
          </div>

          <div class="field-order">{{ index + 1 }}</div>

          <div class="field-main">
            <div class="field-name">
              <span class="name">{{ field.name }}</span>
              <span class="type-badge">{{ getFieldTypeLabel(field.field_type) }}</span>
            </div>
            <div class="field-label">{{ field.label }}</div>
            <div v-if="field.description" class="field-desc">{{ field.description }}</div>
          </div>

          <div class="field-actions">
            <Tooltip :content="t('common.edit')">
              <Button size="small" variant="text" @click="openEditDialog(field)">
                <template #icon><Icon name="edit" /></template>
              </Button>
            </Tooltip>
            <Popconfirm @confirm="handleDelete(field)">
              <template #content>
                <p>{{ t('fields.deleteConfirm') }}</p>
              </template>
              <Tooltip :content="t('common.delete')">
                <Button size="small" variant="text" theme="danger">
                  <template #icon><Icon name="delete" /></template>
                </Button>
              </Tooltip>
            </Popconfirm>
          </div>
        </div>
      </div>
    </Card>

    <!-- 添加/编辑对话框 -->
    <Dialog
      v-model:visible="dialogVisible"
      :header="dialogTitle"
      width="600px"
      :close-on-overlay-click="false"
    >
      <Form :data="formData" :rules="formRules" label-width="100px" colon>
        <FormItem :label="t('fields.fieldName')" name="name">
          <Input
            v-model="formData.name"
            :placeholder="t('fields.fieldNamePlaceholder')"
            :disabled="isEditing"
            @blur="generateLabel"
          />
          <template #help>
            <span style="color: var(--td-text-color-secondary)">
              {{ t('fields.fieldNameHint') }}
            </span>
          </template>
        </FormItem>

        <FormItem :label="t('fields.displayName')" name="label">
          <Input
            v-model="formData.label"
            :placeholder="t('fields.displayNamePlaceholder')"
          />
        </FormItem>

        <FormItem :label="t('fields.fieldType')" name="field_type">
          <Select v-model="formData.field_type" :disabled="isEditing">
            <Option
              v-for="opt in fieldTypeOptions"
              :key="opt.value"
              :value="opt.value"
              :label="opt.label"
            />
          </Select>
        </FormItem>

        <FormItem :label="t('fields.fieldDescription')">
          <Textarea
            v-model="formData.description"
            :placeholder="t('fields.fieldDescPlaceholder')"
            :rows="2"
          />
        </FormItem>

        <!-- 枚举选项（仅 enum 类型） -->
        <FormItem
          v-if="formData.field_type === 'enum'"
          :label="t('fields.enumOptions')"
        >
          <div class="enum-options">
            <Space direction="vertical" size="small" style="width: 100%">
              <div v-if="formData.config?.options?.length" class="enum-tags">
                <span
                  v-for="(opt, idx) in formData.config.options"
                  :key="idx"
                  class="enum-tag"
                >
                  {{ opt }}
                  <button
                    type="button"
                    class="enum-tag-remove"
                    @click="removeEnumOption(Number(idx))"
                  >×</button>
                </span>
              </div>
              <Space>
                <Input
                  v-model="enumOptionInput"
                  :placeholder="t('fields.enumOptionPlaceholder')"
                  style="width: 200px"
                />
                <Button size="small" @click="addEnumOption">
                  {{ t('fields.addEnumOption') }}
                </Button>
              </Space>
            </Space>
          </div>
        </FormItem>

        <!-- 关联字段配置（仅 relation 类型） -->
        <FormItem
          v-if="formData.field_type === 'relation'"
          :label="t('fields.targetSchemas')"
        >
          <CheckboxGroup
            v-model="(formData as any).relation_target_schemas"
          >
            <Checkbox
              v-for="s in schemaList"
              :key="s.id"
              :value="s.id"
              :label="s.name"
            />
          </CheckboxGroup>
          <template #help>
            <span style="color: var(--td-text-color-secondary); font-size: 12px">
              {{ t('fields.relationHint') }}
            </span>
          </template>
        </FormItem>

        <FormItem
          v-if="formData.field_type === 'relation'"
          :label="t('fields.multiple')"
        >
          <RadioGroup v-model="(formData as any).relation_multiple">
            <Radio :value="false">{{ t('fields.singleSelect') }}</Radio>
            <Radio :value="true">{{ t('fields.multiSelect') }}</Radio>
          </RadioGroup>
        </FormItem>
      </Form>

      <template #footer>
        <Space>
          <Button @click="dialogVisible = false">{{ t('common.cancel') }}</Button>
          <Button theme="primary" @click="submitForm">
            {{ isEditing ? t('common.save') : t('fields.addField') }}
          </Button>
        </Space>
      </template>
    </Dialog>
</template>

<style scoped>
/* 页面特有样式：字段管理 */

.page-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  margin-bottom: 24px;
}

.title-section {
  display: flex;
  align-items: flex-start;
  gap: 16px;
}

.title-info h1 {
  font-size: 24px;
  font-weight: 600;
  margin: 0 0 4px 0;
}

.subtitle {
  display: flex;
  align-items: center;
  gap: 12px;
  margin: 0;
}

.slug {
  font-family: monospace;
  color: var(--td-text-color-secondary);
}

.kind {
  padding: 2px 8px;
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
  border-radius: 4px;
  font-size: 12px;
}

.card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}

.field-count {
  color: var(--td-text-color-secondary);
  font-size: 14px;
}

.loading,
.empty {
  padding: 48px;
  text-align: center;
}

.fields-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.field-item {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 12px 16px;
  background: var(--td-bg-content-container);
  border-radius: 8px;
  transition: background 0.2s;
}

.field-item:hover {
  background: var(--td-bg-container);
}

.field-drag {
  cursor: grab;
  color: var(--td-text-color-secondary);
}

.field-order {
  width: 24px;
  height: 24px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--td-bg-container);
  border-radius: 50%;
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.field-main {
  flex: 1;
  min-width: 0;
}

.field-name {
  display: flex;
  align-items: center;
  gap: 8px;
}

.field-name .name {
  font-family: monospace;
  font-weight: 500;
}

.type-badge {
  padding: 2px 6px;
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
  border-radius: 4px;
  font-size: 11px;
}

.field-label {
  color: var(--td-text-color-secondary);
  font-size: 13px;
  margin-top: 2px;
}

.field-desc {
  color: var(--td-text-color-disabled);
  font-size: 12px;
  margin-top: 4px;
}

.field-actions {
  display: flex;
  gap: 4px;
}

.enum-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.enum-tag {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  background: var(--td-brand-color-light);
  border-radius: 4px;
  font-size: 13px;
  color: var(--td-brand-color);
}
.enum-tag-remove {
  background: none;
  border: none;
  cursor: pointer;
  font-size: 16px;
  line-height: 1;
  color: var(--td-brand-color);
  padding: 0 2px;
}
.enum-tag-remove:hover {
  color: var(--td-error-color);
}
</style>
