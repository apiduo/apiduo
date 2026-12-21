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
import { expect, test } from 'vitest'

import { announcementRevised } from '../announcement-revision'

const base = { content: 'Notice', publishDate: '2026-01-01T00:00:00Z' }
const first = { at: '2026-01-01T01:00:00Z', title: 'First' }
const second = { at: '2026-01-01T02:00:00Z', title: 'Second' }

test('missing defaults, empty strings, phase time order and placement order keep the version', () => {
  expect(
    announcementRevised(
      { ...base, phases: [second, first] },
      {
        ...base,
        category: 'announcement',
        title: ' ',
        extra: '',
        expiresAt: '',
        type: 'default',
        placements: ['popover', 'dashboard'],
        phases: [{ ...first, desc: '' }, second],
      }
    )
  ).toBe(false)
})

test('changes in visible fields revise announcements and releases', () => {
  expect(announcementRevised(base, { ...base, extra: 'new' })).toBe(true)
  expect(announcementRevised(base, { ...base, category: 'changelog' })).toBe(
    true
  )
  const release = {
    ...base,
    category: 'changelog' as const,
    kind: 'fix' as const,
  }
  expect(announcementRevised(release, { ...release, kind: 'feature' })).toBe(
    true
  )
  expect(announcementRevised(base, { ...base, publishDate: second.at })).toBe(
    true
  )
  expect(announcementRevised(base, { ...base, placements: ['banner'] })).toBe(
    true
  )
  expect(
    announcementRevised(
      { ...base, phases: [first] },
      { ...base, phases: [{ ...first, desc: 'new' }] }
    )
  ).toBe(true)
})
