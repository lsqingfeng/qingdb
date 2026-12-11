<script setup lang="ts">
import { computed, ref } from 'vue'
import { Braces, Eye, FileCode2, Grid2X2, KeyRound, List, LoaderCircle, RefreshCw, Search, Table2, Terminal, X } from 'lucide-vue-next'
import type { model } from '../../wailsjs/go/models'
import type { ObjectCategory } from '../types'
import { isView } from '../utils/workspace'

const props = defineProps<{
  tables: model.TableItem[]; category: ObjectCategory; selected?: string
  online: boolean; loading: boolean; error: string; redisDb?: string
}>()
const emit = defineEmits<{
  category: [category: ObjectCategory]; select: [object: model.TableItem]
  open: [kind: 'data' | 'structure' | 'query', object: model.TableItem]
  menu: [event: MouseEvent, object: model.TableItem]; query: []; refresh: []; 'redis-keys': []
}>()

const mode = ref<'list' | 'grid'>('list')
const search = ref('')
const visible = computed(() => {
  const term = search.value.trim().toLowerCase()
  return props.tables.filter(object => (props.category === 'all' || isView(object.type) === (props.category === 'view'))
    && (object.name.toLowerCase().includes(term) || object.comment?.toLowerCase().includes(term)))
})
const selectedItem = computed(() => visible.value.find(object => object.name === props.selected))
</script>

<template>
  <section class="tab-content" :aria-label="redisDb !== undefined ? 'Redis 对象' : '对象'">
    <template v-if="redisDb !== undefined">
    <div class="toolbar objects-toolbar">
      <button type="button" class="button" :disabled="!online || !redisDb" @click="emit('redis-keys')"><KeyRound :size="14" /> 打开键浏览</button>
      <button type="button" class="button" :disabled="!online" @click="emit('query')"><Terminal :size="14" /> 打开 Redis 命令行</button>
      <button type="button" class="button" :disabled="!online || loading" @click="emit('refresh')"><RefreshCw :size="14" /> 刷新</button>
    </div>
    <div v-if="error" class="notice error" role="alert">{{ error }}</div>
    <div v-else class="result-placeholder" role="status">
      <LoaderCircle v-if="loading" :size="16" class="spin" />
      {{ loading ? '正在读取数据库…' : !online ? '打开 Redis 连接后浏览键' : redisDb ? '打开键浏览以查看 ' + redisDb + ' 中的键' : '请在左侧选择一个 Redis 数据库' }}
    </div>
    </template>
    <template v-else>
    <div class="toolbar objects-toolbar">
      <button type="button" class="button" :disabled="!selectedItem" @click="selectedItem && emit('open', 'data', selectedItem)"><Table2 :size="14" /> 打开表</button>
      <button type="button" class="button" :disabled="!selectedItem" @click="selectedItem && emit('open', 'structure', selectedItem)"><FileCode2 :size="14" /> 设计表</button>
      <button type="button" class="button" :disabled="!online" @click="selectedItem ? emit('open', 'query', selectedItem) : emit('query')"><Braces :size="14" /> 新建查询</button>
      <button type="button" class="button" :disabled="!online || loading" @click="emit('refresh')"><RefreshCw :size="14" /> 刷新</button>
      <label class="toolbar-field"><select :value="category" aria-label="对象分类" @change="emit('category', ($event.target as HTMLSelectElement).value as ObjectCategory)">
        <option value="all">全部</option><option value="table">表</option><option value="view">视图</option>
      </select></label>
      <div class="segmented">
        <button type="button" class="icon-button" title="列表" aria-label="列表" :aria-pressed="mode === 'list'" @click="mode = 'list'"><List :size="15" /></button>
        <button type="button" class="icon-button" title="网格" aria-label="网格" :aria-pressed="mode === 'grid'" @click="mode = 'grid'"><Grid2X2 :size="14" /></button>
      </div>
      <label class="search-field object-search push-right"><Search :size="14" /><input v-model="search" type="search" aria-label="搜索对象" placeholder="搜索对象" autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
        <button v-if="search" type="button" class="icon-button" aria-label="清除搜索" @click="search = ''"><X :size="13" /></button>
      </label>
    </div>
    <div v-if="error" class="notice error" role="alert">{{ error }} <button type="button" class="text-button" @click="emit('refresh')">重试</button></div>
    <div v-if="!visible.length" class="result-placeholder" role="status">
      <LoaderCircle v-if="loading" :size="16" class="spin" />{{ loading ? '正在读取对象…' : !online ? '打开连接后浏览对象' : search ? '没有匹配的对象' : '暂无对象' }}
    </div>
    <div v-else class="objects-scroll">
      <table v-if="mode === 'list'" class="metadata-table object-list">
        <thead><tr><th>名称</th><th>类型</th><th>预估行数</th><th>注释</th></tr></thead>
        <tbody>
          <tr v-for="object in visible" :key="object.name" :class="{ selected: selected === object.name }" tabindex="0"
            @click="emit('select', object)" @focus="emit('select', object)" @dblclick="emit('open', 'data', object)" @keydown.enter.prevent="emit('open', 'data', object)"
            @contextmenu.prevent="emit('menu', $event, object)">
            <td><span class="object-cell"><component :is="isView(object.type) ? Eye : Table2" :size="15" :class="isView(object.type) ? 'view-icon' : 'object-icon'" />{{ object.name }}</span></td>
            <td>{{ object.type }}</td><td class="mono">{{ object.rowsEst >= 0 ? object.rowsEst.toLocaleString() : '—' }}</td><td>{{ object.comment || '—' }}</td>
          </tr>
        </tbody>
      </table>
      <div v-else class="objects-tiles">
        <button v-for="object in visible" :key="object.name" type="button" class="object-tile" :class="{ selected: selected === object.name }" :title="object.name"
          @click="emit('select', object)" @dblclick="emit('open', 'data', object)" @keydown.enter.prevent="emit('open', 'data', object)" @contextmenu.prevent="emit('menu', $event, object)">
          <component :is="isView(object.type) ? Eye : Table2" :size="22" :class="isView(object.type) ? 'view-icon' : 'object-icon'" /><span class="ellipsis">{{ object.name }}</span>
        </button>
      </div>
    </div>
    </template>
  </section>
</template>
