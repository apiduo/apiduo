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
import { afterEach, expect, test } from 'vitest'

import { pruneAnnouncementReads } from '../apiduo-announcement-reads'
import { useNotificationStore } from '../notification-store'

afterEach(() => {
  useNotificationStore.setState(useNotificationStore.getInitialState(), true)
  localStorage.removeItem('notification-storage')
})

test('existing persisted keys survive hydration and only obsolete versions of current ids are discarded on success', async () => {
  const readAnnouncementKeys = [
    'id:1',
    'id:1:old',
    'id:1:2026-01-01T10:00:00Z',
    'id:11',
    'hash:abc',
  ]
  localStorage.setItem(
    'notification-storage',
    JSON.stringify({
      state: { lastReadNotice: 'legacy', readAnnouncementKeys },
      version: 0,
    })
  )
  await useNotificationStore.persist.rehydrate()
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual(
    readAnnouncementKeys
  )
  pruneAnnouncementReads([
    { id: 1, updatedAt: '2026-01-01T10:00:00Z' },
    { id: 2 },
  ])
  await useNotificationStore.persist.rehydrate()
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
    'id:1:2026-01-01T10:00:00Z',
    'id:11',
    'hash:abc',
  ])
  expect(useNotificationStore.getState().lastReadNotice).toBe('legacy')
})

test('keep active reads even when older than the last 100 disappeared items and bound empty feeds', () => {
  const history = Array.from({ length: 101 }, (_, i) => `id:${i + 1}`)
  useNotificationStore.getState().markAnnouncementsRead(['id:900', ...history])
  pruneAnnouncementReads([{ id: 900 }])
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
    'id:900',
    ...history.slice(1),
  ])
  pruneAnnouncementReads([])
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual(
    history.slice(1)
  )
})
