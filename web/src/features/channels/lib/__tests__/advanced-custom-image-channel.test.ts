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
})
