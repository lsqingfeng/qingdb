<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { ArrowLeftRight, CircleCheck, Database, FolderOpen, Plus, Plug, Search, X } from 'lucide-vue-next'
import { PickKeyFile, PickSQLiteFile, SaveConnection, TestConnection } from '../../wailsjs/go/main/App'
import type { model } from '../../wailsjs/go/models'
import { databaseKinds, errorMessage, type Connection, type DatabaseKind } from '../types'
import DbIcon from './DbIcon.vue'

const props = defineProps<{ connection: Connection | null; initialType?: DatabaseKind; connections: Connection[] }>()
const emit = defineEmits<{ close: []; saved: [connection: Connection] }>()
const dialog = ref<HTMLDialogElement>()
const form = ref<HTMLFormElement>()
const searchInput = ref<HTMLInputElement>()
const nameInput = ref<HTMLInputElement>()
const step = ref(props.connection ? 'configure' : 'choose')
const selectedKind = ref<DatabaseKind | undefined>(props.initialType)
const search = ref('')
const mode = ref<'all' | 'server' | 'file'>('all')
const vendor = ref<DatabaseKind>()
const catalog = (Object.keys(databaseKinds) as DatabaseKind[]).map(type => ({ type, ...databaseKinds[type] }))
const visibleKinds = computed(() => {
  const term = search.value.trim().toLowerCase()
  return catalog.filter(kind => (!vendor.value || kind.type === vendor.value)
    && (mode.value === 'all' || (mode.value === 'file') === (kind.type === 'sqlite'))
    && [kind.name, kind.label, kind.type].some(name => name.toLowerCase().includes(term)))
})
const recentKinds = computed(() => {
  if (search.value.trim() || mode.value !== 'all' || vendor.value) return []
  const recent = [...props.connections].sort((a, b) => String(b.updatedAt ?? '').localeCompare(String(a.updatedAt ?? '')))
  const types = new Set(recent.map(connection => connection.type))
  return [...types].flatMap(type => catalog.filter(kind => kind.type === type))
})
const kindGroups = computed(() => [
  { label: '最近使用', items: recentKinds.value },
  { label: '数据库类型', items: visibleKinds.value },
].filter(group => group.items.length))
const canAdvance = computed(() => visibleKinds.value.some(kind => kind.type === selectedKind.value))
const defaultSSH: model.SSHConfig = {
  enabled: false, host: '', port: 22, user: '', authType: 'password',
  password: '', privateKeyPath: '', passphrase: '',
}
const initial = props.connection
const initialType = props.initialType ?? 'dm'
const draft = ref<Connection>({
  id: '', name: '', type: initialType, env: '', host: 'localhost', port: databaseKinds[initialType].port,
  user: '', database: '', schema: '', filePath: '', params: {},
  createdAt: null, updatedAt: null, hasPassword: false, hasSSHPassword: false,
  hasSSHPassphrase: false, keepPassword: false, keepSSHPassword: false, keepSSHPassphrase: false,
  ...initial,
  password: '',
  ssh: { ...defaultSSH, ...initial?.ssh, password: '', passphrase: '' },
})
const tab = ref<'general' | 'ssh' | 'advanced'>('general')
const sections = [{ id: 'general', label: '常规' }, { id: 'ssh', label: 'SSH' }, { id: 'advanced', label: '高级' }] as const
let nextParamId = 0
const params = ref(Object.entries(draft.value.params ?? {}).map(([key, value]) => ({ id: ++nextParamId, key, value })))
const databaseName = computed(() => databaseKinds[draft.value.type as DatabaseKind]?.name ?? draft.value.type)

function addParam() {
  params.value.push({ id: ++nextParamId, key: '', value: '' })
}
const busy = ref<'test' | 'save' | 'pick' | ''>('')
const failure = ref('')
const tested = ref<model.TestConnectionResult>()
const sqlite = computed(() => draft.value.type === 'sqlite')
const retainedHint = '已加密保存，留空保持不变'

onMounted(() => {
  dialog.value?.showModal()
  if (step.value === 'choose') searchInput.value?.focus()
  else nameInput.value?.focus()
})

async function configure(type = selectedKind.value) {
  if (!type || !visibleKinds.value.some(kind => kind.type === type)) return
  selectedKind.value = type
  if (draft.value.type !== type) {
    draft.value.type = type
    changeType()
  }
  failure.value = ''
  step.value = 'configure'
  tab.value = 'general'
  await nextTick()
  nameInput.value?.focus()
}

async function back() {
  step.value = 'choose'
  await nextTick()
  searchInput.value?.focus()
}

function changeType() {
  draft.value.port = databaseKinds[draft.value.type as DatabaseKind].port
  tested.value = undefined
}

function payload(): Connection {
  const value = draft.value
  return {
    ...value,
    params: Object.fromEntries(params.value.filter(row => row.key.trim()).map(row => [row.key.trim(), row.value])),
    name: value.name.trim(), host: value.host.trim(), user: value.user.trim(),
    database: value.database.trim(), schema: value.type === 'redis' ? '' : value.schema.trim(),
    ssh: { ...value.ssh, enabled: !sqlite.value && value.ssh.enabled, host: value.ssh.host.trim(), user: value.ssh.user.trim() },
    keepPassword: value.hasPassword && value.password === '',
    keepSSHPassword: value.hasSSHPassword && value.ssh.password === '',
    keepSSHPassphrase: value.hasSSHPassphrase && value.ssh.passphrase === '',
  }
}

async function pick(kind: 'sqlite' | 'key') {
  busy.value = 'pick'
  failure.value = ''
  try {
    const path = await (kind === 'sqlite' ? PickSQLiteFile() : PickKeyFile())
    if (path) {
      if (kind === 'sqlite') draft.value.filePath = path
      else draft.value.ssh.privateKeyPath = path
      tested.value = undefined
    }
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    busy.value = ''
  }
}

async function submit(action: 'test' | 'save') {
  if (busy.value) return
  if (action === 'save' && !draft.value.name.trim()) {
    tab.value = 'general'
    failure.value = '请输入连接名称'
    return
  }
  failure.value = ''
  tested.value = undefined
  const input = payload()
  if (sqlite.value ? !input.filePath.trim() : !input.host || !input.port) {
    tab.value = 'general'
    failure.value = sqlite.value ? '请选择 SQLite 文件' : '请输入数据库主机与端口'
    return
  }
  const invalid = form.value?.querySelector('input:invalid, select:invalid')
  if (invalid instanceof HTMLElement) {
    tab.value = (invalid.closest<HTMLElement>('[data-section]')?.dataset.section ?? 'general') as typeof tab.value
    await nextTick()
    invalid.focus()
    if (invalid instanceof HTMLInputElement || invalid instanceof HTMLSelectElement) invalid.reportValidity()
    return
  }
  const keys = params.value.map(row => row.key.trim()).filter(Boolean)
  if (new Set(keys).size !== keys.length || params.value.some(row => !row.key.trim() && row.value)) {
    tab.value = 'advanced'
    failure.value = '请为参数填写唯一的名称'
    return
  }
  busy.value = action
  try {
    if (action === 'save') {
      const connection = await SaveConnection(input)
      dialog.value?.close()
      emit('saved', connection)
    } else tested.value = await TestConnection(input)
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    busy.value = ''
  }
}

function close() {
  if (busy.value) return
  dialog.value?.close()
  emit('close')
}
</script>

<template>
  <dialog ref="dialog" class="modal connection-dialog" :class="{ 'connection-chooser': step === 'choose' }" aria-labelledby="connection-title" @cancel.prevent="close">
    <template v-if="step === 'choose'">
      <header class="dialog-header">
        <h2 id="connection-title">新建连接</h2>
        <label class="search-field chooser-search push-right"><Search :size="14" />
          <input ref="searchInput" v-model="search" type="search" aria-label="搜索数据库类型" placeholder="搜索数据库类型" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" @keydown.enter.prevent="configure()" />
          <button v-if="search" type="button" class="icon-button" aria-label="清除搜索" @click="search = ''; searchInput?.focus()"><X :size="13" /></button>
        </label>
      </header>
      <div class="chooser-body">
        <aside class="chooser-filters" aria-label="数据库类型筛选">
          <h3>连接筛选</h3>
          <button type="button" :aria-pressed="mode === 'all'" @click="mode = 'all'; vendor = undefined">全部连接</button>
          <button type="button" :aria-pressed="mode === 'server'" @click="mode = 'server'; vendor = undefined">数据库服务器</button>
          <button type="button" :aria-pressed="mode === 'file'" @click="mode = 'file'; vendor = undefined">本地文件</button>
          <h3>供应商筛选</h3>
          <button v-for="kind in catalog" :key="kind.type" type="button" :aria-pressed="vendor === kind.type"
            @click="mode = 'all'; vendor = vendor === kind.type ? undefined : kind.type"><DbIcon :type="kind.type" :size="15" />{{ kind.name }}</button>
        </aside>
        <div class="chooser-catalog">
          <section v-for="group in kindGroups" :key="group.label" class="chooser-section">
            <h3>{{ group.label }}</h3>
            <div class="database-cards">
              <button v-for="kind in group.items" :key="kind.type" type="button" class="database-card" :data-database="kind.type"
                :aria-pressed="selectedKind === kind.type" @click="selectedKind = kind.type" @dblclick="configure(kind.type)"
                @keydown.enter.prevent="configure(kind.type)">
                <span class="database-card-icon"><DbIcon :type="kind.type" :size="32" /></span>
                <span>{{ kind.name }}</span>
              </button>
            </div>
          </section>
          <p v-if="!visibleKinds.length" class="muted" role="status">没有匹配的数据库类型</p>
        </div>
      </div>
      <footer class="dialog-footer">
        <button type="button" class="button push-right" @click="close">取消</button>
        <button type="button" class="button primary" :disabled="!canAdvance" @click="configure()">下一步</button>
      </footer>
    </template>
    <form v-else ref="form" novalidate @submit.prevent="submit('save')" @input="tested = undefined">
      <header class="dialog-header configure-header">
        <DbIcon :type="draft.type" :size="18" />
        <h2 id="connection-title">{{ connection ? '编辑连接' : '新建连接' }} ({{ databaseName }})</h2>
        <button type="button" class="icon-button" title="关闭" aria-label="关闭" :disabled="!!busy" @click="close"><X :size="16" /></button>
      </header>
      <div class="connection-tabs" aria-label="连接设置">
        <button v-for="section in sections" :key="section.id" type="button" class="button"
          :aria-pressed="section.id === tab" :disabled="!!busy || (section.id === 'ssh' && sqlite)" @click="tab = section.id">{{ section.label }}</button>
      </div>
      <div class="connection-diagram" aria-hidden="true">
        <span><Database :size="20" /> QingDB</span><ArrowLeftRight :size="17" /><span><DbIcon :type="draft.type" :size="22" /> {{ databaseName }}</span>
      </div>
      <fieldset v-show="tab === 'general'" :disabled="!!busy" class="modal-body connection-fields" data-section="general">
        <label>连接名称<input ref="nameInput" v-model="draft.name" placeholder="例如 本地开发库" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
        <label v-if="connection">数据库类型
          <select v-model="draft.type" @change="changeType">
            <option v-for="(kind, key) in databaseKinds" :key="key" :value="key">{{ kind.name }}</option>
          </select>
        </label>
        <label>环境
          <select v-model="draft.env">
            <option value="">默认</option><option value="dev">开发</option><option value="test">测试</option><option value="prod">生产</option>
          </select>
        </label>
        <label v-if="sqlite">数据库文件
          <span class="input-with-button">
            <input v-model="draft.filePath" placeholder="选择或输入 SQLite 文件路径" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
            <button type="button" class="button" @click="pick('sqlite')"><FolderOpen :size="15" /> 选择文件</button>
          </span>
        </label>
        <template v-else>
          <div class="connection-host">
            <label>主机<input v-model="draft.host" placeholder="localhost" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
            <label>端口<input v-model.number="draft.port" type="number" min="1" max="65535" required autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
          </div>
          <label>用户名<input v-model="draft.user" :placeholder="draft.type === 'redis' ? '可选（Redis 6+ ACL 用户名）' : undefined" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
          <label>密码<input v-model="draft.password" type="password" autocapitalize="none" autocorrect="off" autocomplete="new-password" spellcheck="false" :placeholder="draft.hasPassword ? retainedHint : ''" /></label>
          <label>{{ draft.type === 'redis' ? '默认库号' : draft.type === 'dm' ? '数据库 / 服务名' : '数据库' }}<input v-model="draft.database" :placeholder="draft.type === 'redis' ? '0 ~ 15（默认 0）' : '可选'" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
          <label v-if="draft.type !== 'redis'">默认 Schema<input v-model="draft.schema" placeholder="可选" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
        </template>
      </fieldset>
      <fieldset v-if="!sqlite" v-show="tab === 'ssh'" :disabled="!!busy" class="modal-body connection-fields" data-section="ssh">
        <label class="toggle-row"><input v-model="draft.ssh.enabled" type="checkbox" role="switch" /> 启用 SSH 隧道</label>
        <fieldset v-if="draft.ssh.enabled" class="field-group">
          <div class="connection-host">
            <label>SSH 主机<input v-model="draft.ssh.host" required autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
            <label>端口<input v-model.number="draft.ssh.port" type="number" min="1" max="65535" required autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
          </div>
          <label>SSH 用户名<input v-model="draft.ssh.user" required autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" /></label>
          <label>认证方式
            <select v-model="draft.ssh.authType"><option value="password">密码</option><option value="key">私钥</option></select>
          </label>
          <label v-if="draft.ssh.authType === 'password'">SSH 密码<input v-model="draft.ssh.password" type="password" autocapitalize="none" autocorrect="off" autocomplete="new-password" spellcheck="false" :placeholder="draft.hasSSHPassword ? retainedHint : ''" /></label>
          <template v-else>
            <label>私钥文件
              <span class="input-with-button">
                <input v-model="draft.ssh.privateKeyPath" required autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
                <button type="button" class="button" @click="pick('key')"><FolderOpen :size="15" /> 选择文件</button>
              </span>
            </label>
            <label>私钥口令<input v-model="draft.ssh.passphrase" type="password" autocapitalize="none" autocorrect="off" autocomplete="new-password" spellcheck="false" :placeholder="draft.hasSSHPassphrase ? retainedHint : '可选'" /></label>
          </template>
        </fieldset>
      </fieldset>
      <fieldset v-show="tab === 'advanced'" :disabled="!!busy" class="modal-body connection-fields" data-section="advanced">
        <p class="muted">按数据库驱动要求设置附加连接参数。留空的参数行会被忽略。</p>
        <p v-if="draft.type === 'redis'" class="muted">添加 <code>tls = true</code> 启用 TLS，使用 <code>tls = skip-verify</code> 可跳过证书校验。</p>
        <div v-for="(row, index) in params" :key="row.id" class="param-row">
          <input v-model="row.key" aria-label="参数名" placeholder="参数名" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
          <input v-model="row.value" aria-label="参数值" placeholder="参数值" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
          <button type="button" class="icon-button" aria-label="移除参数" @click="params.splice(index, 1); tested = undefined"><X :size="14" /></button>
        </div>
        <button type="button" class="button" @click="addParam"><Plus :size="14" /> 添加参数</button>
      </fieldset>
      <footer class="dialog-footer">
        <button type="button" class="button" :disabled="!!busy" @click="submit('test')"><Plug :size="14" /> {{ busy === 'test' ? '测试中…' : '测试连接' }}</button>
        <div v-if="failure" class="connection-feedback danger-text" role="alert">{{ failure }}</div>
        <div v-if="tested" class="connection-feedback" :class="tested.success ? 'success-text' : 'danger-text'" role="status">
          <CircleCheck v-if="tested.success" :size="16" />
          <div><strong>{{ tested.success ? '连接成功' : '连接失败' }}</strong> · <span class="mono">{{ tested.latencyMs }} ms</span>
            <div v-if="tested.serverVersion">服务器版本 {{ tested.serverVersion }}</div>
            <div v-if="!tested.success && tested.message">{{ tested.message }}</div>
          </div>
        </div>
        <button type="button" class="button push-right" :disabled="!!busy" @click="close">取消</button>
        <button v-if="!connection" type="button" class="button" :disabled="!!busy" @click="back">上一步</button>
        <button type="submit" class="button primary" :disabled="!!busy">{{ busy === 'save' ? '保存中…' : '好' }}</button>
      </footer>
    </form>
  </dialog>
</template>
