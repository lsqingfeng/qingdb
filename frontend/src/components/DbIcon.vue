<script setup lang="ts">
withDefaults(defineProps<{ type: string; size?: number }>(), { size: 18 })
</script>

<template>
  <svg class="db-icon" :width="size" :height="size" viewBox="0 0 24 24" fill="none" aria-hidden="true">
    <g v-if="type === 'dm'">
      <path fill="#af3040" d="M12 1 22 5v7c0 5-5 9-10 11C7 21 2 17 2 12V5z"/>
      <path stroke="#ffc794" stroke-width="1.6" d="M7 8h4a4 4 0 0 1 0 8H7zm9 0 1.6 3L19 8v8"/>
    </g>
    <g v-else-if="type === 'mysql'">
      <path fill="#007ba3" d="M1 15c4 0 5-7 12-8 3-.5 6 1 8 4l3 2-5 .6c-2 2-5 3-8 2l-3 4v-4c-3 2-6 2-7-.6Z"/>
      <path fill="#f39129" d="M11 5c3-2 7-1 10 2l-1 1c-3-2-6-3-9-2z"/>
      <circle cx="17" cy="10" r=".9" fill="white"/>
    </g>
    <g v-else-if="type === 'tidb'">
      <path fill="#ed3c50" d="M12 1 22 6.5v11L12 23 2 17.5v-11z"/>
      <path stroke="white" stroke-width="1.7" stroke-linejoin="round" d="m6 9 6-3 6 3-6 3zm6 3v6m4-7v5l-4 2-4-2v-5"/>
    </g>
    <g v-else-if="type === 'postgres'">
      <path fill="#32658c" d="M5 4c3-2 5-1 7 0 2-1 5-2 8 0 3 2 2 9-2 11l-3 1v3c0 4-5 5-6 1l-.2-4C3 16 1 12 2 8c0-2 1-3 3-4z"/>
      <path stroke="#e6f4ff" stroke-width="1.4" stroke-linecap="round" d="M6 8c-1 4 0 6 3 6m7-6c2 4 0 6-2 6v5c0 2-3 2-3 0v-4m-1-5h.1m4 0h.1"/>
    </g>
    <g v-else-if="type === 'sqlite'">
      <path fill="#1782a6" d="M2 5h16l3 3v13H2z"/>
      <path fill="#8ce7ed" d="M21 2c-5 0-10 6-12 15l4-3c6-1 10-7 8-12z"/>
      <path stroke="#fff" stroke-width="1.2" stroke-linecap="round" d="m7 20 9-11"/>
    </g>
    <g v-else-if="type === 'redis'">
      <path fill="#d82c20" d="M1 7v11l11 5 11-5V7L12 2z"/>
      <path fill="#ff4438" d="m1 7 11-5 11 5-11 5zm0 3 11 5 11-5v2l-11 5-11-5zm0 5 11 5 11-5v2l-11 5-11-5z"/>
      <path fill="#ffffff" d="m10 4 .8 1.5 2.2.2-1.7 1 .3 1.5-1.8-.8-1.8.6.4-1.4-1.5-1 2.2-.2zM13 8l3.5-1 2.3 1-3.5 1.5z"/>
    </g>
    <path v-else stroke="currentColor" stroke-width="1.5" d="M3 6a9 3 0 1 0 18 0A9 3 0 1 0 3 6Zm0 0v12a9 3 0 0 0 18 0V6M3 12a9 3 0 0 0 18 0"/>
  </svg>
</template>
