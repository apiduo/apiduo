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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { formatQuota } from '@/lib/format'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  archiveCodingPlanSeat,
  createCodingPlanSeat,
  getCodingPlanSeats,
  getCodingPlanTokens,
  resumeCodingPlanSeat,
  suspendCodingPlanSeat,
  updateCodingPlanSeat,
} from '../../api'
import { CodingPlanTeamPage } from '../coding-plan-team-page'
import {
  makeSeat,
  makeSubscription,
  makeToken,
  seatList,
  teamSubscription,
} from './group-fixtures'

vi.mock('../../api', async (original) => ({
  ...(await original<typeof import('../../api')>()),
  getCodingPlanSeats: vi.fn(),
  getCodingPlanTokens: vi.fn(),
  createCodingPlanSeat: vi.fn(),
  updateCodingPlanSeat: vi.fn(),
  suspendCodingPlanSeat: vi.fn(),
  resumeCodingPlanSeat: vi.fn(),
  archiveCodingPlanSeat: vi.fn(),
}))

function renderTeam(subscriptions = [teamSubscription]) {
  const onOpenTab = vi.fn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <CodingPlanTeamPage subscriptions={subscriptions} onOpenTab={onOpenTab} />
    </QueryClientProvider>
  )
  return onOpenTab
}
beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(getCodingPlanSeats).mockResolvedValue(seatList())
  vi.mocked(getCodingPlanTokens).mockResolvedValue([
    makeToken({ seat_id: 11 }),
    makeToken({
      id: 8,
      seat_id: 11,
      user_subscription_id: 15,
      name: 'Wrong subscription',
    }),
  ])
  vi.mocked(createCodingPlanSeat).mockResolvedValue(makeSeat())
})
afterEach(() =>
  useSystemConfigStore
    .getState()
    .setConfig({ surface: 'full', codingPlanCurrency: { mode: 'inherit' } })
)

it('offers plans without requesting group data for individual subscriptions', async () => {
  const user = userEvent.setup()
  const open = renderTeam([makeSubscription()])
  await user.click(screen.getByRole('button', { name: 'View plans & renewal' }))
  expect(open).toHaveBeenCalledWith('plans')
  expect(getCodingPlanSeats).not.toHaveBeenCalled()
  expect(getCodingPlanTokens).not.toHaveBeenCalled()
})

it('shows subscription totals, masked keys and read-only archived groups', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSeats).mockResolvedValue({
    ...seatList([
      makeSeat(),
      makeSeat({ id: 7, status: 'archived', name: 'Closed' }),
    ]),
    used_seat_slots: 4,
  })
  const open = renderTeam()
  expect(await screen.findByText('Studio · #9')).toBeVisible()
  expect(screen.getByText('4 / 4')).toBeVisible()
  expect(screen.getByText('3')).toBeVisible()
  expect(screen.getByText('12')).toBeVisible()
  expect(screen.queryByText(/Per-group concurrency limit/)).toBeNull()
  expect(screen.getByRole('heading', { name: 'Closed' })).toBeVisible()
  expect(screen.getByText('Archived')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Create group' })).toBeDisabled()
  expect(screen.getByText('Group limit reached')).toBeVisible()
  expect(screen.getAllByRole('button', { name: 'Edit' })).toHaveLength(1)
  expect(screen.getAllByRole('button', { name: 'Archive' })).toHaveLength(1)
  expect(await screen.findByText('sk-coding-abcdef…')).toBeVisible()
  expect(screen.queryByText('Wrong subscription')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Manage tokens' }))
  expect(open).toHaveBeenCalledWith('tokens')
})

it('shares account keys when switching subscriptions and only shows the selected group keys', async () => {
  const user = userEvent.setup()
  renderTeam([
    teamSubscription,
    { ...teamSubscription, user_subscription_id: 15 },
  ])
  expect(await screen.findByText('Laptop')).toBeVisible()
  await user.selectOptions(screen.getByLabelText('Subscription'), '15')
  expect(await screen.findByText('Wrong subscription')).toBeVisible()
  expect(screen.queryByText('Laptop')).toBeNull()
  expect(getCodingPlanTokens).toHaveBeenCalledTimes(1)
})

it('rejects zero and submits a positive soft target as integer quota', async () => {
  const user = userEvent.setup()
  renderTeam()
  await user.click(await screen.findByRole('button', { name: 'Create group' }))
  await user.type(screen.getByLabelText('Group name'), ' API ')
  await user.selectOptions(screen.getByLabelText('Purpose'), 'service')
  await user.selectOptions(screen.getByLabelText('Budget mode'), 'soft')
  const input = screen.getByLabelText(/Cycle budget target/)
  await user.type(input, '0')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(
    await screen.findByText('Budget target must be greater than 0')
  ).toBeVisible()
  expect(createCodingPlanSeat).not.toHaveBeenCalled()
  await user.clear(input)
  await user.type(input, '2.5')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(createCodingPlanSeat).toHaveBeenCalledWith(9, {
      name: 'API',
      note: '',
      kind: 'service',
      budget_mode: 'soft',
      budget_quota: 1250000,
      concurrency_limit: 0,
    })
  )
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

it('defaults to personal and sends zero quota for shared mode', async () => {
  const user = userEvent.setup()
  renderTeam()
  await user.click(await screen.findByRole('button', { name: 'Create group' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(
    await screen.findByText('Enter a group name of 1 to 64 characters.')
  ).toBeVisible()
  await user.type(screen.getByLabelText('Group name'), 'Data')
  await user.type(screen.getByLabelText('Note'), 'Test')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(createCodingPlanSeat).toHaveBeenCalledWith(9, {
      name: 'Data',
      note: 'Test',
      kind: 'personal',
      budget_mode: 'shared',
      budget_quota: 0,
      concurrency_limit: 0,
    })
  )
})

it('shows the inherited limit and submits a valid numeric override only after correction', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSeats).mockResolvedValue({
    ...seatList([makeSeat({ effective_concurrency_limit: 3 })]),
    coding_seat_concurrency_limit: 3,
  })
  renderTeam([{ ...teamSubscription, coding_concurrency_limit: 1000 }])
  expect(
    await screen.findByText('Per-group concurrency limit: 3')
  ).toBeVisible()
  expect(screen.getByText('Concurrency 0 / 3')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Create group' }))
  await user.type(screen.getByLabelText('Group name'), 'Build')
  const limit = screen.getByRole('textbox', { name: 'Concurrency limit' })
  expect(limit).toHaveValue('0')
  expect(limit).toHaveAccessibleDescription(
    /0 = inherit the subscription limit.*Inherited limit: 3/
  )
  const save = screen.getByRole('button', { name: 'Save' })
  for (const value of ['-1', '1.5', '1001', '1e2', 'abc']) {
    fireEvent.change(limit, { target: { value } })
    await user.click(save)
    await waitFor(() => expect(limit).toHaveFocus())
    expect(limit).toHaveAttribute('aria-invalid', 'true')
    expect(limit).toHaveAccessibleDescription(
      /Concurrency limit must be an integer between 0 and 1000/
    )
    expect(createCodingPlanSeat).not.toHaveBeenCalled()
  }
  fireEvent.change(limit, { target: { value: ' 1000 ' } })
  await user.click(save)
  await waitFor(() =>
    expect(createCodingPlanSeat).toHaveBeenCalledWith(
      9,
      expect.objectContaining({ concurrency_limit: 1000 })
    )
  )
})

it.each([
  ['Group name', 'Ops', { name: 'Ops' }],
  ['Note', 'Shared', { note: 'Shared' }],
  ['Cycle budget target (USD)', '2', { budget_quota: 1000000 }],
  ['Concurrency limit', '5', { concurrency_limit: 5 }],
])(
  'patches only %s with a historical limit above the subscription cap',
  async (label, value, patch) => {
    const user = userEvent.setup()
    const seat = makeSeat({
      concurrency_limit: 6,
      effective_concurrency_limit: 3,
    })
    vi.mocked(getCodingPlanSeats).mockResolvedValue(seatList([seat]))
    vi.mocked(updateCodingPlanSeat).mockResolvedValue(seat)
    renderTeam([{ ...teamSubscription, coding_concurrency_limit: 3 }])
    await user.click(await screen.findByRole('button', { name: 'Edit' }))
    expect(screen.getByLabelText('Concurrency limit')).toHaveValue('6')
    const input = screen.getByLabelText(label)
    await user.clear(input)
    await user.type(input, value)
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(updateCodingPlanSeat).toHaveBeenCalledWith(9, 11, {
        ...patch,
        expected_version: 3,
      })
    )
  }
)

it('restores inheritance by explicitly patching a cleared group limit to zero', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSeats).mockResolvedValue(
    seatList([
      makeSeat({ concurrency_limit: 2, effective_concurrency_limit: 2 }),
    ])
  )
  vi.mocked(updateCodingPlanSeat).mockResolvedValue(makeSeat())
  renderTeam()
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const limit = screen.getByRole('textbox', { name: 'Concurrency limit' })
  expect(limit).toHaveValue('2')
  expect(limit).toHaveAccessibleDescription('0 = no separate limit')
  await user.clear(limit)
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(updateCodingPlanSeat).toHaveBeenCalledWith(
      9,
      11,
      expect.objectContaining({ concurrency_limit: 0, expected_version: 3 })
    )
  )
})

it('edits in the configured currency below usage, preserves version and reports conflict', async () => {
  useSystemConfigStore.getState().setConfig({
    surface: 'coding',
    codingPlanCurrency: { mode: 'CNY', rate: 7 },
  })
  vi.mocked(updateCodingPlanSeat).mockRejectedValue(
    new Error('version conflict')
  )
  const user = userEvent.setup()
  renderTeam()
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  expect(screen.getByRole('dialog')).toHaveClass('cs-surface', 'cs-dialog')
  expect(screen.queryByLabelText('Purpose')).toBeNull()
  const input = screen.getByLabelText('Cycle budget target (CNY)')
  expect(input).toHaveValue(70)
  await user.clear(input)
  await user.type(input, '7')
  const limit = screen.getByLabelText('Concurrency limit')
  await user.clear(limit)
  await user.type(limit, '3')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByText(/close and reopen/)
  expect(updateCodingPlanSeat).toHaveBeenCalledWith(9, 11, {
    budget_quota: 500000,
    concurrency_limit: 3,
    expected_version: 3,
  })
})

it('refreshes after suspend and resume, then requires confirmation before archive', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSeats)
    .mockResolvedValueOnce(seatList())
    .mockResolvedValueOnce(seatList([makeSeat({ status: 'suspended' })]))
  vi.mocked(suspendCodingPlanSeat).mockResolvedValue(
    makeSeat({ status: 'suspended' })
  )
  vi.mocked(resumeCodingPlanSeat).mockResolvedValue(makeSeat())
  vi.mocked(archiveCodingPlanSeat).mockResolvedValue(
    makeSeat({ status: 'archived' })
  )
  renderTeam()
  await user.click(await screen.findByRole('button', { name: 'Suspend' }))
  await user.click(await screen.findByRole('button', { name: 'Resume' }))
  await screen.findByRole('button', { name: 'Suspend' })
  expect(suspendCodingPlanSeat).toHaveBeenCalledWith(9, 11)
  expect(resumeCodingPlanSeat).toHaveBeenCalledWith(9, 11)
  await user.click(screen.getByRole('button', { name: 'Archive' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog).toHaveTextContent(
    'All keys in this group are revoked immediately.'
  )
  expect(archiveCodingPlanSeat).not.toHaveBeenCalled()
  await user.click(within(dialog).getByRole('button', { name: 'Archive' }))
  await waitFor(() => expect(archiveCodingPlanSeat).toHaveBeenCalledWith(9, 11))
})

it('includes in-flight quota in the amount and progress of an enforced budget', async () => {
  vi.mocked(getCodingPlanSeats).mockResolvedValue(
    seatList([
      makeSeat({
        budget_mode: 'enforced',
        budget_quota: 5000000,
        used_quota: 3000000,
        reserved_quota: 2000000,
        occupied_quota: 5000000,
      }),
    ])
  )
  renderTeam()
  const bar = await screen.findByRole('progressbar', {
    name: 'Enforced budget',
  })
  expect(bar).toHaveAttribute('aria-valuenow', '100')
  expect(bar).toHaveAttribute(
    'aria-valuetext',
    'This cycle · 100% · Target reached'
  )
  expect(screen.getByRole('article')).toHaveTextContent(
    `${formatQuota(5000000)} / ${formatQuota(5000000)} · In flight ${formatQuota(2000000)}`
  )
})

it.each([
  [0, 'On track'],
  [79, 'On track'],
  [80, 'Approaching target'],
  [95, 'Near target'],
  [100, 'Target reached'],
  [105, 'Over target'],
] as const)(
  'shows the correct cycle status at %i percent and excludes shared groups',
  async (percent, status) => {
    vi.mocked(getCodingPlanSeats).mockResolvedValue(
      seatList([
        makeSeat({ budget_quota: 100, used_quota: percent }),
        makeSeat({
          id: 12,
          budget_mode: 'shared',
          budget_quota: 0,
          name: 'Other',
        }),
      ])
    )
    renderTeam()
    const bar = await screen.findByRole('progressbar')
    expect(bar).toHaveAccessibleName('Reminder target')
    expect(bar).toHaveAttribute(
      'aria-valuetext',
      expect.stringContaining(`${percent}% · ${status}`)
    )
    expect(screen.getByText(new RegExp(status))).toBeVisible()
    expect(screen.queryByText(/In flight/)).toBeNull()
    expect(
      screen.queryByText('Usage data is temporarily unavailable')
    ).toBeNull()
  }
)

it.each([
  [false, true],
  [true, false],
])(
  'keeps management available without false usage for list=%s and seat=%s',
  async (list, seat) => {
    vi.mocked(getCodingPlanSeats).mockResolvedValue({
      ...seatList([makeSeat({ usage_available: seat, used_quota: 0 })]),
      usage_available: list,
    })
    renderTeam()
    await screen.findByText('Frontend')
    expect(
      screen.getByText('Usage data is temporarily unavailable')
    ).toBeVisible()
    expect(screen.queryByRole('progressbar')).toBeNull()
    expect(screen.getByRole('article')).not.toHaveTextContent(formatQuota(0))
    expect(screen.queryByText(/In flight/)).toBeNull()
    expect(screen.getByRole('button', { name: 'Edit' })).toBeEnabled()
  }
)

it('distinguishes an effective group limit from no separate limit', async () => {
  vi.mocked(getCodingPlanSeats).mockResolvedValue(
    seatList([
      makeSeat({
        concurrency_limit: 5,
        effective_concurrency_limit: 5,
        active_concurrency: 2,
      }),
      makeSeat({ id: 12, name: 'Backend' }),
    ])
  )
  renderTeam([{ ...teamSubscription, coding_concurrency_limit: 8 }])
  expect(await screen.findByText('Concurrency 2 / 5')).toBeVisible()
  expect(screen.getByText('Concurrency · No separate limit')).toBeVisible()
})

it.each([
  [false, true],
  [true, false],
])(
  'hides unavailable concurrency without hiding budget usage for list=%s and seat=%s',
  async (list, seat) => {
    vi.mocked(getCodingPlanSeats).mockResolvedValue({
      ...seatList([
        makeSeat({
          effective_concurrency_limit: 3,
          concurrency_available: seat,
        }),
      ]),
      coding_seat_concurrency_limit: 3,
      concurrency_available: list,
    })
    renderTeam()
    expect(await screen.findByText('Concurrency · Unavailable')).toBeVisible()
    expect(screen.queryByText('Concurrency 0 / 3')).toBeNull()
    expect(screen.getByRole('progressbar')).toBeVisible()
  }
)

it('translates a 429 relay error that only provides a group concurrency code', async () => {
  vi.mocked(getCodingPlanSeats).mockRejectedValueOnce({
    response: {
      status: 429,
      data: { error: { code: 'coding_seat_concurrency_exhausted' } },
    },
  })
  renderTeam()
  expect(
    await screen.findByText('Coding Plan seat concurrency limit reached')
  ).toBeVisible()
})

it('retries a failed group query without displaying an empty group list', async () => {
  vi.mocked(getCodingPlanSeats).mockRejectedValueOnce({
    response: { status: 403, data: { code: 'coding_seat_budget_exhausted' } },
  })
  renderTeam()
  expect(await screen.findByText('Failed to load key groups')).toBeVisible()
  expect(screen.queryByText('Groups used')).toBeNull()
  expect(screen.getByText('Coding Plan seat budget exhausted')).toBeVisible()
  await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Frontend')).toBeVisible()
})

it('honors unavailable usage returned by a write until fresh group data arrives', async () => {
  const user = userEvent.setup()
  let finish!: (list: ReturnType<typeof seatList>) => void
  vi.mocked(getCodingPlanSeats)
    .mockResolvedValueOnce(seatList())
    .mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve
      })
    )
  vi.mocked(suspendCodingPlanSeat).mockResolvedValue(
    makeSeat({ status: 'suspended', usage_available: false, used_quota: 0 })
  )
  renderTeam()
  await user.click(await screen.findByRole('button', { name: 'Suspend' }))
  expect(
    await screen.findByText('Usage data is temporarily unavailable')
  ).toBeVisible()
  expect(screen.queryByRole('progressbar')).toBeNull()
  finish(seatList([makeSeat({ status: 'suspended', used_quota: 0 })]))
  expect(await screen.findByRole('progressbar')).toHaveAttribute(
    'aria-valuenow',
    '0'
  )
})

it('loads and validates an enforced budget before saving the group version and quota', async () => {
  const user = userEvent.setup()
  const seat = makeSeat({ budget_mode: 'enforced' })
  vi.mocked(getCodingPlanSeats).mockResolvedValue(seatList([seat]))
  vi.mocked(updateCodingPlanSeat).mockResolvedValue(seat)
  renderTeam()
  expect(
    await screen.findByRole('progressbar', { name: 'Enforced budget' })
  ).toHaveAttribute('aria-valuenow', '90')
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  expect(screen.getByLabelText('Budget mode')).toHaveValue('enforced')
  expect(screen.getByRole('dialog')).toHaveTextContent(
    /New requests.*rejected.*in progress/i
  )
  const amount = screen.getByLabelText(/Enforced budget \(/)
  expect(amount).toHaveValue(10)
  await user.clear(amount)
  await user.type(amount, '0')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(
    await screen.findByText('Budget target must be greater than 0')
  ).toBeVisible()
  expect(updateCodingPlanSeat).not.toHaveBeenCalled()
  await user.type(amount, '2')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(updateCodingPlanSeat).toHaveBeenCalledWith(9, 11, {
      expected_version: 3,
      budget_quota: 1000000,
    })
  )
})

it('validates group names and notes by Unicode code point before creating an enforced group', async () => {
  const user = userEvent.setup()
  renderTeam()
  await user.click(await screen.findByRole('button', { name: 'Create group' }))
  const name = screen.getByLabelText('Group name')
  const note = screen.getByLabelText('Note')
  expect(note).not.toHaveAttribute('maxlength')
  await user.selectOptions(screen.getByLabelText('Budget mode'), 'enforced')
  await user.type(screen.getByLabelText(/Enforced budget \(/), '1')
  fireEvent.change(name, { target: { value: '😀'.repeat(65) } })
  fireEvent.change(note, { target: { value: '😀'.repeat(256) } })
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(
    await screen.findByText('Enter a group name of 1 to 64 characters.')
  ).toBeVisible()
  expect(note).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByText('Note must be 255 characters or fewer')).toBeVisible()
  expect(createCodingPlanSeat).not.toHaveBeenCalled()
  fireEvent.change(name, { target: { value: '😀'.repeat(64) } })
  fireEvent.change(note, { target: { value: '😀'.repeat(255) } })
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(createCodingPlanSeat).toHaveBeenCalledWith(9, {
      name: '😀'.repeat(64),
      note: '😀'.repeat(255),
      kind: 'personal',
      budget_mode: 'enforced',
      budget_quota: 500000,
      concurrency_limit: 0,
    })
  )
})
