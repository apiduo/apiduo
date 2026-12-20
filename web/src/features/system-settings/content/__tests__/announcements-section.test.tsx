import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { updateSystemOption } from '../../api'
import { AnnouncementsSection } from '../announcements-section'

vi.mock('../../api', () => ({
  updateSystemOption: vi.fn(async () => ({ success: true })),
}))

const post = {
  id: 1,
  content: 'First',
  publishDate: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-02T00:00:00Z',
}
const change = { ...post, category: 'changelog', kind: 'fix' }

function editor(items: object[]) {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AnnouncementsSection enabled data={JSON.stringify(items)} />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

function button(name: string) {
  return screen.getByRole('button', { name })
}

async function submit(name = 'Update') {
  fireEvent.click(button(name))
  await waitFor(() => expect(button('Save Settings')).toBeEnabled())
  fireEvent.click(button('Save Settings'))
  await waitFor(() => expect(updateSystemOption).toHaveBeenCalledOnce())
  const request = vi.mocked(updateSystemOption).mock.calls[0][0]
  expect(request.key).toBe('console_setting.announcements')
  return JSON.parse(String(request.value))[0]
}

test('editing a changelog without type retains kind and version after switching categories twice', async () => {
  editor([change])
  fireEvent.click(button('Edit'))
  fireEvent.click(button('Announcement'))
  fireEvent.click(button('Feature update'))
  expect(await submit()).toEqual(change)
})

test('type badges show the kind or a feature update fallback for an untagged changelog', () => {
  editor([change, { ...post, id: 2, category: 'changelog' }])
  expect(screen.getByText('Fix')).toBeVisible()
  expect(screen.getByText('Feature update')).toBeVisible()
})

test('an editor can remove a changelog label and publish a new version', async () => {
  const user = editor([change])
  fireEvent.click(button('Edit'))
  await user.click(screen.getByRole('combobox'))
  await user.click(await screen.findByRole('option', { name: 'No label' }))
  const item = await submit()
  expect(item).not.toHaveProperty('kind')
  expect(item.updatedAt).not.toBe(post.updatedAt)
})

test('converting a changelog to an announcement supplies default type and clears kind', async () => {
  editor([change])
  fireEvent.click(button('Edit'))
  fireEvent.click(button('Announcement'))
  const item = await submit()
  expect(item).toMatchObject({
    type: 'default',
    category: 'announcement',
    placements: ['dashboard', 'popover'],
  })
  expect(item).not.toHaveProperty('kind')
  expect(item.updatedAt).not.toBe(post.updatedAt)
})

test('a hidden incomplete phase and empty placements cannot block creating a changelog', async () => {
  editor([])
  fireEvent.click(button('Add Announcement'))
  fireEvent.change(screen.getByRole('textbox', { name: 'Content' }), {
    target: { value: 'Release' },
  })
  fireEvent.click(button('Add phase'))
  fireEvent.click(screen.getByRole('checkbox', { name: /Dashboard panel/ }))
  fireEvent.click(screen.getByRole('checkbox', { name: /Bell/ }))
  fireEvent.click(button('Feature update'))
  const item = await submit('Add')
  expect(item).toMatchObject({ content: 'Release', category: 'changelog' })
  for (const key of ['placements', 'phases', 'type', 'expiresAt']) {
    expect(item).not.toHaveProperty(key)
  }
})

test('new announcements reject blank content and empty placements before saving an explicit selection', async () => {
  editor([])
  fireEvent.click(button('Add Announcement'))
  const content = screen.getByRole('textbox', { name: 'Content' })
  fireEvent.change(content, { target: { value: '   ' } })
  fireEvent.click(screen.getByRole('checkbox', { name: /Dashboard panel/ }))
  fireEvent.click(screen.getByRole('checkbox', { name: /Bell/ }))
  fireEvent.click(button('Add'))
  expect(await screen.findByText('Select at least one placement')).toBeVisible()
  expect(screen.getByText('Content is required')).toBeVisible()
  expect(screen.getByRole('dialog')).toBeVisible()
  fireEvent.change(content, { target: { value: 'Published' } })
  fireEvent.click(screen.getByRole('checkbox', { name: /Bell/ }))
  expect(await submit('Add')).toMatchObject({
    content: 'Published',
    placements: ['popover'],
  })
})

test('editing only extra notes revises a default announcement', async () => {
  editor([post])
  fireEvent.click(button('Edit'))
  fireEvent.change(screen.getByPlaceholderText('Additional information'), {
    target: { value: 'More' },
  })
  const item = await submit()
  expect(item.extra).toBe('More')
  expect(item.updatedAt).not.toBe(post.updatedAt)
})

test('single deletion removes selected id and partial selection can be toggled all and none', async () => {
  const user = editor([post, { ...post, id: 2, content: 'Second' }])
  const [all, first] = screen.getAllByRole('checkbox')
  await user.click(first)
  expect(all).toBePartiallyChecked()
  await user.click(all)
  expect(all).toBeChecked()
  await user.click(all)
  expect(first).not.toBeChecked()
  await user.click(first)
  await user.click(screen.getAllByRole('button', { name: 'Open menu' })[0])
  await user.click(await screen.findByRole('menuitem', { name: /Delete/ }))
  const confirm = await screen.findByRole('alertdialog')
  await user.click(within(confirm).getByRole('button', { name: 'Delete' }))
  expect(screen.queryByText('First')).toBeNull()
  expect(button('Delete (0)')).toBeDisabled()
  expect(all).not.toBeChecked()
})

test('a legacy non-string optional field cannot crash the list or prevent correction in the editor', async () => {
  editor([{ ...post, extra: {}, title: 42, type: 0, expiresAt: false }])
  fireEvent.click(button('Edit'))
  fireEvent.change(screen.getByPlaceholderText('Additional information'), {
    target: { value: 'Repaired' },
  })
  const item = await submit()
  expect(item).toMatchObject({
    content: 'First',
    type: 'default',
    extra: 'Repaired',
  })
  expect(item).not.toHaveProperty('title')
})
