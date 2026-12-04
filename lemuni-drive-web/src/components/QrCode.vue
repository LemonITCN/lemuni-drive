<script setup lang="ts">
// 二维码：前端用 qrcode 库在本地生成矩阵并画成 SVG（不把内容发给任何第三方，也不依赖 CSP 放行 data: 图片）。
// image 为服务端直接给的 data:image 图片（部分网盘只给图片），这种情况需要 CSP 的 img-src 允许 data:。
import { computed } from 'vue'
import QRCode from 'qrcode'
const props = withDefaults(defineProps<{ content?: string; image?: string; size?: number }>(), { size: 200 })

const img = computed(() => (props.image && /^data:image\/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/=]+$/.test(props.image) ? props.image : ''))
const matrix = computed(() => {
  if (!props.content || img.value) return null
  try {
    const q = QRCode.create(props.content, { errorCorrectionLevel: 'M' })
    const n = q.modules.size
    let d = ''
    for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) if (q.modules.get(x, y)) d += `M${x} ${y}h1v1h-1z`
    return { n, d }
  } catch {
    return null
  }
})
</script>

<template>
  <div class="ld-qr" :style="{ width: size + 'px', height: size + 'px' }">
    <img v-if="img" :src="img" alt="QR" :width="size" :height="size" />
    <svg v-else-if="matrix" :width="size" :height="size" :viewBox="`-1 -1 ${matrix.n + 2} ${matrix.n + 2}`" shape-rendering="crispEdges" role="img" aria-label="QR">
      <rect x="-1" y="-1" :width="matrix.n + 2" :height="matrix.n + 2" fill="#fff" />
      <path :d="matrix.d" fill="#000" />
    </svg>
    <span v-else class="spin" />
  </div>
</template>

<style scoped>
.ld-qr { display: flex; align-items: center; justify-content: center; background: #fff; border-radius: 10px; padding: 8px; box-sizing: content-box; border: 1px solid var(--border); }
img, svg { display: block; }
.spin { width: 20px; height: 20px; border-radius: 50%; border: 2px solid #999; border-right-color: transparent; animation: spin .7s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }
</style>
