import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { updateSystemOptionsBatch } from '@/features/system-settings/api-apiduo-batch'

import { PlazaSettingsSection } from '../plaza-settings-section'

vi.mock('@/features/system-settings/api-apiduo-batch', () => ({
  updateSystemOptionsBatch: vi.fn(),
}))

type RenderOptions = {
  scenes?: string
  light?: string
  dark?: string
}

function renderSection(options: RenderOptions = {}) {
  const { scenes = '[]', light = '', dark = '' } = options
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <PlazaSettingsSection
        scenes={scenes}
        bannerLight={light}
        bannerDark={dark}
      />
    </QueryClientProvider>
  )
}

function lastOptions() {
  const call = vi.mocked(updateSystemOptionsBatch).mock.calls.at(-1)
  if (!call) throw new Error('updateSystemOptionsBatch was not called')
  return call[0].options as Record<string, string>
}

beforeEach(() => {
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

describe('PlazaSettingsSection scenes', () => {
  it('saves a scene-only change without sending banner keys', async () => {
    const user = userEvent.setup()
    renderSection()

    const switches = screen.getAllByRole('switch', { name: 'Show scene' })
    await user.click(switches[0])
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => {
      expect(updateSystemOptionsBatch).toHaveBeenCalledTimes(1)
    })
    const options = lastOptions()
    expect(Object.keys(options)).toEqual(['console_setting.plaza_scenes'])
    const saved = JSON.parse(options['console_setting.plaza_scenes'])
    expect(saved.scenes).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'all', enabled: false }),
      ])
    )
    // 保存后表单回到干净状态，即使 props 还没重新取回也不会被旧值盖回去。
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it('saves banner edits and scene edits together in one batch', async () => {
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
    const saved = JSON.parse(options['console_setting.plaza_scenes'])
    expect(saved.scenes).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'all', enabled: false }),
      ])
    )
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
