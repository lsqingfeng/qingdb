<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ChevronDown, ChevronRight, Database, Download, Ellipsis, Eye, LoaderCircle, Search, Table2, Upload, X } from 'lucide-vue-next'
import type { model } from '../../wailsjs/go/models'
import type { Connection, TreeSelection } from '../types'
import { isView } from '../utils/workspace'
import DbIcon from './DbIcon.vue'

const props = defineProps<{
  connections: Connection[]; online: Set<string>; busy: Set<string>; selection?: TreeSelection
  activeId: string; activeSchema: string; schemas: Map<string, model.SchemaInfo[]>
  tablesFor: (id: string, schema: string) => model.TableItem[]
  loadTables: (id: string, schema: string) => Promise<void>
  loadSchemas: (id: string) => Promise<void>
  schemaErrors: Map<string, string>; tableError: (id: string, schema: string) => string
}>()
const emit = defineEmits<{
  connect: [id: string]; select: [selection: TreeSelection]; open: [selection: TreeSelection]
  menu: [event: MouseEvent, selection: TreeSelection]
  'background-menu': [event: MouseEvent]; 'import-ncx': []; 'export-ncx': []
}>()
const search = ref('')
const term = computed(() => search.value.trim().toLowerCase())
const closedConnections = reactive(new Set<string>())
const schemaExpansion = reactive(new Map<string, boolean>())
const closedGroups = reactive(new Set<string>())
const groups = [
  { label: '表', view: false, icon: Table2 },
  { label: '视图', view: true, icon: Eye },
]
const schemaKey = (id: string, schema: string) => JSON.stringify([id, schema])
const matches = (value: string) => value?.toLowerCase().includes(term.value)
function toggle(set: Set<string>, key: string) {
  if (set.has(key)) set.delete(key)
  else set.add(key)
}

const tree = computed(() => props.connections.flatMap(connection => {
  const connMatches = matches(connection.name)
  const schemas = (props.schemas.get(connection.id) ?? []).flatMap(schema => {
    const schemaMatches = connMatches || matches(schema.name)
    if (connection.type === 'redis') return !term.value || schemaMatches ? [{ schema, groups: [] }] : []
    const all = props.tablesFor(connection.id, schema.name)
    const objects = schemaMatches ? all : all.filter(object => matches(object.name) || matches(object.comment))
    if (term.value && !schemaMatches && !objects.length) return []
    return [{ schema, groups: groups.map(group => ({
      ...group, objects: objects.filter(object => isView(object.type) === group.view),
    })).filter(group => !term.value || schemaMatches || group.objects.length) }]
  })
  return !term.value || connMatches || schemas.length ? [{ connection, schemas }] : []
}))

watch([term, () => [...props.online]], async ([value, ids], _, onCleanup) => {
  if (!value) return
  let cancelled = false
  onCleanup(() => { cancelled = true })
  for (const id of ids) {
    if (cancelled) return
    await props.loadSchemas(id)
    if (props.connections.find(connection => connection.id === id)?.type === 'redis') continue
    for (const schema of props.schemas.get(id) ?? []) {
      if (cancelled) return
      await props.loadTables(id, schema.name)
    }
  }
})

function expandConnection(id: string) {
  closedConnections.delete(id)
  emit('connect', id)
}

function toggleConnection(id: string) {
  if (!props.online.has(id)) expandConnection(id)
  else {
    toggle(closedConnections, id)
    if (!closedConnections.has(id)) void props.loadSchemas(id)
  }
}

function schemaExpanded(id: string, schema: string) {
  return !!term.value || (schemaExpansion.get(schemaKey(id, schema))
    ?? (props.activeId === id && props.activeSchema === schema))
}

function toggleSchema(id: string, schema: string) {
  const expanded = !schemaExpanded(id, schema)
  schemaExpansion.set(schemaKey(id, schema), expanded)
  if (expanded) void props.loadTables(id, schema)
}

function openSchema(id: string, schema: string) {
  schemaExpansion.set(schemaKey(id, schema), true)
  emit('open', { kind: 'schema', connId: id, schema })
}

function revealPath(id: string, schema: string, table?: string) {
  closedConnections.delete(id)
  if (!schema) return
  const key = schemaKey(id, schema)
  schemaExpansion.set(key, true)
  const object = props.tablesFor(id, schema).find(item => item.name === table)
  if (object) closedGroups.delete(key + (isView(object.type) ? '视图' : '表'))
}

defineExpose({ revealPath })

function selectNode(event: MouseEvent, item: TreeSelection) {
  (event.currentTarget as HTMLButtonElement).focus({ preventScroll: true })
  emit('select', item)
}

function backgroundMenu(event: MouseEvent) {
  if (event.target instanceof Element && !event.target.closest('.tree-row')) emit('background-menu', event)
}
</script>

<template>
  <aside class="sidebar" aria-label="连接导航">
    <div class="tree-scroll" tabindex="-1" @contextmenu.prevent="backgroundMenu">
      <p v-if="!tree.length" class="sidebar-message">{{ term ? '没有匹配的节点' : '暂无连接' }}</p>
      <ul>
        <li v-for="{ connection, schemas: children } in tree" :key="connection.id">
          <div class="tree-row" :class="{ selected: selection?.kind === 'connection' && selection.connId === connection.id, 'active-path': activeId === connection.id }"
            @dblclick="expandConnection(connection.id)" @contextmenu.prevent="emit('menu', $event, { kind: 'connection', connId: connection.id })">
            <button type="button" class="tree-toggle" :disabled="busy.has(connection.id)" :aria-expanded="online.has(connection.id) && !closedConnections.has(connection.id)" :aria-label="connection.name + ' 的数据库'" @click.stop="toggleConnection(connection.id)" @dblclick.stop>
              <component :is="online.has(connection.id) && (term || !closedConnections.has(connection.id)) ? ChevronDown : ChevronRight" :size="13" />
            </button>
            <button type="button" class="tree-select" @click="selectNode($event, { kind: 'connection', connId: connection.id })" @keydown.enter.prevent="expandConnection(connection.id)">
              <span class="tree-connection-icon" :title="online.has(connection.id) ? '已连接' : '未连接'">
                <DbIcon :type="connection.type" :size="16" />
                <span v-if="online.has(connection.id)" class="status-dot online"></span>
              </span>
              <span class="ellipsis">{{ connection.name }}</span>
              <span v-if="connection.env" class="tree-env" :class="{ dev: connection.env === 'dev', test: connection.env === 'test', prod: connection.env === 'prod' }">{{ connection.env.toUpperCase() }}</span>
              <LoaderCircle v-if="busy.has(connection.id)" :size="12" class="spin" />
            </button>
            <button type="button" class="icon-button tree-more" :aria-label="connection.name + ' 操作'" @click="emit('menu', $event, { kind: 'connection', connId: connection.id })" @dblclick.stop><Ellipsis :size="14" /></button>
          </div>
          <template v-if="online.has(connection.id) && (term || !closedConnections.has(connection.id))">
            <p v-if="schemaErrors.get(connection.id)" class="sidebar-message danger-text" role="alert">{{ schemaErrors.get(connection.id) }}</p>
            <ul>
              <li v-for="{ schema, groups: categories } in children" :key="schema.name">
                <div class="tree-row tree-schema" :class="{
                  selected: selection?.kind === 'schema' && selection.connId === connection.id && selection.schema === schema.name,
                  'active-path': activeId === connection.id && activeSchema === schema.name,
                }"
                  @dblclick="openSchema(connection.id, schema.name)" @contextmenu.prevent="emit('menu', $event, { kind: 'schema', connId: connection.id, schema: schema.name })">
                  <button v-if="connection.type !== 'redis'" type="button" class="tree-toggle" :aria-expanded="schemaExpanded(connection.id, schema.name)" :aria-label="schema.name + ' 的分类'" @click.stop="toggleSchema(connection.id, schema.name)" @dblclick.stop>
                    <component :is="schemaExpanded(connection.id, schema.name) ? ChevronDown : ChevronRight" :size="13" />
                  </button>
                  <button type="button" class="tree-select" @click="selectNode($event, { kind: 'schema', connId: connection.id, schema: schema.name })" @keydown.enter.prevent="openSchema(connection.id, schema.name)">
                    <Database :size="14" class="schema-icon" /><span class="ellipsis">{{ schema.name }}</span><span v-if="schema.isDefault" class="muted">默认</span>
                    <span v-if="connection.type === 'redis' && schema.keyCount && schema.keyCount > 0" class="tree-count mono push-right">{{ schema.keyCount.toLocaleString() }}</span>
                  </button>
                </div>
                <template v-if="connection.type !== 'redis' && schemaExpanded(connection.id, schema.name)">
                  <p v-if="tableError(connection.id, schema.name)" class="sidebar-message danger-text" role="alert">{{ tableError(connection.id, schema.name) }}</p>
                  <ul>
                    <li v-for="group in categories" :key="group.label">
                      <button type="button" class="tree-row tree-category" :aria-expanded="!!term || !closedGroups.has(schemaKey(connection.id, schema.name) + group.label)"
                        @click="toggle(closedGroups, schemaKey(connection.id, schema.name) + group.label); loadTables(connection.id, schema.name)">
                        <component :is="term || !closedGroups.has(schemaKey(connection.id, schema.name) + group.label) ? ChevronDown : ChevronRight" :size="13" />
                        <component :is="group.icon" :size="14" :class="group.view ? 'view-icon' : 'object-icon'" />{{ group.label }} <span class="muted">({{ group.objects.length }})</span>
                      </button>
                      <ul v-if="term || !closedGroups.has(schemaKey(connection.id, schema.name) + group.label)">
                        <li v-for="object in group.objects" :key="object.name">
                          <button type="button" class="tree-row tree-object" :title="object.name + (object.comment ? ' · ' + object.comment : '')"
                            :class="{ selected: selection?.kind === 'object' && selection.connId === connection.id && selection.schema === schema.name && selection.object.name === object.name }"
                            @click="selectNode($event, { kind: 'object', connId: connection.id, schema: schema.name, object })"
                            @dblclick="emit('open', { kind: 'object', connId: connection.id, schema: schema.name, object })"
                            @keydown.enter.prevent="emit('open', { kind: 'object', connId: connection.id, schema: schema.name, object })"
                            @contextmenu.prevent="emit('menu', $event, { kind: 'object', connId: connection.id, schema: schema.name, object })">
                            <component :is="group.icon" :size="14" :class="group.view ? 'view-icon' : 'object-icon'" /><span class="ellipsis">{{ object.name }}</span>
                            <span v-if="object.rowsEst >= 0" class="tree-count mono push-right">{{ object.rowsEst.toLocaleString() }}</span>
                          </button>
                        </li>
                      </ul>
                    </li>
                  </ul>
                </template>
              </li>
            </ul>
          </template>
        </li>
      </ul>
    </div>
    <div class="tree-filter">
      <label class="search-field"><Search :size="12" /><input v-model="search" type="search" placeholder="搜索" aria-label="过滤连接和对象" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
        <button v-if="search" type="button" class="icon-button" aria-label="清除过滤" @click="search = ''"><X :size="13" /></button>
      </label>
      <button type="button" class="icon-button" title="导入连接 (.ncx)..." aria-label="导入连接" @click="emit('import-ncx')"><Download :size="14" /></button>
      <button type="button" class="icon-button" title="导出连接 (.ncx)..." aria-label="导出连接" @click="emit('export-ncx')"><Upload :size="14" /></button>
    </div>
  </aside>
</template>
