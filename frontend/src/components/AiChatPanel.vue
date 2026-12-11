<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowDownLeft, Clipboard, LoaderCircle, Play, Send, Settings, Sparkles, Square, Trash2, X } from 'lucide-vue-next'
import { CancelAIChat, FetchAIModels, GetAIConfig, SaveAIConfig, StartAIChat, TestAIConnection } from '../../wailsjs/go/main/App'
import type { ai } from '../../wailsjs/go/models'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import { databaseLabel, errorMessage, type Connection } from '../types'
import { aiToolWorkspaceTarget, completedChatMessages, isExecutableCodeBlock, parseMarkdown, parseMessageBlocks, type AiCode, type AiPromptOptions, type AiToolTarget, type AiWorkspaceTarget } from '../utils/ai'
import { copyText } from '../utils/sqlCopy'
import AiMarkdownInline from './AiMarkdownInline.vue'

const props = defineProps<{
  visible: boolean
  connection?: Connection
  connections: ai.ConnectionSummary[]
  schema: string
  currentSql: string
  lastError: string
  loadTableSummaries: (connId: string, schema: string) => Promise<ai.TableSummary[]>
}>()
const emit = defineEmits<{
  close: []; 'execute-code': [value: AiCode]; 'insert-code': [value: AiCode]; 'open-workspace': [value: AiWorkspaceTarget]
}>()

const includeSchema = ref(false)
const includeSql = ref(false)
const includeError = ref(false)
const prompt = ref('')
const input = ref<HTMLTextAreaElement>()
const messageList = ref<HTMLElement>()
type ToolStep = AiToolTarget & {
  streamId: string
  step: string
  status: 'running' | 'done' | 'error' | 'stopped'
  summary: string
  reason?: string
}
type PanelMessage = ai.ChatMessage & {
  id: number
  status?: 'pending' | 'done' | 'stopped' | 'failed'
  error?: string
  retry?: AiPromptOptions
  tools?: ToolStep[]
  targetConnId?: string
  targetSchema?: string
}
const messages = ref<PanelMessage[]>([])
const blocks = computed(() => messages.value.map(message => ({
  ...message,
  tools: message.tools?.map(step => ({ ...step, workspace: aiToolWorkspaceTarget(step) })),
  blocks: parseMessageBlocks(message.content).map(block => ({
    ...block, markdown: block.kind === 'text' && message.role === 'assistant' ? parseMarkdown(block.content) : undefined,
  })),
})))
const failure = ref('')
const copied = ref('')
let copyTimer: ReturnType<typeof setTimeout> | undefined
let nextMessageId = 0
let disposed = false
const unsubscribe: (() => void)[] = []
const stream = ref<{ id: string; assistantId: number; phase: 'context' | 'starting' | 'streaming'; stopping: boolean }>()
const status = computed(() => props.connection
  ? `${props.connection.name} · ${databaseLabel(props.connection.type)}${props.schema ? ' · ' + props.schema : ''}`
  : '未连接')

const quickPrompts: (AiPromptOptions & { label: string })[] = [
  { label: '生成 SQL', prompt: '请根据当前数据库方言和表结构协助生成 SQL。如果缺少业务目标，请先向我确认。', includeSchema: true, includeSql: false, includeError: false },
  { label: '诊断报错', prompt: '请诊断最近一次数据库报错，说明原因并给出修复建议。', includeSchema: true, includeSql: true, includeError: true },
  { label: '优化当前 SQL', prompt: '请优化当前 SQL，在保持结果语义的前提下给出改写和索引建议。', includeSchema: true, includeSql: true, includeError: false },
  { label: '解释执行计划', prompt: '请解释当前 SQL 的执行计划。如果没有实际计划，请给出适用于当前方言的 EXPLAIN 语句，并说明应关注哪些指标。', includeSchema: true, includeSql: true, includeError: false },
]

function finishStream(id: string, error = '', stopped = false) {
  const active = stream.value
  if (!active || active.id !== id) return
  const message = messages.value.find(item => item.id === active.assistantId)
  if (message) {
    message.status = error ? 'failed' : stopped || active.stopping ? 'stopped' : 'done'
    message.error = error
    for (const tool of message.tools ?? []) {
      if (tool.status === 'running') tool.status = error ? 'error' : 'stopped'
    }
  }
  stream.value = undefined
}

function streamMessage(id: string) {
  const active = stream.value
  if (active?.id !== id || active.stopping) return
  return messages.value.find(item => item.id === active.assistantId)
}

function setTarget(message: PanelMessage, connId?: string, schema?: string) {
  if (!connId) return
  message.targetConnId = connId
  message.targetSchema = schema
}

onMounted(() => {
  if (!('runtime' in window)) return
  unsubscribe.push(
    EventsOn('ai:chunk', ({ streamId, content }: { streamId: string; content: string }) => {
      const message = streamMessage(streamId)
      if (message) message.content += content
    }),
    EventsOn('ai:tool', (event: ToolStep) => {
      const message = streamMessage(event.streamId)
      if (!message?.tools) return
      const index = message.tools.findIndex(step => step.step === event.step)
      if (index < 0) message.tools.push(event)
      else message.tools[index] = event
      if (event.status === 'done') setTarget(message, event.connId, event.schema)
    }),
    EventsOn('ai:done', ({ streamId, connId, schema }: { streamId: string; connId?: string; schema?: string }) => {
      const message = streamMessage(streamId)
      if (message) setTarget(message, connId, schema)
      finishStream(streamId)
    }),
    EventsOn('ai:error', ({ streamId, error }: { streamId: string; error: string }) => finishStream(streamId, error)),
  )
})

onBeforeUnmount(() => {
  disposed = true
  unsubscribe.forEach(stop => stop())
  if (stream.value?.phase === 'streaming') void CancelAIChat(stream.value.id).catch(() => {})
  clearTimeout(copyTimer)
})

watch([blocks, () => props.visible, failure, stream], async () => {
  await nextTick()
  if (props.visible && messageList.value) messageList.value.scrollTop = messageList.value.scrollHeight
})
watch(() => props.visible, async visible => {
  if (visible) {
    await nextTick()
    input.value?.focus()
  }
})

async function triggerPrompt(opts: AiPromptOptions) {
  const content = opts.prompt.trim()
  if (!content) return
  if (stream.value) {
    failure.value = '当前回复仍在生成，请先停止生成再发送新请求。'
    prompt.value = content
    return
  }
  includeSchema.value = opts.includeSchema ?? includeSchema.value
  includeSql.value = opts.includeSql ?? includeSql.value
  includeError.value = opts.includeError ?? includeError.value
  const { connection, schema } = props
  const id = typeof crypto.randomUUID === 'function' ? crypto.randomUUID()
    : Array.from(crypto.getRandomValues(new Uint32Array(4)), number => number.toString(16).padStart(8, '0')).join('')
  const request: ai.ChatRequest = {
    streamId: id, dbType: connection?.type ?? '', connName: connection?.name ?? '', schema,
    includeSchema: includeSchema.value, includeSql: includeSql.value, includeError: includeError.value,
    currentSql: includeSql.value ? opts.sqlOverride ?? props.currentSql : '',
    lastError: includeError.value ? opts.errorOverride ?? props.lastError : '',
    tables: [], messages: [...completedChatMessages(messages.value), { role: 'user', content }],
    connections: props.connections,
  }
  messages.value.push({ id: ++nextMessageId, role: 'user', content })
  const assistantId = ++nextMessageId
  messages.value.push({
    id: assistantId, role: 'assistant', content: '', status: 'pending', tools: [],
    retry: { ...opts, prompt: content, includeSchema: request.includeSchema, includeSql: request.includeSql, includeError: request.includeError },
  })
  stream.value = { id, assistantId, phase: 'context', stopping: false }
  prompt.value = ''
  failure.value = ''
  try {
    if (request.includeSchema && connection) request.tables = await props.loadTableSummaries(connection.id, schema)
    if (disposed || stream.value?.id !== id) return
    stream.value.phase = 'starting'
    const streamId = await StartAIChat(request)
    if (disposed || stream.value?.id !== id) {
      if (disposed) await CancelAIChat(streamId)
      return
    }
    stream.value.phase = 'streaming'
    if (stream.value.stopping) await cancelStream(id)
  } catch (error) {
    finishStream(id, errorMessage(error))
  }
}

function acceptsWorkspaceEvent(id: string) {
  return stream.value?.id === id && !stream.value.stopping
}

defineExpose({ triggerPrompt, acceptsWorkspaceEvent })

function retryMessage(message: PanelMessage) {
  if (stream.value || !message.retry) return
  if (messages.value.at(-1)?.id === message.id) messages.value.splice(-2)
  void triggerPrompt(message.retry)
}

function send() {
  if (!stream.value) void triggerPrompt({ prompt: prompt.value })
}

function handleKey(event: KeyboardEvent) {
  if (event.key !== 'Enter' || event.shiftKey || event.isComposing) return
  event.preventDefault()
  send()
}

async function cancelStream(id: string) {
  try {
    await CancelAIChat(id)
    finishStream(id, '', true)
  } catch (error) {
    if (stream.value?.id === id) {
      stream.value.stopping = false
      failure.value = errorMessage(error)
    }
  }
}

function stop() {
  const active = stream.value
  if (!active || active.stopping) return
  active.stopping = true
  if (active.phase === 'context') finishStream(active.id, '', true)
  else if (active.phase === 'streaming') void cancelStream(active.id)
}

function clearChat() {
  messages.value = []
  failure.value = ''
  copied.value = ''
}

async function copyBlock(code: string, key: string) {
  try {
    await copyText(code)
    copied.value = key
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = '' }, 1400)
  } catch (error) {
    failure.value = errorMessage(error)
  }
}

const settingsDialog = ref<HTMLDialogElement>()
const settingsForm = ref<HTMLFormElement>()
const config = ref<ai.ConfigDTO>()
const configBusy = ref<'load' | 'models' | 'test' | 'save'>()
const configError = ref('')
const testResult = ref<ai.TestResult>()
const fetchedModels = ref<string[]>([])
const modelsNotice = ref('')
const preset = computed(() => config.value?.presets.find(item => item.id === config.value?.provider))
const modelOptions = computed(() => [...new Set([...fetchedModels.value, ...(preset.value?.models ?? [])])])

async function openSettings() {
  if (configBusy.value) return
  config.value = undefined
  configError.value = ''
  testResult.value = undefined
  resetModels()
  settingsDialog.value?.showModal()
  configBusy.value = 'load'
  try {
    config.value = await GetAIConfig()
  } catch (error) {
    configError.value = errorMessage(error)
  } finally {
    configBusy.value = undefined
  }
}

function changePreset(provider: string) {
  const next = config.value?.presets.find(item => item.id === provider)
  if (!config.value || !next || provider === config.value.provider) return
  Object.assign(config.value, { provider, baseUrl: next.baseUrl, model: next.models[0] ?? '', apiKey: '' })
  resetModels()
  resetTest()
}

function resetModels() {
  fetchedModels.value = []
  modelsNotice.value = ''
}

async function refreshModels() {
  if (!config.value?.baseUrl.trim() || configBusy.value) return
  resetModels()
  configBusy.value = 'models'
  try {
    fetchedModels.value = await FetchAIModels({
      ...config.value,
      keepApiKey: config.value.hasApiKey && config.value.apiKey === '',
    })
    if (!fetchedModels.value.length) modelsNotice.value = '服务商未返回可用模型，请手动填写模型名称。'
  } catch (error) {
    modelsNotice.value = '无法获取模型列表，可手动填写模型名称。' + errorMessage(error)
  } finally {
    configBusy.value = undefined
  }
}

function resetTest() {
  testResult.value = undefined
  configError.value = ''
}

async function applyConfig(action: 'test' | 'save') {
  if (!config.value || configBusy.value || !settingsForm.value?.reportValidity()) return
  configBusy.value = action
  resetTest()
  const value = { ...config.value, keepApiKey: config.value.hasApiKey && config.value.apiKey === '' }
  try {
    if (action === 'test') testResult.value = await TestAIConnection(value)
    else {
      config.value = await SaveAIConfig(value)
      settingsDialog.value?.close()
    }
  } catch (error) {
    configError.value = errorMessage(error)
  } finally {
    configBusy.value = undefined
  }
}
</script>

<template>
  <aside class="ai-panel" aria-label="AI 助手">
    <header class="ai-header">
      <div class="ai-heading">
        <h2><Sparkles :size="17" /> AI 助手</h2>
        <button type="button" class="icon-button push-right" title="清空对话" aria-label="清空对话"
          :disabled="!!stream || !messages.length" @click="clearChat"><Trash2 :size="15" /></button>
        <button type="button" class="icon-button" title="设置" aria-label="设置" @click="openSettings"><Settings :size="16" /></button>
        <button type="button" class="icon-button" title="关闭" aria-label="关闭" @click="emit('close')"><X :size="16" /></button>
      </div>
      <div class="ai-status ellipsis" :title="status">{{ status }}</div>
    </header>
    <div class="ai-context-bar" aria-label="发送给 AI 的上下文">
      <button type="button" class="ai-pill" :aria-pressed="includeSchema" @click="includeSchema = !includeSchema">表结构</button>
      <button type="button" class="ai-pill" :aria-pressed="includeSql" @click="includeSql = !includeSql">
        <span v-if="currentSql.trim()" class="ai-context-dot" aria-label="可用"></span>当前 SQL
      </button>
      <button type="button" class="ai-pill" :aria-pressed="includeError" @click="includeError = !includeError">
        <span v-if="lastError" class="ai-context-dot" aria-label="可用"></span>最近报错
      </button>
    </div>
    <div class="ai-chips" aria-label="快捷提问">
      <button v-for="item in quickPrompts" :key="item.label" type="button" class="ai-pill"
        :disabled="!!stream" @click="triggerPrompt(item)">{{ item.label }}</button>
    </div>
    <div ref="messageList" class="ai-messages" role="log" aria-label="AI 对话">
      <article v-for="message in blocks" :key="message.id" class="ai-message" :class="{ 'ai-user': message.role === 'user' }">
        <strong>{{ message.role === 'user' ? '你' : 'AI 助手' }}</strong>
        <div v-if="message.tools?.length" class="ai-tool-steps" aria-label="数据库工具进度">
          <span v-for="step in message.tools" :key="step.step" class="ai-pill ai-tool-step"
            :class="{ 'danger-text': step.status === 'error' }" :title="step.reason || step.summary">
            <LoaderCircle v-if="step.status === 'running'" :size="12" class="spin" />
            {{ step.summary }}{{ step.status === 'stopped' ? '（已停止）' : '' }}
            <button v-if="step.workspace" type="button" class="ai-tool-action" @click="emit('open-workspace', step.workspace)">
              {{ step.workspace.action === 'open_table' ? '打开表'
                : step.workspace.action === 'open_query' && step.workspace.autoExecute ? '在中间执行' : '在中间查看' }}
            </button>
          </span>
        </div>
        <template v-for="(block, index) in message.blocks" :key="index">
          <div v-if="block.markdown" class="ai-markdown">
            <template v-for="(item, itemIndex) in block.markdown" :key="itemIndex">
              <component :is="item.tag" v-if="item.kind === 'heading'"><AiMarkdownInline :tokens="item.content" /></component>
              <component :is="item.ordered ? 'ol' : 'ul'" v-else-if="item.kind === 'list'" :start="item.start">
                <li v-for="(tokens, rowIndex) in item.items" :key="rowIndex"><AiMarkdownInline :tokens="tokens" /></li>
              </component>
              <div v-else-if="item.kind === 'table'" class="ai-markdown-table" tabindex="0" aria-label="AI 回复表格">
                <table>
                  <thead><tr><th v-for="(tokens, columnIndex) in item.headers" :key="columnIndex" scope="col"><AiMarkdownInline :tokens="tokens" /></th></tr></thead>
                  <tbody>
                    <tr v-for="(row, rowIndex) in item.rows" :key="rowIndex">
                      <td v-for="(tokens, columnIndex) in row" :key="columnIndex"><AiMarkdownInline :tokens="tokens" /></td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-else class="ai-prose"><AiMarkdownInline :tokens="item.content" /></p>
            </template>
          </div>
          <p v-else-if="block.kind === 'text'" class="ai-prose">{{ block.content }}</p>
          <div v-else class="ai-code-card">
            <div v-if="message.role === 'assistant'" class="ai-code-header">
              <span class="mono">{{ block.lang || '代码' }}</span>
              <button type="button" class="button compact push-right"
                :disabled="message.status !== 'done' || !block.content.trim() || !isExecutableCodeBlock(block.lang, (message.targetConnId ? connections.find(item => item.id === message.targetConnId)?.type : connection?.type) ?? '')"
                @click="emit('execute-code', { code: block.content, lang: block.lang, connId: message.targetConnId, schema: message.targetSchema })"><Play :size="12" /> 执行</button>
              <button type="button" class="button compact" :disabled="!block.content.trim()"
                @click="emit('insert-code', { code: block.content, lang: block.lang, connId: message.targetConnId, schema: message.targetSchema })"><ArrowDownLeft :size="13" /> 插入编辑器</button>
              <button type="button" class="button compact" :disabled="!block.content"
                @click="copyBlock(block.content, message.id + ':' + index)"><Clipboard :size="12" /> {{ copied === message.id + ':' + index ? '已复制' : '复制' }}</button>
            </div>
            <pre class="ai-code mono">{{ block.content }}</pre>
          </div>
        </template>
        <p v-if="message.status === 'stopped'" class="muted">已停止生成</p>
        <div v-if="message.status === 'failed'" class="ai-turn-error">
          <span class="danger-text" role="alert">{{ message.error }}</span>
          <button type="button" class="button compact" :disabled="!!stream" @click="retryMessage(message)">重试</button>
        </div>
      </article>
      <div v-if="stream" class="ai-stream-status" role="status"><LoaderCircle :size="15" class="spin" />{{ stream.stopping ? '正在停止…' : '正在生成…' }}</div>
      <div v-if="failure" class="notice error" role="alert">{{ failure }}</div>
    </div>
    <form class="ai-input-area" @submit.prevent="send">
      <textarea ref="input" v-model="prompt" class="ai-input" aria-label="向 AI 助手提问" placeholder="向 AI 助手提问"
        autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" @keydown="handleKey"></textarea>
      <button v-if="stream" type="button" class="button push-right" :disabled="stream.stopping" @click="stop"><Square :size="13" /> 停止生成</button>
      <button v-else type="submit" class="button primary push-right" :disabled="!prompt.trim()"><Send :size="14" /> 发送</button>
    </form>
    <dialog ref="settingsDialog" class="modal ai-settings" aria-labelledby="ai-settings-title"
      @cancel.prevent="!configBusy && settingsDialog?.close()">
      <header class="dialog-header"><Settings :size="16" /><h2 id="ai-settings-title">AI 设置</h2>
        <button type="button" class="icon-button push-right" aria-label="关闭设置" :disabled="!!configBusy" @click="settingsDialog?.close()"><X :size="16" /></button>
      </header>
      <form ref="settingsForm" @submit.prevent="applyConfig('save')">
        <div class="modal-body">
          <fieldset v-if="config" class="ai-settings-fields" :disabled="!!configBusy" @input="resetTest">
            <label>服务商<select :value="config.provider" @change="changePreset(($event.target as HTMLSelectElement).value)">
              <option v-for="item in config.presets" :key="item.id" :value="item.id">{{ item.name }}</option>
            </select></label>
            <label>Base URL<input v-model="config.baseUrl" type="url" required @input="resetModels"
              autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
            <label>API Key<input v-model="config.apiKey" type="password" @input="resetModels"
              :placeholder="config.hasApiKey ? '已加密保存，留空保持不变' : preset?.requiresKey === false ? '本地 Ollama 可留空' : '输入 API Key'"
              autocapitalize="none" autocorrect="off" autocomplete="new-password" spellcheck="false" /></label>
            <div class="ai-model-field">
              <label>模型名称<input v-model="config.model" required
                autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
              <button type="button" class="button" :disabled="!!configBusy || !config.baseUrl.trim()" @click="refreshModels">
                {{ configBusy === 'models' ? '正在刷新…' : '刷新模型' }}
              </button>
            </div>
            <div v-if="modelOptions.length" class="ai-chips ai-model-options">
              <button v-for="model in modelOptions" :key="model" type="button" class="ai-pill" :aria-pressed="config.model === model"
                @click="config.model = model; resetTest()">{{ model }}</button>
            </div>
            <p v-if="modelsNotice" class="notice" role="status">{{ modelsNotice }}</p>
            <div class="ai-setting-numbers">
              <label>Temperature<input v-model.number="config.temperature" type="number" min="0" max="2" step="any" required
                autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
              <label>Max Tokens<input v-model.number="config.maxTokens" type="number" min="1" step="1" required
                autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
            </div>
          </fieldset>
          <p v-else-if="configBusy === 'load'" class="muted">正在读取设置…</p>
          <div v-if="configError" class="notice error" role="alert">{{ configError }}</div>
          <div v-if="testResult" class="notice" :class="testResult.success ? 'success' : 'error'" role="status">
            {{ testResult.message || (testResult.success ? '连接成功' : '连接失败') }} · {{ testResult.latencyMs }} ms
          </div>
        </div>
        <footer v-if="config" class="dialog-footer">
          <button type="button" class="button push-right" :disabled="!!configBusy" @click="applyConfig('test')">{{ configBusy === 'test' ? '测试中…' : '测试连通' }}</button>
          <button type="submit" class="button primary" :disabled="!!configBusy">{{ configBusy === 'save' ? '保存中…' : '保存' }}</button>
        </footer>
      </form>
    </dialog>
  </aside>
</template>
