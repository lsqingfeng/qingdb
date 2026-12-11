<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Braces, Clipboard, Database, Eye, FileCode2, Info, KeyRound, List, LoaderCircle, Table2, Terminal } from 'lucide-vue-next'
import type { model } from '../../wailsjs/go/models'
import { databaseKinds, errorMessage, type Connection, type DatabaseKind, type TreeSelection, type WorkspaceTab } from '../types'
import { copyText } from '../utils/sqlCopy'
import { isView } from '../utils/workspace'
import DbIcon from './DbIcon.vue'

const props = defineProps<{
  selection?: TreeSelection; connection?: Connection; online: boolean; metadata?: model.TableMeta
  tab?: WorkspaceTab
  loading: boolean; error: string
}>()
const emit = defineEmits<{ open: [kind: 'data' | 'structure'] }>()
const object = computed(() => props.selection?.kind === 'object' ? props.selection.object : undefined)
const workspaceKinds = { query: 'SQL 查询', redis: 'Redis 键浏览', 'redis-cli': 'Redis 命令行' }
const workspaceIcons = { query: Braces, redis: KeyRound, 'redis-cli': Terminal }
const workspaceTab = computed(() => {
  const tab = props.tab
  if (!object.value && tab?.connId === props.selection?.connId
    && (tab?.kind === 'query' || tab?.kind === 'redis' || tab?.kind === 'redis-cli')) {
    return tab
  }
})
const kind = computed(() => workspaceTab.value ? workspaceKinds[workspaceTab.value.kind]
  : object.value ? isView(object.value.type) ? '视图' : '表'
  : props.selection?.kind === 'schema' ? props.connection?.type === 'redis' ? 'Redis 数据库' : 'Schema' : '连接')
const database = computed(() => databaseKinds[props.connection?.type as DatabaseKind]?.name ?? props.connection?.type)
const copyStatus = ref('')
const copyFailed = ref(false)
const mode = ref<'general' | 'fields' | 'ddl'>('general')
const modes = [
  { value: 'general', label: '常规信息', icon: Info },
  { value: 'fields', label: '字段概览', icon: List },
  { value: 'ddl', label: 'DDL 摘要', icon: FileCode2 },
] as const
watch(() => props.selection, () => {
  copyStatus.value = ''
  if (!object.value) mode.value = 'general'
})
async function copyDDL() {
  if (!props.metadata?.ddl) return
  try {
    await copyText(props.metadata.ddl)
    copyFailed.value = false
    copyStatus.value = '已复制'
  } catch (error) {
    copyFailed.value = true
    copyStatus.value = errorMessage(error)
  }
}
</script>

<template>
  <aside class="inspector" aria-label="信息栏">
    <header class="inspector-modes" aria-label="信息栏视图">
      <button v-for="item in modes" :key="item.value" type="button" class="icon-button"
        :aria-label="item.label" :title="item.label" :aria-pressed="mode === item.value"
        :disabled="item.value !== 'general' && !object" @click="mode = item.value"><component :is="item.icon" :size="15" /></button>
    </header>
    <div v-if="!selection || !connection" class="sidebar-message">选择连接、Schema 或对象</div>
    <div v-else class="inspector-scroll">
      <div class="inspector-summary">
        <component :is="isView(object.type) ? Eye : Table2" v-if="object" :size="32" :class="isView(object.type) ? 'view-icon' : 'object-icon'" />
        <component :is="workspaceIcons[workspaceTab.kind]" v-else-if="workspaceTab" :size="32" class="query-icon" />
        <Database v-else-if="selection.kind === 'schema'" :size="32" class="schema-icon" />
        <DbIcon v-else :type="connection.type" :size="32" />
        <div>
          <strong class="ellipsis">{{ object?.name ?? workspaceTab?.title ?? (selection.kind === 'schema' ? selection.schema : connection.name) }}</strong>
          <div class="muted ellipsis">{{ kind }}</div>
          <div v-if="workspaceTab || selection.kind !== 'connection'" class="muted ellipsis">
            {{ connection.name }}<template v-if="workspaceTab?.schema || (selection.kind !== 'connection' && selection.schema)"> / {{ workspaceTab?.schema || (selection.kind !== 'connection' && selection.schema) }}</template>
          </div>
          <div v-if="object" class="inspector-actions">
            <button type="button" class="text-button" :disabled="!online" @click="emit('open', 'data')">打开表</button>
            <button type="button" class="text-button" :disabled="!online" @click="emit('open', 'structure')">设计表</button>
          </div>
        </div>
      </div>
      <section v-if="mode === 'general'" class="inspector-section" aria-label="常规信息">
        <dl class="inspector-properties" v-if="object">
          <dt>类型</dt><dd>{{ object.type }}</dd>
          <dt>预估行数</dt><dd class="mono">{{ object.rowsEst >= 0 ? object.rowsEst.toLocaleString() : '—' }}</dd>
          <dt>注释</dt><dd>{{ object.comment || '—' }}</dd>
        </dl>
        <dl class="inspector-properties" v-else>
          <dt>数据库</dt><dd>{{ database }}</dd>
          <dt>{{ connection.type === 'sqlite' ? '文件' : '地址' }}</dt><dd class="mono">{{ connection.type === 'sqlite' ? connection.filePath : connection.host + ':' + connection.port }}</dd>
          <dt>状态</dt><dd><span class="status-dot" :class="{ online }"></span> {{ online ? '已连接' : '未连接' }}</dd>
          <template v-if="connection.env"><dt>环境</dt><dd>{{ connection.env.toUpperCase() }}</dd></template>
        </dl>
      </section>
      <template v-else-if="object">
        <div v-if="error" class="notice error" role="alert">{{ error }}</div>
        <div v-if="loading" class="sidebar-message" role="status"><LoaderCircle :size="14" class="spin" /> 正在读取字段…</div>
        <section v-if="mode === 'fields' && metadata" class="inspector-section" aria-label="字段速览">
          <ul class="field-preview">
            <li v-for="column in metadata.columns ?? []" :key="column.ordinal" :title="column.comment || column.name">
              <KeyRound v-if="column.isPrimaryKey" :size="13" class="primary-key" aria-label="主键" />
              <span class="ellipsis">{{ column.name }}</span><span class="mono muted ellipsis push-right">{{ column.dataType }}</span>
            </li>
          </ul>
          <p v-if="!metadata.columns?.length" class="muted">暂无字段</p>
        </section>
        <section v-if="mode === 'ddl' && metadata?.ddl" class="inspector-section inspector-ddl-section" aria-label="DDL 摘要">
          <div class="inspector-ddl-heading">
            <span v-if="copyStatus" :class="copyFailed ? 'danger-text' : 'muted'" role="status">{{ copyStatus }}</span>
            <button type="button" class="button compact push-right" @click="copyDDL"><Clipboard :size="13" /> 复制 DDL</button>
          </div>
          <pre class="ddl-code">{{ metadata.ddl }}</pre>
        </section>
        <p v-else-if="mode === 'ddl' && metadata" class="sidebar-message">暂无 DDL</p>
        <p v-if="!online && !metadata" class="sidebar-message">连接数据库后可查看</p>
      </template>
    </div>
  </aside>
</template>
