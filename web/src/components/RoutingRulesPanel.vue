<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  batchCreateRoutingRules,
  deleteRoutingRuleGroup,
  fetchRoutingRules,
  fetchRoutingRulesPreview,
  syncRoutingRuleGroup,
  updateRoutingRuleSettings,
  type RoutingRuleBatchItem,
} from '../services/hysteriaService'
import type {
  RoutingRuleAction,
  RoutingRuleConflict,
  RoutingRuleItem,
  RoutingRuleMatchType,
  RoutingRuleScope,
  RoutingRuleSettings,
  RoutingRuleTier,
} from '../types'
import ToggleSwitch from './ToggleSwitch.vue'

interface RoutingRuleGroup {
  key: string
  scope: RoutingRuleScope
  username: string
  tier: RoutingRuleTier
  match_type: RoutingRuleMatchType
  action: RoutingRuleAction
  priority: number
  enabled: boolean
  note: string
  ids: number[]
  items: RoutingRuleItem[]
}

const props = defineProps<{
  canManage: boolean
}>()

const emit = defineEmits<{
  (e: 'notify', message: string, type: 'success' | 'error' | 'info'): void
}>()

const loading = ref(true)
const saving = ref(false)
const items = ref<RoutingRuleItem[]>([])
const conflicts = ref<RoutingRuleConflict[]>([])
const usernames = ref<string[]>([])
const scopeFilter = ref<'all' | 'global' | 'user'>('all')
const usernameFilter = ref('')
const actionFilter = ref<'all' | RoutingRuleAction>('all')
const keywordFilter = ref('')

const popoverVisible = ref(false)
const popoverPatterns = ref<string[]>([])
const popoverStyle = ref<Record<string, string>>({})
let popoverHideTimer: ReturnType<typeof setTimeout> | undefined

const settings = ref<RoutingRuleSettings>({
  default_action: 'PROXY',
  bypass_private: true,
  update_interval_hours: 24,
})

const showEditorModal = ref(false)
const editingGroupIds = ref<number[]>([])
const editorPatterns = ref<string[]>([])
const patternDraft = ref('')
const tagInputRef = ref<HTMLInputElement | null>(null)
const editorForm = ref({
  scope: 'global' as RoutingRuleScope,
  username: '',
  tier: 'normal' as RoutingRuleTier,
  match_type: 'DOMAIN-SUFFIX' as RoutingRuleMatchType,
  action: 'DIRECT' as RoutingRuleAction,
  priority: 100,
  enabled: true,
  note: '',
})

const showBatchModal = ref(false)
const batchImportMode = ref<'text' | 'json'>('text')
const batchJsonText = ref('')
const batchForm = ref({
  scope: 'global' as RoutingRuleScope,
  username: '',
  tier: 'normal' as RoutingRuleTier,
  match_type: 'DOMAIN-SUFFIX' as RoutingRuleMatchType,
  patterns: '',
  action: 'DIRECT' as RoutingRuleAction,
  priority: 100,
  enabled: true,
  note: '',
})

const showExportModal = ref(false)
const exportScope = ref<'filtered' | 'all'>('filtered')
const exportFormat = ref<'json' | 'yaml' | 'text'>('json')

const showPreviewModal = ref(false)
const previewUsername = ref('')
const previewMode = ref<'all' | 'force' | 'off'>('all')
const previewYaml = ref('')
const previewConflicts = ref<RoutingRuleConflict[]>([])
const previewLoading = ref(false)

const filteredItems = computed(() => {
  const kw = keywordFilter.value.trim().toLowerCase()
  return items.value.filter((item) => {
    if (scopeFilter.value !== 'all' && item.scope !== scopeFilter.value) return false
    if (scopeFilter.value === 'user' && usernameFilter.value && item.username !== usernameFilter.value) return false
    if (actionFilter.value !== 'all' && item.action !== actionFilter.value) return false
    if (kw) {
      const hay = `${item.pattern} ${item.note} ${item.match_type} ${item.username}`.toLowerCase()
      if (!hay.includes(kw)) return false
    }
    return true
  })
})

function layerRank(scope: RoutingRuleScope, tier: RoutingRuleTier): number {
  if (scope === 'global' && tier === 'force') return 1
  if (scope === 'user') return 2
  return 3
}

function matchSpecificity(matchType: RoutingRuleMatchType): number {
  switch (matchType) {
    case 'DOMAIN':
      return 1
    case 'IP-CIDR':
    case 'IP-CIDR6':
      return 2
    case 'DOMAIN-SUFFIX':
      return 3
    case 'DOMAIN-KEYWORD':
      return 4
    default:
      return 5
  }
}

function compareItemPriority(a: RoutingRuleItem, b: RoutingRuleItem): number {
  if (a.enabled !== b.enabled) return a.enabled ? -1 : 1
  const ra = layerRank(a.scope, a.tier)
  const rb = layerRank(b.scope, b.tier)
  if (ra !== rb) return ra - rb
  if (a.priority !== b.priority) return a.priority - b.priority
  const sa = matchSpecificity(a.match_type)
  const sb = matchSpecificity(b.match_type)
  if (sa !== sb) return sa - sb
  if (a.pattern.length !== b.pattern.length) return b.pattern.length - a.pattern.length
  if (a.pattern !== b.pattern) return a.pattern < b.pattern ? -1 : 1
  return a.id - b.id
}

const groupedItems = computed<RoutingRuleGroup[]>(() => {
  const kw = keywordFilter.value.trim().toLowerCase()
  const groups: RoutingRuleGroup[] = []
  const byKey = new Map<string, RoutingRuleGroup>()

  for (const item of filteredItems.value) {
    const key = [
      item.scope,
      item.scope === 'user' ? item.username : '',
      item.scope === 'user' ? 'normal' : item.tier,
      item.match_type,
      item.action,
      item.priority,
      item.enabled ? '1' : '0',
      item.note || '',
    ].join('|')

    let group = byKey.get(key)
    if (!group) {
      group = {
        key,
        scope: item.scope,
        username: item.scope === 'user' ? item.username : '',
        tier: item.scope === 'user' ? 'normal' : item.tier,
        match_type: item.match_type,
        action: item.action,
        priority: item.priority,
        enabled: item.enabled,
        note: item.note || '',
        ids: [],
        items: [],
      }
      byKey.set(key, group)
      groups.push(group)
    }
    group.ids.push(item.id)
    group.items.push(item)
  }

  for (const group of groups) {
    group.items.sort((a, b) => {
      if (kw) {
        const aHit = a.pattern.toLowerCase().includes(kw) ? 0 : 1
        const bHit = b.pattern.toLowerCase().includes(kw) ? 0 : 1
        if (aHit !== bHit) return aHit - bHit
      }
      return compareItemPriority(a, b)
    })
  }

  groups.sort((a, b) => {
    if (a.enabled !== b.enabled) return a.enabled ? -1 : 1
    const ra = layerRank(a.scope, a.tier)
    const rb = layerRank(b.scope, b.tier)
    if (ra !== rb) return ra - rb
    if (a.priority !== b.priority) return a.priority - b.priority
    const sa = matchSpecificity(a.match_type)
    const sb = matchSpecificity(b.match_type)
    if (sa !== sb) return sa - sb
    const aMaxLen = a.items.reduce((max, item) => Math.max(max, item.pattern.length), 0)
    const bMaxLen = b.items.reduce((max, item) => Math.max(max, item.pattern.length), 0)
    if (aMaxLen !== bMaxLen) return bMaxLen - aMaxLen
    const aHead = a.items[0]?.pattern ?? ''
    const bHead = b.items[0]?.pattern ?? ''
    if (aHead !== bHead) return aHead < bHead ? -1 : 1
    const aMinId = Math.min(...a.ids)
    const bMinId = Math.min(...b.ids)
    return aMinId - bMinId
  })

  return groups
})

const isFiltered = computed(() => {
  return (
    scopeFilter.value !== 'all' ||
    Boolean(usernameFilter.value) ||
    actionFilter.value !== 'all' ||
    keywordFilter.value.trim() !== ''
  )
})

const exportSourceItems = computed(() => {
  return exportScope.value === 'all' ? items.value : filteredItems.value
})

const exportContent = computed(() => {
  const list = exportSourceItems.value
  if (exportFormat.value === 'json') {
    const rules = list.map((item) => ({
      scope: item.scope,
      username: item.scope === 'user' ? item.username : '',
      tier: item.scope === 'user' ? 'normal' : item.tier,
      match_type: item.match_type,
      pattern: item.pattern,
      action: item.action,
      priority: item.priority,
      enabled: item.enabled,
      note: item.note || '',
    }))
    return JSON.stringify(
      {
        exported_at: new Date().toISOString(),
        rules,
      },
      null,
      2,
    )
  }
  if (exportFormat.value === 'yaml') {
    if (!list.length) return 'rules: []\n'
    const lines = list.map((item) => {
      const suffix = item.match_type === 'IP-CIDR' || item.match_type === 'IP-CIDR6' ? ',no-resolve' : ''
      return `  - ${item.match_type},${item.pattern},${item.action}${suffix}`
    })
    return `rules:\n${lines.join('\n')}\n`
  }
  return list.map((item) => item.pattern).join('\n') + (list.length ? '\n' : '')
})

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : '操作失败'
}

function visibleGroupItems(group: RoutingRuleGroup): RoutingRuleItem[] {
  if (group.items.length <= 2) {
    return group.items
  }
  return group.items.slice(0, 2)
}

function clearPopoverHideTimer() {
  if (popoverHideTimer) {
    clearTimeout(popoverHideTimer)
    popoverHideTimer = undefined
  }
}

function showGroupPopover(event: MouseEvent, group: RoutingRuleGroup) {
  const target = event.currentTarget as HTMLElement | null
  if (!target) return
  clearPopoverHideTimer()
  const hidden = group.items.slice(2).map((item) => item.pattern)
  if (!hidden.length) return
  popoverPatterns.value = hidden

  const rect = target.getBoundingClientRect()
  const maxWidth = Math.min(360, window.innerWidth - 24)
  const left = Math.min(Math.max(12, rect.left), window.innerWidth - maxWidth - 12)
  const estimatedHeight = Math.min(240, 36 + Math.ceil(hidden.length / 2) * 32)
  const showAbove = rect.bottom + estimatedHeight + 12 > window.innerHeight && rect.top > estimatedHeight + 12
  const style: Record<string, string> = {
    left: `${Math.round(left)}px`,
    maxWidth: `${Math.round(maxWidth)}px`,
  }
  if (showAbove) {
    style.bottom = `${Math.round(window.innerHeight - rect.top + 8)}px`
  } else {
    style.top = `${Math.round(rect.bottom + 8)}px`
  }
  popoverStyle.value = style
  popoverVisible.value = true
}

function scheduleHidePopover() {
  clearPopoverHideTimer()
  popoverHideTimer = setTimeout(() => {
    popoverVisible.value = false
  }, 120)
}

function hidePopoverNow() {
  clearPopoverHideTimer()
  popoverVisible.value = false
}

function addPatternsFromRaw(raw: string) {
  const tokens = raw
    .split(/[\s,，\r\n]+/)
    .map((t) => t.trim())
    .filter((t) => t && !t.startsWith('#'))
  if (!tokens.length) return

  const existing = new Set(editorPatterns.value.map((p) => p.toLowerCase()))
  for (const token of tokens) {
    const key = token.toLowerCase()
    if (existing.has(key)) continue
    existing.add(key)
    editorPatterns.value.push(token)
  }
}

function commitPatternDraft() {
  if (!patternDraft.value.trim()) {
    patternDraft.value = ''
    return
  }
  addPatternsFromRaw(patternDraft.value)
  patternDraft.value = ''
}

function removeEditorPattern(index: number) {
  editorPatterns.value.splice(index, 1)
}

function handleTagKeydown(event: KeyboardEvent) {
  if (event.key === 'Enter' || event.key === ',' || event.key === '，' || event.key === ' ') {
    event.preventDefault()
    commitPatternDraft()
    return
  }
  if (event.key === 'Tab' && patternDraft.value.trim()) {
    commitPatternDraft()
    return
  }
  if (event.key === 'Backspace' && !patternDraft.value && editorPatterns.value.length) {
    editorPatterns.value.pop()
  }
}

function handleTagPaste(event: ClipboardEvent) {
  const text = event.clipboardData?.getData('text')
  if (!text) return
  if (/[\s,，\r\n]/.test(text)) {
    event.preventDefault()
    const combined = patternDraft.value ? `${patternDraft.value} ${text}` : text
    addPatternsFromRaw(combined)
    patternDraft.value = ''
  }
}

function focusTagInput() {
  tagInputRef.value?.focus()
}

async function loadRules() {
  loading.value = true
  try {
    const res = await fetchRoutingRules('all', '')
    items.value = res.items
    settings.value = { ...res.settings }
    conflicts.value = res.conflicts
    usernames.value = res.usernames
  } catch (error) {
    emit('notify', errorMessage(error), 'error')
  } finally {
    loading.value = false
  }
}

async function handleSaveSettings() {
  if (!props.canManage || saving.value) return
  const hours = Number(settings.value.update_interval_hours)
  settings.value.update_interval_hours = Number.isFinite(hours)
    ? Math.min(720, Math.max(1, Math.round(hours)))
    : 24
  saving.value = true
  try {
    const res = await updateRoutingRuleSettings(settings.value)
    settings.value = { ...res.settings }
    emit('notify', '分流策略已生效', 'success')
  } catch (error) {
    emit('notify', errorMessage(error), 'error')
  } finally {
    saving.value = false
  }
}

function openCreateModal() {
  editingGroupIds.value = []
  editorPatterns.value = []
  patternDraft.value = ''
  editorForm.value = {
    scope: scopeFilter.value === 'user' ? 'user' : 'global',
    username: scopeFilter.value === 'user' ? usernameFilter.value || usernames.value[0] || '' : '',
    tier: 'normal',
    match_type: 'DOMAIN-SUFFIX',
    action: 'DIRECT',
    priority: 100,
    enabled: true,
    note: '',
  }
  showEditorModal.value = true
}

function openEditGroupModal(group: RoutingRuleGroup) {
  editingGroupIds.value = [...group.ids]
  editorPatterns.value = group.items.map((item) => item.pattern)
  patternDraft.value = ''
  editorForm.value = {
    scope: group.scope,
    username: group.username,
    tier: group.tier,
    match_type: group.match_type,
    action: group.action,
    priority: group.priority,
    enabled: group.enabled,
    note: group.note,
  }
  showEditorModal.value = true
}

async function handleSaveRule() {
  if (!props.canManage || saving.value) return
  commitPatternDraft()
  if (!editorPatterns.value.length) {
    emit('notify', '请输入至少一条匹配内容', 'error')
    focusTagInput()
    return
  }

  saving.value = true
  try {
    const res = await syncRoutingRuleGroup({
      ids: editingGroupIds.value,
      scope: editorForm.value.scope,
      username: editorForm.value.scope === 'user' ? editorForm.value.username : '',
      tier: editorForm.value.scope === 'user' ? 'normal' : editorForm.value.tier,
      match_type: editorForm.value.match_type,
      patterns: editorPatterns.value,
      action: editorForm.value.action,
      priority: editorForm.value.priority,
      enabled: editorForm.value.enabled,
      note: editorForm.value.note,
    })
    showEditorModal.value = false
    emit('notify', `已保存并生效（共 ${res.total} 条）`, 'success')
    await loadRules()
  } catch (error) {
    emit('notify', errorMessage(error), 'error')
  } finally {
    saving.value = false
  }
}

async function handleToggleGroupEnabled(group: RoutingRuleGroup, nextValue: boolean) {
  if (!props.canManage || saving.value) return
  saving.value = true
  try {
    await syncRoutingRuleGroup({
      ids: group.ids,
      scope: group.scope,
      username: group.username,
      tier: group.tier,
      match_type: group.match_type,
      patterns: group.items.map((item) => item.pattern),
      action: group.action,
      priority: group.priority,
      enabled: nextValue,
      note: group.note,
    })
    emit('notify', nextValue ? `已启用 ${group.items.length} 条规则并生效` : `已停用 ${group.items.length} 条规则并生效`, 'success')
    await loadRules()
  } catch (error) {
    emit('notify', errorMessage(error), 'error')
  } finally {
    saving.value = false
  }
}

async function handleDeleteGroup(group: RoutingRuleGroup) {
  if (!props.canManage || saving.value) return
  const label =
    group.items.length > 1
      ? `整组 ${group.items.length} 条 ${group.match_type} 规则`
      : `规则 ${group.match_type}:${group.items[0]?.pattern ?? ''}`
  if (!window.confirm(`确认删除${label}？`)) return
  saving.value = true
  try {
    await deleteRoutingRuleGroup(group.ids)
    emit('notify', `已删除 ${group.ids.length} 条规则并生效`, 'success')
    await loadRules()
  } catch (error) {
    emit('notify', errorMessage(error), 'error')
  } finally {
    saving.value = false
  }
}

function openBatchModal() {
  batchImportMode.value = 'text'
  batchJsonText.value = ''
  batchForm.value = {
    scope: scopeFilter.value === 'user' ? 'user' : 'global',
    username: scopeFilter.value === 'user' ? usernameFilter.value || usernames.value[0] || '' : '',
    tier: 'normal',
    match_type: 'DOMAIN-SUFFIX',
    patterns: '',
    action: 'DIRECT',
    priority: 100,
    enabled: true,
    note: '',
  }
  showBatchModal.value = true
}

function handleBatchFileChange(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  const reader = new FileReader()
  reader.onload = () => {
    batchJsonText.value = typeof reader.result === 'string' ? reader.result : ''
  }
  reader.onerror = () => {
    emit('notify', '读取文件失败', 'error')
  }
  reader.readAsText(file)
  input.value = ''
}

function parseBatchJsonItems(raw: string): RoutingRuleBatchItem[] {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    throw new Error('JSON 格式无效')
  }
  const arr = Array.isArray(parsed)
    ? parsed
    : parsed && typeof parsed === 'object' && Array.isArray((parsed as { rules?: unknown }).rules)
      ? (parsed as { rules: unknown[] }).rules
      : null
  if (!arr || !arr.length) {
    throw new Error('未找到有效的规则数组')
  }
  return arr.map((entry, idx) => {
    if (!entry || typeof entry !== 'object') {
      throw new Error(`第 ${idx + 1} 条规则格式无效`)
    }
    const obj = entry as Record<string, unknown>
    const scope = obj.scope === 'user' ? 'user' : 'global'
    const tier = scope === 'user' ? 'normal' : obj.tier === 'force' ? 'force' : 'normal'
    return {
      scope,
      username: scope === 'user' ? String(obj.username ?? '') : '',
      tier,
      match_type: String(obj.match_type ?? 'DOMAIN-SUFFIX'),
      pattern: String(obj.pattern ?? ''),
      action: String(obj.action ?? 'DIRECT'),
      priority: typeof obj.priority === 'number' ? obj.priority : Number(obj.priority ?? 100) || 100,
      enabled: typeof obj.enabled === 'boolean' ? obj.enabled : true,
      note: typeof obj.note === 'string' ? obj.note : '',
    }
  })
}

async function handleBatchImport() {
  if (!props.canManage || saving.value) return
  saving.value = true
  try {
    const res =
      batchImportMode.value === 'json'
        ? await batchCreateRoutingRules({ items: parseBatchJsonItems(batchJsonText.value) })
        : await batchCreateRoutingRules({
            ...batchForm.value,
            tier: batchForm.value.scope === 'user' ? 'normal' : batchForm.value.tier,
            username: batchForm.value.scope === 'user' ? batchForm.value.username : '',
          })
    showBatchModal.value = false
    emit('notify', `导入完成并已生效：新增 ${res.created} 条，更新 ${res.updated} 条`, 'success')
    await loadRules()
  } catch (error) {
    emit('notify', errorMessage(error), 'error')
  } finally {
    saving.value = false
  }
}

function openExportModal() {
  exportScope.value = isFiltered.value ? 'filtered' : 'all'
  exportFormat.value = 'json'
  showExportModal.value = true
}

async function copyTextContent(content: string, label: string) {
  if (!content) return
  try {
    await navigator.clipboard.writeText(content)
    emit('notify', `已复制${label}`, 'success')
  } catch {
    emit('notify', '复制失败', 'error')
  }
}

function downloadExportFile() {
  const content = exportContent.value
  if (!content) return
  const ext = exportFormat.value === 'json' ? 'json' : exportFormat.value === 'yaml' ? 'yaml' : 'txt'
  const mime =
    exportFormat.value === 'json'
      ? 'application/json;charset=utf-8'
      : exportFormat.value === 'yaml'
        ? 'text/yaml;charset=utf-8'
        : 'text/plain;charset=utf-8'
  const blob = new Blob([content], { type: mime })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `routing-rules.${ext}`
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
  URL.revokeObjectURL(url)
}

async function refreshPreview() {
  previewLoading.value = true
  try {
    const res = await fetchRoutingRulesPreview(previewUsername.value, previewMode.value)
    previewYaml.value = res.rules_yaml
    previewConflicts.value = res.conflicts
  } catch (error) {
    emit('notify', errorMessage(error), 'error')
  } finally {
    previewLoading.value = false
  }
}

function openPreviewModal() {
  previewUsername.value = usernameFilter.value
  previewMode.value = 'all'
  showPreviewModal.value = true
  void refreshPreview()
}

function actionLabel(action: RoutingRuleAction): string {
  switch (action) {
    case 'PROXY':
      return '代理'
    case 'REJECT':
      return '拦截'
    default:
      return '直连'
  }
}

onMounted(() => {
  void loadRules()
})

onBeforeUnmount(() => {
  clearPopoverHideTimer()
})
</script>

<template>
  <section class="content-page routing-page">
    <article class="card routing-toolbar">
      <div class="routing-toolbar-row">
        <input
          v-model="keywordFilter"
          type="search"
          class="routing-search-input"
          placeholder="搜索域名 / IP / 备注"
        />
        <label class="routing-inline-field">
          <span>作用域</span>
          <select v-model="scopeFilter">
            <option value="all">全部</option>
            <option value="global">全局</option>
            <option value="user">用户覆盖</option>
          </select>
        </label>
        <label v-if="scopeFilter === 'user'" class="routing-inline-field">
          <span>用户</span>
          <select v-model="usernameFilter">
            <option value="">全部用户</option>
            <option v-for="name in usernames" :key="name" :value="name">{{ name }}</option>
          </select>
        </label>
        <label class="routing-inline-field">
          <span>动作</span>
          <select v-model="actionFilter">
            <option value="all">全部</option>
            <option value="DIRECT">直连</option>
            <option value="PROXY">代理</option>
            <option value="REJECT">拦截</option>
          </select>
        </label>
        <span class="routing-divider" aria-hidden="true" />
        <label class="routing-inline-field">
          <span>兜底动作</span>
          <select v-model="settings.default_action" :disabled="!canManage || saving" @change="handleSaveSettings">
            <option value="PROXY">代理</option>
            <option value="DIRECT">直连</option>
          </select>
        </label>
        <label class="routing-inline-field">
          <span>更新周期(h)</span>
          <input
            v-model.number="settings.update_interval_hours"
            type="number"
            min="1"
            max="720"
            :disabled="!canManage || saving"
            @change="handleSaveSettings"
          />
        </label>
        <div class="routing-inline-switch">
          <span>局域网直连</span>
          <ToggleSwitch
            v-model="settings.bypass_private"
            label="局域网直连"
            :disabled="!canManage || saving"
            @update:model-value="handleSaveSettings"
          />
        </div>
        <div class="routing-toolbar-actions">
          <button class="secondary compact-button" @click="openPreviewModal">预览下发</button>
          <button class="secondary compact-button" @click="openExportModal">批量导出</button>
          <button v-if="canManage" class="secondary compact-button" @click="openBatchModal">批量导入</button>
          <button v-if="canManage" class="primary compact-button" @click="openCreateModal">新增规则</button>
        </div>
      </div>
    </article>

    <article v-if="conflicts.length" class="card routing-conflict-card">
      <div class="routing-conflict-title">规则冲突提示（{{ conflicts.length }}）</div>
      <ul class="routing-conflict-list">
        <li v-for="(conflict, index) in conflicts" :key="index">{{ conflict.message }}</li>
      </ul>
    </article>

    <article class="card routing-table-card">
      <div class="routing-table-header">
        <h3>分流规则</h3>
        <span class="routing-count-badge">
          {{ groupedItems.length }} 组 · {{ isFiltered ? `${filteredItems.length} / ${items.length} 条` : `共 ${items.length} 条` }}
        </span>
      </div>
      <div v-if="loading" class="empty-card"><p>加载中…</p></div>
      <div v-else-if="!groupedItems.length" class="empty-card"><p>暂无匹配的分流规则</p></div>
      <div v-else class="routing-table-wrap">
        <table class="routing-table">
          <thead>
            <tr>
              <th class="col-scope">作用域</th>
              <th class="col-tier">层级</th>
              <th class="col-type">类型</th>
              <th class="col-pattern">匹配内容</th>
              <th class="col-action">动作</th>
              <th class="col-priority">优先级</th>
              <th class="col-status">状态</th>
              <th class="col-note">备注</th>
              <th v-if="canManage" class="col-ops">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="group in groupedItems" :key="group.key" :class="{ 'is-disabled': !group.enabled }">
              <td class="col-scope">
                <span class="routing-scope-badge" :class="group.scope === 'global' ? 'is-global' : 'is-user'">
                  {{ group.scope === 'global' ? '全局' : group.username }}
                </span>
              </td>
              <td class="col-tier">
                <span
                  class="routing-pill"
                  :class="group.scope === 'user' ? 'is-user-tier' : group.tier === 'force' ? 'is-warning' : 'is-neutral'"
                >
                  {{ group.scope === 'user' ? '用户覆盖' : group.tier === 'force' ? '强制' : '推荐' }}
                </span>
              </td>
              <td class="col-type">
                <code class="routing-type-code">{{ group.match_type }}</code>
              </td>
              <td class="col-pattern">
                <div class="routing-pattern-chips">
                  <span v-for="item in visibleGroupItems(group)" :key="item.id" class="routing-pattern-chip" :title="item.pattern">
                    <span class="routing-chip-text">{{ item.pattern }}</span>
                  </span>
                  <span
                    v-if="group.items.length > 2"
                    class="routing-chip-more"
                    @mouseenter="showGroupPopover($event, group)"
                    @mouseleave="scheduleHidePopover"
                  >
                    +{{ group.items.length - 2 }}
                  </span>
                </div>
              </td>
              <td class="col-action">
                <span
                  class="routing-pill"
                  :class="group.action === 'PROXY' ? 'is-accent' : group.action === 'REJECT' ? 'is-danger' : 'is-success'"
                >
                  {{ actionLabel(group.action) }}
                </span>
              </td>
              <td class="col-priority">
                <span class="routing-priority-num">{{ group.priority }}</span>
              </td>
              <td class="col-status">
                <div class="routing-status-cell">
                  <ToggleSwitch
                    :model-value="group.enabled"
                    label="启用规则"
                    :disabled="!canManage || saving"
                    @update:model-value="(val) => handleToggleGroupEnabled(group, val)"
                  />
                </div>
              </td>
              <td class="col-note">
                <span class="routing-note-text" :title="group.note || ''">{{ group.note || '—' }}</span>
              </td>
              <td v-if="canManage" class="col-ops">
                <div class="routing-row-actions">
                  <button class="secondary compact-button" @click="openEditGroupModal(group)">编辑</button>
                  <button class="secondary compact-button danger-button" @click="handleDeleteGroup(group)">删除</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </article>

    <div v-if="showEditorModal" class="modal-overlay" @click.self="showEditorModal = false">
      <section class="modal-card routing-modal-card">
        <div class="section-head routing-modal-head">
          <h3>{{ editingGroupIds.length ? '编辑分流规则' : '新增分流规则' }}</h3>
          <button class="secondary compact-button" @click="showEditorModal = false">关闭</button>
        </div>
        <div class="form-grid two-up-grid modal-form-grid">
          <label class="form-field">
            <span>作用域</span>
            <select v-model="editorForm.scope">
              <option value="global">全局</option>
              <option value="user">用户覆盖</option>
            </select>
          </label>
          <label v-if="editorForm.scope === 'user'" class="form-field">
            <span>用户名</span>
            <select v-model="editorForm.username">
              <option value="" disabled>选择用户</option>
              <option v-for="name in usernames" :key="name" :value="name">{{ name }}</option>
            </select>
          </label>
          <label v-else class="form-field">
            <span>层级</span>
            <select v-model="editorForm.tier">
              <option value="normal">推荐</option>
              <option value="force">强制</option>
            </select>
          </label>
          <label class="form-field">
            <span>类型</span>
            <select v-model="editorForm.match_type">
              <option value="DOMAIN-SUFFIX">DOMAIN-SUFFIX</option>
              <option value="DOMAIN">DOMAIN</option>
              <option value="DOMAIN-KEYWORD">DOMAIN-KEYWORD</option>
              <option value="IP-CIDR">IP-CIDR</option>
              <option value="IP-CIDR6">IP-CIDR6</option>
            </select>
          </label>
          <label class="form-field">
            <span>动作</span>
            <select v-model="editorForm.action">
              <option value="DIRECT">直连</option>
              <option value="PROXY">代理</option>
              <option value="REJECT">拦截</option>
            </select>
          </label>
          <div class="form-field wide-field">
            <div class="routing-tag-label-row">
              <span class="routing-tag-title">
                匹配内容
                <span v-if="editorPatterns.length" class="routing-tag-count">{{ editorPatterns.length }} 项</span>
              </span>
              <button
                v-if="editorPatterns.length"
                type="button"
                class="routing-tag-clear"
                @click="editorPatterns = []"
              >
                清空
              </button>
            </div>
            <div class="routing-tag-box" @click="focusTagInput">
              <span v-for="(pattern, index) in editorPatterns" :key="`${pattern}-${index}`" class="routing-tag-chip">
                <span class="routing-tag-chip-text">{{ pattern }}</span>
                <button
                  type="button"
                  class="routing-chip-remove"
                  :aria-label="`移除 ${pattern}`"
                  @click.stop="removeEditorPattern(index)"
                >
                  ×
                </button>
              </span>
              <input
                ref="tagInputRef"
                v-model="patternDraft"
                type="text"
                class="routing-tag-input"
                :placeholder="editorPatterns.length ? '' : 'example.com 或 1.2.3.0/24'"
                @keydown="handleTagKeydown"
                @paste="handleTagPaste"
                @blur="commitPatternDraft"
              />
            </div>
          </div>
          <label class="form-field">
            <span>优先级</span>
            <input v-model.number="editorForm.priority" type="number" min="1" max="9999" />
          </label>
          <label class="form-field">
            <span>备注</span>
            <input v-model="editorForm.note" type="text" />
          </label>
        </div>
        <div class="routing-modal-footer">
          <div class="routing-inline-switch">
            <span>启用</span>
            <ToggleSwitch v-model="editorForm.enabled" label="启用规则" />
          </div>
          <div class="routing-modal-actions">
            <button class="secondary" @click="showEditorModal = false">取消</button>
            <button class="primary" :disabled="saving" @click="handleSaveRule">{{ saving ? '保存中...' : '保存' }}</button>
          </div>
        </div>
      </section>
    </div>

    <div v-if="showBatchModal" class="modal-overlay" @click.self="showBatchModal = false">
      <section class="modal-card routing-modal-batch">
        <div class="section-head routing-modal-head">
          <h3>批量导入分流规则</h3>
          <button class="secondary compact-button" @click="showBatchModal = false">关闭</button>
        </div>
        <div class="routing-mode-tabs">
          <button
            type="button"
            class="routing-mode-tab"
            :class="{ active: batchImportMode === 'text' }"
            @click="batchImportMode = 'text'"
          >
            逐行文本
          </button>
          <button
            type="button"
            class="routing-mode-tab"
            :class="{ active: batchImportMode === 'json' }"
            @click="batchImportMode = 'json'"
          >
            JSON 备份
          </button>
        </div>
        <div v-if="batchImportMode === 'text'" class="form-grid two-up-grid modal-form-grid">
          <label class="form-field">
            <span>作用域</span>
            <select v-model="batchForm.scope">
              <option value="global">全局</option>
              <option value="user">用户覆盖</option>
            </select>
          </label>
          <label v-if="batchForm.scope === 'user'" class="form-field">
            <span>用户名</span>
            <select v-model="batchForm.username">
              <option value="" disabled>选择用户</option>
              <option v-for="name in usernames" :key="name" :value="name">{{ name }}</option>
            </select>
          </label>
          <label v-else class="form-field">
            <span>层级</span>
            <select v-model="batchForm.tier">
              <option value="normal">推荐</option>
              <option value="force">强制</option>
            </select>
          </label>
          <label class="form-field">
            <span>类型</span>
            <select v-model="batchForm.match_type">
              <option value="DOMAIN-SUFFIX">DOMAIN-SUFFIX</option>
              <option value="DOMAIN">DOMAIN</option>
              <option value="DOMAIN-KEYWORD">DOMAIN-KEYWORD</option>
              <option value="IP-CIDR">IP-CIDR</option>
              <option value="IP-CIDR6">IP-CIDR6</option>
            </select>
          </label>
          <label class="form-field">
            <span>动作</span>
            <select v-model="batchForm.action">
              <option value="DIRECT">直连</option>
              <option value="PROXY">代理</option>
              <option value="REJECT">拦截</option>
            </select>
          </label>
          <label class="form-field">
            <span>优先级</span>
            <input v-model.number="batchForm.priority" type="number" min="1" max="9999" />
          </label>
          <label class="form-field">
            <span>备注</span>
            <input v-model="batchForm.note" type="text" />
          </label>
          <label class="form-field wide-field">
            <span>匹配列表（每行一条）</span>
            <textarea
              v-model="batchForm.patterns"
              class="config-editor routing-code-textarea"
              rows="7"
              placeholder="openai.com&#10;claude.ai"
              spellcheck="false"
            />
          </label>
        </div>
        <div v-else class="routing-json-import">
          <div class="routing-json-import-bar">
            <label class="secondary compact-button routing-file-trigger">
              选择 JSON 文件
              <input type="file" accept=".json,application/json" hidden @change="handleBatchFileChange" />
            </label>
          </div>
          <label class="form-field">
            <span>JSON 内容</span>
            <textarea
              v-model="batchJsonText"
              class="config-editor routing-code-textarea"
              rows="11"
              placeholder='{"rules":[{"scope":"global","tier":"normal","match_type":"DOMAIN-SUFFIX","pattern":"example.com","action":"PROXY","priority":100,"enabled":true}]}'
              spellcheck="false"
            />
          </label>
        </div>
        <div class="routing-modal-footer">
          <div v-if="batchImportMode === 'text'" class="routing-inline-switch">
            <span>启用</span>
            <ToggleSwitch v-model="batchForm.enabled" label="启用规则" />
          </div>
          <span v-else />
          <div class="routing-modal-actions">
            <button class="secondary" @click="showBatchModal = false">取消</button>
            <button class="primary" :disabled="saving" @click="handleBatchImport">{{ saving ? '导入中...' : '导入' }}</button>
          </div>
        </div>
      </section>
    </div>

    <div v-if="showExportModal" class="modal-overlay" @click.self="showExportModal = false">
      <section class="modal-card routing-modal-preview">
        <div class="section-head routing-modal-head">
          <h3>批量导出分流规则</h3>
          <button class="secondary compact-button" @click="showExportModal = false">关闭</button>
        </div>
        <div class="routing-preview-bar">
          <label class="routing-inline-field">
            <span>导出范围</span>
            <select v-model="exportScope">
              <option value="filtered">当前筛选（{{ filteredItems.length }} 条）</option>
              <option value="all">全部规则（{{ items.length }} 条）</option>
            </select>
          </label>
          <label class="routing-inline-field">
            <span>导出格式</span>
            <select v-model="exportFormat">
              <option value="json">JSON 备份（可再导入）</option>
              <option value="yaml">Clash 规则（YAML）</option>
              <option value="text">纯匹配列表</option>
            </select>
          </label>
          <div class="routing-toolbar-actions">
            <button class="secondary compact-button" :disabled="!exportSourceItems.length" @click="copyTextContent(exportContent, '导出内容')">
              复制内容
            </button>
            <button class="primary compact-button" :disabled="!exportSourceItems.length" @click="downloadExportFile">
              下载文件
            </button>
          </div>
        </div>
        <textarea
          class="config-editor routing-code-textarea"
          :value="exportContent"
          rows="14"
          readonly
          spellcheck="false"
        />
      </section>
    </div>

    <div v-if="showPreviewModal" class="modal-overlay" @click.self="showPreviewModal = false">
      <section class="modal-card routing-modal-preview">
        <div class="section-head routing-modal-head">
          <h3>下发规则预览</h3>
          <button class="secondary compact-button" @click="showPreviewModal = false">关闭</button>
        </div>
        <div class="routing-preview-bar">
          <label class="routing-inline-field">
            <span>用户</span>
            <select v-model="previewUsername" @change="refreshPreview">
              <option value="">仅全局</option>
              <option v-for="name in usernames" :key="name" :value="name">{{ name }}</option>
            </select>
          </label>
          <label class="routing-inline-field">
            <span>下发模式</span>
            <select v-model="previewMode" @change="refreshPreview">
              <option value="all">完整（all）</option>
              <option value="force">仅强制（force）</option>
              <option value="off">纯节点（off）</option>
            </select>
          </label>
          <div class="routing-toolbar-actions">
            <button class="secondary compact-button" :disabled="previewLoading || !previewYaml" @click="copyTextContent(previewYaml, ' YAML')">
              复制 YAML
            </button>
          </div>
        </div>
        <ul v-if="previewConflicts.length" class="routing-conflict-list routing-preview-conflicts">
          <li v-for="(conflict, index) in previewConflicts" :key="index">{{ conflict.message }}</li>
        </ul>
        <textarea
          class="config-editor routing-code-textarea"
          :value="previewLoading ? '加载中…' : previewYaml"
          rows="14"
          readonly
          spellcheck="false"
        />
      </section>
    </div>
    <Teleport to="body">
      <div
        v-if="popoverVisible"
        class="routing-popover"
        :style="popoverStyle"
        @mouseenter="clearPopoverHideTimer"
        @mouseleave="hidePopoverNow"
      >
        <div class="routing-popover-list">
          <span v-for="pattern in popoverPatterns" :key="pattern" class="routing-popover-chip">
            {{ pattern }}
          </span>
        </div>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.routing-page {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  gap: 16px;
  overflow: hidden;
  padding-right: 0;
}

.routing-toolbar,
.routing-conflict-card {
  flex: none;
}

.routing-toolbar {
  padding: 14px 18px;
}

.routing-toolbar-row {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}

.routing-search-input {
  width: 196px;
  height: 38px;
  padding: 0 12px;
  border-radius: 10px;
  border: 1px solid var(--panel-border);
  background: var(--panel-bg-soft);
  color: var(--text-main);
  font: inherit;
  font-size: 13px;
  transition: border-color 0.15s, box-shadow 0.15s;
}

.routing-search-input::placeholder {
  color: var(--text-muted);
}

.routing-inline-field {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
  white-space: nowrap;
}

.routing-inline-field select,
.routing-inline-field input {
  height: 38px;
  padding: 0 10px;
  border-radius: 10px;
  border: 1px solid var(--panel-border);
  background: var(--panel-bg-soft);
  color: var(--text-main);
  font: inherit;
  font-size: 13px;
  transition: border-color 0.15s, box-shadow 0.15s;
}

.routing-inline-field input {
  width: 72px;
  text-align: center;
}

.routing-search-input:focus,
.routing-inline-field select:focus,
.routing-inline-field input:focus {
  outline: none;
  border-color: var(--accent-border);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.routing-divider {
  width: 1px;
  height: 20px;
  background: var(--panel-border-strong);
  flex: none;
}

.routing-inline-switch {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
  white-space: nowrap;
}

.routing-toolbar-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-left: auto;
  flex-wrap: wrap;
}

.routing-toolbar-actions button {
  height: 38px;
  padding: 0 14px;
  border-radius: 10px;
  font-size: 13px;
}

.routing-conflict-card {
  border: 1px solid rgba(251, 191, 36, 0.32);
  padding: 14px 18px;
}

.routing-conflict-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--warning);
  margin-bottom: 8px;
}

.routing-conflict-list {
  margin: 0;
  padding-left: 18px;
  font-size: 12px;
  line-height: 1.7;
  color: var(--text-muted);
}

.routing-table-card {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  padding: 0;
  overflow: hidden;
}

.routing-table-header {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 18px;
  border-bottom: 1px solid var(--panel-border);
}

.routing-table-header h3 {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-strong);
}

.routing-count-badge {
  display: inline-flex;
  align-items: center;
  height: 24px;
  padding: 0 10px;
  border-radius: 999px;
  border: 1px solid var(--panel-border);
  background: var(--panel-bg-soft);
  color: var(--text-muted);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

.routing-table-wrap {
  flex: 1;
  min-height: 0;
  width: 100%;
  overflow: auto;
  scrollbar-width: thin;
  scrollbar-color: rgba(226, 232, 240, 0.18) transparent;
}

.routing-table-wrap::-webkit-scrollbar,
.routing-tag-box::-webkit-scrollbar,
.routing-code-textarea::-webkit-scrollbar {
  width: 6px;
  height: 6px;
}

.routing-table-wrap::-webkit-scrollbar-track,
.routing-tag-box::-webkit-scrollbar-track,
.routing-code-textarea::-webkit-scrollbar-track {
  background: transparent;
}

.routing-table-wrap::-webkit-scrollbar-thumb,
.routing-tag-box::-webkit-scrollbar-thumb,
.routing-code-textarea::-webkit-scrollbar-thumb {
  border: 1px solid transparent;
  border-radius: 999px;
  background: rgba(226, 232, 240, 0.16);
  background-clip: padding-box;
}

.routing-table-wrap::-webkit-scrollbar-thumb:hover,
.routing-tag-box::-webkit-scrollbar-thumb:hover,
.routing-code-textarea::-webkit-scrollbar-thumb:hover {
  background: rgba(148, 197, 255, 0.45);
  background-clip: padding-box;
}

.routing-table-wrap::-webkit-scrollbar-corner {
  background: transparent;
}

.routing-table {
  width: 100%;
  min-width: 960px;
  border-collapse: collapse;
  table-layout: fixed;
}

.routing-table thead th {
  position: sticky;
  top: 0;
  z-index: 2;
  padding: 11px 14px;
  background: rgba(14, 23, 39, 0.82);
  backdrop-filter: blur(12px);
  -webkit-backdrop-filter: blur(12px);
  border-bottom: 1px solid var(--panel-border-strong);
  font-size: 12px;
  font-weight: 600;
  color: var(--text-muted);
  text-align: left;
  white-space: nowrap;
}

.routing-table tbody td {
  padding: 10px 14px;
  border-bottom: 1px solid rgba(148, 163, 184, 0.09);
  font-size: 13px;
  color: var(--text-main);
  vertical-align: middle;
}

.routing-table tbody tr {
  transition: background-color 0.14s ease;
}

.routing-table tbody tr:hover {
  background: rgba(79, 140, 255, 0.06);
}

.routing-table tbody tr:last-child td {
  border-bottom: none;
}

.routing-table tbody tr.is-disabled {
  opacity: 0.52;
}

.col-scope {
  width: 90px;
}

.col-tier {
  width: 90px;
}

.col-type {
  width: 142px;
}

.col-pattern {
  width: 34%;
  min-width: 260px;
}

.col-action {
  width: 78px;
}

.col-priority {
  width: 68px;
  text-align: center !important;
}

.col-status {
  width: 68px;
  text-align: center !important;
}

.col-note {
  width: auto;
}

.col-ops {
  width: 128px;
  text-align: right !important;
}

.routing-scope-badge,
.routing-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 24px;
  padding: 0 9px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  border: 1px solid transparent;
}

.routing-scope-badge.is-global {
  color: var(--text-muted);
  background: rgba(148, 163, 184, 0.1);
  border-color: rgba(148, 163, 184, 0.18);
}

.routing-scope-badge.is-user {
  color: #93c5fd;
  background: rgba(79, 140, 255, 0.14);
  border-color: rgba(79, 140, 255, 0.3);
}

.routing-pill.is-warning {
  color: #fcd34d;
  background: rgba(251, 191, 36, 0.14);
  border-color: rgba(251, 191, 36, 0.28);
}

.routing-pill.is-user-tier {
  color: #a5b4fc;
  background: rgba(99, 102, 241, 0.16);
  border-color: rgba(99, 102, 241, 0.32);
}

.routing-pill.is-neutral {
  color: #cbd5e1;
  background: rgba(148, 163, 184, 0.12);
  border-color: rgba(148, 163, 184, 0.2);
}

.routing-pill.is-success {
  color: #6ee7b7;
  background: rgba(52, 211, 153, 0.14);
  border-color: rgba(52, 211, 153, 0.28);
}

.routing-pill.is-accent {
  color: #93c5fd;
  background: rgba(79, 140, 255, 0.16);
  border-color: rgba(79, 140, 255, 0.32);
}

.routing-pill.is-danger {
  color: #fca5a5;
  background: rgba(248, 113, 113, 0.15);
  border-color: rgba(248, 113, 113, 0.3);
}

.routing-type-code {
  display: inline-block;
  padding: 3px 8px;
  border-radius: 6px;
  background: rgba(148, 163, 184, 0.08);
  border: 1px solid rgba(148, 163, 184, 0.14);
  color: #cbd5e1;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  white-space: nowrap;
}

.routing-pattern-chips {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: nowrap;
  overflow: hidden;
}

.routing-pattern-chip {
  display: inline-flex;
  align-items: center;
  max-width: 190px;
  height: 26px;
  padding: 0 9px;
  border-radius: 7px;
  border: 1px solid rgba(148, 163, 184, 0.18);
  background: rgba(15, 23, 42, 0.78);
  color: var(--text-strong);
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  font-weight: 500;
}

.routing-chip-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.routing-chip-remove {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 15px;
  height: 15px;
  padding: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--text-muted);
  font-size: 13px;
  line-height: 1;
  flex: none;
}

.routing-chip-remove:hover:not(:disabled) {
  background: rgba(248, 113, 113, 0.22);
  color: #fca5a5;
}

.routing-chip-more {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 24px;
  padding: 0 8px;
  border-radius: 999px;
  border: 1px solid var(--accent-border);
  background: var(--accent-soft);
  color: #93c5fd;
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  flex: none;
  cursor: default;
}

.routing-chip-more:hover {
  background: rgba(79, 140, 255, 0.26);
}

.routing-priority-num {
  font-variant-numeric: tabular-nums;
  color: var(--text-muted);
  font-size: 13px;
}

.routing-status-cell {
  display: flex;
  justify-content: center;
}

.routing-status-cell :deep(.toggle-switch) {
  width: 38px;
  height: 22px;
  padding: 3px;
}

.routing-status-cell :deep(.toggle-switch span) {
  width: 14px;
  height: 14px;
}

.routing-status-cell :deep(.toggle-switch.enabled span) {
  transform: translateX(16px);
}

.routing-note-text {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-muted);
  font-size: 13px;
}

.routing-row-actions {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
  white-space: nowrap;
}

.routing-row-actions .compact-button {
  height: 30px;
  padding: 0 10px;
  font-size: 12px;
  border-radius: 8px;
}

.routing-modal-card {
  width: min(640px, 100%);
}

.routing-modal-batch {
  width: min(640px, 100%);
}

.routing-modal-preview {
  width: min(740px, 100%);
}

.routing-modal-head {
  padding-bottom: 14px;
  border-bottom: 1px solid var(--panel-border);
}

.routing-modal-head h3 {
  margin: 0;
  font-size: 17px;
  font-weight: 600;
  color: var(--text-strong);
}

.routing-tag-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.routing-tag-title {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.routing-tag-count {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 8px;
  border-radius: 999px;
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
  color: #93c5fd;
  font-size: 11px;
  font-weight: 500;
}

.routing-tag-clear {
  padding: 2px 8px;
  border-radius: 6px;
  background: transparent;
  color: var(--text-muted);
  font-size: 12px;
}

.routing-tag-clear:hover {
  background: rgba(148, 163, 184, 0.12);
  color: var(--text-main);
}

.routing-tag-box {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-height: 46px;
  max-height: 156px;
  overflow-y: auto;
  padding: 8px 10px;
  border: 1px solid rgba(148, 163, 184, 0.2);
  border-radius: 14px;
  background: rgba(8, 17, 32, 0.85);
  cursor: text;
  transition: border-color 0.15s, box-shadow 0.15s;
  scrollbar-width: thin;
  scrollbar-color: rgba(226, 232, 240, 0.18) transparent;
}

.routing-tag-box:focus-within {
  border-color: rgba(96, 165, 250, 0.5);
  box-shadow: 0 0 0 4px rgba(37, 99, 235, 0.12);
}

.routing-tag-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  height: 28px;
  padding: 0 9px;
  border-radius: 8px;
  border: 1px solid rgba(148, 163, 184, 0.2);
  background: rgba(30, 41, 59, 0.82);
  color: var(--text-strong);
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
}

.routing-tag-chip-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.routing-tag-input {
  flex: 1 1 160px;
  min-width: 140px;
  min-height: 28px !important;
  height: 28px;
  padding: 0 4px !important;
  border: none !important;
  border-radius: 0 !important;
  background: transparent !important;
  box-shadow: none !important;
  color: var(--text-main);
  font-size: 13px;
}

.routing-tag-input:focus {
  outline: none;
  box-shadow: none !important;
}

.routing-mode-tabs {
  display: inline-flex;
  gap: 6px;
  margin-top: 16px;
  padding: 4px;
  border-radius: 10px;
  border: 1px solid var(--panel-border);
  background: var(--panel-bg-soft);
}

.routing-mode-tab {
  height: 30px;
  padding: 0 14px;
  border-radius: 8px;
  background: transparent;
  color: var(--text-muted);
  font-size: 12px;
  font-weight: 500;
}

.routing-mode-tab.active {
  background: var(--accent-soft);
  color: #bfdbfe;
  border: 1px solid var(--accent-border);
}

.routing-json-import {
  margin-top: 16px;
  display: grid;
  gap: 12px;
}

.routing-json-import-bar {
  display: flex;
  align-items: center;
  gap: 10px;
}

.routing-file-trigger {
  display: inline-flex;
  align-items: center;
  height: 34px;
  padding: 0 12px;
  border-radius: 9px;
  cursor: pointer;
}

.routing-modal-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 22px;
  padding-top: 16px;
  border-top: 1px solid var(--panel-border);
}

.routing-modal-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}

.routing-preview-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  margin: 16px 0 12px;
}

.routing-preview-conflicts {
  margin-bottom: 12px;
}

.routing-code-textarea {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  line-height: 1.6;
  scrollbar-width: thin;
  scrollbar-color: rgba(226, 232, 240, 0.18) transparent;
}

@media (max-width: 1024px) {
  .routing-page {
    height: auto;
    overflow: visible;
  }

  .routing-table-card {
    overflow: visible;
  }

  .routing-table-wrap {
    overflow-x: auto;
    overflow-y: visible;
  }
}

@media (max-width: 720px) {
  .routing-divider {
    display: none;
  }

  .routing-search-input {
    width: 100%;
  }

  .routing-toolbar-actions {
    margin-left: 0;
  }

  .routing-modal-card .two-up-grid,
  .routing-modal-batch .two-up-grid {
    grid-template-columns: 1fr;
  }
}
</style>

<style>
.routing-popover {
  position: fixed;
  z-index: 90;
  padding: 10px;
  border-radius: 12px;
  border: 1px solid var(--panel-border-strong);
  background: rgba(15, 23, 42, 0.96);
  box-shadow: 0 14px 36px rgba(0, 0, 0, 0.45);
  backdrop-filter: blur(12px);
  max-height: 240px;
  overflow-y: auto;
  scrollbar-width: thin;
  scrollbar-color: rgba(226, 232, 240, 0.18) transparent;
}

.routing-popover::-webkit-scrollbar {
  width: 5px;
}

.routing-popover::-webkit-scrollbar-track {
  background: transparent;
}

.routing-popover::-webkit-scrollbar-thumb {
  border: 1px solid transparent;
  border-radius: 999px;
  background: rgba(226, 232, 240, 0.16);
  background-clip: padding-box;
}

.routing-popover-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.routing-popover-chip {
  display: inline-flex;
  align-items: center;
  height: 26px;
  padding: 0 9px;
  border-radius: 7px;
  border: 1px solid rgba(148, 163, 184, 0.2);
  background: rgba(30, 41, 59, 0.85);
  color: var(--text-strong);
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  white-space: nowrap;
}
</style>
