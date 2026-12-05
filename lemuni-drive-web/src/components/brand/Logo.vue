<script setup lang="ts">
// 品牌标：由 scripts/brand/gen-brand.py 生成，改图标请改那里
withDefaults(defineProps<{ size?: number }>(), { size: 28 })
const uid = `lg${Math.random().toString(36).slice(2, 8)}`
</script>

<template>
  <svg :width="size" :height="size" viewBox="0 0 1024 1024" aria-hidden="true">
    <defs>
      <linearGradient :id="uid + 'b'" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#252A26" /><stop offset="1" stop-color="#141714" /></linearGradient>
      <linearGradient :id="uid + 'c'" gradientUnits="userSpaceOnUse" x1="260" y1="290" x2="800" y2="690"><stop offset="0" stop-color="#FFE94A" /><stop offset="0.5" stop-color="#C9E64B" /><stop offset="1" stop-color="#4FD65A" /></linearGradient>
    </defs>
    <rect width="1024" height="1024" rx="230" :fill="`url(#${uid}b)`" />
    <path d="M692 674 L345 674 A112 112 0 0 1 348 450 A172 172 0 0 1 691.1 430 A122 122 0 0 1 692 674 Z M478 406 L478 538 Q478 550.32 488.56 545.04 L520.24 527.44 L548.4 578.48 Q552.8 586.4 561.6 582 L576.56 573.2 Q584.48 568.8 580.08 560 L551.92 510.72 L588 501.04 Q598.56 497.52 590.64 489.6 L493.84 398.96 Q478 386.64 478 406 Z" :fill="`url(#${uid}c)`" fill-rule="evenodd" />
  </svg>
</template>
