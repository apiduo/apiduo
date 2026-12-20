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
