<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { autocompletion, completionKeymap, type CompletionContext } from '@codemirror/autocomplete'
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { MySQL, PostgreSQL, SQLite, StandardSQL, schemaCompletionSource, sql } from '@codemirror/lang-sql'
import { Compartment, EditorState } from '@codemirror/state'
import { oneDark } from '@codemirror/theme-one-dark'
import { EditorView, drawSelection, highlightActiveLine, highlightActiveLineGutter, keymap, lineNumbers } from '@codemirror/view'
import { tags } from '@lezer/highlight'
import { CircleCheck, ClipboardX, Clock3, Code2, Database, Download, LoaderCircle, PanelBottom, PanelTop, PanelsTopLeft, Play, Plug, Sparkles, Square } from 'lucide-vue-next'
import { CancelQuery, ExecuteQuery, ExecuteReadOnlyQuery, ExportQueryCSV, ExportQueryJSON } from '../../wailsjs/go/main/App'
import type { model } from '../../wailsjs/go/models'
import { errorMessage, type Connection, type ExportFormat, type OperationStats, type Theme, type WorkspaceTab } from '../types'
import DataGrid from './DataGrid.vue'

const props = defineProps<{
  tab: Extract<WorkspaceTab, { kind: 'query' }>; dbType: string; online: boolean
  theme: Theme; connections: Connection[]; connectedIds: Set<string>; schemas: model.SchemaInfo[]
  tables: model.TableItem[]; active: boolean
  loadMetadata: (id: string, schema: string, table: string) => Promise<model.TableMeta | undefined>
}>()
const emit = defineEmits<{
  context: [id: string, schema: string]; history: []; stats: [stats: OperationStats | undefined]
  ready: []; 'sql-change': [sql: string]; 'error-change': [error: string]
  'ai-optimize': [value: { sql: string }]; 'ai-fix': [value: { sql: string; error: string }]
  cursor: [position: { line: number; column: number }]
}>()
const editorHost = ref<HTMLElement>()
const maxRows = ref(500)
const queryId = ref('')
const stopping = ref(false)
const exporting = ref(false)
const editorPanel = ref<HTMLElement>()
const editorShare = ref(42)
const layout = ref<'editor' | 'split' | 'results'>('split')
const layouts = [
  { value: 'editor', label: '仅编辑器', icon: PanelTop },
  { value: 'split', label: '编辑器与结果', icon: PanelsTopLeft },
  { value: 'results', label: '仅结果', icon: PanelBottom },
] as const
const splitDragging = ref(false)
const hasSelection = ref(false)
const resultSection = ref<'info' | 'data'>('data')
const results = shallowRef<model.QueryResult[]>([])
const selected = ref(0)
const failure = ref('')
const editorSQL = ref(props.tab.seed ?? '')
const feedback = ref('')
const feedbackError = ref(false)
const executed = ref(false)
const result = computed(() => results.value[selected.value])
const queryError = computed(() => failure.value || result.value?.error || results.value.find(item => item.error)?.error || '')
const insertTarget = computed(() => props.tab.target ?? { table: '', schema: props.tab.schema })
const defaultDialect = () => dialects[props.dbType as keyof typeof dialects] ?? StandardSQL
const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘ ↵' : 'Ctrl ↵'
const languageConfig = new Compartment()
const themeConfig = new Compartment()
const dialects = { mysql: MySQL, tidb: MySQL, postgres: PostgreSQL, sqlite: SQLite }
const lightSyntax = HighlightStyle.define([
  { tag: [tags.keyword, tags.operatorKeyword, tags.typeName, tags.bool, tags.null], class: 'sql-keyword' },
  { tag: tags.string, class: 'sql-string' },
  { tag: tags.number, class: 'sql-number' },
  { tag: tags.comment, class: 'sql-comment' },
])
let editor: EditorView | undefined
let disposed = false

function languageExtension() {
  return sql({ dialect: defaultDialect(), upperCaseKeywords: true })
}

async function completeSchema(context: CompletionContext) {
  if (!context.explicit && !context.matchBefore(/[\w$\p{L}.]+/u)) return null
  if (context.tokenBefore(['String', 'LineComment', 'BlockComment'])) return null
  const { connId, schema } = props.tab
  const tables = props.tables
  const document = context.state.doc.toString()
  const names = new Set((document.match(/[\p{L}\p{N}_$]+|"(?:""|[^"])*"|`(?:``|[^`])*`/gu) ?? [])
    .map(name => (/^["`]/.test(name) ? name.slice(1, -1).replace(/(["`])\1/g, '$1') : name).toLowerCase()))
  const referenced = tables.filter(table => names.has(table.name.toLowerCase()))
  const namespace = Object.fromEntries(tables.map(table => [table.name, [] as string[]]))
  for (const table of referenced) {
    if (context.aborted || props.tab.connId !== connId || props.tab.schema !== schema) return null
    const metadata = await props.loadMetadata(connId, table.schema || schema, table.name)
    namespace[table.name] = (metadata?.columns ?? []).map(column => column.name)
  }
  if (context.aborted || props.tab.connId !== connId || props.tab.schema !== schema) return null
  return schemaCompletionSource({
    dialect: defaultDialect(),
    schema: schema ? { [schema]: namespace } : namespace,
    defaultSchema: schema || undefined,
    defaultTable: referenced.length === 1 ? referenced[0]?.name : undefined,
  })(context)
}

function startSplit(event: PointerEvent) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  splitDragging.value = true
}

function setSplit(value: number) {
  editorShare.value = Math.min(80, Math.max(20, value))
}

function moveSplit(event: PointerEvent) {
  if (!splitDragging.value || !editorPanel.value) return
  const bounds = editorPanel.value.getBoundingClientRect()
  if (bounds.height) setSplit((event.clientY - bounds.top) / bounds.height * 100)
}

function selectConnection(id: string) {
  emit('context', id, id === props.tab.connId ? props.tab.schema : '')
}

function themeExtension() {
  return props.theme === 'dark' ? oneDark : syntaxHighlighting(lightSyntax)
}

function reportCursor(state: EditorState) {
  const head = state.selection.main.head
  const line = state.doc.lineAt(head)
  emit('cursor', { line: line.number, column: head - line.from + 1 })
}

onMounted(() => {
  if (!editorHost.value) return
  editor = new EditorView({
    state: EditorState.create({
      doc: props.tab.seed ?? '',
      extensions: [
        keymap.of([
          { key: 'Mod-Enter', run: () => { void run(hasSelection.value); return true } },
          ...completionKeymap, ...defaultKeymap, ...historyKeymap,
        ]),
        lineNumbers(), highlightActiveLineGutter(), highlightActiveLine(), drawSelection(), history(),
        autocompletion(), EditorState.languageData.of(() => [{ autocomplete: completeSchema }]),
        EditorView.updateListener.of(update => {
          if (update.docChanged) {
            editorSQL.value = update.state.doc.toString()
            emit('sql-change', editorSQL.value)
          }
          if (update.selectionSet || update.docChanged) {
            hasSelection.value = !update.state.selection.main.empty
            reportCursor(update.state)
          }
        }),
        languageConfig.of(languageExtension()), themeConfig.of(themeExtension()),
        EditorView.contentAttributes.of({
          'aria-label': 'SQL 编辑器',
          autocapitalize: 'none',
          autocorrect: 'off',
          autocomplete: 'off',
          spellcheck: 'false',
        }),
      ],
    }),
    parent: editorHost.value,
  })
  reportCursor(editor.state)
  if (props.active) editor.focus()
  emit('sql-change', editorSQL.value)
  emit('ready')
})

watch(() => props.dbType, () => {
  editor?.dispatch({ effects: languageConfig.reconfigure(languageExtension()) })
})
watch(() => [props.tab.connId, props.tab.schema], () => {
  results.value = []
  selected.value = 0
  failure.value = ''
  feedback.value = ''
  executed.value = false
  emit('stats', undefined)
})
watch(queryError, error => emit('error-change', error))
watch(() => props.theme, () => editor?.dispatch({ effects: themeConfig.reconfigure(themeExtension()) }))
watch([() => props.active, layout], ([active, view]) => {
  if (active && view !== 'results') editor?.requestMeasure()
}, { flush: 'post' })

onBeforeUnmount(() => {
  disposed = true
  if (queryId.value) void cancel(queryId.value).catch(() => {})
  editor?.destroy()
})

function replaceSQL(value: string) {
  if (!editor) return
  editor.dispatch({ changes: { from: 0, to: editor.state.doc.length, insert: value }, selection: { anchor: value.length } })
  editor.focus()
}

function getSQL() {
  return editorSQL.value
}

function runSQL(sql?: string, readOnly = false) {
  if (!editor || queryId.value || !props.online) return false
  if (sql !== undefined && getSQL() !== sql) replaceSQL(sql)
  void run(false, readOnly)
  return true
}

defineExpose({ replaceSQL, getSQL, runSQL })

async function run(selectionOnly = false, readOnly = false) {
  if (!editor || queryId.value || !props.online) return
  const { from, to, empty } = editor.state.selection.main
  if (selectionOnly && empty) return
  const source = (selectionOnly ? editor.state.sliceDoc(from, to) : editor.state.doc.toString()).trim()
  if (!source) {
    resultSection.value = 'info'
    failure.value = '请输入 SQL 后再运行。'
    return
  }
  const id = typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : Array.from(crypto.getRandomValues(new Uint32Array(4)), number => number.toString(16).padStart(8, '0')).join('')
  queryId.value = id
  results.value = []
  selected.value = 0
  failure.value = ''
  feedback.value = ''
  executed.value = false
  emit('stats', undefined)
  try {
    const execute = readOnly ? ExecuteReadOnlyQuery : ExecuteQuery
    const returned = await execute(id, props.tab.connId, props.tab.schema, source, maxRows.value) ?? []
    if (disposed) return
    results.value = returned
    const firstResult = returned.findIndex(item => item.isSelect && !item.error)
    selected.value = Math.max(0, firstResult)
    resultSection.value = returned.some(item => item.error) || firstResult < 0 ? 'info' : 'data'
    if (returned.length) {
      emit('stats', {
        durationMs: returned.reduce((sum, item) => sum + item.durationMs, 0),
        rowCount: returned.reduce((sum, item) => sum + item.rowCount, 0),
        affectedRows: returned.reduce((sum, item) => sum + item.affectedRows, 0),
        truncated: returned.some(item => item.truncated),
        isSelect: returned.some(item => item.isSelect),
      })
    }
    executed.value = true
  } catch (error) {
    failure.value = errorMessage(error)
    resultSection.value = 'info'
  } finally {
    queryId.value = ''
    stopping.value = false
  }
}

async function cancel(id: string) {
  // The stop request can reach Wails before the execute call has registered its query ID.
  for (let attempt = 0; queryId.value === id && attempt < 10; attempt++) {
    if (await CancelQuery(id)) return true
    if (queryId.value === id) await new Promise(resolve => window.setTimeout(resolve, 50))
  }
  return false
}

async function stop() {
  const id = queryId.value
  if (!id || stopping.value) return
  stopping.value = true
  try {
    if (!await cancel(id) && queryId.value === id) {
      showFeedback('未找到正在执行的查询，请重试。', true)
      stopping.value = false
    }
  } catch (error) {
    if (queryId.value === id) {
      showFeedback(errorMessage(error), true)
      stopping.value = false
    }
  }
}

function statementStatus(error: string) {
  if (!error) return '成功'
  if (error === 'context canceled') return '已取消'
  if (error === 'context deadline exceeded') return '超时'
  return '失败'
}

function showFeedback(message: string, isError = false) {
  feedback.value = message
  feedbackError.value = isError
}

async function exportResult(format: ExportFormat) {
  const current = result.value
  if (!current?.isSelect || current.error || exporting.value) return
  exporting.value = true
  showFeedback('')
  try {
    const save = format === 'csv' ? ExportQueryCSV : ExportQueryJSON
    const destination = await save('qingdb-query-' + (selected.value + 1) + '.' + format, current.columns ?? [], current.rows ?? [])
    if (destination) showFeedback('已导出至 ' + destination)
  } catch (error) {
    showFeedback(errorMessage(error), true)
  } finally {
    exporting.value = false
  }
}
</script>

<template>
  <div class="tab-content sql-workspace">
    <div class="toolbar query-toolbar">
      <label class="toolbar-field query-context" title="目标连接">
        <Plug :size="13" />
        <select :value="tab.connId" aria-label="目标连接" :disabled="!!queryId" @change="selectConnection(($event.target as HTMLSelectElement).value)">
          <option v-if="!connections.some(connection => connection.id === tab.connId)" value="" disabled>选择连接</option>
          <option v-for="connection in connections" :key="connection.id" :value="connection.id">{{ connection.name }}{{ connectedIds.has(connection.id) ? '' : '（离线）' }}</option>
        </select>
      </label>
      <label class="toolbar-field query-context" title="目标 Schema">
        <Database :size="13" />
        <select :value="tab.schema" aria-label="目标 Schema" :disabled="!!queryId || !online || !schemas.length" @change="emit('context', tab.connId, ($event.target as HTMLSelectElement).value)">
          <option v-if="!tab.schema || !schemas.some(schema => schema.name === tab.schema)" :value="tab.schema">{{ tab.schema || '默认' }}</option>
          <option v-for="schema in schemas" :key="schema.name" :value="schema.name">{{ schema.name }}</option>
        </select>
      </label>
      <button type="button" class="button primary" :disabled="!!queryId || !online" :title="'运行 SQL · ' + shortcut" @click="run()">
        <LoaderCircle v-if="queryId" :size="14" class="spin" /><Play v-else :size="13" />
        {{ queryId ? '运行中…' : '运行' }} <kbd v-if="!queryId">{{ shortcut }}</kbd>
      </button>
      <button type="button" class="button" :disabled="!!queryId || !online || !hasSelection" @click="run(true)"><Play :size="13" /> 运行选中</button>
      <button type="button" class="button" :disabled="!queryId || stopping" @click="stop"><Square :size="12" /> {{ stopping ? '停止中…' : '停止' }}</button>
      <label class="toolbar-field" title="最大返回行数">上限
        <select v-model.number="maxRows" aria-label="最大返回行数" :disabled="!!queryId"><option :value="500">500</option><option :value="1000">1000</option><option :value="5000">5000</option></select>
      </label>
      <button type="button" class="button" @click="replaceSQL('')"><ClipboardX :size="14" /> 清空</button>
      <button type="button" class="button" @click="emit('history')"><Clock3 :size="14" /> 历史</button>
      <button type="button" class="button ai-action" :disabled="!editorSQL.trim()" @click="emit('ai-optimize', { sql: getSQL() })"><Sparkles :size="14" /> AI 优化</button>
      <button type="button" class="button" title="导出 CSV" :disabled="!result?.isSelect || !!result.error || exporting" @click="exportResult('csv')"><Download :size="14" /> CSV</button>
      <button type="button" class="button" title="导出 JSON" :disabled="!result?.isSelect || !!result.error || exporting" @click="exportResult('json')"><Download :size="14" /> JSON</button>
      <div class="segmented query-layout push-right" aria-label="查询布局">
        <button v-for="item in layouts" :key="item.value" type="button" class="icon-button" :aria-label="item.label"
          :title="item.label" :aria-pressed="layout === item.value" @click="layout = item.value"><component :is="item.icon" :size="15" /></button>
      </div>
    </div>
    <div v-if="!online" class="notice warning">连接数据库后可运行 SQL。</div>
    <div ref="editorPanel" class="query-split" :class="{ 'split-dragging': splitDragging, 'editor-only': layout === 'editor' }" :style="{ '--editor-share': editorShare + '%' }">
      <div v-show="layout !== 'results'" ref="editorHost" class="editor-host"></div>
      <div v-show="layout === 'split'" class="query-splitter" role="separator" aria-label="调整编辑器高度" aria-orientation="horizontal" tabindex="0"
        :aria-valuemin="20" :aria-valuemax="80" :aria-valuenow="Math.round(editorShare)"
        @pointerdown.prevent="startSplit" @pointermove="moveSplit" @lostpointercapture="splitDragging = false"
        @keydown.up.prevent="setSplit(editorShare - 4)" @keydown.down.prevent="setSplit(editorShare + 4)" />
      <section v-show="layout !== 'editor'" class="results-panel" aria-label="查询结果">
        <header class="subtabs">
          <button type="button" class="result-tab" :class="{ active: resultSection === 'info' }" :aria-pressed="resultSection === 'info'" @click="resultSection = 'info'">信息</button>
          <button type="button" class="result-tab" :class="{ active: resultSection === 'data' }" :aria-pressed="resultSection === 'data'" @click="resultSection = 'data'">结果</button>
        </header>
        <div v-if="failure" class="notice error ai-error-banner" role="alert">
          <span>{{ failure }}</span>
          <button type="button" class="button compact ai-action" @click="emit('ai-fix', { sql: getSQL(), error: failure })"><Sparkles :size="13" /> AI 修复</button>
        </div>
        <div v-else-if="resultSection === 'info' && queryError" class="notice error ai-error-banner" role="alert">
          <span>{{ queryError }}</span>
          <button type="button" class="button compact ai-action" @click="emit('ai-fix', { sql: getSQL(), error: queryError })"><Sparkles :size="13" /> AI 修复</button>
        </div>
        <div v-if="feedback" class="notice" :class="feedbackError ? 'error' : 'success'" role="status">{{ feedback }}</div>
        <div v-if="resultSection === 'info' && results.length" class="metadata-scroll">
          <table class="metadata-table query-info">
            <thead><tr><th>语句</th><th>状态</th><th>返回行数</th><th>影响行数</th><th>耗时</th><th>详情</th></tr></thead>
            <tbody>
              <tr v-for="(item, index) in results" :key="index">
                <td>{{ index + 1 }}</td><td :class="item.error ? 'danger-text' : 'success-text'">{{ statementStatus(item.error) }}</td>
                <td class="mono">{{ item.rowCount }}</td><td class="mono">{{ item.affectedRows }}</td><td class="mono">{{ item.durationMs }} ms</td>
                <td>{{ item.error || item.message || (item.truncated ? '结果已截断' : '—') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <template v-else-if="resultSection === 'data' && results.length">
          <div v-if="results.length > 1" class="result-tabs" aria-label="结果集">
            <button v-for="(item, index) in results" :key="index" type="button" class="result-tab" :class="{ active: index === selected }"
              :aria-pressed="index === selected" @click="selected = index; showFeedback('')">
              结果 {{ index + 1 }} <span v-if="item.error" class="danger-text">●</span>
            </button>
          </div>
          <div v-if="result?.error" class="notice error ai-error-banner" role="alert">
            <span>{{ result.error }}</span>
            <button type="button" class="button compact ai-action" @click="emit('ai-fix', { sql: getSQL(), error: failure || result.error })"><Sparkles :size="13" /> AI 修复</button>
          </div>
          <div v-if="result?.isSelect && result.truncated" class="notice warning">结果已截断，仅显示前 {{ result.rowCount }} 行。</div>
          <DataGrid v-if="result?.isSelect && result.columns?.length" :key="selected" :columns="result.columns"
            :column-types="result.columnTypes ?? []" :rows="result.rows ?? []" :db-type="dbType"
            :target="insertTarget" editable-target @feedback="showFeedback" />
          <div v-else-if="result && !result.error" class="result-placeholder"><CircleCheck :size="16" /> 影响 {{ result.affectedRows }} 行</div>
        </template>
        <div v-else-if="!failure" class="result-placeholder">
          <LoaderCircle v-if="queryId" :size="16" class="spin" /><Code2 v-else :size="16" />
          {{ queryId ? '正在执行 SQL…' : executed ? '没有可执行的 SQL 语句' : '运行 SQL 后显示执行结果' }}
        </div>
      </section>
    </div>
  </div>
</template>
