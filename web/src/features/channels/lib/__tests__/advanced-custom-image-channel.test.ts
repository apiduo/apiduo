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
import { describe, expect, test } from 'vitest'

import { getAdvancedCustomStats } from '../advanced-custom'

// 图片协议的五个入口默认接管，后端 ValidateForImageChannel 允许空路由表。
// 摘要必须能拿到同一个前提，否则 0 条路由的图片渠道会被标成「未完成」，
// 而弹窗里五个入口都在正常服务 —— 前端参数漏传时就是这样对客户说谎的。
describe('image-protocol channel summary', () => {
  test('no routes is complete when the image protocol serves the entries', () => {
    const emptyRoutes = JSON.stringify({ advanced_routes: [] })

    expect(getAdvancedCustomStats(emptyRoutes).valid).toBe(false)
    expect(
      getAdvancedCustomStats(emptyRoutes, { allowEmptyRoutes: true }).valid
    ).toBe(true)
  })

  // 摘要回答的是「这个渠道服务几个入口」，不是「存了几行路由」。协议接管后
  // advanced_routes 只是历史遗留：拿行数当入口数会把 5 个入口说成 1 个，
  // 用户看到的就是「1 条路由」对着一张 5 行的入口表。
  const chatOnly = JSON.stringify({
    advanced_routes: [
      {
        incoming_path: '/v1/chat/completions',
        upstream_path: '/v1/chat/completions',
        converter: 'none',
      },
    ],
  })

  test('one stored chat route still serves the five protocol entries', () => {
    const stats = getAdvancedCustomStats(chatOnly, { imageProtocol: true })

    expect(stats.routeCount).toBe(5)
    expect(stats.routeTypeLabels).toEqual([
      'OpenAI Image Generations',
      'OpenAI Image Edits',
      'OpenAI Chat',
      'OpenAI Responses',
      'Gemini Generate Content',
    ])
  })

  test('no routes still serves five entries when the protocol is on', () => {
    const stats = getAdvancedCustomStats(
      JSON.stringify({ advanced_routes: [] }),
      { allowEmptyRoutes: true, imageProtocol: true }
    )

    expect(stats.routeCount).toBe(5)
    expect(stats.valid).toBe(true)
  })

  test('a management route stays an entry of its own', () => {
    // /v1/models 不在协议接管集合里，路由表声明了它就是第 6 个入口；
    // 界面上的入口表把它放在「模型列表」页签，计数不该把它丢掉。
    const stats = getAdvancedCustomStats(
      JSON.stringify({
        advanced_routes: [
          {
            incoming_path: '/v1/models',
            upstream_path: '/v1/models',
            converter: 'none',
          },
        ],
      }),
      { imageProtocol: true }
    )

    expect(stats.routeCount).toBe(6)
    expect(stats.routeTypeLabels).toContain('OpenAI Models')
  })

  test('without the protocol the count follows the route table', () => {
    const stats = getAdvancedCustomStats(chatOnly)

    expect(stats.routeCount).toBe(1)
    expect(stats.routeTypeLabels).toEqual(['OpenAI Chat'])
  })

  test('two rows of the same entry count as one entry', () => {
    const stats = getAdvancedCustomStats(
      JSON.stringify({
        advanced_routes: [
          {
            incoming_path: '/v1/chat/completions',
            upstream_path: '/v1/chat/completions',
            converter: 'none',
            models: ['gpt-4o'],
          },
          {
            incoming_path: '/v1/chat/completions',
            upstream_path: '/v1/chat/completions',
            converter: 'none',
            models: ['gpt-4o-mini'],
          },
        ],
      })
    )

    expect(stats.routeCount).toBe(1)
    expect(stats.routeTypeLabels).toEqual(['OpenAI Chat'])
  })
})
