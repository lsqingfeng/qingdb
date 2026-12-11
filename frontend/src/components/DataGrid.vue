<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowDown, ArrowUp, ChevronsUpDown, Clipboard, Code2, Ellipsis, FileJson, Filter, KeyRound, Table2 } from 'lucide-vue-next'
import type { model } from '../../wailsjs/go/models'
import { errorMessage, type CellValue, type GridRowState, type MenuItem, type ObjectTarget, type SortDirection } from '../types'
import { cellAsText, cellWhereClause, copyText, rowAsInsert, rowAsJSON } from '../utils/sqlCopy'
import { asCell, columnTypeIcon } from '../utils/workspace'
import ContextMenu from './ContextMenu.vue'

const props = defineProps<{
  columns: string[]; columnTypes: string[]; rows: unknown[][];
  dbType: string; target?: ObjectTarget; editableTarget?: boolean; rowOffset?: number
  metadata?: model.ColumnInfo[]; rowStates?: GridRowState[]; dataset?: object; editable?: boolean; search?: string
  sortable?: boolean; sortColumn?: string; sortDir?: SortDirection; filterable?: boolean
}>()
const emit = defineEmits<{ sort: [column: string]; filter: [where: string]; feedback: [message: string, isError?: boolean]
  selection: [row: number | undefined]; edit: [row: number, column: string, value: CellValue]
}>()
const viewport = ref<HTMLElement>()
const menu = ref<{ row: unknown[]; id: number; column?: number; x: number; y: number; origin: HTMLElement }>()
const selection = ref<{ row: number; column?: number }>()
const editor = ref<{ row: number; column: number; text: string; initial: string; empty: boolean; touched: boolean }>()
const editorInput = ref<HTMLTextAreaElement[]>([])
const metadataByName = computed(() => new Map(props.metadata?.map(column => [column.name, column])))
const rowState = (index: number) => props.rowStates?.[index]
const rowId = (index: number) => rowState(index)?.id ?? index
const rowNumber = (index: number) => rowState(index)?.number ?? (props.rowOffset ?? 0) + index + 1

function canEdit(id: number) {
  return props.editable && !props.rowStates?.find(row => row.id === id)?.deleted
}

function select(row: number, column?: number) {
  selection.value = { row, column }
  emit('selection', row)
}

function clearSelection() {
  selection.value = undefined
  emit('selection', undefined)
}

function indexFor(id: number) {
  return props.rowStates ? props.rowStates.findIndex(row => row.id === id) : id
}

async function focusCell(id: number, column: number) {
  await nextTick()
  const index = indexFor(id)
  if (!viewport.value || index < 0) return false
  const cell = () => viewport.value?.querySelector<HTMLElement>(`[data-row="${id}"][data-column="${column}"]`)
  if (!cell()) {
    viewport.value.scrollTop = index * rowHeight
    scrollTop.value = viewport.value.scrollTop
    await nextTick()
  }
  const target = cell()
  if (!target) return false
  target.focus()
  return true
}

async function startEdit(id: number, column: number) {
  if (!canEdit(id)) return
  const row = props.rows[indexFor(id)]
  if (!row || column < 0 || column >= props.columns.length) return
  const value = row[column]
  const text = value == null ? '' : cellAsText(value)
  select(id, column)
  editor.value = { row: id, column, text, initial: text, empty: value == null, touched: false }
  await nextTick()
  editorInput.value[0]?.focus()
  editorInput.value[0]?.select()
}

async function focusEdit(id: number, column: number) {
  if (await focusCell(id, column)) await startEdit(id, column)
}

function hasEdit() {
  const current = editor.value
  return Boolean(current && (current.text !== current.initial || (current.empty && current.touched)))
}

function finishEdit(restoreFocus = false, value?: CellValue, cancel = false) {
  const current = editor.value
  if (!current) return
  const changed = hasEdit()
  editor.value = undefined
  const column = props.columns[current.column]
  if (!cancel && column !== undefined && (value || changed)) {
    emit('edit', current.row, column, value ?? asCell(current.text))
  }
  if (restoreFocus) void focusCell(current.row, current.column)
}

function onEditorBlur(event: FocusEvent) {
  if (event.currentTarget instanceof HTMLElement && event.relatedTarget instanceof Node
    && event.currentTarget.contains(event.relatedTarget)) return
  finishEdit()
}

function onEditorKey(event: KeyboardEvent) {
  if (event.isComposing) return
  if (!['Enter', 'Escape', 'Tab'].includes(event.key) || event.metaKey || event.ctrlKey) return
  const current = editor.value
  if (!current) return
  event.stopPropagation()
  if (event.key === 'Tab') {
    const columns = props.columns.length
    const step = event.shiftKey ? -1 : 1
    const length = props.rows.length * columns
    for (let at = indexFor(current.row) * columns + current.column + step; at >= 0 && at < length; at += step) {
      const next = rowId(Math.floor(at / columns))
      if (!canEdit(next)) continue
      event.preventDefault()
      finishEdit()
      void focusCell(next, at % columns)
      return
    }
    finishEdit()
  } else {
    event.preventDefault()
    finishEdit(true, undefined, event.key === 'Escape')
  }
}

function onCellEnter(event: KeyboardEvent, row: unknown[], index: number, column: number) {
  if (event.isComposing) return
  if (canEdit(rowId(index))) void startEdit(rowId(index), column)
  else openMenu(event, row, index, column)
}

function matchesSearch(value: unknown) {
  return Boolean(props.search && cellAsText(value).toLowerCase().includes(props.search))
}

defineExpose({ focusEdit, clearSelection, finishEdit, pendingEditRow: () => hasEdit() ? editor.value?.row : undefined })

const widths = ref(new Map<string, number>())
const columnWidth = (column: string) => widths.value.get(column) ?? Math.min(320, Math.max(148, column.length * 9 + 68))
const gridWidth = computed(() => 48 + props.columns.reduce((sum, column) => sum + columnWidth(column), 0))
let resize: { column: string; x: number; width: number } | undefined

function startResize(event: PointerEvent, column: string) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  resize = { column, x: event.clientX, width: columnWidth(column) }
}

function resizeColumn(event: PointerEvent) {
  if (resize) widths.value.set(resize.column, Math.max(52, Math.min(800, resize.width + event.clientX - resize.x)))
}

const insertMode = ref(false)
const insertSchema = ref('')
const insertTable = ref('')
const scrollTop = ref(0)
const viewportHeight = ref(0)
const rowHeight = 24
let observer: ResizeObserver | undefined

const first = computed(() => {
  const start = Math.max(0, Math.min(props.rows.length - 1, Math.floor(scrollTop.value / rowHeight) - 6))
  const editing = editor.value ? indexFor(editor.value.row) : -1
  return editing >= 0 ? Math.min(start, editing) : start
})
const last = computed(() => {
  const end = Math.min(props.rows.length, Math.ceil((scrollTop.value + viewportHeight.value) / rowHeight) + 6)
  return Math.max(end, editor.value ? indexFor(editor.value.row) + 1 : 0)
})
const visibleRows = computed(() => props.rows.slice(first.value, last.value))
const columnSpan = computed(() => props.columns.length + 1)

onMounted(() => {
  if (viewport.value) {
    viewportHeight.value = viewport.value.clientHeight
    if (typeof ResizeObserver === 'undefined') return
    observer = new ResizeObserver(() => { viewportHeight.value = viewport.value?.clientHeight ?? 0 })
    observer.observe(viewport.value)
  }
})
onBeforeUnmount(() => {
  observer?.disconnect()
})

watch([() => props.dataset ?? props.rows, () => props.search], () => {
  if (viewport.value) viewport.value.scrollTop = 0
  scrollTop.value = 0
  finishEdit(false, undefined, true)
  clearSelection()
  closeMenu(false)
})
watch(() => props.target, () => {
  insertTable.value = props.target?.table ?? ''
  insertSchema.value = props.target?.schema ?? ''
}, { immediate: true })

function closeMenu(restoreFocus: boolean) {
  if (restoreFocus) menu.value?.origin?.focus({ preventScroll: true })
  menu.value = undefined
  insertMode.value = false
}

function onScroll(event: Event) {
  scrollTop.value = (event.currentTarget as HTMLElement).scrollTop
  closeMenu(false)
}

function openMenu(event: MouseEvent | KeyboardEvent, row: unknown[], rowIndex: number, column?: number) {
  const origin = event.currentTarget as HTMLElement
  const rect = origin.getBoundingClientRect()
  const pointer = event instanceof MouseEvent
  const anchored = !pointer || event.type === 'click' || (!event.clientX && !event.clientY)
  const x = anchored ? rect.left : event.clientX
  const y = anchored ? rect.bottom : event.clientY
  origin.focus({ preventScroll: true })
  const id = rowId(rowIndex)
  select(id, column)
  menu.value = { row, id, column, x, y, origin }
  insertMode.value = false
}

const menuItems = computed<MenuItem[]>(() => {
  const current = menu.value
  if (!current || insertMode.value) return []
  const column = current.column
  const items: MenuItem[] = []
  if (column !== undefined) items.push({ label: '复制单元格值', icon: Clipboard, action: () => { void copy('cell', current) } })
  if (column !== undefined && canEdit(current.id)) items.push({
    label: '设为 NULL', action: () => emit('edit', current.id, props.columns[column]!, asCell(null)),
  })
  items.push({ label: '复制整行为 JSON', icon: FileJson, action: () => { void copy('json', current) } })
  if (props.target || props.editableTarget) items.push({
    label: '复制为 INSERT 语句' + (props.editableTarget ? '…' : ''), icon: Code2,
    action: () => {
      if (!props.editableTarget) void copy('insert', current)
      else {
        menu.value = { ...current }
        insertMode.value = true
      }
    },
  })
  if (props.filterable && column !== undefined) items.push({
    label: '按此值快速筛选', icon: Filter, divider: true,
    action: () => emit('filter', cellWhereClause(props.columns[column]!, current.row[column], props.dbType)),
  })
  return items
})

async function copy(kind: 'cell' | 'json' | 'insert', current = menu.value) {
  if (!current) return
  try {
    let output: string
    if (kind === 'cell') {
      if (current.column === undefined) return
      output = cellAsText(current.row[current.column])
    } else if (kind === 'json') {
      output = rowAsJSON(props.columns, current.row)
    } else {
      const target = props.editableTarget ? { schema: insertSchema.value, table: insertTable.value } : props.target
      if (!target?.table.trim()) return
      output = rowAsInsert(target, props.columns, current.row, props.dbType)
    }
    await copyText(output)
    emit('feedback', '已复制到剪贴板')
  } catch (error) {
    emit('feedback', errorMessage(error), true)
  } finally {
    if (menu.value === current) closeMenu(true)
  }
}
</script>

<template>
  <div ref="viewport" class="grid-viewport" @scroll.passive="onScroll">
    <table class="data-grid" :class="{ 'table-grid': metadata }" aria-label="数据结果" :aria-rowcount="rows.length + 1" :style="{ '--grid-row-height': rowHeight + 'px', width: gridWidth + 'px' }">
      <colgroup>
        <col class="grid-number-column" />
        <col v-for="(column, index) in columns" :key="index" :style="{ width: columnWidth(column) + 'px' }" />
      </colgroup>
      <thead>
        <tr>
          <th scope="col" class="row-number">#</th>
          <th v-for="(column, columnIndex) in columns" :key="columnIndex" scope="col"
            :class="{ 'grid-focused-header': selection?.column === columnIndex }"
            :aria-sort="sortable ? (sortColumn !== column ? 'none' : sortDir === 'DESC' ? 'descending' : 'ascending') : undefined">
            <component :is="sortable ? 'button' : 'div'" :type="sortable ? 'button' : undefined"
              :class="sortable ? 'column-sort' : 'column-heading'"
              :title="[column, metadataByName.get(column)?.dataType ?? columnTypes[columnIndex]].filter(Boolean).join(' · ')"
              @click="sortable && emit('sort', column)">
              <span class="grid-column-label">
                <span class="grid-column-name">
                  <KeyRound v-if="metadataByName.get(column)?.isPrimaryKey" :size="12" class="grid-key" aria-label="主键" />
                  <span class="ellipsis">{{ column }}</span>
                </span>
                <small v-if="metadataByName.get(column)?.dataType || columnTypes[columnIndex]" class="column-type">
                  <span v-if="metadata" aria-hidden="true">{{ columnTypeIcon(metadataByName.get(column)?.dataType ?? columnTypes[columnIndex] ?? '') }}</span>
                  {{ metadataByName.get(column)?.dataType ?? columnTypes[columnIndex] }}
                </small>
              </span>
              <ArrowUp v-if="sortColumn === column && sortDir === 'ASC'" :size="13" />
              <ArrowDown v-else-if="sortColumn === column && sortDir === 'DESC'" :size="13" />
              <ChevronsUpDown v-else-if="sortable" :size="12" class="muted sort-icon" />
            </component>
            <span class="column-resize" aria-hidden="true" @pointerdown.stop.prevent="startResize($event, column)"
              @pointermove="resizeColumn" @lostpointercapture="resize = undefined" @click.stop @dblclick.stop></span>
          </th>
        </tr>
      </thead>
      <tbody>
        <tr v-if="first" aria-hidden="true" class="grid-spacer"><td :colspan="columnSpan" :style="{ height: first * rowHeight + 'px' }"></td></tr>
        <tr v-for="(row, rowIndex) in visibleRows" :key="rowId(first + rowIndex)" :aria-rowindex="first + rowIndex + 2"
          :class="{ 'grid-selected-row': selection?.row === rowId(first + rowIndex), 'grid-alt-row': (first + rowIndex) % 2 === 1,
            'grid-inserted-row': rowState(first + rowIndex)?.inserted, 'grid-deleted-row': rowState(first + rowIndex)?.deleted }">
          <th scope="row" class="row-number">
            <button type="button" class="grid-row-action" :aria-label="'第 ' + rowNumber(first + rowIndex) + ' 行操作'"
              title="行操作" @click.stop="openMenu($event, row, first + rowIndex)" @contextmenu.prevent="openMenu($event, row, first + rowIndex)">
              <span class="grid-row-marker" v-if="rowState(first + rowIndex)?.inserted">+</span>
              <span class="grid-row-marker" v-else-if="rowState(first + rowIndex)?.deleted">−</span>
              <span v-else>{{ rowNumber(first + rowIndex) }}</span><Ellipsis :size="15" />
            </button>
          </th>
          <td v-for="(column, columnIndex) in columns" :key="columnIndex" :title="cellAsText(row[columnIndex])" tabindex="0"
            :data-row="rowId(first + rowIndex)" :data-column="columnIndex"
            :class="{ 'grid-selected-cell': selection?.row === rowId(first + rowIndex) && selection.column === columnIndex,
              'grid-dirty-cell': rowState(first + rowIndex)?.changed.has(column) && !rowState(first + rowIndex)?.inserted,
              'grid-numeric-cell': typeof row[columnIndex] === 'number' || (row[columnIndex] != null && columnTypeIcon(metadataByName.get(column)?.dataType ?? '') === '#'),
              'grid-editing-cell': editor?.row === rowId(first + rowIndex) && editor.column === columnIndex }"
            @focus="select(rowId(first + rowIndex), columnIndex)" @click="select(rowId(first + rowIndex), columnIndex)"
            @dblclick="startEdit(rowId(first + rowIndex), columnIndex)"
            @contextmenu.prevent="openMenu($event, row, first + rowIndex, columnIndex)"
            @keydown.enter.prevent="onCellEnter($event, row, first + rowIndex, columnIndex)"
            @keydown.f2.prevent="startEdit(rowId(first + rowIndex), columnIndex)"
            @keydown.shift.f10.prevent="openMenu($event, row, first + rowIndex, columnIndex)">
            <div v-if="editor && editor.row === rowId(first + rowIndex) && editor.column === columnIndex" class="grid-cell-editor"
              @focusout="onEditorBlur" @keydown.stop="onEditorKey" @dblclick.stop>
              <textarea ref="editorInput" v-model="editor.text" rows="1" :aria-label="'编辑 ' + column"
                autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false"
                @input="editor.touched = true" />
              <button type="button" aria-label="设为 NULL" title="设为 SQL NULL"
                @pointerdown.prevent @click.stop="finishEdit(true, asCell(null))">NULL</button>
            </div>
            <span v-else-if="row[columnIndex] === undefined && rowState(first + rowIndex)?.inserted" class="null-badge">(默认)</span>
            <mark v-else-if="matchesSearch(row[columnIndex])" class="cell-value grid-search-match">{{ row[columnIndex] == null ? '(Null)' : cellAsText(row[columnIndex]) }}</mark>
            <span v-else-if="row[columnIndex] == null" class="null-badge">{{ metadata ? '(Null)' : 'NULL' }}</span>
            <span v-else class="cell-value">{{ cellAsText(row[columnIndex]) }}</span>
          </td>
        </tr>
        <tr v-if="last < rows.length" aria-hidden="true" class="grid-spacer"><td :colspan="columnSpan" :style="{ height: (rows.length - last) * rowHeight + 'px' }"></td></tr>
      </tbody>
    </table>
    <div v-if="!rows.length" class="result-placeholder"><Table2 :size="20" /> 暂无数据行</div>
  </div>
  <ContextMenu v-if="menu" :position="menu" :trigger="menu.origin" :items="menuItems" @close="closeMenu(false)">
    <form v-if="insertMode" class="insert-form" @submit.prevent="copy('insert')">
      <label>目标表<input v-model="insertTable" required placeholder="表名" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
      <label>目标 Schema<input v-model="insertSchema" placeholder="可选" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
      <button type="submit" class="button primary" :disabled="!insertTable.trim()">复制 INSERT</button>
    </form>
  </ContextMenu>
</template>
