import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'

export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    host: true,
    port: 5174,
    proxy: { '/api': { target: 'http://127.0.0.1:8090', changeOrigin: true }, '/v1': { target: 'http://127.0.0.1:8090', changeOrigin: true } },
  },
  build: {
    // 内联字体与小资源，避免产生外部请求
    assetsInlineLimit: 409600,
    // 所有路由组件均为静态导入（见 src/router/index.ts），这里再做两道保险：
    // 1) 不拆分 CSS —— 避免按页面产生额外样式分块请求；
    // 2) 内联动态导入 —— 即使依赖里出现 import()，也并进单一入口包。
    // 目标：CDN 后版本更新时，不再出现「旧 chunk 拉不到（404/521）」导致的页面空白/无响应。
    cssCodeSplit: false,
    chunkSizeWarningLimit: 4096,
    rollupOptions: {
      output: {
        inlineDynamicImports: true,
      },
    },
  },
})