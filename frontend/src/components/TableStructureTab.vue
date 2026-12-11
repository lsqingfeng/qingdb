<script setup lang="ts">
import { onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { EditorState } from '@codemirror/state'
import { defaultHighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { sql } from '@codemirror/lang-sql'
import { oneDark } from '@codemirror/theme-one-dark'
import { EditorView, lineNumbers } from '@codemirror/view'
import { Clipboard, FileCode2, KeyRound, LoaderCircle, RefreshCw } from 'lucide-vue-next'
import type { model } from '../../wailsjs/go/models'
import { errorMessage, type ObjectTarget, type Theme } from '../types'
import { copyText } from '../utils/sqlCopy'

const props = defineProps<{
  connId: string; target: ObjectTarget; online: boolean; theme: Theme; refreshVersion: number; metadataError: string
  loadMetadata: (id: string, schema: string, table: string, refresh?: boolean) => Promise<model.TableMeta | undefined>
}>()
const metadata = shallowRef<model.TableMeta>()
const loading = ref(false)
const copyStatus = ref('')
const copyFailed = ref(false)
const section = ref('columns')
const sections = [
  { id: 'columns', label: '栏位' }, { id: 'indexes', label: '索引' }, { id: 'ddl', label: 'SQL 预览' },
]
const ddlHost = ref<HTMLElement>()
let editor: EditorView | undefined
let version = 0

watch(() => [props.online, props.refreshVersion] as const, ([online], previous) => {
  if (online) void reload(previous?.[0] === true && previous[1] !== props.refreshVersion)
  else {
    version++
    loading.value = false
  }
}, { immediate: true })

async function reload(refresh = true) {
  const request = ++version
  loading.value = true
  copyStatus.value = ''
  try {
    const result = await props.loadMetadata(props.connId, props.target.schema, props.target.table, refresh)
    if (request === version && result) metadata.value = result
  } finally {
    if (request === version) loading.value = false
  }
}

watch([ddlHost, () => metadata.value?.ddl, () => props.theme], ([host, ddl, theme]) => {
  editor?.destroy()
  editor = undefined
  if (!host || !ddl) return
  editor = new EditorView({
    parent: host,
    state: EditorState.create({
      doc: ddl, extensions: [sql(), lineNumbers(), EditorState.readOnly.of(true),
        EditorView.editable.of(false),
        EditorView.contentAttributes.of({
          tabindex: '0',
          'aria-label': 'DDL',
          autocapitalize: 'none',
          autocorrect: 'off',
          autocomplete: 'off',
          spellcheck: 'false',
        }),
        theme === 'dark' ? oneDark : syntaxHighlighting(defaultHighlightStyle)],
    }),
  })
}, { flush: 'post' })
onBeforeUnmount(() => { version++; editor?.destroy() })

async function copyDDL() {
  if (!metadata.value?.ddl) return
  try {
    await copyText(metadata.value.ddl)
    copyStatus.value = 'DDL 已复制'
    copyFailed.value = false
  } catch (error) {
    copyStatus.value = errorMessage(error)
    copyFailed.value = true
  }
}
</script>

<template>
  <div class="tab-content">
    <div class="toolbar">
      <div class="object-caption"><FileCode2 :size="15" /><span class="mono ellipsis">{{ [target.schema, target.table].filter(Boolean).join('.') }}</span></div>
      <button type="button" class="button push-right" :disabled="!online || loading" @click="reload()"><RefreshCw :size="14" :class="{ spin: loading }" /> 刷新结构</button>
    </div>
    <div class="subtabs" aria-label="表结构">
      <button v-for="item in sections" :key="item.id" type="button" class="result-tab" :class="{ active: section === item.id }"
        :aria-pressed="section === item.id" @click="section = item.id">{{ item.label }}</button>
    </div>
    <div v-if="!online" class="notice warning">当前连接已断开，重新连接后可读取最新结构。</div>
    <div v-if="metadataError" class="notice error" role="alert">{{ metadataError }}</div>
    <div v-if="loading && !metadata" class="result-placeholder"><LoaderCircle :size="16" class="spin" /> 正在读取表结构…</div>
    <template v-if="metadata">
      <div v-if="section === 'columns'" class="metadata-scroll">
        <table class="metadata-table">
          <thead><tr><th>序号</th><th>字段名</th><th>类型</th><th>允许 NULL</th><th>默认值</th><th>主键</th><th>注释</th></tr></thead>
          <tbody>
            <tr v-for="column in metadata.columns ?? []" :key="column.ordinal">
              <td class="mono">{{ column.ordinal }}</td><td class="mono strong">{{ column.name }}</td><td class="mono">{{ column.dataType }}</td>
              <td>{{ column.nullable ? '是' : '否' }}</td><td class="mono">{{ column.defaultVal || '—' }}</td>
              <td><KeyRound v-if="column.isPrimaryKey" :size="14" class="primary-key" aria-label="主键" /><span v-else class="muted">—</span></td>
              <td>{{ column.comment || '—' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else-if="section === 'indexes'" class="metadata-scroll">
        <table class="metadata-table">
          <thead><tr><th>索引名</th><th>列</th><th>唯一性</th><th>类型</th></tr></thead>
          <tbody>
            <tr v-for="index in metadata.indexes ?? []" :key="index.name">
              <td class="mono strong">{{ index.name }}</td><td class="mono">{{ index.columns?.join(', ') || '—' }}</td>
              <td>{{ index.unique ? '唯一' : '非唯一' }}</td><td>{{ index.type || '—' }}</td>
            </tr>
            <tr v-if="!metadata.indexes?.length"><td colspan="4" class="muted">暂无索引</td></tr>
          </tbody>
        </table>
      </div>
      <template v-else>
        <div class="toolbar">
          <span v-if="copyStatus" role="status" :class="copyFailed ? 'danger-text' : 'muted'">{{ copyStatus }}</span>
          <button type="button" class="button push-right" :disabled="!metadata.ddl" @click="copyDDL"><Clipboard :size="14" /> 复制 DDL</button>
        </div>
        <div v-if="metadata.ddl" ref="ddlHost" class="editor-host ddl-editor"></div>
        <div v-else class="result-placeholder">暂无 DDL</div>
      </template>
    </template>
  </div>
</template>
