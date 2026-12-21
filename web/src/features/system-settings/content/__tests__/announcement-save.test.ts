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

import {
  type Announcement,
  announcementRevised,
} from '../announcement-revision'
import {
  buildAnnouncementWritePayload,
  normalizeStoredAnnouncements,
  parseStoredAnnouncements,
  planAnnouncementSave,
} from '../announcement-save'

const base: Announcement = {
  id: 1,
  title: 'Title',
  content: 'Body',
  publishDate: '2026-12-20T10:00:00+08:00',
  category: 'announcement',
  type: 'warning',
  placements: ['dashboard', 'popover'],
  phases: [{ at: '2026-12-20T09:00:00+08:00', title: 'Step 1' }],
  updatedAt: '2026-12-20T10:00:01+08:00',
}

test('normalizeStoredAnnouncements assigns ids above the existing maximum', () => {
  const result = normalizeStoredAnnouncements([
    { content: 'Legacy', publishDate: base.publishDate },
    base,
    { content: 'Legacy 2', publishDate: base.publishDate },
  ])
  expect(result.announcements.map((item) => item.id)).toEqual([2, 1, 3])
  expect(result.synthesizedIds).toEqual([2, 3])
  expect(parseStoredAnnouncements('{')).toEqual({
    announcements: [],
    synthesizedIds: [],
  })
  expect(normalizeStoredAnnouncements('nope')).toEqual({
    announcements: [],
    synthesizedIds: [],
  })
})

test('an unchanged list plans no writes at all', () => {
  expect(planAnnouncementSave([base], [{ ...base }], new Set())).toEqual({
    kind: 'diff',
    deletes: [],
    patches: [],
    creates: [],
  })
})

test('edits patch only the changed row with explicit clears for empty fields', () => {
  const changed: Announcement = {
    ...base,
    title: '  New title ',
    extra: ' note ',
    expiresAt: '',
    phases: [
      { at: '2026-12-20T11:00:00+08:00', title: ' Step 2 ', desc: '  ' },
      {
        at: '2026-12-20T08:00:00+08:00',
        title: 'Step 1',
        desc: ' done ',
      },
    ],
  }
  const plan = planAnnouncementSave([base], [changed], new Set())
  expect(plan.kind).toBe('diff')
  if (plan.kind !== 'diff') return
  expect(plan.creates).toEqual([])
  expect(plan.deletes).toEqual([])
  expect(plan.patches.map((patch) => patch.id)).toEqual([1])
  expect(plan.patches[0].payload).toEqual({
    category: 'announcement',
    type: 'warning',
    title: 'New title',
    content: 'Body',
    publishDate: base.publishDate,
    extra: 'note',
    kind: '',
    expiresAt: '',
    placements: ['dashboard', 'popover'],
    phases: [
      { at: '2026-12-20T11:00:00+08:00', title: 'Step 2' },
      {
        at: '2026-12-20T08:00:00+08:00',
        title: 'Step 1',
        desc: 'done',
      },
    ],
  })
})

test('converting announcement to changelog omits hidden fields and clears kind with empty string', () => {
  const changelog: Announcement = {
    ...base,
    category: 'changelog',
    kind: undefined,
  }
  expect(buildAnnouncementWritePayload(changelog, 'patch')).toEqual({
    category: 'changelog',
    kind: '',
    title: 'Title',
    content: 'Body',
    publishDate: base.publishDate,
    extra: '',
  })
})

test('converting changelog back to announcement restores defaults and explicit clears', () => {
  const changelog: Announcement = {
    ...base,
    category: 'changelog',
    kind: 'fix',
    type: undefined,
    placements: undefined,
    phases: undefined,
  }
  const normal: Announcement = { ...base, kind: undefined, phases: undefined }
  expect(buildAnnouncementWritePayload(normal, 'patch')).toEqual({
    category: 'announcement',
    type: 'warning',
    kind: '',
    title: 'Title',
    content: 'Body',
    publishDate: base.publishDate,
    extra: '',
    expiresAt: '',
    placements: ['dashboard', 'popover'],
    phases: [],
  })
  expect(buildAnnouncementWritePayload(changelog, 'create')).toEqual({
    category: 'changelog',
    kind: 'fix',
    title: 'Title',
    content: 'Body',
    publishDate: base.publishDate,
  })
})

test('creates omit empty optional fields and never include hidden changelog fields', () => {
  const fresh: Announcement = {
    id: 9,
    content: 'Fresh',
    publishDate: base.publishDate,
  }
  expect(buildAnnouncementWritePayload(fresh, 'create')).toEqual({
    category: 'announcement',
    type: 'default',
    content: 'Fresh',
    publishDate: base.publishDate,
    placements: ['dashboard', 'popover'],
  })
  const plan = planAnnouncementSave(
    [base],
    [base, { ...fresh, id: 2 }],
    new Set()
  )
  expect(plan.kind).toBe('diff')
  if (plan.kind !== 'diff') return
  expect(plan.creates).toEqual([
    {
      localId: 2,
      payload: {
        category: 'announcement',
        type: 'default',
        content: 'Fresh',
        publishDate: base.publishDate,
        placements: ['dashboard', 'popover'],
      },
    },
  ])
})

test('legacy idless rows force replace-all only when they are edited or deleted', () => {
  const legacyId = 2
  const original = [base, { ...base, id: legacyId, content: 'Legacy' }]
  const synthesized = new Set([legacyId])

  const untouched = planAnnouncementSave(
    original,
    [
      { ...base, title: 'Edited' },
      original[1],
      { ...base, id: 3, content: 'New' },
    ],
    synthesized
  )
  expect(untouched.kind).toBe('diff')

  const edited = planAnnouncementSave(
    original,
    [base, { ...original[1], content: 'Changed' }],
    synthesized
  )
  expect(edited).toEqual({ kind: 'replace-all' })

  const removed = planAnnouncementSave(original, [base], synthesized)
  expect(removed).toEqual({ kind: 'replace-all' })
})

test('revision comparison tolerates malformed legacy fields without throwing', () => {
  const legacy = {
    id: 1,
    content: 'Body',
    publishDate: base.publishDate,
    title: 42,
    extra: {},
    type: 0,
    placements: 'dashboard',
    phases: [null, { at: 1, title: null }],
  } as unknown as Announcement
  const normalized: Announcement = {
    id: 1,
    content: 'Body',
    publishDate: base.publishDate,
    title: '',
    extra: '',
    type: 'default',
    category: 'announcement',
    placements: base.placements,
    phases: [{ at: '', title: '', desc: '' }],
  }
  expect(announcementRevised(legacy, normalized)).toBe(false)
  expect(
    announcementRevised(legacy, { ...normalized, title: 'Different' })
  ).toBe(true)
})
