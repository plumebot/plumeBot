import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  build: {
    outDir: 'dist',
    assetsDir: 'assets',
    emptyOutDir: true,
    // three.js 只在圣环机关出现时按需加载（独立 chunk），不影响首屏
    chunkSizeWarningLimit: 800,
  },
  server: {
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:9321',
        changeOrigin: true,
      },
      '/ping': {
        target: 'http://127.0.0.1:9321',
        changeOrigin: true,
      },
    },
  },
})
