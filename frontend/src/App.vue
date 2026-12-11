<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Braces, Clipboard, Database, Download, FileCode2, Files, KeyRound, Pencil, Plug, Power, RefreshCw, Table2, Terminal, Trash2, TriangleAlert, Upload, X } from 'lucide-vue-next'
import { ClassifySQL, Connect, DeleteConnection, Disconnect, DuplicateConnection, ExportTableDataDialog, GetTableMeta, ListConnectedIDs, ListConnections, ListSchemas, ListTables, PickAndPreviewNavicatNCX } from '../wailsjs/go/main/App'
import type { ai, model, ncx } from '../wailsjs/go/models'
import { EventsOn } from '../wailsjs/runtime/runtime'
import AiChatPanel from './components/AiChatPanel.vue'
import ContextMenu from './components/ContextMenu.vue'
import HistoryDrawer from './components/HistoryDrawer.vue'
import ImportExportModal from './components/ImportExportModal.vue'
import InspectorPanel from './components/InspectorPanel.vue'
import ObjectsTab from './components/ObjectsTab.vue'
import RibbonToolbar from './components/RibbonToolbar.vue'
import Sidebar from './components/Sidebar.vue'
import ConnectionModal from './components/ConnectionModal.vue'
import TableDataTab from './components/TableDataTab.vue'
import { databaseLabel, errorMessage, type Connection, type ConnectionAction, type DatabaseKind, type MenuItem, type MenuPosition, type ObjectCategory, type OperationStats, type TreeSelection, type Theme, type WorkspaceTab } from './types'
import { buildTableSummaries, canAutoExecuteAIQuery, parseAIWorkspaceEvent, type AiCode, type AiWorkspaceTarget } from './utils/ai'
import { copyText, previewSQL } from './utils/sqlCopy'
import { isView } from './utils/workspace'

const SqlQueryTab = defineAsyncComponent(() => import('./components/SqlQueryTab.vue'))
const TableStructureTab = defineAsyncComponent(() => import('./components/TableStructureTab.vue'))
const RedisTab = defineAsyncComponent(() => import('./components/RedisTab.vue'))
const RedisConsoleTab = defineAsyncComponent(() => import('./components/RedisConsoleTab.vue'))

const connections = ref<Connection[]>([])
const online = reactive(new Set<string>())
const busy = reactive(new Set<string>())
const activeId = ref('')
const tabs = ref<WorkspaceTab[]>([])
const activeTabId = ref('')
const metrics = reactive(new Map<string, OperationStats>())
const queryCursors = reactive(new Map<string, { line: number; column: number }>())
const modal = ref<{ connection: Connection | null; initialType?: DatabaseKind }>()
const transfer = ref<{ mode: 'import'; preview: ncx.PreviewResult } | { mode: 'export'; preview?: undefined }>()
const pickingNCX = ref(false)
const transferStatus = ref({ text: '', detail: '' })
const deleteTarget = ref<Connection>()
const deleteDialog = ref<HTMLDialogElement>()
const deleteError = ref('')
const discardDialog = ref<HTMLDialogElement>()
const discardAction = ref('')
let resolveDiscard: ((confirmed: boolean) => void) | undefined
const failure = ref('')
const initializing = ref(true)
const sidebarWidth = ref(248)
const sidebarVisible = ref(true)
const inspectorVisible = ref(true)
const aiPanelVisible = ref(false)
const aiPanelWidth = ref(380)
const draggingAi = ref(false)
const aiPanelRef = ref<InstanceType<typeof AiChatPanel>>()
const sidebarRef = ref<InstanceType<typeof Sidebar>>()
const aiConfirmDialog = ref<HTMLDialogElement>()
const aiClassifying = ref(false)
type QueryTarget = { connId: string; schema: string; explicit?: boolean }
const aiConfirmation = ref<{ code: string; risk: ai.SQLRiskResult; target: QueryTarget }>()
const sqlByTab = reactive(new Map<string, string>())
const errorsBySchema = reactive(new Map<string, string>())
const pendingAIQueries = new Map<string, { code: string; target: QueryTarget; readOnly: boolean }>()
let aiResizeStart = { x: 0, width: 380 }
const historyOpen = ref(false)
const category = ref<ObjectCategory>('all')
const selection = ref<TreeSelection>()
const menu = ref<{ position: MenuPosition; items: MenuItem[] }>()
const notification = ref('')
const refreshVersions = reactive(new Map<string, number>())
const objectMetadata = reactive(new Map<string, model.TableMeta>())
const objectErrors = reactive(new Map<string, string>())
const objectLoading = reactive(new Map<string, Promise<model.TableMeta | undefined>>())
const dragging = ref(false)
const theme = ref<Theme>(localStorage.getItem('qingdb-theme') === 'dark' ? 'dark' : 'light')
const schemaByConnection = reactive(new Map<string, string>())
const schemasByConnection = reactive(new Map<string, model.SchemaInfo[]>())
const tablesBySchema = reactive(new Map<string, model.TableItem[]>())
const schemaErrors = reactive(new Map<string, string>())
const tableErrors = reactive(new Map<string, string>())
const pendingSchemas = new Map<string, Promise<void>>()
const pendingTables = new Map<string, Promise<void>>()
const loadingSchemas = reactive(new Set<string>())
const loadingTables = reactive(new Set<string>())
const metadataVersions = new Map<string, number>()
const emptyTables: model.TableItem[] = []
let nextTabId = 0
let nextQuery = 0

const byId = computed(() => new Map(connections.value.map(connection => [connection.id, connection])))
const sqlConnections = computed(() => connections.value.filter(connection => connection.type !== 'redis'))
const activeConnection = computed(() => byId.value.get(activeId.value))
const activeSchema = computed(() => schemaByConnection.get(activeId.value) ?? '')
const activeTab = computed(() => tabs.value.find(tab => tab.id === activeTabId.value))
const activeStats = computed(() => metrics.get(activeTabId.value))
const activeCursor = computed(() => queryCursors.get(activeTabId.value))
const isMac = /Mac/.test(navigator.platform)
const aiConnection = computed(() => online.has(activeId.value) ? activeConnection.value : undefined)
const currentEditorSQL = computed(() => sqlByTab.get(activeTabId.value) ?? '')
const lastErrorText = computed(() => errorsBySchema.get(tableKey(activeId.value, activeTab.value?.schema ?? activeSchema.value)) ?? '')
const activeKey = computed(() => tableKey(activeId.value, activeSchema.value))
const selectedObject = computed(() => {
  const item = selection.value
  return item?.kind === 'object' && item.connId === activeId.value && item.schema === activeSchema.value ? item.object.name : undefined
})
const inspectorKey = computed(() => {
  const item = selection.value
  return item?.kind === 'object' ? objectKey(item.connId, item.schema, item.object.name) : ''
})
const activeError = computed(() => schemaErrors.get(activeId.value) || tableErrors.get(activeKey.value) || '')
const tabIcon = { query: Braces, data: Table2, structure: FileCode2, redis: KeyRound, 'redis-cli': Terminal }
const dataEditors = new Map<string, InstanceType<typeof TableDataTab>>()
const queryEditors = new Map<string, InstanceType<typeof SqlQueryTab>>()
const redisEditors = new Map<string, InstanceType<typeof RedisConsoleTab>>()
watch(() => [inspectorVisible.value, selection.value, online.has(selection.value?.connId ?? '')] as const,
  ([visible, item, connected]) => {
    if (visible && connected && item?.kind === 'object') void loadObjectMeta(item.connId, item.schema, item.object.name)
  })


watch(theme, value => {
  document.documentElement.dataset.theme = value
  localStorage.setItem('qingdb-theme', value)
})

const stopAiEvents: (() => void)[] = []
onMounted(() => {
  document.documentElement.dataset.theme = theme.value
  if ('runtime' in window) {
    stopAiEvents.push(
      EventsOn('ai:connected', ({ connId, connected }: { connId: string; connected: string }) => {
        if (connId && connected === 'true') markConnectionOnline(connId)
      }),
      EventsOn('ai:ui_action', (payload: unknown) => {
        const action = parseAIWorkspaceEvent(payload)
        if (action && aiPanelRef.value?.acceptsWorkspaceEvent(action.streamId)) {
          void openAIWorkspace(action, true)
        }
      }),
    )
  }
  void loadConnections()
})
onBeforeUnmount(() => stopAiEvents.forEach(stop => stop()))

const aiConnections = computed<ai.ConnectionSummary[]>(() => connections.value.map(({ id, name, type, database }) => ({
  id, name, type, database, connected: online.has(id), schemas: schemasByConnection.get(id)?.map(item => item.name),
})))

function markConnectionOnline(id: string) {
  online.add(id)
  void loadSchemas(id)
}

async function loadConnections() {
  initializing.value = true
  failure.value = ''
  try {
    const desktop = window as Window & { go?: { main?: { App?: object } } }
    if (!desktop.go?.main?.App) throw new Error('桌面连接服务不可用，请在 QingDB 桌面客户端中打开连接。')
    const [saved, connected] = await Promise.all([ListConnections(), ListConnectedIDs()])
    connections.value = saved ?? []
    for (const id of connected ?? []) online.add(id)
    const first = connections.value.find(connection => online.has(connection.id))
    if (first) await activate(first.id)
    else if (connections.value[0]) selectTree({ kind: 'connection', connId: connections.value[0].id })
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    initializing.value = false
  }
}

function tableKey(id: string, schema: string) {
  return JSON.stringify([id, schema])
}

function tablesFor(id: string, schema: string) {
  return tablesBySchema.get(tableKey(id, schema)) ?? emptyTables
}

function objectKey(id: string, schema: string, table: string) {
  return JSON.stringify([id, schema, table])
}

function loadObjectMeta(id: string, schema: string, table: string, refresh = false) {
  const key = objectKey(id, schema, table)
  const pending = objectLoading.get(key)
  if (pending) return pending
  if (!online.has(id)) return Promise.resolve(undefined)
  if (!refresh && objectMetadata.has(key)) return Promise.resolve(objectMetadata.get(key))
  const version = metadataVersions.get(id)
  objectErrors.delete(key)
  const request = (async () => {
    try {
      const metadata = await Promise.resolve().then(() => GetTableMeta(id, schema, table))
      if (version !== metadataVersions.get(id)) return undefined
      objectMetadata.set(key, metadata)
      return metadata
    } catch (error) {
      if (version === metadataVersions.get(id)) objectErrors.set(key, errorMessage(error))
      return undefined
    } finally {
      if (version === metadataVersions.get(id)) objectLoading.delete(key)
    }
  })()
  objectLoading.set(key, request)
  return request
}

function invalidateMetadata(id: string) {
  metadataVersions.set(id, (metadataVersions.get(id) ?? 0) + 1)
  schemasByConnection.delete(id)
  schemaErrors.delete(id)
  pendingSchemas.delete(id)
  loadingSchemas.delete(id)
  for (const cache of [tablesBySchema, tableErrors, pendingTables, loadingTables, errorsBySchema, objectMetadata, objectErrors, objectLoading]) {
    for (const key of cache.keys()) if (key.startsWith('[' + JSON.stringify(id) + ',')) cache.delete(key)
  }
}

async function loadSchemas(id: string, refresh = false) {
  if (!online.has(id)) return
  const pending = pendingSchemas.get(id)
  if (pending) return pending
  if (!refresh && schemasByConnection.has(id)) {
    await loadTables(id, schemaByConnection.get(id) ?? '')
    return
  }

  const version = metadataVersions.get(id)
  loadingSchemas.add(id)
  schemaErrors.delete(id)
  const request = (async () => {
    try {
      const schemas = await Promise.resolve().then(() => ListSchemas(id)) ?? []
      if (version !== metadataVersions.get(id)) return
      schemasByConnection.set(id, schemas)
      const previous = schemaByConnection.get(id) ?? byId.value.get(id)?.schema
      const schema = schemas.find(item => item.name === previous) ?? schemas.find(item => item.isDefault) ?? schemas[0]
      schemaByConnection.set(id, schema?.name ?? '')
      if (schema) await loadTables(id, schema.name, refresh)
    } catch (error) {
      if (version === metadataVersions.get(id)) schemaErrors.set(id, errorMessage(error))
    } finally {
      if (version === metadataVersions.get(id)) {
        loadingSchemas.delete(id)
        pendingSchemas.delete(id)
      }
    }
  })()
  pendingSchemas.set(id, request)
  return request
}

async function loadTables(id: string, schema: string, refresh = false) {
  if (!online.has(id) || !schema || byId.value.get(id)?.type === 'redis') return
  const key = tableKey(id, schema)
  const pending = pendingTables.get(key)
  if (pending) return pending
  if (!refresh && tablesBySchema.has(key)) return

  const version = metadataVersions.get(id)
  loadingTables.add(key)
  tableErrors.delete(key)
  const request = (async () => {
    try {
      const tables = await Promise.resolve().then(() => ListTables(id, schema)) ?? []
      if (version === metadataVersions.get(id)) tablesBySchema.set(key, tables)
    } catch (error) {
      if (version === metadataVersions.get(id)) tableErrors.set(key, errorMessage(error))
    } finally {
      if (version === metadataVersions.get(id)) {
        loadingTables.delete(key)
        pendingTables.delete(key)
      }
    }
  })()
  pendingTables.set(key, request)
  return request
}

function askDiscard(action: string): Promise<boolean> {
  const dialog = discardDialog.value
  if (!dialog || resolveDiscard) return Promise.resolve(false)
  discardAction.value = action
  return new Promise(resolve => {
    resolveDiscard = resolve
    dialog.showModal()
  })
}

function finishDiscard(confirmed: boolean) {
  discardDialog.value?.close()
  const resolve = resolveDiscard
  resolveDiscard = undefined
  resolve?.(confirmed)
}

async function canSwitchTab(id = '') {
  const current = activeTabId.value
  const editor = dataEditors.get(current)
  if (current === id || !editor) return true
  return await editor.allowDiscard('切换标签页') && activeTabId.value === current
}

async function selectTree(item: TreeSelection) {
  if (!await canSwitchTab()) return false
  selection.value = item
  activeId.value = item.connId
  activeTabId.value = ''
  if (item.kind !== 'connection') {
    schemaByConnection.set(item.connId, item.schema)
    void loadTables(item.connId, item.schema)
  } else if (online.has(item.connId)) {
    void loadSchemas(item.connId)
  }
  return true
}

async function openTree(item: TreeSelection) {
  if (item.kind === 'schema' && byId.value.get(item.connId)?.type === 'redis') {
    await openRedisTab(item.connId, item.schema)
    return
  }
  if (!await selectTree(item)) return
  if (item.kind === 'object') {
    if (category.value !== 'all') category.value = 'all'
    openObjectTab('data', item.connId, item.schema, item.object.name)
  }
}

function highlightTree(item: TreeSelection) {
  if (byId.value.get(item.connId)?.type === 'redis' && !activeTabId.value) {
    void selectTree(item)
  } else {
    selection.value = item
  }
}

function retryMetadata(id = activeId.value, schema = schemaByConnection.get(id) ?? '', includeSchemas = false) {
  if (!id) return void loadConnections()
  if (includeSchemas || schemaErrors.has(id) || !schema || byId.value.get(id)?.type === 'redis') return void loadSchemas(id, true)
  void loadTables(id, schema, true)
}

function refreshWorkspace() {
  const tab = activeTab.value
  retryMetadata(activeId.value, activeSchema.value, selection.value?.kind === 'connection' && selection.value.connId === activeId.value)
  if (tab && tab.kind !== 'query') refreshTab(tab.id)
  const item = selection.value
  if (item?.kind === 'object') void loadObjectMeta(item.connId, item.schema, item.object.name, true)
}

function refreshTab(id: string) {
  refreshVersions.set(id, (refreshVersions.get(id) ?? 0) + 1)
}

async function showCategory(value: ObjectCategory) {
  if (!await canSwitchTab()) return
  const item = selection.value
  if (item?.kind === 'schema' && byId.value.get(item.connId)?.type === 'redis') {
    activeId.value = item.connId
    schemaByConnection.set(item.connId, item.schema)
  }
  category.value = value
  activeTabId.value = ''
}

async function activate(id: string): Promise<boolean> {
  if (busy.has(id)) return false
  if (!await selectTree({ kind: 'connection', connId: id })) return false
  if (!online.has(id)) {
    busy.add(id)
    failure.value = ''
    try {
      await Connect(id)
      online.add(id)
    } catch (error) {
      failure.value = errorMessage(error)
      return false
    } finally {
      busy.delete(id)
    }
  }
  await loadSchemas(id)
  return online.has(id)
}

async function startQuery(id = activeId.value, schema = schemaByConnection.get(id) ?? '', object?: model.TableItem) {
  const connection = byId.value.get(id)
  if (connection?.type === 'redis') return openRedisCli(id, schema)
  if (!connection || !online.has(id) || !await canSwitchTab()) return
  const target = object ? { schema: object.schema || schema, table: object.name } : undefined
  const tab: WorkspaceTab = {
    id: String(++nextTabId), kind: 'query', title: 'SQL 查询 ' + (++nextQuery),
    connId: id, schema, target, seed: target ? previewSQL(target, connection.type) : undefined,
  }
  tabs.value.push(tab)
  void selectTab(tab, true)
}

function redisSchema(id: string) {
  const schemas = schemasByConnection.get(id)
  return schemaByConnection.get(id) || schemas?.find(schema => schema.isDefault)?.name || schemas?.[0]?.name
    || ('db' + Number(byId.value.get(id)?.database.trim().replace(/^db/i, '') || 0))
}

async function openRedisTab(connId: string, schema = redisSchema(connId)) {
  if (!online.has(connId)) return
  const existing = tabs.value.find(tab => tab.kind === 'redis' && tab.connId === connId && tab.schema === schema)
  if (existing) return selectTab(existing)
  if (!await canSwitchTab() || !online.has(connId)) return
  const opened = tabs.value.find(tab => tab.kind === 'redis' && tab.connId === connId && tab.schema === schema)
  if (opened) return selectTab(opened, true)
  const tab: WorkspaceTab = { id: String(++nextTabId), kind: 'redis', connId, schema, title: schema + ' · 键浏览' }
  tabs.value.push(tab)
  void selectTab(tab, true)
}

async function openRedisCli(connId: string, schema = redisSchema(connId), seed?: string) {
  if (!await canSwitchTab() || (seed === undefined && !online.has(connId))) return
  const tab: WorkspaceTab = { id: String(++nextTabId), kind: 'redis-cli', connId,
    schema: schema || redisSchema(connId), title: 'Redis 命令行', seed }
  tabs.value.push(tab)
  void selectTab(tab, true)
  return tab
}

async function openObject(kind: 'query' | 'data' | 'structure', object: model.TableItem) {
  const schema = object.schema || activeSchema.value
  if (!await selectTree({ kind: 'object', connId: activeId.value, schema, object })) return
  if (kind === 'query') startQuery(activeId.value, schema, object)
  else openObjectTab(kind, activeId.value, schema, object.name)
}

async function openObjectTab(kind: 'data' | 'structure', id: string, schema: string, name: string) {
  const existing = tabs.value.find(tab => tab.kind !== 'query' && tab.kind === kind
    && tab.connId === id && tab.schema === schema && tab.table === name)
  if (existing) {
    return selectTab(existing)
  }
  if (!await canSwitchTab()) return
  const tab: WorkspaceTab = {
    id: String(++nextTabId), kind, connId: id, schema, table: name,
    title: name + (kind === 'structure' ? ' · 结构 & DDL' : ''),
  }
  tabs.value.push(tab)
  return selectTab(tab, true)
}

async function selectTab(tab: WorkspaceTab, confirmed = false) {
  if (!confirmed && !await canSwitchTab(tab.id)) return
  activeTabId.value = tab.id
  activeId.value = tab.connId
  if (tab.schema) schemaByConnection.set(tab.connId, tab.schema)
  if (tab.kind === 'query' || tab.kind === 'redis' || tab.kind === 'redis-cli') {
    selection.value = tab.schema ? { kind: 'schema', connId: tab.connId, schema: tab.schema } : { kind: 'connection', connId: tab.connId }
  } else {
    const object = tablesFor(tab.connId, tab.schema).find(item => item.name === tab.table)
    selection.value = { kind: 'object', connId: tab.connId, schema: tab.schema,
      object: object ?? { name: tab.table, schema: tab.schema, type: '', comment: '', rowsEst: -1 } }
  }
  if (online.has(tab.connId)) void loadSchemas(tab.connId)
}

async function closeTab(id: string, confirmed = false) {
  const editor = dataEditors.get(id)
  if (!confirmed && editor && !await editor.allowDiscard('关闭标签页')) return
  const index = tabs.value.findIndex(tab => tab.id === id)
  if (index === -1) return
  tabs.value.splice(index, 1)
  metrics.delete(id)
  queryCursors.delete(id)
  sqlByTab.delete(id)
  pendingAIQueries.delete(id)
  refreshVersions.delete(id)
  if (id !== activeTabId.value) return
  const neighbor = tabs.value[index] ?? tabs.value[index - 1]
  if (neighbor) void selectTab(neighbor, true)
  else activeTabId.value = ''
}

function recordStats(id: string, stats?: OperationStats) {
  if (!tabs.value.some(tab => tab.id === id)) return
  if (stats) metrics.set(id, stats)
  else metrics.delete(id)
}

function upsert(connection: Connection) {
  const index = connections.value.findIndex(item => item.id === connection.id)
  if (index < 0) connections.value.push(connection)
  else connections.value[index] = connection
}

function saved(connection: Connection) {
  upsert(connection)
  online.delete(connection.id)
  invalidateMetadata(connection.id)
  schemaByConnection.delete(connection.id)
  void selectTree({ kind: 'connection', connId: connection.id })
  modal.value = undefined
  failure.value = ''
}

async function previewNCX() {
  if (pickingNCX.value || transfer.value) return
  pickingNCX.value = true
  failure.value = ''
  try {
    const preview = await PickAndPreviewNavicatNCX()
    if (!preview.canceled) {
      transferStatus.value = { text: '', detail: '' }
      transfer.value = { mode: 'import', preview }
    }
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    pickingNCX.value = false
  }
}

function openNCXExport() {
  if (pickingNCX.value || transfer.value) return
  failure.value = ''
  transferStatus.value = { text: '', detail: '' }
  transfer.value = { mode: 'export' }
}

function resetOverwrittenConnection(id: string) {
  online.delete(id)
  invalidateMetadata(id)
  schemaByConnection.delete(id)
  if (selection.value?.connId === id) selection.value = { kind: 'connection', connId: id }
}

async function refreshImportedConnections(result?: ncx.ImportResult) {
  for (const id of result?.overwrittenIDs ?? []) resetOverwrittenConnection(id)
  try {
    const saved = await ListConnections()
    if (!result) {
      // A failed batch can have already saved some connections.
      for (const connection of saved ?? []) {
        const previous = byId.value.get(connection.id)
        if (previous && previous.updatedAt !== connection.updatedAt) resetOverwrittenConnection(connection.id)
      }
    }
    connections.value = saved ?? []
  } catch (error) {
    failure.value = '刷新连接列表失败。' + errorMessage(error)
  }
}

function importedNCX(result: ncx.ImportResult) {
  transfer.value = undefined
  const warnings = result.warnings ?? []
  transferStatus.value = {
    text: `导入完成 · 新增 ${result.imported} · 覆盖 ${result.overwritten} · 跳过 ${result.skipped}` +
      (warnings.length ? ` · ${warnings.length} 条提示` : ''),
    detail: warnings.join('\n'),
  }
  void refreshImportedConnections(result)
}

function exportedNCX(path: string) {
  transfer.value = undefined
  notification.value = '已导出至 ' + path
}

async function connectionAction(action: ConnectionAction, connection: Connection) {
  if (action === 'edit') {
    modal.value = { connection }
    return
  }
  if (action === 'delete') {
    deleteTarget.value = connection
    deleteError.value = ''
    await nextTick()
    deleteDialog.value?.showModal()
    return
  }
  if (action === 'connect') {
    await activate(connection.id)
    return
  }
  if (action === 'query' || action === 'redis-keys' || action === 'redis-cli') {
    const connected = online.has(connection.id) || await activate(connection.id)
    if (connected) {
      await loadSchemas(connection.id)
      if (action === 'redis-keys') await openRedisTab(connection.id)
      else await startQuery(connection.id)
    }
    return
  }

  const { id } = connection
  busy.add(id)
  failure.value = ''
  try {
    if (action === 'duplicate') upsert(await DuplicateConnection(id))
    else {
      await Disconnect(id)
      online.delete(id)
      invalidateMetadata(id)
    }
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    busy.delete(id)
  }
}

function dismissDelete() {
  if (deleteTarget.value && !busy.has(deleteTarget.value.id)) deleteTarget.value = undefined
}

async function confirmClosing(targets: WorkspaceTab[], action: string) {
  for (const tab of targets) {
    const editor = dataEditors.get(tab.id)
    if (editor && (editor.committing || !await editor.confirmDiscard(action))) return false
  }
  return true
}

async function confirmDelete() {
  const id = deleteTarget.value?.id
  if (!id || busy.has(id)) return
  const closing = tabs.value.filter(tab => tab.connId === id)
  if (!await confirmClosing(closing, '删除连接') || busy.has(id)) return
  busy.add(id)
  deleteError.value = ''
  try {
    await DeleteConnection(id)
    online.delete(id)
    connections.value = connections.value.filter(connection => connection.id !== id)
    invalidateMetadata(id)
    schemaByConnection.delete(id)
    for (const tab of closing) await closeTab(tab.id, true)
    if (activeId.value === id) activeId.value = ''
    if (selection.value?.connId === id) selection.value = undefined
    deleteTarget.value = undefined
  } catch (error) {
    deleteError.value = errorMessage(error)
  } finally {
    busy.delete(id)
  }
}

function resizeSidebar(width: number) {
  sidebarWidth.value = Math.max(180, Math.min(420, width))
}

function startResize(event: PointerEvent) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  dragging.value = true
  event.preventDefault()
}
function resizeAi(width: number) {
  aiPanelWidth.value = Math.max(340, Math.min(460, width))
}

function startAiResize(event: PointerEvent) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  aiResizeStart = { x: event.clientX, width: aiPanelWidth.value }
  draggingAi.value = true
  event.preventDefault()
}

function recordSqlError(tab: WorkspaceTab, error: string) {
  if (error) errorsBySchema.set(tableKey(tab.connId, tab.schema), error)
}

async function loadAiTableSummaries(connId: string, schema: string) {
  await loadTables(connId, schema)
  const tables = tablesFor(connId, schema)
  const selected = selection.value
  const table = selected?.kind === 'object' && selected.connId === connId && selected.schema === schema
    ? selected.object.name : undefined
  const selectedTable = tables.find(item => item.name === table)
  const relevant = (selectedTable ? [selectedTable, ...tables.filter(item => item !== selectedTable)] : tables).slice(0, 40)
  for (let offset = 0; offset < relevant.length; offset += 6) {
    await Promise.all(relevant.slice(offset, offset + 6).map(item => loadObjectMeta(connId, item.schema || schema, item.name)))
  }
  return buildTableSummaries(relevant, objectMetadata, connId, schema)
}

function queryTarget(): QueryTarget {
  const tab = activeTab.value
  return { connId: activeId.value, schema: tab?.kind === 'query' ? tab.schema : activeSchema.value }
}

function isCurrentTarget(target: QueryTarget) {
  const current = queryTarget()
  return current.connId === target.connId && current.schema === target.schema
}

function aiQueryTarget({ connId, schema }: AiCode): QueryTarget {
  if (connId === undefined && schema === undefined) return queryTarget()
  const current = queryTarget()
  const id = connId ?? current.connId
  return { connId: id, schema: schema ?? (id === current.connId ? current.schema : schemaByConnection.get(id) ?? ''), explicit: true }
}

async function ensureAIConnection(connId: string) {
  if (!byId.value.has(connId)) {
    failure.value = 'AI 代码指定的连接已不可用。'
    return false
  }
  if (online.has(connId)) return true
  try {
    await Connect(connId)
    markConnectionOnline(connId)
    return true
  } catch (error) {
    failure.value = errorMessage(error)
    return false
  }
}

async function openAIWorkspace(action: AiWorkspaceTarget, connectedByTool = false) {
  const { connId } = action
  const connection = byId.value.get(connId)
  if (!connection || connection.type === 'redis') {
    failure.value = '找不到 AI 指定的 SQL 连接。'
    return
  }
  if (connectedByTool) markConnectionOnline(connId)
  else if (!await ensureAIConnection(connId)) return
  if (!action.schema) await loadSchemas(connId)
  const schema = action.schema || schemasByConnection.get(connId)?.find(item => item.isDefault)?.name
    || schemaByConnection.get(connId) || ''

  if (action.action === 'open_schema') {
    if (await selectTree(schema ? { kind: 'schema', connId, schema } : { kind: 'connection', connId })) {
      category.value = 'all'
      sidebarRef.value?.revealPath(connId, schema)
    }
    return
  }
  if (action.action === 'open_table') {
    const mode = action.mode || 'data'
    await loadTables(connId, schema)
    await openObjectTab(mode, connId, schema, action.table)
    if (activeTab.value?.kind === mode && activeTab.value.connId === connId
      && activeTab.value.schema === schema && activeTab.value.table === action.table) {
      sidebarRef.value?.revealPath(connId, schema, action.table)
    }
    return
  }

  let execute = false
  if (action.autoExecute) {
    try {
      execute = canAutoExecuteAIQuery(action.autoExecute, await ClassifySQL(action.sql))
    } catch (error) {
      failure.value = errorMessage(error)
    }
  }
  await applyAIQuery(action.sql, { connId, schema, explicit: true }, execute ? 'readonly' : false, action.title ?? '')
  if (isCurrentTarget({ connId, schema })) sidebarRef.value?.revealPath(connId, schema)
}

async function applyAIQuery(code: string, target: QueryTarget, execute: boolean | 'readonly' = false, workspaceTitle?: string) {
  function targetAvailable() {
    if (!target.explicit && (!isCurrentTarget(target) || (execute && !online.has(target.connId)))) {
      failure.value = '当前连接或 Schema 已变更，请重新选择代码卡片中的操作。'
      return false
    }
    return true
  }
  if (!targetAvailable()) return
  if (target.explicit && !await ensureAIConnection(target.connId)) return

  const readOnly = execute === 'readonly'
  let tab = activeTab.value
  if (workspaceTitle !== undefined || tab?.kind !== 'query' || tab.connId !== target.connId || tab.schema !== target.schema) {
    tab = target.explicit && workspaceTitle === undefined ? tabs.value.find(item => item.kind === 'query'
      && item.connId === target.connId && item.schema === target.schema) : undefined
    if (!await canSwitchTab(tab?.id) || !targetAvailable()) return
    if (!tab) {
      tab = { id: String(++nextTabId), kind: 'query', title: workspaceTitle?.trim() || 'SQL 查询 ' + (++nextQuery),
        connId: target.connId, schema: target.schema, seed: code }
      tabs.value.push(tab)
      if (execute) pendingAIQueries.set(tab.id, { code, target, readOnly })
      await selectTab(tab, true)
      return
    }
    await selectTab(tab, true)
    await nextTick()
    if (activeTabId.value !== tab.id || !isCurrentTarget(target)) return
  }
  const editor = queryEditors.get(tab.id)
  if (!editor) {
    if (tab.kind === 'query') tab.seed = code
    if (execute) pendingAIQueries.set(tab.id, { code, target, readOnly })
    else pendingAIQueries.delete(tab.id)
    return
  }
  if (execute) {
    if (!editor.runSQL(code, readOnly)) failure.value = '查询暂时无法运行，请等待当前查询完成。'
  } else editor.replaceSQL(code)
}

async function runPendingAIQuery(tab: WorkspaceTab) {
  const pending = pendingAIQueries.get(tab.id)
  if (!pending) return
  pendingAIQueries.delete(tab.id)
  await nextTick()
  const editor = queryEditors.get(tab.id)
  if (!editor) return
  const { connId, schema } = pending.target
  if (!online.has(connId) || tab.connId !== connId || tab.schema !== schema
    || (pending.readOnly ? editor.getSQL() !== pending.code.replace(/\r\n?/g, '\n')
      : activeTabId.value !== tab.id || !isCurrentTarget(pending.target))) {
    failure.value = '查询目标已变更，请检查编辑器中的 SQL 后手动运行。'
    return
  }
  if (!editor.runSQL(pending.code, pending.readOnly)) failure.value = '查询暂时无法运行，请检查编辑器后重试。'
}

async function prepareRedisCode(code: string, target: QueryTarget) {
  if (target.explicit && byId.value.get(target.connId)?.type !== 'redis') {
    failure.value = 'AI 代码指定的连接不支持 Redis 命令。'
    return
  }
  const candidates = connections.value.filter(connection => connection.type === 'redis' && online.has(connection.id))
  const connId = target.explicit ? target.connId : candidates.find(connection => connection.id === activeId.value)?.id
    ?? (candidates.length === 1 ? candidates[0].id : '')
  if (!connId) {
    failure.value = '请先打开 Redis 连接，再将命令插入 Redis 命令行。'
    return
  }
  if (target.explicit && !await ensureAIConnection(connId)) return
  const schema = (target.explicit ? target.schema : '') || redisSchema(connId)
  const tab = tabs.value.find(item => item.kind === 'redis-cli' && item.connId === connId && item.schema === schema)
  if (!tab) {
    await openRedisCli(connId, schema, code)
    return
  }
  await selectTab(tab)
  if (activeTabId.value !== tab.id) return
  await nextTick()
  const editor = redisEditors.get(tab.id)
  if (editor) editor.replaceCommand(code)
  else if (tab.kind === 'redis-cli') tab.seed = code
}

function insertAICode(value: AiCode) {
  const target = aiQueryTarget(value)
  if (byId.value.get(target.connId)?.type === 'redis' || value.lang === 'redis') return prepareRedisCode(value.code, target)
  return applyAIQuery(value.code, target)
}

async function executeAICode(value: AiCode) {
  const target = aiQueryTarget(value)
  const { code, lang } = value
  if (byId.value.get(target.connId)?.type === 'redis' || lang === 'redis') return prepareRedisCode(code, target)
  if (aiClassifying.value || aiConfirmation.value || !code.trim()) return
  if (!target.explicit && !online.has(target.connId)) {
    failure.value = '打开数据库连接后再执行 SQL。'
    return
  }
  aiClassifying.value = true
  try {
    const risk = await ClassifySQL(code)
    if (!target.explicit && (!isCurrentTarget(target) || !online.has(target.connId))) {
      failure.value = '当前连接或 Schema 已变更，请重新发起执行。'
      return
    }
    if (risk.readOnly) await applyAIQuery(code, target, true)
    else {
      aiConfirmation.value = { code, risk, target }
      aiConfirmDialog.value?.showModal()
    }
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    aiClassifying.value = false
  }
}

function closeAIConfirmation() {
  aiConfirmDialog.value?.close()
  aiConfirmation.value = undefined
}

function confirmAIExecution() {
  const pending = aiConfirmation.value
  closeAIConfirmation()
  if (pending) void applyAIQuery(pending.code, pending.target, true)
}

async function aiOptimize(tab: WorkspaceTab, { sql }: { sql: string }) {
  aiPanelVisible.value = true
  sqlByTab.set(tab.id, sql)
  await nextTick()
  void aiPanelRef.value?.triggerPrompt({
    prompt: '请优化当前 SQL，在保持结果语义的前提下给出改写和索引建议。',
    includeSchema: true, includeSql: true, includeError: false, sqlOverride: sql,
  })
}

async function aiFix(tab: WorkspaceTab, { sql, error, table }: { sql: string; error: string; table?: string }) {
  aiPanelVisible.value = true
  recordSqlError(tab, error)
  if (tab.kind === 'query') sqlByTab.set(tab.id, sql)
  await nextTick()
  void aiPanelRef.value?.triggerPrompt({
    prompt: table ? '请诊断表「' + table + '」的数据查询报错，解释原因并给出修复后的 SQL。'
      : '请诊断当前 SQL 的报错，解释原因并给出修复后的 SQL。',
    includeSchema: true, includeSql: true, includeError: true, sqlOverride: sql, errorOverride: error,
  })
}

function openMenu(event: MouseEvent, items: MenuItem[]) {
  const origin = event.currentTarget as HTMLElement
  const rect = origin.getBoundingClientRect()
  const anchored = event.type === 'click' || (!event.clientX && !event.clientY)
  origin.focus({ preventScroll: true })
  menu.value = { position: { x: anchored ? rect.left : event.clientX, y: anchored ? rect.bottom : event.clientY }, items }
}

function treeBackgroundMenu(event: MouseEvent) {
  openMenu(event, [
    { label: '新建连接', icon: Plug, action: () => { modal.value = { connection: null } } },
    { label: '导入连接 (.ncx)...', icon: Download, divider: true, action: previewNCX },
    { label: '导出连接 (.ncx)...', icon: Upload, action: openNCXExport },
  ])
}

function treeMenu(event: MouseEvent, item: TreeSelection) {
  selection.value = item
  const connection = byId.value.get(item.connId)
  if (!connection) return
  const connected = online.has(item.connId)
  const working = busy.has(item.connId)
  const action = (name: ConnectionAction) => () => { void connectionAction(name, connection) }
  if (item.kind === 'connection') {
    openMenu(event, [
      { label: '打开连接', icon: Power, disabled: connected || working, action: action('connect') },
      { label: '关闭连接', icon: Power, disabled: !connected || working, action: action('disconnect') },
      ...(connection.type === 'redis' ? [
        { label: '打开键浏览', icon: KeyRound, disabled: working, action: action('redis-keys') },
        { label: '打开 Redis 命令行', icon: Terminal, disabled: working, action: action('redis-cli') },
      ] : [{ label: '新建查询', icon: Braces, disabled: working, action: action('query') }]),
      { label: '编辑连接', icon: Pencil, divider: true, disabled: working, action: action('edit') },
      { label: '复制连接', icon: Files, disabled: working, action: action('duplicate') },
      { label: '刷新', icon: RefreshCw, disabled: !connected || working, action: () => retryMetadata(item.connId, '', true) },
      { label: '删除连接', icon: Trash2, divider: true, danger: true, disabled: working, action: action('delete') },
    ])
  } else if (item.kind === 'schema') {
    openMenu(event, [
      ...(connection.type === 'redis' ? [
        { label: '打开键浏览', icon: KeyRound, disabled: !connected, action: () => openRedisTab(item.connId, item.schema) },
        { label: '打开 Redis 命令行', icon: Terminal, disabled: !connected, action: () => openRedisCli(item.connId, item.schema) },
      ] : [{ label: '新建查询', icon: Braces, disabled: !connected, action: () => startQuery(item.connId, item.schema) }]),
      { label: '刷新', icon: RefreshCw, disabled: !connected, action: () => {
        retryMetadata(item.connId, item.schema)
        const browser = tabs.value.find(tab => tab.kind === 'redis' && tab.connId === item.connId && tab.schema === item.schema)
        if (browser) refreshTab(browser.id)
      } },
    ])
  } else {
    const open = (kind: 'data' | 'structure') => openObjectTab(kind, item.connId, item.schema, item.object.name)
    openMenu(event, [
      { label: '打开表（数据）', icon: Table2, disabled: !connected, action: () => open('data') },
      { label: '设计表（结构）', icon: FileCode2, disabled: !connected, action: () => open('structure') },
      { label: '新建 SELECT 查询', icon: Braces, disabled: !connected, action: () => startQuery(item.connId, item.schema, item.object) },
      { label: '导出 CSV', icon: Download, divider: true, disabled: !connected, action: () => { void exportObject(item) } },
      { label: '复制表名', icon: Clipboard, action: () => {
        void copyText(item.object.name).then(() => { notification.value = '已复制表名' }).catch(error => { failure.value = errorMessage(error) })
      } },
    ])
  }
}

async function exportObject(item: Extract<TreeSelection, { kind: 'object' }>) {
  try {
    const path = await ExportTableDataDialog({
      connId: item.connId, schema: item.schema, table: item.object.name,
      page: 1, pageSize: 50, sortColumn: '', sortDir: '', whereClause: '',
    }, 'csv')
    if (path) notification.value = '已导出至 ' + path
  } catch (error) {
    failure.value = errorMessage(error)
  }
}

function tabMenu(event: MouseEvent, id: string) {
  const index = tabs.value.findIndex(tab => tab.id === id)
  const closeMany = async (targets: WorkspaceTab[]) => {
    if (!await confirmClosing(targets, '关闭标签页')) return
    for (const tab of targets) await closeTab(tab.id, true)
  }
  openMenu(event, [
    { label: '关闭当前', disabled: index < 0, action: () => closeTab(id) },
    { label: '关闭其他', disabled: index < 0 || tabs.value.length < 2, action: () => closeMany(tabs.value.filter(tab => tab.id !== id)) },
    { label: '关闭右侧', disabled: index === tabs.value.length - 1, action: () => closeMany(tabs.value.slice(index + 1)) },
    { label: '关闭全部动态标签', divider: true, disabled: !tabs.value.length, action: () => closeMany([...tabs.value]) },
  ])
}

function changeQueryContext(tab: Extract<WorkspaceTab, { kind: 'query' }>, connId: string, schema: string) {
  if (tab.connId !== connId && !schema) schema = schemaByConnection.get(connId) ?? ''
  if (tab.connId !== connId || tab.schema !== schema) tab.target = undefined
  tab.connId = connId
  tab.schema = schema
  selectTab(tab)
  if (!schema && online.has(connId)) void loadSchemas(connId).then(() => {
    if (tab.connId !== connId || tab.schema || !tabs.value.some(item => item.id === tab.id)) return
    tab.schema = schemaByConnection.get(connId) ?? ''
    if (activeTabId.value === tab.id) selectTab(tab)
  })
}

async function restoreHistory(entry: model.HistoryItem) {
  if (entry.dbType === 'redis') {
    if (byId.value.get(entry.connId)?.type !== 'redis') {
      failure.value = '原 Redis 连接已不可用'
      return
    }
    if (await openRedisCli(entry.connId, redisSchema(entry.connId), entry.sql)) historyOpen.value = false
    return
  }
  const tab = activeTab.value
  if (tab?.kind === 'query') {
    historyOpen.value = false
    await nextTick()
    queryEditors.get(tab.id)?.replaceSQL(entry.sql)
    return
  }
  if (!await canSwitchTab()) return
  const candidates = [entry.connId, activeId.value, ...online].filter(id => byId.value.has(id) && byId.value.get(id)?.type !== 'redis')
  const id = candidates.find(connectionId => online.has(connectionId))
    ?? candidates.find(connectionId => connectionId === entry.connId || connectionId === activeId.value)
  const targetId = id ?? ''
  const draft: WorkspaceTab = {
    id: String(++nextTabId), kind: 'query', title: 'SQL 查询 ' + (++nextQuery), connId: targetId,
    schema: schemaByConnection.get(targetId) ?? '', seed: entry.sql,
  }
  tabs.value.push(draft)
  void selectTab(draft, true)
  historyOpen.value = false
}
</script>


<template>
  <div class="app-shell" :class="{ resizing: dragging, 'native-mac': isMac }">
    <RibbonToolbar :connection="activeConnection" :tab="activeTab" :category="category" :connected="online.has(activeId)"
      :sidebar="sidebarVisible" :inspector="inspectorVisible" :history="historyOpen" :ai-panel="aiPanelVisible" :theme="theme"
      @create="type => modal = { connection: null, initialType: type }" @query="startQuery()"
      @import-ncx="previewNCX" @export-ncx="openNCXExport"
      @objects="showCategory" @refresh="refreshWorkspace" @history="historyOpen = !historyOpen"
      @ai="aiPanelVisible = !aiPanelVisible" @sidebar="sidebarVisible = !sidebarVisible" @inspector="inspectorVisible = !inspectorVisible"
      @theme="theme = theme === 'light' ? 'dark' : 'light'" />
    <div class="main-layout" :class="{ 'ai-docked': aiPanelVisible }"
      :style="{ '--sidebar-width': sidebarWidth + 'px', '--ai-panel-width': aiPanelWidth + 'px' }">
      <Sidebar v-if="sidebarVisible" ref="sidebarRef" :connections="connections" :online="online" :busy="busy" :selection="selection"
        :active-id="activeId" :active-schema="activeSchema" :schemas="schemasByConnection" :tables-for="tablesFor"
        :load-tables="loadTables" :load-schemas="loadSchemas" :schema-errors="schemaErrors"
        :table-error="(id, schema) => tableErrors.get(tableKey(id, schema)) ?? ''"
        @connect="activate" @select="highlightTree" @open="openTree" @menu="treeMenu"
        @background-menu="treeBackgroundMenu" @import-ncx="previewNCX" @export-ncx="openNCXExport" />
      <div v-if="sidebarVisible" class="resize-handle" role="separator" aria-label="调整侧栏宽度" aria-orientation="vertical" tabindex="0"
        :aria-valuenow="sidebarWidth" :aria-valuemin="180" :aria-valuemax="420"
        @pointerdown="startResize" @pointermove="dragging && resizeSidebar($event.clientX)" @lostpointercapture="dragging = false"
        @keydown.left.prevent="resizeSidebar(sidebarWidth - 12)" @keydown.right.prevent="resizeSidebar(sidebarWidth + 12)" />
      <main class="workspace">
        <nav class="workspace-tabs" aria-label="工作区标签">
          <div class="workspace-tab fixed-tab" :class="{ active: !activeTabId }" @contextmenu.prevent="tabMenu($event, '')">
            <button type="button" class="tab-select" :aria-current="!activeTabId ? 'page' : undefined" @click="showCategory(category)"><Database :size="15" /> 对象</button>
          </div>
          <div class="tab-strip">
            <div v-for="tab in tabs" :key="tab.id" class="workspace-tab" :class="{ active: activeTabId === tab.id }"
              @auxclick.middle.prevent="closeTab(tab.id)" @contextmenu.prevent="tabMenu($event, tab.id)">
              <button type="button" class="tab-select" :aria-current="activeTabId === tab.id ? 'page' : undefined"
                :title="[byId.get(tab.connId)?.name, tab.schema, tab.title].filter(Boolean).join(' / ')" @click="selectTab(tab)">
                <component :is="tabIcon[tab.kind]" :size="15" /><span class="ellipsis">{{ tab.title }}</span>
              </button>
              <button type="button" class="icon-button tab-close" :aria-label="'关闭 ' + tab.title" @click="closeTab(tab.id)"><X :size="13" /></button>
            </div>
          </div>
        </nav>
        <div v-if="failure || notification" class="notice workspace-error" :class="failure ? 'error' : 'success'" :role="failure ? 'alert' : 'status'">
          <TriangleAlert v-if="failure" :size="15" /><span>{{ failure || notification }}</span>
          <button v-if="failure && !connections.length" type="button" class="button compact" @click="loadConnections">重试</button>
          <button type="button" class="icon-button push-right" aria-label="关闭提示" @click="failure = ''; notification = ''"><X :size="15" /></button>
        </div>
        <ObjectsTab v-show="!activeTabId" :tables="tablesFor(activeId, activeSchema)" :category="category" :selected="selectedObject"
          :redis-db="activeConnection?.type === 'redis' ? activeSchema : undefined"
          :online="online.has(activeId)" :loading="initializing || loadingSchemas.has(activeId) || loadingTables.has(activeKey)" :error="activeError"
          @category="category = $event" @select="object => selectTree({ kind: 'object', connId: activeId, schema: activeSchema, object })"
          @open="openObject" @menu="(event, object) => treeMenu(event, { kind: 'object', connId: activeId, schema: activeSchema, object })"
          @query="startQuery()" @redis-keys="openRedisTab(activeId, activeSchema)" @refresh="retryMetadata()" />
        <div v-for="tab in tabs" v-show="tab.id === activeTabId" :key="tab.id" class="tab-panel">
          <SqlQueryTab v-if="tab.kind === 'query'" :ref="instance => {
              if (instance) queryEditors.set(tab.id, instance as InstanceType<typeof SqlQueryTab>)
              else queryEditors.delete(tab.id)
            }" :tab="tab" :db-type="byId.get(tab.connId)?.type ?? ''" :theme="theme"
            :connections="sqlConnections" :connected-ids="online" :schemas="schemasByConnection.get(tab.connId) ?? []"
            :tables="tablesFor(tab.connId, tab.schema)" :online="online.has(tab.connId)" :active="tab.id === activeTabId"
            :load-metadata="loadObjectMeta" @context="(id, schema) => changeQueryContext(tab, id, schema)"
            @history="historyOpen = !historyOpen" @stats="recordStats(tab.id, $event)"
            @cursor="queryCursors.set(tab.id, $event)" @ready="runPendingAIQuery(tab)"
            @sql-change="sqlByTab.set(tab.id, $event)" @error-change="recordSqlError(tab, $event)"
            @ai-optimize="aiOptimize(tab, $event)" @ai-fix="aiFix(tab, $event)" />
          <TableDataTab v-else-if="tab.kind === 'data'" :ref="instance => {
              if (instance) dataEditors.set(tab.id, instance as InstanceType<typeof TableDataTab>)
              else dataEditors.delete(tab.id)
            }" :conn-id="tab.connId" :target="tab" :db-type="byId.get(tab.connId)?.type ?? ''"
            :active="tab.id === activeTabId" :ask-discard="askDiscard" :read-only="isView(tablesFor(tab.connId, tab.schema).find(item => item.name === tab.table)?.type ?? '')"
            :online="online.has(tab.connId)" :refresh-version="refreshVersions.get(tab.id) ?? 0"
            @stats="recordStats(tab.id, $event)" @error-change="recordSqlError(tab, $event)" @ai-fix="aiFix(tab, $event)" @structure="openObjectTab('structure', tab.connId, tab.schema, tab.table)" />
          <RedisTab v-else-if="tab.kind === 'redis'" :conn-id="tab.connId" :schema="tab.schema"
            :online="online.has(tab.connId)" :refresh-version="refreshVersions.get(tab.id) ?? 0"
            @changed="loadSchemas(tab.connId, true)" />
          <RedisConsoleTab v-else-if="tab.kind === 'redis-cli'" :ref="instance => {
              if (instance) redisEditors.set(tab.id, instance as InstanceType<typeof RedisConsoleTab>)
              else redisEditors.delete(tab.id)
            }" :conn-id="tab.connId" :schema="tab.schema" :seed="tab.seed"
            :connection-name="byId.get(tab.connId)?.name ?? ''" :schemas="schemasByConnection.get(tab.connId) ?? []"
            :online="online.has(tab.connId)" :refresh-version="refreshVersions.get(tab.id) ?? 0"
            @schema="tab.schema = $event; selectTab(tab, true)" @sql-change="sqlByTab.set(tab.id, $event)" />
          <TableStructureTab v-else-if="tab.kind === 'structure'" :conn-id="tab.connId" :target="tab" :online="online.has(tab.connId)" :theme="theme"
            :refresh-version="refreshVersions.get(tab.id) ?? 0" :load-metadata="loadObjectMeta"
            :metadata-error="objectErrors.get(objectKey(tab.connId, tab.schema, tab.table)) ?? ''" />
        </div>
      </main>
      <InspectorPanel v-if="inspectorVisible" :selection="selection" :connection="byId.get(selection?.connId ?? '')"
        :tab="activeTab"
        :online="online.has(selection?.connId ?? '')" :metadata="objectMetadata.get(inspectorKey)"
        :loading="objectLoading.has(inspectorKey)" :error="objectErrors.get(inspectorKey) ?? ''"
        @open="kind => selection?.kind === 'object' && openObjectTab(kind, selection.connId, selection.schema, selection.object.name)" />
      <div v-if="aiPanelVisible" class="resize-handle ai-resize-handle" :class="{ 'ai-resizing': draggingAi }"
        role="separator" aria-label="调整 AI 助手宽度" aria-orientation="vertical" tabindex="0"
        :aria-valuenow="aiPanelWidth" :aria-valuemin="340" :aria-valuemax="460"
        @pointerdown="startAiResize" @pointermove="draggingAi && resizeAi(aiResizeStart.width + aiResizeStart.x - $event.clientX)"
        @lostpointercapture="draggingAi = false"
        @keydown.left.prevent="resizeAi(aiPanelWidth + 12)" @keydown.right.prevent="resizeAi(aiPanelWidth - 12)" />
      <AiChatPanel v-show="aiPanelVisible" ref="aiPanelRef" :visible="aiPanelVisible" :connection="aiConnection" :connections="aiConnections" :schema="activeSchema"
        :current-sql="currentEditorSQL" :last-error="lastErrorText" :load-table-summaries="loadAiTableSummaries"
        @close="aiPanelVisible = false" @insert-code="insertAICode" @execute-code="executeAICode" @open-workspace="openAIWorkspace" />
    </div>
    <footer class="status-bar" aria-label="工作区状态">
      <div class="status-summary">
        <span class="status-dot" :class="{ online: online.has(activeId) }"></span>
        <strong class="ellipsis">{{ activeConnection?.name ?? '未连接' }}</strong>
        <span v-if="activeConnection" class="status-type">{{ databaseLabel(activeConnection.type) }}</span>
        <span v-if="activeSchema" class="mono ellipsis">{{ activeSchema }}</span>
      </div>
      <span class="status-transfer ellipsis" role="status" :title="transferStatus.detail || transferStatus.text">{{ transferStatus.text }}</span>
      <div class="status-metrics mono" aria-live="polite">
        <template v-if="activeStats">
          <span>{{ activeStats.durationMs }} ms</span>
          <span v-if="activeStats.isSelect">{{ activeStats.rowCount.toLocaleString() }} 行返回</span>
          <span v-if="!activeStats.isSelect || activeStats.affectedRows">{{ activeStats.affectedRows.toLocaleString() }} 行受影响</span>
          <span v-if="activeStats.truncated" class="truncated"><TriangleAlert :size="12" /> 已截断</span>
        </template>
      </div>
      <span v-if="activeCursor" class="status-cursor mono">Line: {{ activeCursor.line }} Col: {{ activeCursor.column }}</span>
    </footer>
    <ContextMenu v-if="menu" :position="menu.position" :items="menu.items" @close="menu = undefined" />
    <HistoryDrawer v-if="historyOpen" @close="historyOpen = false" @restore="restoreHistory" />
    <ConnectionModal v-if="modal" :connection="modal.connection" :initial-type="modal.initialType" :connections="connections"
      @close="modal = undefined" @saved="saved" />
    <ImportExportModal v-if="transfer" :mode="transfer.mode" :preview="transfer.preview" :connections="connections"
      @close="transfer = undefined" @imported="importedNCX" @import-failed="refreshImportedConnections()" @exported="exportedNCX" />
    <dialog ref="aiConfirmDialog" class="modal ai-confirm-dialog" aria-labelledby="ai-confirm-title" @cancel.prevent="closeAIConfirmation">
      <header class="dialog-header"><TriangleAlert :size="17" class="danger-text" /><h2 id="ai-confirm-title">确认执行 AI 生成的 SQL</h2></header>
      <div v-if="aiConfirmation" class="modal-body">
        <strong class="danger-text">{{ aiConfirmation.risk.risk === 'destructive' ? '高危操作' : aiConfirmation.risk.risk === 'ddl' ? 'DDL 变更' : '写操作' }}</strong>
        <p>{{ byId.get(aiConfirmation.target.connId)?.name }}{{ aiConfirmation.target.schema ? ' · ' + aiConfirmation.target.schema : '' }}</p>
        <p>{{ aiConfirmation.risk.reason }}</p>
        <pre class="ai-code ai-confirm-code mono">{{ aiConfirmation.code }}</pre>
      </div>
      <footer class="dialog-footer">
        <button type="button" class="button push-right" autofocus @click="closeAIConfirmation">取消</button>
        <button type="button" class="button danger-button" @click="confirmAIExecution">确认执行</button>
      </footer>
    </dialog>
    <dialog ref="discardDialog" class="modal delete-dialog" aria-labelledby="discard-title" @cancel.prevent="finishDiscard(false)">
      <header class="dialog-header"><TriangleAlert :size="17" class="danger-text" /><h2 id="discard-title">有未提交的修改</h2></header>
      <div class="modal-body"><p>是否放弃表格修改并{{ discardAction }}？</p></div>
      <footer class="dialog-footer">
        <button type="button" class="button push-right" autofocus @click="finishDiscard(false)">继续编辑</button>
        <button type="button" class="button danger-button" @click="finishDiscard(true)">放弃修改</button>
      </footer>
    </dialog>
    <dialog v-if="deleteTarget" ref="deleteDialog" class="modal delete-dialog" aria-labelledby="delete-title" @cancel.prevent="dismissDelete">
      <header class="dialog-header"><TriangleAlert :size="17" class="danger-text" /><h2 id="delete-title">删除连接</h2></header>
      <div class="modal-body">
        <p>确定删除连接「{{ deleteTarget.name }}」？此连接的工作区标签也会关闭。</p>
        <div v-if="deleteError" class="notice error" role="alert">{{ deleteError }}</div>
      </div>
      <footer class="dialog-footer">
        <button type="button" class="button push-right" :disabled="busy.has(deleteTarget.id)" autofocus @click="dismissDelete">取消</button>
        <button type="button" class="button danger-button" :disabled="busy.has(deleteTarget.id)" @click="confirmDelete">{{ busy.has(deleteTarget.id) ? '正在删除…' : '确定删除' }}</button>
      </footer>
    </dialog>
  </div>
</template>
