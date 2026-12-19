import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import {
  exportCodingPlanSubscriptionUsage,
  getCodingPlanSubscriptionUsage,
  getCodingPlanSubscriptionUsageLogs,
} from '../../api'
import type { CodingPlanScopedUsagePayload } from '../../types'
import { CodingPlanUsagePage } from '../coding-plan-usage-page'
import { makeSubscription, teamSubscription } from './group-fixtures'

vi.mock('../../api', async (original) => ({
  ...(await original<typeof import('../../api')>()),
  getCodingPlanSubscriptionUsage: vi.fn(),
  getCodingPlanSubscriptionUsageLogs: vi.fn(),
  exportCodingPlanSubscriptionUsage: vi.fn(),
}))

const summary = {
  requests: 42,
  prompt_tokens: 1200,
  completion_tokens: 200,
  consumed: 5000000,
}
const zero = {
  requests: 0,
  prompt_tokens: 0,
  completion_tokens: 0,
  consumed: 0,
}
const row = {
  created_at: 1700000000,
  token_name: 'Build',
  token_id: 21,
  model: 'Test model',
  seat_id: 11,
  seat_name: 'Frontend',
  prompt_tokens: 80,
  completion_tokens: 12,
  consumed: 500000,
  use_time_ms: 250,
}
const usage: CodingPlanScopedUsagePayload = {
  subscription_id: 9,
  plan_title: 'Studio',
  range: 'cycle',
  days: 2,
  is_team: true,
  start_time: 1700000000,
  end_time: 1700172800,
  tz_offset_minutes: 480,
  cycle: { start_time: 1700000000, end_time: 1702592000 },
  filters: { seat_id: 0, token_id: 0, model: '' },
  summary,
  budget: {
    amount_used: 45000000,
    amount_total: 50000000,
    remaining: 5000000,
    percent_used: 90,
    window_5h_used: 0,
    window_week_used: 2500000,
    coding_window_5h_quota: 5000000,
    coding_window_week_quota: 10000000,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    concurrency_active: 2,
    coding_concurrency_limit: 4,
    days_total: 30,
    days_elapsed: 15,
    days_remaining: 15,
    period_elapsed_percent: 50,
    cycle_consumed: 45000000,
    daily_avg: 3000000,
    estimated_days_left: 1,
    pace_diff: 40,
  },
  series: [
    { date: '2026-12-01', ...summary, consumed: 6000000 },
    { date: '2026-12-02', ...zero, consumed: -1000000 },
  ],
  models: [{ model: 'Test model', ...summary }],
  seats: [
    {
      ...summary,
      seat_id: 11,
      seat_name: 'Frontend',
      seat_kind: 'project',
      budget_quota: 6000000,
      budget_mode: 'soft',
    },
  ],
  tokens: [
    {
      ...summary,
      token_id: 21,
      token_name: 'Build',
      token_prefix: 'masked…',
      seat_id: 11,
      seat_name: 'Frontend',
      status: 'active',
      last_used_at: 1700000000,
    },
  ],
  recent: [],
}

function renderUsage() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <CodingPlanUsagePage
        subscriptions={[
          teamSubscription,
          makeSubscription({ user_subscription_id: 12 }),
        ]}
      />
    </QueryClientProvider>
  )
}
beforeEach(() => {
  vi.mocked(getCodingPlanSubscriptionUsage)
    .mockReset()
    .mockImplementation(async (id, query) => ({
      ...usage,
      subscription_id: id,
      is_team: id === 9,
      range: query.range ?? 'cycle',
    }))
  vi.mocked(getCodingPlanSubscriptionUsageLogs)
    .mockReset()
    .mockResolvedValue({ rows: [row], next_cursor: '' })
  vi.mocked(exportCodingPlanSubscriptionUsage).mockReset()
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it('renders the budget, KPIs, model, group and key with daily refunds below zero', async () => {
  const user = userEvent.setup()
  renderUsage()
  expect(await screen.findByText('42')).toBeVisible()
  expect(screen.getByText('1.4K')).toBeVisible()
  expect(
    screen.getByText('15 days left in cycle', { exact: false })
  ).toBeVisible()
  expect(screen.getByText('Net usage over 15 elapsed cycle days')).toBeVisible()
  expect(
    screen.getByRole('progressbar', { name: 'Cycle budget' })
  ).toHaveAttribute('aria-valuenow', '90')
  expect(
    screen.getByText('Usage is 40 percentage points ahead of schedule')
  ).toBeVisible()
  expect(screen.getByText('Test model', { selector: 'code' })).toBeVisible()
  expect(
    screen.getByRole('button', { name: /Frontend.*Reminder target/ })
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: /Build.*masked.*Active/ })
  ).toBeVisible()
  expect(screen.getByRole('cell', { name: '250 ms' })).toBeVisible()
  expect(screen.getByRole('cell', { name: '↑ 80 ↓ 12' })).toBeVisible()
  const chart = screen.getByRole('img', { name: 'Daily usage chart' })
  const [positive, negative] = chart.querySelectorAll('rect')
  expect(negative.parentElement).toHaveTextContent(/2026-12-02.*-.*2/)
  expect(Number(negative.getAttribute('height'))).toBeGreaterThan(0)
  expect(Number(negative.getAttribute('y'))).toBeCloseTo(
    Number(positive.getAttribute('y')) + Number(positive.getAttribute('height'))
  )
  expect(chart.querySelector('polyline')).not.toBeNull()
  await user.click(screen.getByRole('button', { name: 'Requests' }))
  expect(chart.querySelector('title')).toHaveTextContent('Requests 42')
  await user.click(screen.getByRole('button', { name: 'Last 14 days' }))
  await waitFor(() =>
    expect(getCodingPlanSubscriptionUsage).toHaveBeenLastCalledWith(
      9,
      expect.objectContaining({ range: '14d' })
    )
  )
  await waitFor(() =>
    expect(screen.getByRole('img')).not.toHaveTextContent('Cumulative quota')
  )
})

it('appends log pages, resets the cursor on filtering and isolates subscriptions', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSubscriptionUsageLogs).mockImplementation(
    async (id, q) => {
      if (id !== 9) return { rows: [], next_cursor: '' }
      if (q.cursor) {
        return { rows: [{ ...row, model: 'Older' }], next_cursor: '' }
      }
      return { rows: [row], next_cursor: '1700000000:2' }
    }
  )
  renderUsage()
  await user.click(await screen.findByRole('button', { name: 'Load more' }))
  expect(await screen.findByRole('cell', { name: 'Older' })).toBeVisible()
  expect(screen.getByRole('cell', { name: 'Test model' })).toBeVisible()
  expect(getCodingPlanSubscriptionUsageLogs).toHaveBeenLastCalledWith(
    9,
    expect.objectContaining({ cursor: '1700000000:2' })
  )
  await user.click(
    screen.getByRole('button', { name: /Frontend.*Reminder target/ })
  )
  expect(
    await screen.findByRole('button', { name: /Frontend.*Reminder target/ })
  ).toHaveAttribute('aria-pressed', 'true')
  expect(screen.queryByText('Older')).toBeNull()
  expect(getCodingPlanSubscriptionUsageLogs).toHaveBeenLastCalledWith(
    9,
    expect.objectContaining({ seat_id: 11, cursor: '' })
  )
  expect(getCodingPlanSubscriptionUsage).toHaveBeenLastCalledWith(
    9,
    expect.objectContaining({ seat_id: 11, range: 'cycle' })
  )
  await user.click(screen.getByRole('button', { name: /Build.*masked/ }))
  await user.selectOptions(await screen.findByLabelText('Model'), 'Test model')
  await waitFor(() =>
    expect(getCodingPlanSubscriptionUsage).toHaveBeenLastCalledWith(
      9,
      expect.objectContaining({
        seat_id: 11,
        token_id: 21,
        model: 'Test model',
      })
    )
  )
  vi.mocked(getCodingPlanSubscriptionUsage).mockRejectedValueOnce(
    new Error('offline')
  )
  await user.selectOptions(screen.getByLabelText('Subscription'), '12')
  expect(await screen.findByText('Unable to load usage')).toBeVisible()
  expect(screen.queryByText('Frontend')).toBeNull()
  expect(screen.queryByText('42')).toBeNull()
  expect(getCodingPlanSubscriptionUsage).toHaveBeenLastCalledWith(12, {
    seat_id: 0,
    token_id: 0,
    model: '',
    range: 'cycle',
    tz_offset_minutes: -new Date().getTimezoneOffset(),
  })
  expect(getCodingPlanSubscriptionUsageLogs).toHaveBeenLastCalledWith(
    12,
    expect.objectContaining({ cursor: '', seat_id: 0, token_id: 0, model: '' })
  )
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByText('No requests match the current filters')
  ).toBeVisible()
  expect(screen.queryByLabelText('Key group')).toBeNull()
})

it('keeps refund-only usage and offsetting nonzero days visible until every day is zero', async () => {
  const user = userEvent.setup()
  const refund = { ...zero, consumed: -1000000 }
  const data = {
    ...usage,
    summary: refund,
    models: [],
    tokens: [],
    seats: [],
    series: [{ date: '2026-12-02', ...refund }],
    budget: { ...usage.budget, estimated_days_left: 0 },
  }
  vi.mocked(getCodingPlanSubscriptionUsage)
    .mockResolvedValueOnce(data)
    .mockResolvedValueOnce({
      ...data,
      summary: zero,
      series: [
        ...data.series,
        { date: '2026-12-03', ...zero, consumed: 1000000 },
      ],
    })
    .mockResolvedValueOnce({
      ...data,
      summary: zero,
      series: [{ date: '2026-12-03', ...zero }],
    })
  vi.mocked(getCodingPlanSubscriptionUsageLogs).mockResolvedValue({
    rows: [],
    next_cursor: '',
  })
  renderUsage()
  expect(await screen.findByRole('img')).toHaveTextContent(/2026-12-02.*-/)
  expect(screen.queryByText(/days left at this pace/)).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() =>
    expect(screen.getByRole('img')).toHaveTextContent(/2026-12-03/)
  )
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(
    await screen.findByText('No metered usage in this range')
  ).toBeVisible()
  expect(screen.queryByRole('img')).toBeNull()
})

it('exports the filtered range with the server filename and releases the URL', async () => {
  const user = userEvent.setup()
  const create = vi.fn(() => 'blob:download')
  const revoke = vi.fn()
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL = create
      static revokeObjectURL = revoke
    }
  )
  let name = ''
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement
  ) {
    name = this.download
  })
  vi.mocked(exportCodingPlanSubscriptionUsage).mockResolvedValue({
    filename: 'details.csv',
    content: '\ufefftest',
  })
  renderUsage()
  await user.click(await screen.findByRole('button', { name: 'Last 7 days' }))
  await user.selectOptions(await screen.findByLabelText('Key group'), '11')
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Export CSV' })).toBeEnabled()
  )
  await user.click(screen.getByRole('button', { name: 'Export CSV' }))
  await waitFor(() => expect(name).toBe('details.csv'))
  expect(exportCodingPlanSubscriptionUsage).toHaveBeenCalledWith(
    9,
    expect.objectContaining({ range: '7d', kind: 'details', seat_id: 11 })
  )
  expect(create).toHaveBeenCalledWith(
    expect.objectContaining({ type: 'text/csv;charset=utf-8;' })
  )
  expect(revoke).toHaveBeenCalledWith('blob:download')
  expect(within(document.body).queryByRole('link')).toBeNull()
})

it('shows net quota and the gross charge for adjusted requests', async () => {
  vi.mocked(getCodingPlanSubscriptionUsageLogs).mockResolvedValue({
    rows: [
      {
        ...row,
        has_adjustment: true,
        gross_consumed: 1500000,
        consumed: -1000000,
      },
      { ...row, model: 'Older response' },
    ],
    next_cursor: '',
  })
  renderUsage()
  const adjusted = await screen.findByRole('row', {
    name: /Test model.*Adjusted/,
  })
  expect(
    within(adjusted).getByRole('cell', { name: /-.*2.*Adjusted/ })
  ).toBeVisible()
  expect(within(adjusted).getByText('Adjusted')).toHaveAttribute(
    'title',
    expect.stringMatching(/Gross quota charged.*3/)
  )
  const older = screen.getByRole('row', { name: /Older response/ })
  expect(within(older).queryByText('Adjusted')).toBeNull()
})

it.each([
  [1, 0],
  [0, -100],
])(
  'explains excluded usage for %i requests and %i quota',
  async (requests, consumed) => {
    vi.mocked(getCodingPlanSubscriptionUsage).mockResolvedValueOnce({
      ...usage,
      coverage: {
        legacy_fallback: false,
        attribution_epoch: 1700000000,
        unattributed_requests: requests,
        unattributed_consumed: consumed,
      },
    })
    renderUsage()
    const message =
      'Some usage from before attribution is enabled is not included in this view'
    expect(await screen.findByText(message)).toBeVisible()
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(screen.queryByText(message)).toBeNull())
  }
)
