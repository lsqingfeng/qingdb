<script setup lang="ts">
import { nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import type { MenuItem, MenuPosition } from '../types'

const props = defineProps<{ position: MenuPosition; items: MenuItem[]; trigger?: HTMLElement }>()
const emit = defineEmits<{ close: [] }>()
const panel = ref<HTMLElement>()
const coordinates = ref({ left: '0px', top: '0px' })
let origin: Element | null
let observer: ResizeObserver | undefined

function place() {
  if (!panel.value) return
  const bounds = panel.value.getBoundingClientRect()
  coordinates.value = {
    left: Math.max(4, Math.min(props.position.x, window.innerWidth - bounds.width - 4)) + 'px',
    top: Math.max(4, Math.min(props.position.y, window.innerHeight - bounds.height - 4)) + 'px',
  }
}

function outside(event: Event) {
  const target = event.target
  if (target instanceof Node && (panel.value?.contains(target)
    || (event.type === 'pointerdown' && props.trigger?.contains(target)))) return
  emit('close')
}

function dismiss(restore = false) {
  emit('close')
  if (restore && origin instanceof HTMLElement) origin.focus({ preventScroll: true })
}

function keys(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    dismiss(true)
  }
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key) || event.target instanceof HTMLInputElement) return
  const buttons = Array.from(panel.value?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)') ?? [])
  if (!buttons.length) return
  event.preventDefault()
  const current = buttons.indexOf(document.activeElement as HTMLButtonElement)
  const next = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1
    : (current + (event.key === 'ArrowDown' ? 1 : current < 0 ? 0 : -1) + buttons.length) % buttons.length
  buttons[next]?.focus({ preventScroll: true })
}

function choose(item: MenuItem) {
  dismiss(true)
  item.action()
}

async function focusMenu() {
  await nextTick()
  place()
  const first = panel.value?.querySelector<HTMLElement>('button:not(:disabled), input') ?? panel.value
  first?.focus({ preventScroll: true })
}

watch(() => props.position, focusMenu)
onMounted(() => {
  origin = props.trigger ?? document.activeElement
  void focusMenu()
  if (panel.value && typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(place)
    observer.observe(panel.value)
  }
  window.addEventListener('pointerdown', outside, true)
  window.addEventListener('scroll', outside, true)
  window.addEventListener('resize', place)
  window.addEventListener('keydown', keys, true)
})
onUnmounted(() => {
  observer?.disconnect()
  window.removeEventListener('pointerdown', outside, true)
  window.removeEventListener('scroll', outside, true)
  window.removeEventListener('resize', place)
  window.removeEventListener('keydown', keys, true)
})
</script>

<template>
  <Teleport to="body">
    <div ref="panel" class="popover context-menu" :style="coordinates" tabindex="-1" @contextmenu.prevent>
      <template v-for="item in items" :key="item.label">
        <hr v-if="item.divider" class="menu-divider">
        <button type="button" :class="{ 'danger-text': item.danger }" :disabled="item.disabled" @click="choose(item)">
          <component :is="item.icon" v-if="item.icon" :size="14" />
          <span>{{ item.label }}</span>
          <span v-if="item.detail || item.shortcut" class="menu-detail">{{ item.detail || item.shortcut }}</span>
        </button>
      </template>
      <slot />
    </div>
  </Teleport>
</template>
