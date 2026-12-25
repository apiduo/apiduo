import path from 'node:path'
import { fileURLToPath } from 'node:url'

import { defineConfig } from 'vitest/config'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

export default defineConfig({
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  test: {
    environment: 'jsdom',
    server: {
      deps: { inline: [/@lobehub\//, /antd-style/] },
    },
    setupFiles: ['./src/test-setup.ts'],
    /* APIDUO:test-hook-order:BEGIN */
    // 全局 cleanup 必须早于测试文件自己的 afterEach 执行。默认 'stack' 下
    // 文件级 afterEach 先跑，此时组件仍挂载：回写 useSystemConfigStore 会让
    // SurfaceHome 等组件切到懒加载分支，在后台加载整张首页依赖图（曾拖慢
    // coding-plan-landing 并偶发 20s 超时）。'list' 按注册顺序执行 hook，
    // setup 注册的 cleanup 先卸载，所有测试文件的 afterEach 都不再面对挂载中
    // 的组件；回归由 src/__tests__/test-setup-order.test.tsx 自动值守。
    sequence: { hooks: 'list' },
    /* APIDUO:test-hook-order:END */
    // Several heavy jsdom suites (channel-configuration, visual-billing-editor)
    // legitimately take >5s per test on contended CI runners; the vitest
    // default of 5000ms fails whichever of them crosses the line first. The
    // heaviest test measures ~3.2s uncontended, so 20s keeps headroom for the
    // ~4x slowdown observed on shared runners.
    testTimeout: 20000,
    clearMocks: true,
    restoreMocks: true,
    include: [
      'src/**/*.{test,spec}.{ts,tsx}',
      'scripts/oxlint/__tests__/*.test.ts',
    ],
  },
})
