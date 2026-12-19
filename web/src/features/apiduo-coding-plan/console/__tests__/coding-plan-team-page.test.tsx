import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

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
  vi.mocked(getCodingPlanSeats).mockResolvedValue(
    seatList([
      makeSeat(),
      makeSeat({ id: 5, kind: 'legacy', name: 'Original' }),
    ])
  )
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

it('shows subscription totals, masked keys and read-only legacy and archived groups', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSeats).mockResolvedValue({
    ...seatList([
      makeSeat(),
      makeSeat({ id: 5, kind: 'legacy', name: 'Original' }),
      makeSeat({ id: 7, status: 'archived', name: 'Closed' }),
    ]),
    used_seat_slots: 4,
  })
  const open = renderTeam()
  expect(await screen.findByText('Studio · #9')).toBeVisible()
  expect(screen.getByText('4 / 4')).toBeVisible()
  expect(screen.getByText('3')).toBeVisible()
  expect(screen.getByText('12')).toBeVisible()
  expect(screen.getByText('Legacy shared keys')).toBeVisible()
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
    })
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
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByText(/close and reopen/)
  expect(updateCodingPlanSeat).toHaveBeenCalledWith(9, 11, {
    name: 'Frontend',
    note: '',
    budget_mode: 'soft',
    budget_quota: 500000,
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
