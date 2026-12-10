import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'

// 开发时：LEMUNI_MOCK=1（npm run dev:mock）使用内置模拟接口，不需要后端；
// 否则把接口转发到本机运行的 lemuni-drive Web 端（默认 127.0.0.1:7800）。
// 模拟接口只在 vite dev 生效（apply: 'serve'），不会进入构建产物。
const useMock = process.env.LEMUNI_MOCK === '1'
const target = process.env.LEMUNI_API || 'http://127.0.0.1:7800'

export default defineConfig({
  plugins: [vue(), ...(useMock ? [(await import('./mock/plugin')).mockApi()] : [])],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    port: 5380,
    proxy: useMock
      ? undefined
      : {
          '/api': { target, changeOrigin: false },
          '/mcp': { target, changeOrigin: false },
          '/oauth': { target, changeOrigin: false },
          '/.well-known': { target, changeOrigin: false },
          '/healthz': { target, changeOrigin: false },
        },
  },
  build: {
    outDir: 'dist',
    assetsDir: 'assets',
    emptyOutDir: true,
    chunkSizeWarningLimit: 2000,
    sourcemap: false,
  },
  test: {
    environment: 'happy-dom',
    include: ['src/**/*.test.ts'],
  },
} as any)
