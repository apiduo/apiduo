import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { getUserSiteRemindPref, updateUserSiteRemindPref } from '../../api'
import { TokenPlanRemindSwitchCard } from '../token-plan-remind-switch-card'

vi.mock('../../api', () => ({
  getUserSiteRemindPref: vi.fn(),
  updateUserSiteRemindPref: vi.fn(),
}))

function renderCard() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <TokenPlanRemindSwitchCard />
    </QueryClientProvider>
  )
}

describe('TokenPlanRemindSwitchCard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })
  afterEach(() => {
    cleanup()
  })

  it('reads remind-pref with site_key=tokenplan and toggles via PUT', async () => {
    vi.mocked(getUserSiteRemindPref).mockResolvedValue({
      site_key: 'tokenplan',
      remind_enabled: true,
    })
    vi.mocked(updateUserSiteRemindPref).mockResolvedValue({
      site_key: 'tokenplan',
      remind_enabled: false,
    })

    renderCard()
    const sw = await screen.findByTestId('token-plan-remind-switch')
    await waitFor(() => expect(sw.getAttribute('aria-checked')).toBe('true'))
    expect(getUserSiteRemindPref).toHaveBeenCalledWith('tokenplan')

    fireEvent.click(sw)
    await waitFor(() => {
      expect(updateUserSiteRemindPref).toHaveBeenCalledWith('tokenplan', false)
    })
  })

  it('reflects disabled state from server', async () => {
    vi.mocked(getUserSiteRemindPref).mockResolvedValue({
      site_key: 'tokenplan',
      remind_enabled: false,
    })
    renderCard()
    const sw = await screen.findByTestId('token-plan-remind-switch')
    await waitFor(() => expect(sw.getAttribute('aria-checked')).toBe('false'))
  })
})
