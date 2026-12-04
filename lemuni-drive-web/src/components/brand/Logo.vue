<script setup lang="ts">
withDefaults(defineProps<{ size?: number }>(), { size: 28 })
</script>

<template>
  <svg :width="size" :height="size" viewBox="0 0 64 64" aria-hidden="true">
    <rect width="64" height="64" rx="14" fill="#1d2430" />
    <path d="M14 40a10 10 0 0 1 3-19.5A14 14 0 0 1 44 18a11 11 0 0 1 6 21" fill="none" stroke="#f2d54a" stroke-width="4.5" stroke-linecap="round" />
    <path d="M20 46h24M24 38h16" stroke="#f2d54a" stroke-width="4.5" stroke-linecap="round" />
  </svg>
</template>
