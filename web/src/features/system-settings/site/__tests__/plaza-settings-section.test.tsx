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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { updateSystemOptionsBatch } from '@/features/system-settings/api-apiduo-batch'
import { api } from '@/lib/api'

import { PlazaSettingsSection } from '../plaza-settings-section'

vi.mock('@/features/system-settings/api-apiduo-batch', () => ({
  updateSystemOptionsBatch: vi.fn(),
}))

type RenderOptions = {
  scenes?: string
  light?: string
  dark?: string
  hideOfferDisplay?: boolean
}

function renderSection(options: RenderOptions = {}) {
  const {
    scenes = '[]',
    light = '',
    dark = '',
    hideOfferDisplay = false,
  } = options
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <PlazaSettingsSection
        scenes={scenes}
        bannerLight={light}
        bannerDark={dark}
        hideOfferDisplay={hideOfferDisplay}
      />
    </QueryClientProvider>
  )
}

function lastOptions() {
  const call = vi.mocked(updateSystemOptionsBatch).mock.calls.at(-1)
  if (!call) throw new Error('updateSystemOptionsBatch was not called')
  return call[0].options as Record<string, string>
}

const defaults = {
  new_days: 14,
  warn_days: 30,
  urgent_days: 7,
  unused_days: 30,
  grace_days: 7,
  auto_retire_mode: 'execute',
}
const settings = {
  options: defaults,
  defaults,
  idle_scan_at: 0,
  tracking_ready: false,
}
beforeEach(() => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: settings },
  })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
  vi.mocked(updateSystemOptionsBatch).mockClear()
  vi.mocked(updateSystemOptionsBatch).mockResolvedValue({
    success: true,
    data: { count: 1 },
  } as never)
})

describe('PlazaSettingsSection banner', () => {
  it('shows saved values and previews light/dark images', () => {
    renderSection({ light: 'https://cdn.example.com/light.webp' })

    expect(
      (screen.getByLabelText('Light background image URL') as HTMLInputElement)
        .value
    ).toBe('https://cdn.example.com/light.webp')
    expect(
      (screen.getByLabelText('Dark background image URL') as HTMLInputElement)
        .value
    ).toBe('')
    // 深色留空时预览沿用浅色图，两个预览都拿到同一张图。
    const images = document.querySelectorAll('figure img')
    expect(images).toHaveLength(2)
    for (const image of images) {
      expect(image).toHaveAttribute('src', 'https://cdn.example.com/light.webp')
    }
  })

  it('previews the bundled aurora artwork when both fields are empty', () => {
    renderSection()
    const images = document.querySelectorAll('figure img')
    expect(images).toHaveLength(2)
    expect(images[0]).toHaveAttribute('src', '/plaza/banner-light.webp')
    expect(images[1]).toHaveAttribute('src', '/plaza/banner-dark.webp')
  })

  it('rejects a non-http URL and refuses to save it', async () => {
    const user = userEvent.setup()
    renderSection()

    await user.type(
      screen.getByLabelText('Light background image URL'),
      'ftp://cdn.example.com/light.webp'
    )

    expect(
      screen.getByText('Enter an http(s) image URL, or leave empty.')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    expect(updateSystemOptionsBatch).not.toHaveBeenCalled()
  })

  it('saves only the fields that changed, trimmed, in one batch', async () => {
    const user = userEvent.setup()
    renderSection({ light: 'https://cdn.example.com/old.webp' })

    const light = screen.getByLabelText('Light background image URL')
    await user.clear(light)
    await user.type(light, '  https://cdn.example.com/new.webp  ')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => {
      expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1)
    })
    expect(lastOptions()).toEqual({
      'console_setting.plaza_banner_light': 'https://cdn.example.com/new.webp',
    })
  })

  it('leaves the dark image untouched when only light is edited', async () => {
    const user = userEvent.setup()
    renderSection({
      light: 'https://cdn.example.com/light.webp',
      dark: 'https://cdn.example.com/dark.webp',
    })

    const light = screen.getByLabelText('Light background image URL')
    await user.clear(light)
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => {
      expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1)
    })
    expect(lastOptions()).toEqual({
      'console_setting.plaza_banner_light': '',
    })
  })

  it('restores the banner to the built-in artwork and saves empty URLs', async () => {
    const user = userEvent.setup()
    renderSection({
      light: 'https://cdn.example.com/light.webp',
      dark: 'https://cdn.example.com/dark.webp',
    })

    const reset = screen.getByRole('button', { name: 'Restore defaults' })
    expect(reset).toBeEnabled()
    await user.click(reset)

    expect(
      (screen.getByLabelText('Light background image URL') as HTMLInputElement)
        .value
    ).toBe('')
    expect(
      (screen.getByLabelText('Dark background image URL') as HTMLInputElement)
        .value
    ).toBe('')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => {
      expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1)
    })
    expect(lastOptions()).toEqual({
      'console_setting.plaza_banner_light': '',
      'console_setting.plaza_banner_dark': '',
    })
  })

  it('keeps restore disabled while the banner already uses the default', () => {
    renderSection()
    expect(
      screen.getByRole('button', { name: 'Restore defaults' })
    ).toBeDisabled()
  })
})

describe('PlazaSettingsSection offer display', () => {
  it('reflects the saved value and saves only the toggle', async () => {
    const user = userEvent.setup()
    renderSection({ hideOfferDisplay: true })

    const toggle = screen.getByRole('switch', { name: 'Hide offer display' })
    expect(toggle).toBeChecked()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()

    await user.click(toggle)
    expect(toggle).not.toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() =>
      expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1)
    )
    expect(lastOptions()).toEqual({
      'console_setting.plaza_hide_offer_display': false,
    })
    expect(api.put).not.toHaveBeenCalled()
  })

  it('turns the hide switch on for a site that still shows offers', async () => {
    const user = userEvent.setup()
    renderSection()

    const toggle = screen.getByRole('switch', { name: 'Hide offer display' })
    expect(toggle).not.toBeChecked()
    await user.click(toggle)
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() =>
      expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1)
    )
    expect(lastOptions()).toEqual({
      'console_setting.plaza_hide_offer_display': true,
    })
  })
})

describe('PlazaSettingsSection scenes', () => {
  it('saves a scene-only change without sending banner keys', async () => {
    const user = userEvent.setup()
    renderSection()

    const switches = screen.getAllByRole('switch', { name: 'Show scene' })
    await user.click(switches[0])
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith(
        '/api/models/scenes',
        expect.objectContaining({
          scenes: expect.any(Array),
          order: expect.any(Array),
        })
      )
    )
    expect(updateSystemOptionsBatch).not.toHaveBeenCalled()
    const saved = vi.mocked(api.put).mock.calls[0][1] as {
      scenes: unknown[]
      order: string[]
    }
    expect(saved.order).toContain('all')
    expect(saved.scenes).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'all', enabled: false }),
      ])
    )
    // 保存后表单回到干净状态，即使 props 还没重新取回也不会被旧值盖回去。
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it('saves banner edits and scene edits through their separate endpoints', async () => {
    const user = userEvent.setup()
    renderSection()

    await user.type(
      screen.getByLabelText('Dark background image URL'),
      'https://cdn.example.com/dark.webp'
    )
    const switches = screen.getAllByRole('switch', { name: 'Show scene' })
    await user.click(switches[0])
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => {
      expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1)
    })
    const options = lastOptions()
    expect(options['console_setting.plaza_banner_dark']).toBe(
      'https://cdn.example.com/dark.webp'
    )
    expect(options).not.toHaveProperty('console_setting.plaza_banner_light')
    expect(Object.keys(options)).toEqual(['console_setting.plaza_banner_dark'])
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith(
        '/api/models/scenes',
        expect.anything()
      )
    )
    const saved = vi.mocked(api.put).mock.calls[0][1] as { scenes: unknown[] }
    expect(saved.scenes).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'all', enabled: false }),
      ])
    )
  })

  it('retains edits made while the scene request is pending and sends them on the next save', async () => {
    const user = userEvent.setup()
    let finish!: () => void
    vi.mocked(api.put).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () => resolve({ data: { success: true } })
        })
    )
    renderSection()
    const switches = screen.getAllByRole('switch', { name: 'Show scene' })
    await user.click(switches[0])
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    expect(
      await screen.findByRole('button', { name: 'Saving...' })
    ).toBeDisabled()
    await user.click(switches[1])
    finish()
    const save = await screen.findByRole('button', { name: 'Save Changes' })
    expect(switches[1]).not.toBeChecked()
    expect(save).toBeEnabled()
    await user.click(save)
    expect(api.put).toHaveBeenLastCalledWith(
      '/api/models/scenes',
      expect.objectContaining({
        scenes: [
          expect.objectContaining({ enabled: false }),
          expect.objectContaining({ enabled: false }),
        ],
      })
    )
  })
  it('reports a rejected replacement and allows retry without losing the draft', async () => {
    const user = userEvent.setup()
    const error = vi.spyOn(toast, 'error')
    vi.mocked(api.put).mockResolvedValueOnce({
      data: { success: false, message: 'Scene save failed' },
    })
    renderSection()
    await user.click(screen.getAllByRole('switch', { name: 'Show scene' })[0])
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(error).toHaveBeenCalled())
    const retry = await screen.findByRole('button', { name: 'Save Changes' })
    expect(retry).toBeEnabled()
    await user.click(retry)
    await waitFor(() =>
      expect(screen.queryByText('Unsaved changes')).not.toBeInTheDocument()
    )
    expect(api.put).toHaveBeenCalledTimes(2)
  })

  it('blocks saving while a custom scene is invalid', async () => {
    const user = userEvent.setup()
    renderSection()

    await user.click(screen.getByRole('button', { name: 'Add scene' }))

    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    expect(
      screen.getAllByText(/Scene id must be 2-32 lowercase letters/).length
    ).toBeGreaterThan(0)
    expect(updateSystemOptionsBatch).not.toHaveBeenCalled()
  })
})

it('retries just the banner after saving scenes if the options request fails', async () => {
  const user = userEvent.setup()
  vi.mocked(updateSystemOptionsBatch).mockRejectedValueOnce(
    new Error('Banner save failed')
  )
  renderSection({ light: 'https://example.com/light.webp' })
  await user.clear(screen.getByLabelText('Light background image URL'))
  await user.click(screen.getAllByRole('switch', { name: 'Show scene' })[0])
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1))
  const retry = await screen.findByRole('button', { name: 'Save Changes' })
  await user.click(retry)
  await waitFor(() =>
    expect(screen.queryByText('Unsaved changes')).not.toBeInTheDocument()
  )
  expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(2)
  expect(api.put).toHaveBeenCalledTimes(1)
})

it('preserves banner input typed while the banner request is pending', async () => {
  const user = userEvent.setup()
  let finish!: () => void
  vi.mocked(updateSystemOptionsBatch).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = () => resolve({ success: true })
      })
  )
  renderSection({ light: 'https://example.com/light' })
  const light = screen.getByLabelText('Light background image URL')
  await user.type(light, '-saved')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))
  await screen.findByRole('button', { name: 'Saving...' })
  await user.type(light, '-local')
  finish()
  expect(
    await screen.findByRole('button', { name: 'Save Changes' })
  ).toBeEnabled()
  expect(light).toHaveValue('https://example.com/light-saved-local')
})

it('keeps lifecycle drafts through scans and resets only after a successful settings update', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { total_calls: 12, active_models: 3, updated_models: 2 },
    },
  })
  vi.mocked(api.get)
    .mockResolvedValueOnce({ data: { success: true, data: settings } })
    .mockResolvedValue({
      data: {
        success: true,
        data: { ...settings, tracking_ready: true, idle_scan_at: 1798112101 },
      },
    })
  renderSection()
  const input = await screen.findByLabelText(/New model badge/)
  expect(input).toHaveAttribute('placeholder', '14')
  expect(screen.getByText(/Never scanned/)).toBeVisible()
  const save = screen.getByRole('button', { name: 'Save' })
  expect(save).toBeDisabled()
  await user.clear(input)
  await user.type(input, '25')
  await user.selectOptions(
    screen.getByLabelText('Automatic retirement'),
    'recommend'
  )
  await user.click(screen.getByRole('button', { name: 'Scan now' }))
  expect(await screen.findByText('Ready')).toBeVisible()
  expect(
    await screen.findByText(/Calls 12 · Active models 3 · Updated 2/)
  ).toBeVisible()
  expect(input).toHaveValue(25)
  expect(api.post).toHaveBeenCalledWith(
    '/api/apiduo/admin/model-lifecycle/scan'
  )
  vi.mocked(api.put).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        ...settings,
        options: { ...defaults, new_days: 24, auto_retire_mode: 'recommend' },
      },
    },
  })
  expect(save).toBeEnabled()
  await user.click(save)
  await waitFor(() =>
    expect(screen.getByLabelText(/New model badge/)).toHaveValue(24)
  )
  expect(api.put).toHaveBeenCalledWith(
    '/api/apiduo/admin/model-lifecycle/settings',
    { ...defaults, new_days: 25, auto_retire_mode: 'recommend' }
  )
  expect(save).toBeDisabled()
  expect(updateSystemOptionsBatch).not.toHaveBeenCalled()
})

it('explains why a scan was skipped and rejects an urgent notice longer than the warning', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        total_calls: 0,
        active_models: 0,
        updated_models: 0,
        skipped: 'no_traffic',
      },
    },
  })
  const user = userEvent.setup()
  renderSection()
  await user.click(await screen.findByRole('button', { name: 'Scan now' }))
  expect(await screen.findByText(/No usage in the last 30 days/)).toBeVisible()
  const urgent = screen.getByLabelText(/Urgent notice/)
  await user.clear(urgent)
  await user.type(urgent, '31')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(
    await screen.findByText(
      'The urgent notice cannot exceed the retirement notice.'
    )
  ).toBeVisible()
  expect(api.put).not.toHaveBeenCalled()
})
