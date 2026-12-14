/// <reference types="vitest" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// 构建产物直接落到 Go 侧的 embed 目录：
// 这样 go build 出来的单二进制自带面板，运行期不需要 Node。
// emptyOutDir 会把旧的原生实现文件清掉，避免残留。
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
    // antd 单独成块：升级应用代码时这一块不变，浏览器可以直接复用缓存。
    rollupOptions: {
      output: {
        manualChunks: {
          react: ['react', 'react-dom', 'react-router-dom'],
          antd: ['antd', '@ant-design/icons'],
        },
      },
    },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    include: ['src/**/*.test.{ts,tsx}'],
    setupFiles: ['./src/setupTests.ts'],
    // antd + jsdom 很慢：带 Modal/Table 的用例在本机要 5～9 秒，默认 5 秒会随机超时。
    // 全量并行跑时更明显（单个文件跑过、整包跑挂），这类假失败比没测试更糟。
    testTimeout: 30000,
  },
  server: {
    // 开发时把 /api 与 /webhook 代理到本地 serve
    proxy: {
      '/api': 'http://127.0.0.1:7788',
      '/webhook': 'http://127.0.0.1:7788',
    },
  },
})
