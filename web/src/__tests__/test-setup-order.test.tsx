/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { render } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'

/**
 * 自动值守测试钩子的执行顺序（vitest.config.ts 的 sequence.hooks 必须为 'list'）。
 *
 * 不变量：全局 setup 注册的 cleanup 先卸载组件，测试文件自己的 afterEach 后执行。
 * 如果顺序被改回默认的 'stack'，文件级 afterEach 会在组件仍挂载时运行；此时
 * 回写 useSystemConfigStore 会让 SurfaceHome 等组件切换懒加载分支，在后台加载
 * 整张首页依赖图（曾让 coding-plan-landing 用例偶发 20s 超时）。本文件把顺序
 * 变成每次 `bun run test` 都会跑的自检，不靠人工排查。
 */

const PROBE = 'test-setup-order-probe'

let probeMountedDuringFileAfterEach: boolean | null = null

// 文件级 afterEach 记录“它运行时首个用例的组件是否还在 DOM 里”。
afterEach(() => {
  probeMountedDuringFileAfterEach = Boolean(
    document.querySelector(`[data-probe='${PROBE}']`)
  )
})

it('挂载一个探针组件，供下一个用例检查卸载时机', () => {
  const { container } = render(<div data-probe={PROBE} />)
  expect(container.querySelector(`[data-probe='${PROBE}']`)).not.toBeNull()
})

it('全局 cleanup 先于测试文件的 afterEach 执行', () => {
  expect(
    probeMountedDuringFileAfterEach,
    "测试文件的 afterEach 在组件仍挂载时执行了：检查 vitest.config.ts 的 sequence.hooks 必须为 'list'，否则 afterEach 回写 store 会触发后台懒加载。"
  ).toBe(false)
})
