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

import { usageLogsSearchSchema } from '../search-schema'

// 路由默认解析器会先把 URL 值 JSON.parse：`?userId=2` 是 number 2，
// `?username=true` 是 boolean。文本字段必须还原成同一个字符串，否则
// validateSearch 的 catch('') 会把筛选吞掉（刷新 / 收藏链接复现）。
describe('usageLogsSearchSchema text coercion', () => {
  const parsed = usageLogsSearchSchema.parse({
    userId: 2,
    channel: 12,
    username: true,
    model: 123,
    status: 'SUCCESS,FAILURE',
    filter: 'local-task-alice-1',
  })

  it('keeps numeric ids as strings', () => {
    expect(parsed.userId).toBe('2')
    expect(parsed.channel).toBe('12')
    expect(parsed.model).toBe('123')
  })

  it('keeps boolean scalars as strings', () => {
    expect(parsed.username).toBe('true')
  })

  it('passes strings through unchanged', () => {
    expect(parsed.status).toBe('SUCCESS,FAILURE')
    expect(parsed.filter).toBe('local-task-alice-1')
  })

  it('drops structured values instead of failing', () => {
    const structured = usageLogsSearchSchema.parse({
      userId: { id: 1 },
      username: ['x'],
    })
    expect(structured.userId).toBeUndefined()
    expect(structured.username).toBeUndefined()
  })

  it('keeps numeric page and time fields', () => {
    const numeric = usageLogsSearchSchema.parse({
      page: 2,
      startTime: 1700000000000,
    })
    expect(numeric.page).toBe(2)
    expect(numeric.startTime).toBe(1700000000000)
  })
})
