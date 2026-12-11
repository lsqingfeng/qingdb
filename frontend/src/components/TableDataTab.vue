<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { Check, ChevronFirst, ChevronLast, ChevronLeft, ChevronRight, Download, Filter, FileCode2, LoaderCircle, Minus, Plus, RefreshCw, Search, Sparkles, X } from 'lucide-vue-next'
import { ApplyTableChanges, ExportTableDataDialog, GetTableData } from '../../wailsjs/go/main/App'
import type { model } from '../../wailsjs/go/models'
import { errorMessage, type CellValue, type ExportFormat, type FilterCondition, type ObjectTarget, type OperationStats, type SortDirection, type SortRule } from '../types'
import { cellAsText, copyText } from '../utils/sqlCopy'
import { buildTableChangeBatch, editTableCell, nextSort, normalizeWhere, pendingRowCount, serializeFilters, tableDraft, tableRows, toggleRowDeletion, totalPages } from '../utils/workspace'
import DataGrid from './DataGrid.vue'
import FilterBuilder from './FilterBuilder.vue'

const props = defineProps<{
  connId: string; target: ObjectTarget; dbType: string; online: boolean; refreshVersion: number
  active: boolean; readOnly: boolean; askDiscard: (action: string) => Promise<boolean>
}>()
const emit = defineEmits<{
  structure: []; stats: [stats: OperationStats | undefined]; 'error-change': [error: string]
  'ai-fix': [value: { sql: string; error: string; table: string }]
}>()
const grid = ref<InstanceType<typeof DataGrid>>()
const result = shallowRef<model.TableDataResult>()
const request = shallowRef<model.TableDataRequest>({
  connId: props.connId, schema: props.target.schema, table: props.target.table, page: 1, pageSize: 50,
  sortColumn: '', sortDir: '', whereClause: '',
})
const filters = ref<FilterCondition[]>([])
const sorts = ref<SortRule[]>([])
const manualWhere = ref('')
const filtersOpen = ref(false)
const sqlOpen = ref(false)
const searchOpen = ref(false)
const searchText = ref('')
const searchInput = ref<HTMLInputElement>()
const searchQuery = computed(() => searchText.value.trim().toLowerCase())
const selected = ref<number>()
const pageInput = ref('1')
const refreshedAt = ref('')
const draft = ref(tableDraft())
const loading = ref(false)
const committing = ref(false)
const stale = ref(false)
const exporting = ref(false)
const failure = ref('')
const failedSQL = ref('')
watch(failure, error => emit('error-change', error))
const feedback = ref('')
const feedbackError = ref(false)
const pages = computed(() => totalPages(result.value?.totalRows ?? 0, request.value.pageSize))
const queryEnabled = computed(() => props.online && !loading.value && !committing.value)
const editable = computed(() => queryEnabled.value && !props.readOnly && !stale.value && !!result.value)
const columns = computed(() => result.value?.columns ?? [])
const columnInfo = computed(() => result.value?.columnInfo ?? [])
const originalRows = computed(() => result.value?.rows ?? [])
const rows = computed(() => tableRows(draft.value, columns.value, originalRows.value, (request.value.page - 1) * request.value.pageSize))
const visibleRows = computed(() => searchQuery.value
  ? rows.value.filter(row => row.values.some(value => cellAsText(value).toLowerCase().includes(searchQuery.value)))
  : rows.value)
const gridRows = computed(() => visibleRows.value.map(row => row.values))
const gridStates = computed(() => visibleRows.value.map(row => row.state))
const selectedRow = computed(() => visibleRows.value.find(row => row.state.id === selected.value)?.state)
const dirtyCount = computed(() => pendingRowCount(draft.value))
const pendingCount = computed(() => {
  const row = grid.value?.pendingEditRow()
  const { inserts, updates, deletes } = draft.value
  const newRow = row !== undefined && !inserts.has(row) && !updates.has(row) && !deletes.has(row)
  return dirtyCount.value + Number(newRow)
})
const filterInput = computed(() => serializeFilters(filters.value, sorts.value, manualWhere.value))
const activeConditions = computed(() => (request.value.filters?.length ?? 0) + Number(!!request.value.whereClause))
const filterDirty = computed(() => JSON.stringify(filterInput.value) !== JSON.stringify({
  filters: request.value.filters ?? [], sorts: request.value.sorts ?? [], whereClause: request.value.whereClause,
}))
let requestVersion = 0
let nextDraftId = 0

watch(() => [props.online, props.refreshVersion] as const, ([online]) => {
  if (online) refresh()
  else {
    requestVersion++
    loading.value = false
  }
}, { immediate: true })

watch(() => request.value.page, page => { pageInput.value = String(page) })

async function load(changes: Partial<model.TableDataRequest> = {}) {
  if (!props.online) return false
  const version = ++requestVersion
  const input = { ...request.value, ...changes }
  loading.value = true
  failure.value = ''
  failedSQL.value = ''
  const check = (returned: model.TableDataResult) => {
    if (!returned.error) return
    failedSQL.value = returned.querySql ?? ''
    throw new Error(returned.error)
  }
  try {
    let returned = await GetTableData(input)
    if (version !== requestVersion) return false
    check(returned)
    const lastPage = totalPages(returned.totalRows, input.pageSize)
    if (input.page > lastPage) {
      input.page = lastPage
      returned = await GetTableData(input)
      if (version !== requestVersion) return false
      check(returned)
    }
    request.value = input
    result.value = returned
    refreshedAt.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
    nextDraftId = returned.rows?.length ?? 0
    stale.value = false
    emit('stats', returned)
    return true
  } catch (error) {
    if (version === requestVersion) failure.value = errorMessage(error)
    return false
  } finally {
    if (version === requestVersion) loading.value = false
  }
}

function discardChanges() {
  grid.value?.finishEdit(false, undefined, true)
  if (selectedRow.value?.inserted) grid.value?.clearSelection()
  draft.value = tableDraft()
}

async function confirmDiscard(action: string) {
  return !pendingCount.value || await props.askDiscard(action)
}

async function allowDiscard(action: string) {
  if (committing.value || !await confirmDiscard(action) || committing.value) return false
  discardChanges()
  return true
}

defineExpose({ allowDiscard, confirmDiscard, discardChanges, committing })

async function refresh() {
  if (queryEnabled.value && await allowDiscard('刷新数据') && queryEnabled.value) {
    showFeedback('')
    void load()
  }
}

function openFilters() {
  filtersOpen.value = !filtersOpen.value
  if (filtersOpen.value && !filters.value.length && !activeConditions.value && columns.value[0]) {
    filters.value = [{ enabled: true, column: columns.value[0], operator: '=', value: '', logic: 'AND' }]
  }
}

async function applyFilters() {
  if (!queryEnabled.value || !await allowDiscard('应用筛选与排序') || !queryEnabled.value) return
  manualWhere.value = normalizeWhere(manualWhere.value)
  showFeedback('')
  void load({ ...filterInput.value, sortColumn: '', sortDir: '', page: 1 })
}

async function clearFilters() {
  if (props.online && (!queryEnabled.value || !await allowDiscard('清空筛选与排序') || !queryEnabled.value)) return
  filters.value = []
  sorts.value = []
  manualWhere.value = ''
  if (props.online) {
    showFeedback('')
    void load({ filters: [], sorts: [], whereClause: '', sortColumn: '', sortDir: '', page: 1 })
  }
}

async function quickFilter(whereClause: string) {
  if (!queryEnabled.value || !await allowDiscard('按此值筛选') || !queryEnabled.value) return
  sqlOpen.value = true
  manualWhere.value = whereClause
  showFeedback('')
  void load({ whereClause, page: 1 })
}

const firstSort = computed(() => request.value.sorts?.[0])
async function sortColumn(column: string) {
  if (!queryEnabled.value || !await allowDiscard('应用排序') || !queryEnabled.value) return
  const next = nextSort(firstSort.value?.column ?? '', (firstSort.value?.dir ?? '') as SortDirection, column)
  const rules: SortRule[] = next.sortColumn ? [{ column: next.sortColumn, dir: next.sortDir }] : []
  sorts.value = rules
  showFeedback('')
  void load({ sorts: rules, sortColumn: '', sortDir: '', page: 1 })
}

async function changePage(page: number, pageSize = request.value.pageSize) {
  if (!queryEnabled.value || (page === request.value.page && pageSize === request.value.pageSize)
    || !await allowDiscard('切换页面') || !queryEnabled.value) return
  showFeedback('')
  void load({ page, pageSize })
}

function gotoInputPage() {
  const value = Number(pageInput.value)
  pageInput.value = String(request.value.page)
  if (Number.isSafeInteger(value) && value > 0) changePage(Math.min(pages.value, value))
}

function showFeedback(message: string, isError = false) {
  feedback.value = message
  feedbackError.value = isError
}

function updateCell(row: number, column: string, value: CellValue) {
  editTableCell(draft.value, row, column, value, originalRows.value[row]?.[columns.value.indexOf(column)])
}

async function addRow() {
  if (!editable.value || !columns.value.length) return
  grid.value?.finishEdit()
  searchText.value = ''
  const id = nextDraftId++
  draft.value.inserts.set(id, {})
  await nextTick()
  await grid.value?.focusEdit(id, 0)
}

function deleteRow() {
  const row = selectedRow.value
  if (!editable.value || !row) return
  grid.value?.finishEdit()
  toggleRowDeletion(draft.value, row.id)
  if (row.inserted) grid.value?.clearSelection()
}

async function commitChanges() {
  if (!editable.value || !result.value) return
  grid.value?.finishEdit()
  if (!dirtyCount.value) return
  const primaryKeys = columnInfo.value.filter(column => column.isPrimaryKey).map(column => column.name)
  const batch = buildTableChangeBatch(draft.value, columns.value, originalRows.value, primaryKeys, result.value.rowKeys)
  committing.value = true
  showFeedback('')
  try {
    const applied = await ApplyTableChanges(props.connId, props.target.schema, props.target.table, batch)
    stale.value = true
    discardChanges()
    showFeedback(`已提交：新增 ${applied.inserted} 行，更新 ${applied.updated} 行，删除 ${applied.deleted} 行`)
    await load()
  } catch (error) {
    showFeedback(errorMessage(error), true)
  } finally {
    committing.value = false
  }
}

function saveShortcut(event: KeyboardEvent) {
  if (!props.active || !(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 's' || document.querySelector('dialog[open]')) return
  event.preventDefault()
  void commitChanges()
}

onMounted(() => window.addEventListener('keydown', saveShortcut, true))
onUnmounted(() => {
  requestVersion++
  window.removeEventListener('keydown', saveShortcut, true)
})

async function toggleSearch() {
  searchOpen.value = !searchOpen.value
  if (!searchOpen.value) searchText.value = ''
  else {
    await nextTick()
    searchInput.value?.focus()
  }
}

async function copyQuery() {
  if (!result.value?.querySql) return
  try {
    await copyText(result.value.querySql)
    showFeedback('已复制查询 SQL')
  } catch (error) {
    showFeedback(errorMessage(error), true)
  }
}

async function exportData(format: ExportFormat) {
  exporting.value = true
  showFeedback('')
  try {
    const path = await ExportTableDataDialog({ ...request.value }, format)
    if (path) showFeedback('已导出至 ' + path)
  } catch (error) {
    showFeedback(errorMessage(error), true)
  } finally {
    exporting.value = false
  }
}
</script>

<template>
  <div class="tab-content table-data-tab">
    <div class="toolbar table-toolbar">
      <button type="button" class="button" :class="{ 'table-tool-active': filtersOpen || activeConditions }"
        :aria-expanded="filtersOpen" @click="openFilters"><Filter :size="14" /> 筛选<span v-if="activeConditions" class="table-badge">{{ activeConditions }}</span></button>
      <button type="button" class="button" :class="{ 'table-tool-active': sqlOpen }"
        :aria-expanded="sqlOpen" @click="sqlOpen = !sqlOpen">文本/SQL条件</button>
      <span class="toolbar-spacer"></span>
      <button type="button" class="button" :disabled="!queryEnabled || !result || exporting" title="导出当前条件下的全部数据" @click="exportData('csv')"><Download :size="14" /> 导出 CSV</button>
      <button type="button" class="button" :disabled="!queryEnabled || !result || exporting" title="导出当前条件下的全部数据" @click="exportData('json')"><Download :size="14" /> 导出 JSON</button>
      <button type="button" class="button" @click="emit('structure')"><FileCode2 :size="15" /> 设计表</button>
    </div>
    <form v-if="sqlOpen" class="table-sql-filter where-form" @submit.prevent="applyFilters">
      <label class="where-input"><span>WHERE</span><input v-model="manualWhere" placeholder="输入 SQL 条件，回车应用" aria-label="WHERE 过滤条件" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
      <button type="submit" class="button" :disabled="!queryEnabled">应用</button>
      <button v-if="manualWhere" type="button" class="icon-button" aria-label="清空 SQL 条件" @click="manualWhere = ''"><X :size="13" /></button>
      <span v-if="!filtersOpen && filterDirty" class="filter-pending">筛选或排序尚未应用</span>
    </form>
    <FilterBuilder v-if="filtersOpen" v-model:filters="filters" v-model:sorts="sorts" :columns="columnInfo" :disabled="!queryEnabled"
      :dirty="filterDirty" @apply="applyFilters" @clear="clearFilters" />
    <div v-if="!online" class="notice warning">当前连接已断开，重新连接后可刷新数据。</div>
    <div v-if="failure" class="notice error ai-error-banner" role="alert">
      <span>{{ failure }}</span>
      <button type="button" class="button compact ai-action"
        @click="emit('ai-fix', { sql: failedSQL || result?.querySql || manualWhere || target.table, error: failure, table: target.table })"><Sparkles :size="13" /> AI 修复</button>
    </div>
    <div v-if="feedback" class="notice" :class="feedbackError ? 'error' : 'success'" role="status">{{ feedback }}</div>
    <DataGrid v-if="result" ref="grid" :columns="columns" :column-types="result.columnTypes ?? []" :rows="gridRows"
      :db-type="dbType" :target="target" :metadata="columnInfo" :row-states="gridStates" :dataset="result" :editable="editable" :search="searchQuery"
      :sortable="queryEnabled" :filterable="queryEnabled" :sort-column="firstSort?.column" :sort-dir="firstSort?.dir as SortDirection"
      @sort="sortColumn" @filter="quickFilter" @feedback="showFeedback" @selection="selected = $event" @edit="updateCell" />
    <div v-else class="result-placeholder table-placeholder" role="status"><LoaderCircle v-if="loading" :size="20" class="spin" />{{ loading ? '正在读取表数据…' : '' }}</div>
    <footer class="table-data-footer">
      <div class="table-operation-bar">
        <div class="table-row-actions" role="group" aria-label="记录操作">
          <button type="button" class="icon-button" :disabled="!editable" aria-label="添加行" title="添加行" @click="addRow"><Plus :size="15" /></button>
          <button type="button" class="icon-button" :disabled="!editable || !selectedRow" aria-label="切换待删" title="删除行 / 恢复待删行" @click="deleteRow"><Minus :size="15" /></button>
          <button type="button" class="icon-button table-commit" :disabled="!editable || !pendingCount" aria-label="提交修改" title="提交修改（⌘S / Ctrl+S）" @click="commitChanges">
            <LoaderCircle v-if="committing" :size="14" class="spin" /><Check v-else :size="15" /><span v-if="pendingCount" class="table-badge">{{ pendingCount }}</span>
          </button>
          <button type="button" class="icon-button" :disabled="!pendingCount || committing" aria-label="放弃修改" title="放弃修改" @click="discardChanges"><X :size="15" /></button>
          <button type="button" class="icon-button" :disabled="!queryEnabled" aria-label="刷新数据" title="刷新数据" @click="refresh">
            <LoaderCircle v-if="loading" :size="14" class="spin" /><RefreshCw v-else :size="14" />
          </button>
        </div>
        <button type="button" class="table-query-preview mono" :disabled="!result?.querySql" :title="result?.querySql" aria-label="复制当前查询 SQL" @click="copyQuery">{{ result?.querySql }}</button>
        <div class="table-page-actions" role="group" aria-label="分页与搜索">
          <button type="button" class="icon-button" :disabled="!queryEnabled || request.page <= 1" aria-label="第一页" title="第一页" @click="changePage(1)"><ChevronFirst :size="15" /></button>
          <button type="button" class="icon-button" :disabled="!queryEnabled || request.page <= 1" aria-label="上一页" title="上一页" @click="changePage(request.page - 1)"><ChevronLeft :size="15" /></button>
          <input v-model="pageInput" class="table-page-input" inputmode="numeric" aria-label="当前页码" :title="'共 ' + pages + ' 页'" :disabled="!queryEnabled || !result"
            autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false"
            @focus="($event.target as HTMLInputElement).select()" @blur="pageInput = String(request.page)" @keydown.enter.prevent="gotoInputPage" />
          <button type="button" class="icon-button" :disabled="!queryEnabled || request.page >= pages" aria-label="下一页" title="下一页" @click="changePage(request.page + 1)"><ChevronRight :size="15" /></button>
          <button type="button" class="icon-button" :disabled="!queryEnabled || request.page >= pages" aria-label="最后一页" title="最后一页" @click="changePage(pages)"><ChevronLast :size="15" /></button>
          <select :value="request.pageSize" aria-label="每页条数" :disabled="!queryEnabled || !result"
            @change="event => { const control = event.target as HTMLSelectElement; changePage(1, Number(control.value)); control.value = String(request.pageSize) }">
            <option v-for="size in [25, 50, 100, 250, 500]" :key="size" :value="size">{{ size }} / 页</option>
          </select>
          <input v-if="searchOpen" ref="searchInput" v-model="searchText" class="table-page-search" aria-label="页内搜索" placeholder="搜索当前页" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" @keydown.esc.prevent="toggleSearch" />
          <button type="button" class="icon-button" :class="{ 'table-tool-active': searchOpen }" :aria-expanded="searchOpen" :disabled="!result"
            aria-label="页内搜索" title="页内搜索" @click="toggleSearch"><Search :size="14" /></button>
        </div>
      </div>
      <div class="table-record-status" role="status">
        <span v-if="selectedRow">第 {{ selectedRow.number.toLocaleString() }} 条记录 (共 {{ (result?.totalRows ?? 0).toLocaleString() }} 条)</span>
        <span v-else>{{ (result?.totalRows ?? 0).toLocaleString() }} 条记录在第 {{ request.page }} 页</span>
        <span v-if="refreshedAt">上次刷新时间: {{ refreshedAt }}</span>
        <span v-if="searchQuery">本页匹配 {{ visibleRows.length }} 条</span>
        <span v-if="pendingCount" class="table-unsaved">{{ pendingCount }} 行待提交</span>
      </div>
    </footer>
  </div>
</template>
