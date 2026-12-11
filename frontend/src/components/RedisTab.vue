<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { KeyRound, Plus, RefreshCw, Search, Trash2, X } from 'lucide-vue-next'
import { DeleteRedisKeys, GetRedisKey, ListRedisKeys, RenameRedisKey, SaveRedisKey, SetRedisTTL } from '../../wailsjs/go/main/App'
import type { model } from '../../wailsjs/go/models'
import { errorMessage } from '../types'
import { editableRedisTypes, formatRedisJSON, isPartialRedisValue, mergeRedisKeys, redisSaveTTL, redisTTL, redisTypeLabels, redisTypes } from '../utils/redis'
import { copyText } from '../utils/sqlCopy'

const props = defineProps<{ connId: string; schema: string; online: boolean; refreshVersion: number }>()
const emit = defineEmits<{ changed: [] }>()
const pattern = ref('')
const typeFilter = ref('')
const items = ref<model.RedisKeyItem[]>([])
const checked = ref(new Set<string>())
const selected = ref<string>()
const detail = ref<model.RedisKeyDetail>()
const creating = ref(false)
const keyName = ref('')
const keyInput = ref<HTMLInputElement>()
const type = ref<string>('string')
const ttl = ref<number | string>(-1)
const value = ref('')
const rows = ref<{ id: number; name: string; value: string; score: number | string }[]>([])
const cursor = ref(0)
const total = ref(0)
const hasMore = ref(false)
const scanning = ref(false)
const loading = ref(false)
const working = ref(false)
const notice = ref<{ kind: 'error' | 'success'; text: string }>()
const deleteDialog = ref<HTMLDialogElement>()
const deleteTargets = ref<string[]>([])
let nextRowId = 0
let scanVersion = 0
let detailVersion = 0
let sampledAt = 0
let scanFilter = { pattern: '', typeFilter: '' }

const partial = computed(() => !!detail.value && isPartialRedisValue(detail.value))
const canSave = computed(() => (creating.value || !!detail.value) && editableRedisTypes.some(kind => kind === type.value) && !partial.value)
const rowEditor = computed(() => type.value === 'hash' || type.value === 'zset' || type.value === 'list' || type.value === 'set')
const bytes = computed(() => new TextEncoder().encode(value.value).length)
const leftDeleteTargets = computed(() => checked.value.size ? [...checked.value] : selected.value === undefined ? [] : [selected.value])

function message(kind: 'error' | 'success', text: string) {
  notice.value = { kind, text }
}

function addRow(name = '', value = '', score: number | string = 0) {
  rows.value.push({ id: ++nextRowId, name, value, score })
}

async function scan(append = false) {
  if (!props.online || (append && (scanning.value || !hasMore.value))) return
  const version = ++scanVersion
  if (!append) {
    scanFilter = { pattern: pattern.value || '*', typeFilter: typeFilter.value }
    cursor.value = 0
    hasMore.value = false
    items.value = []
    checked.value = new Set()
    total.value = 0
  }
  scanning.value = true
  try {
    const page = await ListRedisKeys({ connId: props.connId, schema: props.schema, ...scanFilter, cursor: cursor.value, count: 200 })
    if (version !== scanVersion) return
    items.value = mergeRedisKeys(items.value, page.keys ?? [])
    cursor.value = page.cursor
    total.value = page.totalHint
    hasMore.value = page.hasMore
  } catch (error) {
    if (version === scanVersion) message('error', errorMessage(error))
  } finally {
    if (version === scanVersion) scanning.value = false
  }
}

function refresh() {
  notice.value = undefined
  void scan()
  if (selected.value !== undefined && !detail.value && !working.value) void openKey(selected.value)
}

function resetEditor() {
  detailVersion++
  selected.value = undefined
  detail.value = undefined
  creating.value = false
  loading.value = false
  keyName.value = ''
  type.value = 'string'
  ttl.value = -1
  value.value = ''
  rows.value = []
}

function applyDetail(result: model.RedisKeyDetail, time: number) {
  detail.value = result
  selected.value = result.key
  keyName.value = result.key
  type.value = result.type
  ttl.value = result.ttl
  sampledAt = time
  value.value = result.stringValue
  rows.value = []
  for (const entry of result.hashEntries ?? []) addRow(entry.field, entry.value)
  const members = result.type === 'list' ? result.listItems : result.setMembers
  for (const item of members ?? []) addRow(item)
  for (const entry of result.zsetMembers ?? []) addRow(entry.member, '', Number.isFinite(entry.score) ? entry.score : String(entry.score))
}

async function openKey(key: string, clearNotice = true) {
  if (!props.online) return
  if (clearNotice) notice.value = undefined
  resetEditor()
  selected.value = key
  const version = detailVersion
  loading.value = true
  try {
    const result = await GetRedisKey(props.connId, props.schema, key)
    if (version === detailVersion) applyDetail(result, Date.now())
  } catch (error) {
    if (version === detailVersion) message('error', errorMessage(error))
  } finally {
    if (version === detailVersion) loading.value = false
  }
}

async function newKey() {
  resetEditor()
  creating.value = true
  notice.value = undefined
  await nextTick()
  keyInput.value?.focus()
}

async function mutate(action: () => Promise<void>) {
  if (!props.online || working.value) return
  const version = detailVersion
  working.value = true
  notice.value = undefined
  try {
    await action()
  } catch (error) {
    if (version === detailVersion) message('error', errorMessage(error))
  } finally {
    working.value = false
  }
}

function save() {
  if (!canSave.value) return
  return mutate(async () => {
    const original = detail.value
    const key = original?.key ?? keyName.value
    if (!key) throw new Error('请输入键名')
    if (original && keyName.value !== key) throw new Error('请先重命名，或恢复原键名')
    const kind = type.value
    const entries = rows.value
    if (kind !== 'string' && !entries.length) throw new Error('请至少添加一条数据')
    if (kind !== 'string' && kind !== 'list' && new Set(entries.map(row => row.name)).size !== entries.length) {
      throw new Error(kind === 'hash' ? '字段名称不能重复' : '成员不能重复')
    }
    const scores = kind === 'zset' ? entries.map(({ name, score }) => {
      if (score === '' || !Number.isFinite(Number(score))) throw new Error('请输入有效的 Score')
      return { member: name, score: Number(score) }
    }) : []
    const seconds = redisSaveTTL(ttl.value, original && { ttl: original.ttl, sampledAt })
    const version = detailVersion
    const payload: model.RedisSaveKeyRequest = {
      connId: props.connId, schema: props.schema, key, type: kind, ttl: seconds, createOnly: creating.value,
      stringValue: value.value, hashEntries: kind === 'hash' ? entries.map(row => ({ field: row.name, value: row.value })) : [],
      listItems: kind === 'list' ? entries.map(row => row.name) : [], setMembers: kind === 'set' ? entries.map(row => row.name) : [],
      zsetMembers: scores,
    }
    await SaveRedisKey(payload)
    if (version !== detailVersion) return
    message('success', '已保存')
    // Keep the committed value available even if the follow-up SCAN fails.
    detail.value = { ...payload, length: kind === 'string' ? bytes.value : entries.length, streamEntries: [] }
    ttl.value = seconds
    sampledAt = Date.now()
    selected.value = key
    creating.value = false
    emit('changed')
    await scan()
  })
}

function rename() {
  const original = detail.value
  const name = keyName.value
  if (!original || !name || name === original.key) return
  return mutate(async () => {
    const version = detailVersion
    await RenameRedisKey(props.connId, props.schema, original.key, name)
    if (version !== detailVersion) return
    detail.value = { ...original, key: name }
    selected.value = name
    message('success', '已重命名')
    await scan()
  })
}

function setTTL() {
  const original = detail.value
  if (!original) return
  return mutate(async () => {
    const seconds = redisTTL(ttl.value)
    const version = detailVersion
    await SetRedisTTL(props.connId, props.schema, original.key, seconds)
    if (version !== detailVersion) return
    detail.value = { ...original, ttl: seconds }
    ttl.value = seconds
    sampledAt = Date.now()
    items.value = items.value.map(item => item.key === original.key ? { ...item, ttl: seconds } : item)
    message('success', '已设置 TTL')
    if (scanning.value) await scan()
  })
}

function askDelete(keys: string[]) {
  if (!props.online || working.value || !keys.length) return
  deleteTargets.value = [...keys]
  deleteDialog.value?.showModal()
}

function cancelDelete() {
  deleteDialog.value?.close()
  deleteTargets.value = []
}

function removeKeys() {
  const keys = [...deleteTargets.value]
  cancelDelete()
  if (!keys.length) return
  return mutate(async () => {
    const version = detailVersion
    const count = await DeleteRedisKeys(props.connId, props.schema, keys)
    if (version !== detailVersion) return
    if (selected.value !== undefined && keys.includes(selected.value)) resetEditor()
    message('success', '已删除 ' + count.toLocaleString() + ' 个键')
    emit('changed')
    await scan()
  })
}

function formatJSON(pretty: boolean) {
  try {
    value.value = formatRedisJSON(value.value, pretty)
    message('success', pretty ? '已格式化 JSON' : '已压缩 JSON')
  } catch {
    message('error', '值不是有效的 JSON')
  }
}

async function copyValue() {
  try {
    await copyText(value.value)
    message('success', '已复制值')
  } catch (error) {
    message('error', errorMessage(error))
  }
}

watch(() => [props.connId, props.schema, props.online] as const, () => {
  scanVersion++
  scanning.value = false
  resetEditor()
  cancelDelete()
  items.value = []
  checked.value = new Set()
  hasMore.value = false
  total.value = 0
  notice.value = undefined
  if (props.online) void scan()
}, { immediate: true })
watch(() => props.refreshVersion, refresh)
</script>

<template>
  <section class="tab-content" aria-label="Redis 键浏览">
    <div v-if="notice" class="notice" :class="notice.kind === 'error' ? 'error' : 'success'" :role="notice.kind === 'error' ? 'alert' : 'status'">
      <span>{{ notice.text }}</span>
      <button type="button" class="icon-button push-right" aria-label="关闭提示" @click="notice = undefined"><X :size="14" /></button>
    </div>
    <div class="redis-browser">
      <aside class="redis-key-pane" aria-label="键列表">
        <form class="toolbar redis-filters" @submit.prevent="refresh">
          <label class="search-field">
            <Search :size="14" />
            <input v-model="pattern" aria-label="键匹配模式" placeholder="* 或 user:*" :disabled="!online || working" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
          </label>
          <select v-model="typeFilter" aria-label="键类型过滤" :disabled="!online || working" @change="refresh">
            <option value="">全部</option>
            <option v-for="kind in redisTypes" :key="kind">{{ kind }}</option>
          </select>
        </form>
        <div class="toolbar">
          <button type="button" class="button" :disabled="!online || working" @click="newKey"><Plus :size="14" /> 新建 Key</button>
          <button type="button" class="button" :disabled="!online || working || scanning" @click="refresh"><RefreshCw :size="14" /> 刷新</button>
          <button type="button" class="button" :disabled="!online || working || !leftDeleteTargets.length" @click="askDelete(leftDeleteTargets)"><Trash2 :size="14" /> 删除</button>
        </div>
        <div class="redis-key-list" :aria-busy="scanning">
          <p v-if="!items.length" class="result-placeholder" role="status">
            {{ !online ? '打开 Redis 连接后浏览键' : scanning ? '正在扫描键…' : hasMore ? '当前批次没有匹配的键' : '没有匹配的键' }}
          </p>
          <div v-for="item in items" :key="item.key" class="redis-key-row" :class="{ selected: item.key === selected }">
            <input v-model="checked" type="checkbox" :value="item.key" :aria-label="'勾选键 ' + item.key" :disabled="working" />
            <button type="button" class="redis-key-select" :disabled="working" :aria-pressed="item.key === selected" @click="openKey(item.key)">
              <span class="redis-type mono" :data-redis-type="item.type">{{ redisTypeLabels[item.type] ?? item.type }}</span>
              <span class="mono ellipsis" :title="item.key">{{ item.key || '（空键名）' }}</span>
              <span class="redis-ttl mono push-right">{{ item.ttl === -1 ? '永久' : item.ttl + 's' }}</span>
            </button>
          </div>
        </div>
        <footer class="redis-key-footer">
          <span class="muted" role="status">已加载 {{ items.length.toLocaleString() }} / 约 {{ total.toLocaleString() }} 键</span>
          <button v-if="hasMore" type="button" class="button compact push-right" :disabled="scanning || working" @click="scan(true)">
            {{ scanning ? '扫描中…' : 'SCAN 加载更多' }}
          </button>
        </footer>
      </aside>
      <div class="redis-detail">
        <div v-if="!creating && !detail" class="result-placeholder" role="status">
          <KeyRound :size="17" /> {{ loading ? '正在读取键值…' : '选择一个键查看详情，或新建 Key' }}
        </div>
        <template v-else>
          <div class="toolbar redis-detail-toolbar">
            <input ref="keyInput" v-model="keyName" class="mono redis-key-name" aria-label="键名" placeholder="键名" :disabled="working" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
            <button v-if="detail" type="button" class="button" :disabled="working || !keyName || keyName === detail.key" @click="rename">重命名</button>
            <select v-if="creating" v-model="type" aria-label="新键类型" :disabled="working" @change="rows = []">
              <option v-for="kind in editableRedisTypes" :key="kind">{{ kind }}</option>
            </select>
            <span v-else class="redis-type mono" :data-redis-type="type">{{ redisTypeLabels[type] ?? type }}</span>
            <label class="toolbar-field">TTL
              <input v-model="ttl" class="mono redis-ttl-input" type="number" min="-1" step="1" title="-1 表示永不过期" aria-label="TTL（秒，-1 表示永不过期）" :disabled="working" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
            </label>
            <button v-if="detail" type="button" class="button" :disabled="working" @click="setTTL">设置 TTL</button>
            <button type="button" class="button primary" :disabled="working || !canSave" @click="save">保存</button>
            <button v-if="detail" type="button" class="button danger-text" :disabled="working" @click="askDelete([detail.key])">删除</button>
          </div>
          <p v-if="partial && detail" class="notice warning" role="status">只读预览，共 {{ detail.length.toLocaleString() }} 条，当前仅显示部分数据。</p>
          <div v-if="type === 'string'" class="redis-string-editor">
            <div class="toolbar">
              <button type="button" class="button compact" :disabled="working" @click="formatJSON(true)">JSON 格式化</button>
              <button type="button" class="button compact" :disabled="working" @click="formatJSON(false)">JSON 压缩</button>
              <button type="button" class="button compact" :disabled="working" @click="copyValue">复制值</button>
              <span class="mono muted push-right">{{ bytes.toLocaleString() }} 字节</span>
            </div>
            <textarea v-model="value" class="redis-textarea mono" aria-label="字符串值" :readonly="working" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false"></textarea>
          </div>
          <div v-else-if="rowEditor" class="redis-editor-scroll">
            <table class="metadata-table redis-value-table">
              <thead><tr>
                <th v-if="type === 'list'">索引</th>
                <th>{{ type === 'hash' ? 'Field' : type === 'list' ? '元素' : 'Member' }}</th>
                <th v-if="type === 'hash' || type === 'zset'">{{ type === 'hash' ? 'Value' : 'Score' }}</th>
                <th v-if="!partial" aria-label="行操作"></th>
              </tr></thead>
              <tbody><tr v-for="(row, index) in rows" :key="row.id">
                <td v-if="type === 'list'" class="mono muted">{{ index }}</td>
                <td><input v-model="row.name" class="mono" :aria-label="'第 ' + (index + 1) + ' 行' + (type === 'hash' ? ' Field' : ' 成员')" :readonly="working || partial" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></td>
                <td v-if="type === 'hash'"><input v-model="row.value" class="mono" :aria-label="'第 ' + (index + 1) + ' 行 Value'" :readonly="working" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></td>
                <td v-else-if="type === 'zset'">
                  <span v-if="partial" class="mono">{{ row.score }}</span>
                  <input v-else v-model="row.score" class="mono" type="number" step="any" :aria-label="'第 ' + (index + 1) + ' 行 Score'" :readonly="working" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
                </td>
                <td v-if="!partial"><button type="button" class="icon-button" :aria-label="'移除第 ' + (index + 1) + ' 行'" :disabled="working" @click="rows.splice(index, 1)"><X :size="14" /></button></td>
              </tr></tbody>
            </table>
            <div v-if="!partial" class="toolbar redis-add-row">
              <button type="button" class="button" :disabled="working" @click="addRow()"><Plus :size="14" /> {{ type === 'hash' ? '添加字段' : type === 'list' ? '添加元素' : '添加成员' }}</button>
            </div>
          </div>
          <div v-else-if="type === 'stream'" class="redis-editor-scroll">
            <table class="metadata-table redis-value-table">
              <thead><tr><th>ID</th><th>字段</th></tr></thead>
              <tbody><tr v-for="entry in detail?.streamEntries ?? []" :key="entry.id">
                <td class="mono">{{ entry.id }}</td>
                <td><dl class="redis-stream-fields mono"><template v-for="(fieldValue, field) in entry.fields" :key="field"><dt>{{ field }}</dt><dd>{{ fieldValue }}</dd></template></dl></td>
              </tr></tbody>
            </table>
          </div>
        </template>
      </div>
    </div>
    <dialog ref="deleteDialog" class="modal delete-dialog" aria-label="删除 Redis 键" @cancel.prevent="cancelDelete">
      <header class="dialog-header"><Trash2 :size="16" class="danger-text" /><h2>删除 Redis 键</h2></header>
      <div class="modal-body"><p>确定从 {{ schema }} 删除 {{ deleteTargets.length.toLocaleString() }} 个键？</p>
        <p v-if="deleteTargets.length === 1" class="mono redis-delete-name">{{ deleteTargets[0] || '（空键名）' }}</p>
      </div>
      <footer class="dialog-footer">
        <button type="button" class="button push-right" autofocus @click="cancelDelete">取消</button>
        <button type="button" class="button danger-button" @click="removeKeys">确定删除</button>
      </footer>
    </dialog>
  </section>
</template>
