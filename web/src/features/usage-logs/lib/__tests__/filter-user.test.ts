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
import { describe, expect, it } from 'vitest'

import { buildSearchParams } from '../filter'

// 用户维度用一个关键词参数 `user`（用户名 / 姓名 / 邮箱 / 数字 ID，同用户管理页搜索），
// 任务与通用日志都走它，不再分别发 username 与 userId。
describe('buildSearchParams user keyword', () => {
  it('carries the user keyword for task logs', () => {
    expect(buildSearchParams({ user: 'alice' }, 'task')).toMatchObject({
      user: 'alice',
    })
  })

  it('carries the user keyword for common logs', () => {
    expect(buildSearchParams({ user: '9101' }, 'common')).toMatchObject({
      user: '9101',
    })
  })
})
