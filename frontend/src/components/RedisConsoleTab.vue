<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { LoaderCircle, Play, Terminal, Trash2 } from 'lucide-vue-next'
import { ExecuteRedisCommand } from '../../wailsjs/go/main/App'
import type { model } from '../../wailsjs/go/models'
import { errorMessage } from '../types'
import { canRecallRedisHistory } from '../utils/redis'

const props = defineProps<{
  connId: string; schema: string; connectionName: string; schemas: model.SchemaInfo[]
  seed?: string; online: boolean; refreshVersion: number
}>()
const emit = defineEmits<{ schema: [name: string]; 'sql-change': [command: string] }>()
const command = ref(props.seed ?? '')
const input = ref<HTMLTextAreaElement>()
const output = ref<HTMLElement>()
const running = ref(false)
const entries = ref<(model.RedisCommandResult & { schema: string; executedAt: Date })[]>([])
const history: string[] = []
const shortcut = /Mac/.test(navigator.platform) ? '⌘ ↵' : 'Ctrl ↵'
let historyIndex = 0
let pendingCommand = ''

async function execute() {
  const text = command.value
  if (!text.trim() || running.value || !props.online) return
  const schema = props.schema
  const executedAt = new Date()
  const start = performance.now()
  if (history[history.length - 1] !== text) history.push(text)
  historyIndex = history.length
  running.value = true
  try {
    const results = await ExecuteRedisCommand(props.connId, schema, text) ?? []
    entries.value.push(...results.map(result => ({ ...result, schema, executedAt })))
  } catch (error) {
    entries.value.push({ command: text, schema, executedAt, type: 'error', output: '',
      durationMs: Math.round(performance.now() - start), error: errorMessage(error) })
  } finally {
    running.value = false
    await nextTick()
    if (output.value) output.value.scrollTop = output.value.scrollHeight
  }
}

async function handleKey(event: KeyboardEvent) {
  if (event.isComposing) return
  if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
    event.preventDefault()
    void execute()
    return
  }
  if (event.altKey || event.shiftKey || event.metaKey || event.ctrlKey || !history.length) return
  const editor = event.currentTarget as HTMLTextAreaElement
  if (!canRecallRedisHistory(editor.value, editor.selectionStart, editor.selectionEnd, event.key)) return
  const next = historyIndex + (event.key === 'ArrowUp' ? -1 : 1)
  if (next < 0 || next > history.length) return
  event.preventDefault()
  if (historyIndex === history.length) pendingCommand = command.value
  historyIndex = next
  command.value = history[next] ?? pendingCommand
  await nextTick()
  const caret = event.key === 'ArrowUp' ? 0 : editor.value.length
  editor.setSelectionRange(caret, caret)
}

function replaceCommand(value: string) {
  command.value = value
  historyIndex = history.length
  input.value?.focus()
}

defineExpose({ replaceCommand })
watch(command, value => emit('sql-change', value), { immediate: true })
watch(() => props.refreshVersion, () => input.value?.focus())
</script>

<template>
  <section class="tab-content" aria-label="Redis 命令行">
    <div class="toolbar redis-console-toolbar">
      <Terminal :size="16" /><strong class="ellipsis" :title="connectionName">{{ connectionName }}</strong>
      <label class="toolbar-field">数据库
        <select :value="schema" aria-label="目标 Redis 数据库" :disabled="running || !online || !schemas.length" @change="emit('schema', ($event.target as HTMLSelectElement).value)">
          <option v-if="!schemas.some(db => db.name === schema)" :value="schema">{{ schema }}</option>
          <option v-for="db in schemas" :key="db.name" :value="db.name">{{ db.name }}</option>
        </select>
      </label>
      <button type="button" class="button primary" :disabled="!online || running || !command.trim()" @click="execute">
        <LoaderCircle v-if="running" :size="14" class="spin" /><Play v-else :size="13" />
        {{ running ? '执行中…' : '执行' }} <kbd>{{ shortcut }}</kbd>
      </button>
      <button type="button" class="button push-right" :disabled="!entries.length || running" @click="entries = []"><Trash2 :size="14" /> 清空输出</button>
    </div>
    <textarea ref="input" v-model="command" class="redis-textarea redis-command-input mono" aria-label="Redis 命令" placeholder="PING" :readonly="running"
      autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" @keydown="handleKey" @input="historyIndex = history.length"></textarea>
    <div ref="output" class="redis-console-output" role="log" aria-label="Redis 命令输出" :aria-busy="running">
      <p v-if="!entries.length" class="result-placeholder">
        {{ !online ? '打开 Redis 连接后执行命令' : running ? '正在执行 Redis 命令…' : '执行命令后显示输出' }}
      </p>
      <article v-for="(entry, index) in entries" :key="index" class="redis-console-entry">
        <div class="redis-output-meta mono">
          <time :datetime="entry.executedAt.toISOString()">{{ entry.executedAt.toLocaleTimeString() }}</time>
          <span>{{ entry.schema }}</span><span class="redis-type" :class="{ 'danger-text': !!entry.error }">{{ entry.type }}</span>
          <span class="push-right">{{ entry.durationMs }} ms</span>
        </div>
        <pre class="redis-output-command mono">› {{ entry.command }}</pre>
        <pre class="redis-output-result mono" :class="{ 'danger-text': !!entry.error }">{{ entry.error || (entry.type === 'string' && entry.output === '' ? '""' : entry.output) }}</pre>
      </article>
    </div>
  </section>
</template>
