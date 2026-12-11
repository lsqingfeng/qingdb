<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Clock3, CornerDownLeft, Trash2, X } from 'lucide-vue-next'
import { ClearHistory, ListHistory } from '../../wailsjs/go/main/App'
import type { model } from '../../wailsjs/go/models'
import { errorMessage } from '../types'

const emit = defineEmits<{ close: []; restore: [entry: model.HistoryItem] }>()
const drawer = ref<HTMLElement>()
function escape(event: KeyboardEvent) {
  if (event.key === 'Escape' && !document.querySelector('dialog[open]')) emit('close')
}
onUnmounted(() => window.removeEventListener('keydown', escape))
const entries = ref<model.HistoryItem[]>([])
const busy = ref(true)
const confirming = ref(false)
const failure = ref('')
const status: Record<string, string> = { success: '成功', error: '失败', cancelled: '已取消', timeout: '超时' }

onMounted(async () => {
  drawer.value?.focus({ preventScroll: true })
  window.addEventListener('keydown', escape)
  try {
    entries.value = await ListHistory() ?? []
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    busy.value = false
  }
})

async function clear() {
  busy.value = true
  failure.value = ''
  try {
    await ClearHistory()
    entries.value = []
    confirming.value = false
  } catch (error) {
    failure.value = errorMessage(error)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <aside ref="drawer" class="history-drawer" aria-labelledby="history-title" tabindex="-1">
    <header class="dialog-header">
      <Clock3 :size="17" /><h2 id="history-title">查询历史</h2>
      <button type="button" class="icon-button push-right" aria-label="关闭历史" @click="emit('close')"><X :size="16" /></button>
    </header>
    <div class="history-content">
      <div v-if="failure" class="notice error" role="alert">{{ failure }}</div>
      <p v-if="busy && !entries.length" class="result-placeholder">正在读取历史记录…</p>
      <p v-else-if="!entries.length && !failure" class="result-placeholder">暂无查询历史</p>
      <article v-for="entry in entries" :key="entry.id" class="history-entry">
        <div class="history-meta">
          <strong class="ellipsis">{{ entry.connName }}</strong>
          <span :class="entry.status === 'success' ? 'success-text' : 'danger-text'">{{ status[entry.status] ?? entry.status }}</span>
          <span class="mono push-right">{{ entry.durationMs }} ms</span>
        </div>
        <button type="button" class="history-sql" :title="entry.sql" @click="emit('restore', entry)"><pre>{{ entry.sql }}</pre></button>
        <p v-if="entry.error" class="danger-text">{{ entry.error }}</p>
        <div class="history-meta">
          <time :datetime="entry.executedAt">{{ new Date(entry.executedAt).toLocaleString() }}</time>
          <button type="button" class="button compact push-right" @click="emit('restore', entry)"><CornerDownLeft :size="14" /> 回填</button>
        </div>
      </article>
    </div>
    <footer class="dialog-footer">
      <template v-if="confirming">
        <span class="muted">清空全部查询历史？</span>
        <button type="button" class="button push-right" :disabled="busy" @click="confirming = false">取消</button>
        <button type="button" class="button danger-text" :disabled="busy" @click="clear">清空</button>
      </template>
      <button v-else type="button" class="button danger-text" :disabled="busy || !entries.length" @click="confirming = true"><Trash2 :size="15" /> 清空历史</button>
    </footer>
  </aside>
</template>
