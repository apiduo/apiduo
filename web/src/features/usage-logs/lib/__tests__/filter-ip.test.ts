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

import { parseAppSearch } from '@/lib/route-search-parser'

import { buildSearchParams } from '../filter'
import { usageLogsSearchSchema } from '../search-schema'
import { buildApiParams } from '../utils'

describe('common log IP filters', () => {
  it.each([
    ['10.0', '10.0'],
    ['192.10', '192.10'],
    ['%22192.10%22', '192.10'],
    ['%22null%22', 'null'],
    ['false', 'false'],
    ['10.0.%25+2001%3Adb8%3A*', '10.0.% 2001:db8:*'],
  ])('preserves IP text in the raw query ip=%s', (raw, expected) => {
    expect(parseAppSearch(`?ip=${raw}`).ip).toBe(expected)
  })

  it('removes an unquoted null IP and preserves default parsing for other keys', () => {
    expect(
      parseAppSearch('?ip=null&page=4&active=true&type=%5B%222%22%5D&user=null')
    ).toEqual({
      page: 4,
      active: true,
      type: ['2'],
      user: null,
    })
  })

  it.each([
    [10, '10'],
    [false, 'false'],
    ['2001:DB8::1', '2001:DB8::1'],
    [null, undefined],
    [['10.0'], undefined],
  ])('parses the URL value %j as %j', (input, expected) => {
    expect(usageLogsSearchSchema.parse({ ip: input }).ip).toBe(expected)
  })

  it('keeps IP and user filters together only for the admin API', () => {
    const ip = '10.0.*, 2001:DB8::1'
    const searchParams = buildSearchParams({ ip, user: 'alice' }, 'common')
    expect(searchParams).toMatchObject({ ip, user: 'alice' })
    const config = { page: 3, pageSize: 20, searchParams }
    expect(buildApiParams({ ...config, isAdmin: true })).toMatchObject({
      ip,
      user: 'alice',
    })
    const self = buildApiParams({ ...config, isAdmin: false })
    expect(self.ip).toBe(ip)
    expect(self.user).toBeUndefined()
  })

  it('omits cleared IP filters and keeps IP out of task searches', () => {
    expect(buildSearchParams({ ip: '' }, 'common')).not.toHaveProperty('ip')
    expect(buildSearchParams({ ip: '10.0.' }, 'task')).not.toHaveProperty('ip')
  })
})
