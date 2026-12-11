<script setup lang="ts">
import { h, ref } from 'vue'
import { Braces, ChevronDown, Clock3, Database, Download, Eye, FileCode2, Info, KeyRound, Moon, PanelLeft, Plug, RefreshCw, Sparkles, Sun, Table2, Terminal, Upload } from 'lucide-vue-next'
import { databaseKinds, type Connection, type DatabaseKind, type MenuItem, type MenuPosition, type ObjectCategory, type Theme, type WorkspaceTab } from '../types'
import ContextMenu from './ContextMenu.vue'
import DbIcon from './DbIcon.vue'

defineProps<{
  connection?: Connection; tab?: WorkspaceTab; category: ObjectCategory
  connected: boolean; sidebar: boolean; inspector: boolean; history: boolean; aiPanel: boolean; theme: Theme
}>()
const emit = defineEmits<{
  create: [type?: DatabaseKind]; query: []; objects: [category: ObjectCategory]; refresh: []; history: []; sidebar: []; inspector: []; ai: []; theme: []
  'import-ncx': []; 'export-ncx': []
}>()
const tabIcons = { query: Braces, data: Table2, structure: FileCode2, redis: KeyRound, 'redis-cli': Terminal }
const menu = ref<MenuPosition>()
const connectionButton = ref<HTMLButtonElement>()
const connectionItems: MenuItem[] = [
  ...Object.entries(databaseKinds).map(([type, kind]) => ({
    label: kind.name, icon: () => h(DbIcon, { type, size: 17 }),
    detail: kind.port ? String(kind.port) : '本地文件', action: () => emit('create', type as DatabaseKind),
  })),
  { label: '导入连接 (.ncx)...', icon: Download, divider: true, action: () => emit('import-ncx') },
  { label: '导出连接 (.ncx)...', icon: Upload, action: () => emit('export-ncx') },
]
function toggleMenu(event: MouseEvent) {
  if (menu.value) {
    menu.value = undefined
    return
  }
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  menu.value = { x: rect.left, y: rect.bottom + 2 }
}
</script>

<template>
  <header class="window-chrome">
    <div class="window-title">
      <component :is="tabIcons[tab.kind]" v-if="tab" :size="16" />
      <DbIcon v-else-if="connection" :type="connection.type" :size="16" />
      <Database v-else :size="16" />
      <strong class="ellipsis">{{ tab?.title || connection?.name || 'QingDB' }}</strong>
    </div>
    <div class="ribbon" aria-label="主工具栏">
      <div class="ribbon-connect">
        <button type="button" class="ribbon-command" @click="emit('create')">
          <span class="command-icon command-connect"><Plug :size="19" /></span><span>新建连接</span>
        </button>
        <button ref="connectionButton" type="button" class="icon-button" aria-label="新建、导入或导出连接" :aria-expanded="!!menu" @click="toggleMenu">
          <ChevronDown :size="12" />
        </button>
      </div>
      <ContextMenu v-if="menu" :position="menu" :trigger="connectionButton" :items="connectionItems" @close="menu = undefined" />
      <button type="button" class="ribbon-command" :disabled="!connected" :title="connected ? (connection?.type === 'redis' ? '打开 Redis 命令行' : '新建查询') : '请先打开连接'" @click="emit('query')">
        <span class="command-icon command-query"><Terminal v-if="connection?.type === 'redis'" :size="19" /><Braces v-else :size="19" /></span><span>{{ connection?.type === 'redis' ? '命令行' : '新建查询' }}</span>
      </button>
      <button v-if="connection?.type !== 'redis'" type="button" class="ribbon-command" :aria-pressed="!tab && category === 'table'" @click="emit('objects', 'table')"><span class="command-icon command-table"><Table2 :size="19" /></span><span>表</span></button>
      <button v-if="connection?.type !== 'redis'" type="button" class="ribbon-command" :aria-pressed="!tab && category === 'view'" @click="emit('objects', 'view')"><span class="command-icon command-view"><Eye :size="19" /></span><span>视图</span></button>
      <button type="button" class="ribbon-command" :aria-pressed="history" @click="emit('history')"><span class="command-icon command-history"><Clock3 :size="19" /></span><span>历史</span></button>
      <button type="button" class="ribbon-command" @click="emit('refresh')"><span class="command-icon command-refresh"><RefreshCw :size="19" /></span><span>刷新</span></button>
      <div class="ribbon-panels push-right">
        <button type="button" class="button ai-ribbon-toggle" :aria-pressed="aiPanel" @click="emit('ai')"><Sparkles :size="16" /> AI 助手</button>
        <button type="button" class="icon-button" title="连接导航" aria-label="连接导航" :aria-pressed="sidebar" @click="emit('sidebar')"><PanelLeft :size="16" /></button>
        <button type="button" class="icon-button" title="信息栏" aria-label="信息栏" :aria-pressed="inspector" @click="emit('inspector')"><Info :size="16" /></button>
        <button type="button" class="icon-button" title="查询历史" aria-label="查询历史" :aria-pressed="history" @click="emit('history')"><Clock3 :size="16" /></button>
        <button type="button" class="icon-button" title="切换主题" aria-label="切换主题" @click="emit('theme')"><Moon v-if="theme === 'light'" :size="16" /><Sun v-else :size="16" /></button>
      </div>
    </div>
  </header>
</template>
