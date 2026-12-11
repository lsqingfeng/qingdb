<script setup lang="ts">
import { Minus, Plus } from 'lucide-vue-next'
import type { model } from '../../wailsjs/go/models'
import type { FilterCondition, SortRule } from '../types'
import { columnTypeIcon, filterOperators, filterValueMode } from '../utils/workspace'

const props = defineProps<{ columns: model.ColumnInfo[]; disabled: boolean; dirty: boolean }>()
const filters = defineModel<FilterCondition[]>('filters', { required: true })
const sorts = defineModel<SortRule[]>('sorts', { required: true })
const emit = defineEmits<{ apply: []; clear: [] }>()

function addCondition() {
  const column = props.columns[0]?.name
  if (column) filters.value.push({ enabled: true, column, operator: '=', value: '', logic: 'AND' })
}

function addSort() {
  const column = props.columns.find(col => !sorts.value.some(sort => sort.column === col.name))
  if (column) sorts.value.push({ column: column.name, dir: 'ASC' })
}
</script>

<template>
  <form class="filter-builder" aria-label="筛选和排序" @submit.prevent="emit('apply')">
    <div class="filter-section">
      <strong>筛选</strong>
      <div class="filter-rules">
        <div v-for="(rule, index) in filters" :key="index" class="filter-rule">
          <select v-if="index" v-model="rule.logic" aria-label="条件连接方式"><option>AND</option><option>OR</option></select>
          <input v-model="rule.enabled" type="checkbox" aria-label="启用此条件" />
          <select v-model="rule.column" aria-label="筛选列">
            <option v-for="column in columns" :key="column.name" :value="column.name">{{ columnTypeIcon(column.dataType) }} {{ column.name }}</option>
          </select>
          <select v-model="rule.operator" aria-label="操作符">
            <option v-for="[value, label] in filterOperators" :key="value" :value="value">{{ label }}</option>
          </select>
          <input v-if="filterValueMode(rule.operator) !== 'none'" v-model="rule.value" class="filter-value" aria-label="筛选值"
            autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false"
            :placeholder="filterValueMode(rule.operator) === 'list' ? '逗号分隔，可用引号' : '?'" />
          <template v-if="filterValueMode(rule.operator) === 'range'">
            <span class="muted">至</span><input v-model="rule.value2" class="filter-value" aria-label="筛选结束值" placeholder="?"
              autocapitalize="none" autocorrect="off" autocomplete="off" spellcheck="false" />
          </template>
          <button type="button" class="icon-button rule-action" title="删除条件" aria-label="删除条件" @click="filters.splice(index, 1)"><Minus :size="13" /></button>
        </div>
        <button type="button" class="icon-button rule-action" title="添加条件" aria-label="添加条件" :disabled="!columns.length" @click="addCondition"><Plus :size="13" /></button>
      </div>
    </div>
    <div class="filter-section">
      <strong>排序方式</strong>
      <div class="filter-rules">
        <div v-for="(rule, index) in sorts" :key="index" class="filter-rule">
          <select v-model="rule.column" aria-label="排序列">
            <option v-for="column in columns" :key="column.name" :value="column.name"
              :disabled="sorts.some((other, i) => i !== index && other.column === column.name)">{{ columnTypeIcon(column.dataType) }} {{ column.name }}</option>
          </select>
          <select v-model="rule.dir" aria-label="排序方向"><option>ASC</option><option>DESC</option></select>
          <button type="button" class="icon-button rule-action" title="删除排序" aria-label="删除排序" @click="sorts.splice(index, 1)"><Minus :size="13" /></button>
        </div>
        <button type="button" class="icon-button rule-action" title="添加排序" aria-label="添加排序" :disabled="sorts.length >= columns.length" @click="addSort"><Plus :size="13" /></button>
        <span v-if="!sorts.length" class="muted">点击 + 添加排序规则</span>
      </div>
    </div>
    <div class="filter-actions">
      <button type="submit" class="button table-primary" :disabled="disabled">应用筛选 &amp; 排序</button>
      <button type="button" class="button" @click="emit('clear')">清空</button>
      <span v-if="dirty" class="filter-pending" role="status">筛选或排序尚未应用</span>
    </div>
  </form>
</template>
