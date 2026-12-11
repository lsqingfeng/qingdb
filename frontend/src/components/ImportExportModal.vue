<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Download, Upload, X } from 'lucide-vue-next'
import { ExportNavicatNCX, ImportNavicatNCX } from '../../wailsjs/go/main/App'
import type { ncx } from '../../wailsjs/go/models'
import { databaseLabel, errorMessage, type Connection } from '../types'
import DbIcon from './DbIcon.vue'

const props = defineProps<{
  mode: 'import' | 'export'
  preview?: ncx.PreviewResult
  connections: Connection[]
}>()
const emit = defineEmits<{
  close: []
  imported: [result: ncx.ImportResult]
  'import-failed': []
  exported: [path: string]
}>()
const dialog = ref<HTMLDialogElement>()
const conflictMode = ref<'skip' | 'rename' | 'overwrite'>('skip')
const includePasswords = ref(false)
const busy = ref(false)
const failure = ref('')

function endpoint(filePath: string, host: string, port: number) {
  if (filePath) return filePath
  if (!host || !port) return host
  return (host.includes(':') && !host.startsWith('[') ? '[' + host + ']' : host) + ':' + port
}

const rows = computed(() => {
  if (props.mode === 'import') {
    return (props.preview?.items ?? []).map((item, index) => ({
      key: index, value: item.name, name: item.name, dbType: item.dbType, label: item.navicatType,
      address: endpoint(item.filePath, item.host, item.port), ssh: item.sshEnabled,
      conflict: item.conflict, supported: item.supported, skipReason: item.skipReason,
    }))
  }
  return props.connections.map(connection => ({
    key: connection.id, value: connection.id, name: connection.name, dbType: connection.type,
    label: databaseLabel(connection.type), address: endpoint(connection.filePath, connection.host, connection.port),
    ssh: connection.ssh.enabled, conflict: false, supported: true, skipReason: '',
  }))
})
const selectable = computed(() => rows.value.filter(row => row.supported).map(row => row.value))
const selected = ref(new Set(selectable.value))
const selectedCount = computed(() => selectable.value.filter(value => selected.value.has(value)).length)
const hasDuplicateNames = computed(() => props.mode === 'import' && new Set(selectable.value).size < selectable.value.length)
const skippedTypes = computed(() => Object.entries(props.preview?.skippedByType ?? {})
  .sort(([left], [right]) => left.localeCompare(right))
  .map(([type, count]) => type + '×' + count)
  .join('、'))

onMounted(() => dialog.value?.showModal())

function close() {
  if (!busy.value) emit('close')
}

function toggleSelection(value: string) {
  if (selected.value.has(value)) selected.value.delete(value)
  else selected.value.add(value)
}

async function submit() {
  if (busy.value || !selectedCount.value) return
  busy.value = true
  failure.value = ''
  const selection = [...new Set(selectable.value.filter(value => selected.value.has(value)))]
  try {
    if (props.mode === 'import' && props.preview) {
      const result = await ImportNavicatNCX(props.preview.filePath, selection, conflictMode.value)
      emit('imported', result)
    } else if (props.mode === 'export') {
      const path = await ExportNavicatNCX(selection, includePasswords.value)
      if (path) emit('exported', path)
    }
  } catch (error) {
    failure.value = errorMessage(error)
    if (props.mode === 'import') emit('import-failed')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <dialog ref="dialog" class="modal ncx-dialog" aria-labelledby="ncx-title" @cancel.prevent="close">
    <header class="dialog-header">
      <Download v-if="mode === 'import'" :size="16" /><Upload v-else :size="16" />
      <h2 id="ncx-title">{{ mode === 'import' ? '导入 Navicat 连接' : '导出 Navicat 连接' }}</h2>
      <button type="button" class="icon-button push-right" aria-label="关闭" :disabled="busy" @click="close"><X :size="15" /></button>
    </header>
    <div class="modal-body">
      <template v-if="mode === 'import' && preview">
        <p class="mono muted ellipsis" :title="preview.filePath">{{ preview.filePath }}</p>
        <p>
          共发现 {{ preview.totalCount }} 个连接，可导入 {{ preview.importableCount }} 个，暂不支持 {{ preview.skippedCount }} 个
          <span v-if="skippedTypes" class="muted">（{{ skippedTypes }}）</span>
        </p>
        <details v-if="preview.warnings.length" class="notice warning ncx-warnings" open>
          <summary>{{ preview.warnings.length }} 条解析提示</summary>
          <ul><li v-for="(warning, index) in preview.warnings" :key="index">{{ warning }}</li></ul>
        </details>
        <label class="ncx-controls">
          同名连接
          <select v-model="conflictMode" :disabled="busy">
            <option value="skip">跳过同名</option>
            <option value="rename">自动重命名</option>
            <option value="overwrite">覆盖同名</option>
          </select>
        </label>
        <p v-if="hasDuplicateNames" class="muted">文件中同名的连接会一起勾选，并按所选策略处理。</p>
      </template>

      <div class="ncx-controls">
        <span class="muted" aria-live="polite">已选择 {{ selectedCount }} / {{ selectable.length }} 个连接</span>
        <button type="button" class="button push-right" :disabled="busy || selectedCount === selectable.length" @click="selected = new Set(selectable)">全选</button>
        <button type="button" class="button" :disabled="busy || !selectedCount" @click="selected = new Set()">取消全选</button>
      </div>
      <ul v-if="rows.length" class="ncx-list" aria-label="连接列表">
        <li v-for="row in rows" :key="row.key">
          <label class="ncx-row" :class="{ muted: !row.supported }">
            <input type="checkbox" :checked="row.supported && selected.has(row.value)" :disabled="busy || !row.supported"
              @change="toggleSelection(row.value)" />
            <DbIcon :type="row.dbType" :size="17" />
            <span class="ncx-connection">
              <strong class="ellipsis" :title="row.name">{{ row.name }}</strong>
              <span v-if="row.address" class="mono muted ellipsis" :title="row.address">{{ row.address }}</span>
            </span>
            <span class="ncx-badge">{{ row.label }}</span>
            <span v-if="row.ssh" class="ncx-badge">SSH</span>
            <span v-if="row.conflict" class="ncx-badge ncx-conflict">同名</span>
            <span v-if="row.skipReason" class="ncx-badge" :title="row.skipReason">不支持</span>
          </label>
        </li>
      </ul>
      <p v-else class="muted">{{ mode === 'import' ? '文件中没有连接' : '暂无可导出的连接' }}</p>
      <label v-if="mode === 'export'" class="ncx-controls">
        <input v-model="includePasswords" type="checkbox" :disabled="busy" />
        同时导出加密密码（Navicat 12+ 兼容）
      </label>
      <div v-if="failure" class="notice error" role="alert">{{ failure }}</div>
    </div>
    <footer class="dialog-footer">
      <button type="button" class="button push-right" :disabled="busy" @click="close">取消</button>
      <button type="button" class="button primary" :disabled="busy || !selectedCount" @click="submit">
        {{ mode === 'import' ? (busy ? '正在导入…' : '导入所选连接') : (busy ? '正在导出…' : '导出 .ncx...') }}
      </button>
    </footer>
  </dialog>
</template>
