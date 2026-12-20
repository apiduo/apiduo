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
