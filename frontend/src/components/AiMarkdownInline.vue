<script setup lang="ts">
import type { MarkdownInline } from '../utils/ai'

defineProps<{ tokens: MarkdownInline[] }>()
</script>

<template>
  <template v-for="(token, index) in tokens" :key="index">
    <strong v-if="token.kind === 'strong'">{{ token.content }}</strong>
    <code v-else-if="token.kind === 'code'">{{ token.content }}</code>
    <template v-else>{{ token.content }}</template>
  </template>
</template>
