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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  createCodingPlanToken,
  getCodingPlanSeats,
  getCodingPlanTokens,
  revokeCodingPlanToken,
  updateCodingPlanToken,
} from '../../api'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanToken,
} from '../../types'
import { CodingPlanTokensCard } from '../coding-plan-tokens-card'
import {
  makeToken,
  makeSubscription,
  makeSeat,
  seatList,
  teamSubscription,
} from './group-fixtures'

vi.mock('@/lib/copy-to-clipboard', () => ({
  copyToClipboard: vi.fn(),
}))

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return {
    ...actual,
    getCodingPlanSeats: vi.fn(),
    getCodingPlanTokens: vi.fn(),
    createCodingPlanToken: vi.fn(),
    updateCodingPlanToken: vi.fn(),
    revokeCodingPlanToken: vi.fn(),
  }
})

function renderCard(subscription: CodingPlanCurrentSubscription | null) {
  return renderCardWithSubscriptions(subscription ? [subscription] : [])
}

function renderCardWithSubscriptions(
  subscriptions: CodingPlanCurrentSubscription[],
  onOpenTab = vi.fn()
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <CodingPlanTokensCard
        subscriptions={subscriptions}
        onOpenTab={onOpenTab}
      />
    </QueryClientProvider>
  )
}

async function createTokenWithPlaintext(
  plaintext: string,
  existing: CodingPlanToken[] = []
) {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanTokens)
    .mockResolvedValueOnce(existing)
    .mockResolvedValue([makeToken(), ...existing])
  vi.mocked(createCodingPlanToken).mockResolvedValue(makeToken({ plaintext }))
  const card = renderCard(makeSubscription())
  await user.click(await screen.findByRole('button', { name: 'Create token' }))
  await user.type(await screen.findByLabelText('Token name'), 'Laptop')
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await screen.findByTestId('coding-plan-token-plaintext')
  return { user, card }
}

beforeEach(() => {
  vi.mocked(getCodingPlanSeats).mockReset()
  vi.mocked(getCodingPlanTokens).mockReset()
  vi.mocked(createCodingPlanToken).mockReset()
  vi.mocked(updateCodingPlanToken).mockReset()
  vi.mocked(revokeCodingPlanToken).mockReset()
  vi.mocked(copyToClipboard).mockReset()
})

describe('CodingPlanTokensCard', () => {
  it('requires an active subscription before creating tokens', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([makeToken()])
    renderCard(null)

    expect(
      await screen.findByText(
        'An active Token Plan subscription is required before creating tokens.'
      )
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Create token' })
    ).not.toBeInTheDocument()
    await user.click(
      await screen.findByRole('button', { name: 'Connect WorkBuddy' })
    )
    expect(
      screen.getByRole('button', { name: 'Create token and connect' })
    ).toBeDisabled()
  })

  it('creates a token and reveals the plaintext exactly once', async () => {
    const { user } = await createTokenWithPlaintext('sk-coding-plaintext-value')

    expect(createCodingPlanToken).toHaveBeenCalledWith({
      name: 'Laptop',
      subscription_id: 9,
    })
    expect(screen.getByTestId('coding-plan-token-plaintext')).toHaveTextContent(
      'sk-coding-plaintext-value'
    )
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByTestId('coding-plan-token-plaintext')).toBeNull()
  })

  it('offers WorkBuddy only on active rows and keeps suspended tokens resumable', async () => {
    vi.mocked(getCodingPlanTokens).mockResolvedValue([
      makeToken(),
      makeToken({ id: 8, name: 'Paused', status: 'suspended' }),
      makeToken({ id: 9, name: 'Old', status: 'revoked' }),
      makeToken({ id: 10, name: 'Past', status: 'expired' }),
    ])
    renderCard(makeSubscription())

    const active = await screen.findByRole('row', { name: /Laptop/ })
    const connect = { name: 'Connect WorkBuddy' }
    expect(within(active).getByRole('button', connect)).toBeVisible()
    expect(screen.getAllByRole('button', connect)).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Resume' })).toBeVisible()
  })

  it('offers WorkBuddy on active mobile cards but not suspended cards', async () => {
    const matchMedia = window.matchMedia
    vi.stubGlobal('matchMedia', (query: string) => {
      const media = matchMedia(query)
      return query === '(max-width: 640px)'
        ? { ...media, matches: true }
        : media
    })
    try {
      vi.mocked(getCodingPlanTokens).mockResolvedValue([
        makeToken(),
        makeToken({ id: 8, name: 'Paused', status: 'suspended' }),
      ])
      renderCard(makeSubscription())
      expect(
        await screen.findByRole('button', { name: 'Connect WorkBuddy' })
      ).toBeVisible()
      expect(screen.queryByRole('table')).toBeNull()
      expect(screen.getByRole('button', { name: 'Resume' })).toBeVisible()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('guides an existing token to creation without constructing a link from its prefix', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([makeToken()])
    renderCard(makeSubscription())
    const connect = await screen.findByRole('button', {
      name: 'Connect WorkBuddy',
    })
    connect.focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', {
      name: 'Connect WorkBuddy',
    })
    expect(dialog).toHaveAccessibleDescription('Laptop · sk-coding-abcdef…')
    expect(dialog).toHaveTextContent(
      'The plaintext token is only shown once at creation. Create a new token to build a WorkBuddy link that contains the key.'
    )
    expect(screen.queryByTestId('workbuddy-deeplink')).toBeNull()
    expect(screen.queryByTestId('workbuddy-copy-link')).toBeNull()
    await user.click(
      screen.getByRole('button', { name: 'Create token and connect' })
    )
    expect(await screen.findByLabelText('Token name')).toBeVisible()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(screen.getByRole('dialog')).toHaveAccessibleName('Create token')
  })

  it('copies the full WorkBuddy link from the creation dialog without changing the page URL', async () => {
    const location = window.location.href
    const plaintext = 'sk-coding-plaintext-value'
    const { user } = await createTokenWithPlaintext(plaintext)
    const anchor = screen.getByTestId<HTMLAnchorElement>('workbuddy-deeplink')
    expect(anchor).toBe(screen.getByRole('link', { name: 'Open in WorkBuddy' }))
    expect(anchor.href).toMatch(/^workbuddy:\/\/task\?/)
    expect(decodeURIComponent(anchor.href)).toContain(plaintext)
    expect(decodeURIComponent(anchor.href)).toContain(
      `${window.location.origin}/v1`
    )
    expect(
      screen.getByText(
        'The link contains your plaintext token. Do not forward it.'
      )
    ).toBeVisible()
    expect(
      screen.getByText(
        'The link only works when the WorkBuddy desktop app is installed.'
      )
    ).toBeVisible()
    const copy = screen.getByTestId('workbuddy-copy-link')
    expect(copy).toHaveAccessibleName('Copy deep link')
    vi.mocked(copyToClipboard).mockResolvedValue(true)
    const success = vi.spyOn(toast, 'success')
    try {
      await user.click(copy)
      expect(copyToClipboard).toHaveBeenCalledWith(anchor.href)
      expect(success).toHaveBeenCalledWith('Copied to clipboard')
      expect(window.location.href).toBe(location)
    } finally {
      success.mockRestore()
    }
  })

  it('builds the link from the admin-configured WorkBuddy templates', async ({
    onTestFinished,
  }) => {
    const plaintext = 'sk-coding-plaintext-value'
    const previous = useSystemConfigStore.getState().config
    onTestFinished(() => {
      useSystemConfigStore.setState({ config: previous })
    })
    useSystemConfigStore.getState().setConfig({
      surface: 'coding',
      codingPublicOrigin: 'https://gateway.example.org///',
      codingPlanWorkBuddyLink: {
        url_template:
          'workbuddy://task?action=start&skills=wb-models&prompt={prompt}&brand={label}',
        prompt_template: '网关：{base_url}\nKey：{key}\n胶囊：{label}',
      },
    })
    await createTokenWithPlaintext(plaintext)
    const anchor = screen.getByTestId<HTMLAnchorElement>('workbuddy-deeplink')
    const prompt = [
      '网关：https://gateway.example.org/v1',
      `Key：${plaintext}`,
      '胶囊：gateway',
    ].join('\n')
    expect(anchor.href).toBe(
      `workbuddy://task?action=start&skills=wb-models&prompt=${encodeURIComponent(prompt)}&brand=gateway`
    )
  })

  it('reopens the same link without showing the key, then removes the action on revocation', async () => {
    const plaintext = 'sk-coding-plaintext-value'
    const { user } = await createTokenWithPlaintext(plaintext)
    const href =
      screen.getByTestId<HTMLAnchorElement>('workbuddy-deeplink').href
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByTestId('workbuddy-deeplink')).toBeNull()
    await user.click(
      await screen.findByRole('button', { name: 'Connect WorkBuddy' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Connect WorkBuddy',
    })
    expect(dialog).toHaveAccessibleDescription('Laptop · sk-coding-abcdef…')
    expect(dialog).not.toHaveTextContent(plaintext)
    expect(
      within(dialog).getByRole('link', { name: 'Open in WorkBuddy' })
    ).toHaveAttribute('href', href)
    await user.click(within(dialog).getByRole('button', { name: 'Done' }))

    const revoked = makeToken({ status: 'revoked' })
    vi.mocked(revokeCodingPlanToken).mockResolvedValue(revoked)
    vi.mocked(getCodingPlanTokens).mockResolvedValue([revoked])
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(
      await screen.findByRole('menuitem', { name: 'Revoke token' })
    )
    await user.click(await screen.findByRole('button', { name: 'Revoke' }))
    expect(
      await screen.findByText('Revoked', { selector: 'span.cs-status' })
    ).toBeVisible()
    expect(revokeCodingPlanToken).toHaveBeenCalledWith(7)
    expect(
      screen.queryByRole('button', { name: 'Connect WorkBuddy' })
    ).toBeNull()
  })

  it('never reuses a new key for another active token with the same prefix', async () => {
    const { user } = await createTokenWithPlaintext(
      'sk-coding-plaintext-value',
      [makeToken({ id: 8, name: 'Other' })]
    )
    await user.click(screen.getByRole('button', { name: 'Done' }))
    const other = await screen.findByRole('row', { name: /Other/ })
    await user.click(
      within(other).getByRole('button', { name: 'Connect WorkBuddy' })
    )
    expect(screen.queryByTestId('workbuddy-deeplink')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('cannot reuse a WorkBuddy link after the token card unmounts', async () => {
    const { user, card } = await createTokenWithPlaintext(
      'sk-coding-plaintext-value'
    )
    card.unmount()
    renderCard(makeSubscription())
    await user.click(
      await screen.findByRole('button', { name: 'Connect WorkBuddy' })
    )
    expect(
      await screen.findByRole('button', { name: 'Create token and connect' })
    ).toBeVisible()
    expect(screen.queryByTestId('workbuddy-deeplink')).toBeNull()
  })

  it('reports a failed link copy without closing the dialog', async () => {
    const { user } = await createTokenWithPlaintext('sk-coding-plaintext-value')
    vi.mocked(copyToClipboard).mockResolvedValue(false)
    const error = vi.spyOn(toast, 'error')
    try {
      await user.click(screen.getByRole('button', { name: 'Copy deep link' }))
      expect(error).toHaveBeenCalledWith('Copy failed')
      expect(
        screen.getByRole('link', { name: 'Open in WorkBuddy' })
      ).toBeVisible()
    } finally {
      error.mockRestore()
    }
  })

  it('warns instead of offering an oversized WorkBuddy link', async () => {
    await createTokenWithPlaintext('k'.repeat(9000))
    expect(screen.getByRole('alert')).toHaveTextContent(
      'The prompt exceeds the 8000 character limit.'
    )
    expect(screen.queryByTestId('workbuddy-deeplink')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Copy deep link' })
    ).toBeDisabled()
  })

  it('warns when the expanded deep link URL exceeds 16384 characters', async () => {
    // 4000 个 emoji 的提示词未超过 8000 码点，但编码后 URL 会超过 16K。
    await createTokenWithPlaintext('🔥'.repeat(4000))
    expect(screen.getByRole('alert')).toHaveTextContent(
      'The deep link exceeds the 16384 character limit.'
    )
    expect(screen.queryByTestId('workbuddy-deeplink')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Copy deep link' })
    ).toBeDisabled()
  })

  it('keeps token creation to a single name field without protocol choices', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(makeToken())
    renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    expect(screen.queryByText('Allowed protocols')).not.toBeInTheDocument()

    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 9,
      })
    )
  })

  it('rejects an empty name before calling the API', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    expect(
      screen.getByText('Coding Plan token name cannot be empty')
    ).toBeInTheDocument()
    expect(createCodingPlanToken).not.toHaveBeenCalled()
  })

  it('lists tokens with status and suspends, resumes and revokes them', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([
      makeToken(),
      makeToken({
        id: 8,
        name: 'Old',
        status: 'revoked',
        token_prefix: 'sk-coding-zzzzzz',
      }),
    ])
    vi.mocked(updateCodingPlanToken).mockResolvedValue(
      makeToken({ status: 'suspended' })
    )
    vi.mocked(revokeCodingPlanToken).mockResolvedValue(
      makeToken({ status: 'revoked' })
    )
    renderCard(makeSubscription())

    expect(await screen.findByText('sk-coding-abcdef…')).toBeInTheDocument()
    expect(
      screen.getByText('Active', { selector: 'span.cs-status' })
    ).toBeInTheDocument()
    expect(
      screen.getByText('Revoked', { selector: 'span.cs-status' })
    ).toBeInTheDocument()
    // 已吊销的令牌没有操作按钮，只剩活跃那条有。
    expect(screen.getAllByRole('button', { name: 'Suspend' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Edit' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: 'Open menu' })).toHaveLength(1)

    await user.click(screen.getByRole('button', { name: 'Suspend' }))
    await waitFor(() =>
      expect(updateCodingPlanToken).toHaveBeenCalledWith(7, {
        status: 'suspended',
      })
    )

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(
      await screen.findByRole('menuitem', { name: 'Revoke token' })
    )
    const confirmButton = await screen.findByRole('button', {
      name: 'Revoke',
    })
    await user.click(confirmButton)
    await waitFor(() => expect(revokeCodingPlanToken).toHaveBeenCalledWith(7))
  })

  it('keeps unique subscription options in key order including historical subscriptions', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([
      makeToken({
        id: 8,
        name: 'Historical',
        user_subscription_id: 23,
        status: 'revoked',
      }),
      makeToken(),
      makeToken({ id: 10, name: 'Another' }),
    ])
    renderCard(makeSubscription())
    const select = await screen.findByLabelText('Subscription')
    expect(
      Array.from(
        select.querySelectorAll('option'),
        (option) => option.textContent
      )
    ).toEqual(['All subscriptions', '#23', 'Pro · #9'])
    await user.selectOptions(select, '23')
    expect(screen.getByText('Historical')).toBeVisible()
    expect(screen.queryByText('Laptop')).toBeNull()
    expect(screen.queryByText('Another')).toBeNull()
  })

  it('filters tokens by keyword and status, then clears filters', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([
      makeToken(),
      makeToken({
        id: 8,
        name: 'Old',
        status: 'revoked',
        token_prefix: 'sk-coding-zzzzzz',
      }),
    ])
    renderCard(makeSubscription())

    expect(await screen.findByText('sk-coding-abcdef…')).toBeInTheDocument()
    const search = screen.getByRole('textbox', { name: 'Search tokens' })
    await user.type(search, 'zzzz')
    expect(screen.queryByText('sk-coding-abcdef…')).not.toBeInTheDocument()
    expect(screen.getByText('sk-coding-zzzzzz…')).toBeInTheDocument()

    await user.clear(search)
    await user.selectOptions(screen.getByLabelText('Status'), 'active')
    expect(screen.getByText('sk-coding-abcdef…')).toBeInTheDocument()
    expect(screen.queryByText('sk-coding-zzzzzz…')).not.toBeInTheDocument()

    await user.selectOptions(screen.getByLabelText('Status'), 'suspended')
    expect(screen.getByText('No tokens match')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await screen.findByText('sk-coding-zzzzzz…')).toBeInTheDocument()
  })

  it('copies the token prefix and shows the one-time visibility note', async () => {
    const user = userEvent.setup()
    vi.mocked(copyToClipboard).mockResolvedValue(true)
    vi.mocked(getCodingPlanTokens).mockResolvedValue([makeToken()])
    renderCard(makeSubscription())

    await user.click(await screen.findByRole('button', { name: 'Copy prefix' }))
    await waitFor(() =>
      expect(copyToClipboard).toHaveBeenCalledWith('sk-coding-abcdef')
    )
    await user.click(
      screen.getByRole('button', {
        name: 'Token prefix: sk-coding-abcdef',
      })
    )
    expect(
      await screen.findByText(
        'The full token is shown only once at creation and cannot be retrieved again.'
      )
    ).toBeInTheDocument()
  })

  it('edits a token name and sends the expiry alongside it', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([makeToken()])
    vi.mocked(updateCodingPlanToken).mockResolvedValue(
      makeToken({ name: 'Desktop' })
    )
    renderCard(makeSubscription())

    await user.click(await screen.findByRole('button', { name: 'Edit' }))
    expect(await screen.findByText('Edit token')).toBeInTheDocument()
    const nameInput = screen.getByLabelText('Token name')
    await user.clear(nameInput)
    await user.type(nameInput, 'Desktop')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(updateCodingPlanToken).toHaveBeenCalledWith(7, {
        name: 'Desktop',
        expires_at: 0,
      })
    )
  })

  it('lets the user pick which active subscription a token binds to', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(
      makeToken({ user_subscription_id: 12 })
    )
    const first = makeSubscription()
    const second = makeSubscription({
      user_subscription_id: 12,
      plan_id: 2,
      plan_title: 'Max',
      coding_protocols: ['/v1/messages'],
    })
    renderCardWithSubscriptions([first, second])

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    const picker = await screen.findByLabelText('Subscription')
    await user.selectOptions(picker, '12')
    expect(
      screen.getByRole('option', { name: 'Max · #12' })
    ).toBeInTheDocument()

    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 12,
      })
    )
  })

  it('themes the create dialog per surface (portal inherits nothing)', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    const first = renderCard(makeSubscription())

    await user.click(
      await screen.findByRole('button', { name: 'Create token' })
    )
    const plainDialog = document.querySelector('[data-slot="dialog-content"]')
    expect(plainDialog).not.toBeNull()
    expect(plainDialog?.className).not.toContain('cs-surface')
    first.unmount()

    useSystemConfigStore.getState().setConfig({ surface: 'coding' })
    try {
      renderCard(makeSubscription())
      await user.click(
        await screen.findByRole('button', { name: 'Create token' })
      )
      const neonDialog = document.querySelector('[data-slot="dialog-content"]')
      expect(neonDialog?.className).toContain('cs-surface')
    } finally {
      useSystemConfigStore.getState().setConfig({ surface: 'full' })
    }
  })
})

describe('Team tokens', () => {
  beforeEach(() => {
    vi.mocked(getCodingPlanTokens).mockResolvedValue([])
    vi.mocked(createCodingPlanToken).mockResolvedValue(makeToken())
  })
  it('only accepts a selected active group in the target subscription', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanSeats).mockResolvedValue(
      seatList([
        makeSeat(),
        makeSeat({ id: 5, status: 'archived', name: 'Closed' }),
        makeSeat({ id: 4, status: 'suspended', name: 'Paused' }),
        makeSeat({ id: 8, user_subscription_id: 8, name: 'Other' }),
      ])
    )
    renderCard(teamSubscription)
    expect(getCodingPlanSeats).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    await screen.findByRole('option', { name: 'Frontend' })
    expect(getCodingPlanSeats).toHaveBeenCalledWith(9)
    expect(screen.getAllByRole('option')).toHaveLength(2)
    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    expect(screen.getByText('Please select a key group')).toBeInTheDocument()
    expect(createCodingPlanToken).not.toHaveBeenCalled()
    await user.selectOptions(screen.getByLabelText('Key group'), '11')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 9,
        seat_id: 11,
      })
    )
  })
  it('closes creation and opens Team when no groups are available', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanSeats).mockResolvedValue(seatList([]))
    const onOpenTab = vi.fn()
    renderCardWithSubscriptions([teamSubscription], onOpenTab)
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    expect(
      await screen.findByText('Create a group on the Key groups page first.')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Confirm' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Go to key groups' }))
    expect(onOpenTab).toHaveBeenCalledWith('team')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
  })
  it('blocks failed group loading and omits group binding after switching to personal', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanSeats).mockRejectedValue(new Error('offline'))
    renderCardWithSubscriptions([
      teamSubscription,
      makeSubscription({ user_subscription_id: 12 }),
    ])
    await user.click(screen.getByRole('button', { name: 'Create token' }))
    await screen.findByText('Failed to load key groups')
    expect(screen.getByRole('button', { name: 'Confirm' })).toBeDisabled()
    await user.selectOptions(screen.getByLabelText('Subscription'), '12')
    expect(screen.queryByLabelText('Key group')).toBeNull()
    await user.type(screen.getByLabelText('Token name'), 'CI')
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(createCodingPlanToken).toHaveBeenCalledWith({
        name: 'CI',
        subscription_id: 12,
      })
    )
  })
  it('shows a group column and filters historical tokens by group ID', async () => {
    const user = userEvent.setup()
    vi.mocked(getCodingPlanTokens).mockResolvedValue([
      makeToken({ seat_id: 11, seat_name: 'Frontend' }),
      makeToken({ id: 8, name: 'Desk', seat_id: 12 }),
      makeToken({ id: 9, name: 'Personal' }),
    ])
    renderCard(makeSubscription())
    expect(
      await screen.findByRole('columnheader', { name: 'Key group' })
    ).toBeVisible()
    expect(screen.getByRole('cell', { name: '#12' })).toBeVisible()
    await user.selectOptions(screen.getByLabelText('Key group'), '11')
    expect(screen.queryByText('Desk')).toBeNull()
    expect(screen.getByText('Laptop')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Reset' }))
    expect(screen.getByText('Desk')).toBeVisible()
  })
})
