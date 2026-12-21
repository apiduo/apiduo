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
import { render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { formatQuota } from '@/lib/format'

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
  series_baseline_consumed: 0,
  is_team: true,
  start_time: 1700000000,
  end_time: 1700172800,
  tz_offset_minutes: 480,
  cycle: { start_time: 1700000000, end_time: 1702592000 },
  filters: { seat_id: 0, token_id: 0, model: '' },
  summary,
  budget: {
    gate_available: true,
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
      occupied_quota: 5700000,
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

it('refreshes only the first log page after loading more', async () => {
  const user = userEvent.setup()
  const logs = vi.mocked(getCodingPlanSubscriptionUsageLogs)
  logs.mockImplementation(async (_, query) =>
    query.cursor
      ? { rows: [{ ...row, model: 'Older' }], next_cursor: '' }
      : { rows: [row], next_cursor: '1700000000:2' }
  )
  renderUsage()
  await user.click(await screen.findByRole('button', { name: 'Load more' }))
  expect(await screen.findByRole('cell', { name: 'Older' })).toBeVisible()
  logs.mockClear()
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(await screen.findByRole('button', { name: 'Load more' })).toBeEnabled()
  expect(screen.queryByRole('cell', { name: 'Older' })).toBeNull()
  expect(logs).toHaveBeenCalledTimes(1)
  expect(logs).toHaveBeenCalledWith(9, expect.objectContaining({ cursor: '' }))
})

it('blocks CSV export until the newly selected range and filters have loaded', async () => {
  const user = userEvent.setup()
  renderUsage()
  const button = screen.getByRole('button', { name: 'Export CSV' })
  await waitFor(() => expect(button).toBeEnabled())
  for (const kind of ['range', 'group']) {
    let resolve!: (data: CodingPlanScopedUsagePayload) => void
    const next = new Promise<CodingPlanScopedUsagePayload>((done) => {
      resolve = done
    })
    vi.mocked(getCodingPlanSubscriptionUsage).mockReturnValueOnce(next)
    if (kind === 'range') {
      await user.click(screen.getByRole('button', { name: 'Last 7 days' }))
    } else {
      await user.selectOptions(screen.getByLabelText('Key group'), '11')
    }
    expect(button).toBeDisabled()
    expect(exportCodingPlanSubscriptionUsage).not.toHaveBeenCalled()
    resolve({ ...usage, range: '7d' })
    await waitFor(() => expect(button).toBeEnabled())
  }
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
  [40000000, 46000000, 45000000],
  [0, 6000000, 5000000],
  [-7000000, -1000000, -2000000],
])(
  'includes the clipped cycle baseline %i in the line and keyboard-accessible totals',
  async (baseline, first, end) => {
    const user = userEvent.setup()
    const start =
      Date.parse(
        baseline === 0 ? '2026-11-30T15:59:00Z' : '2026-10-03T00:00:00Z'
      ) / 1000
    const data = {
      ...usage,
      start_time: start,
      end_time: Date.parse('2026-12-31T16:00:00Z') / 1000,
      cycle: {
        start_time: start,
        end_time: Date.parse('2027-02-01T00:00:00Z') / 1000,
      },
      days: 31,
      series: [
        usage.series[0],
        ...Array.from({ length: 29 }, (_, index) => ({
          ...zero,
          date: `2026-12-${String(index + 2).padStart(2, '0')}`,
        })),
        { ...usage.series[1], date: '2026-12-31' },
      ],
      series_baseline_consumed: baseline,
      summary: { ...summary, consumed: end },
    }
    vi.mocked(getCodingPlanSubscriptionUsage).mockResolvedValueOnce(data)
    renderUsage()
    const chart = await screen.findByRole('img')
    const titles = chart.querySelectorAll('title')
    expect(titles[0]).toHaveTextContent(
      `Cumulative quota ${formatQuota(first)}`
    )
    expect(titles).toHaveLength(31)
    expect(titles[30]).toHaveTextContent(
      `Cumulative quota ${formatQuota(data.summary.consumed)}`
    )
    expect(
      screen.getByText(/2026-12-01.*2026-12-31.*earlier/)
    ).toHaveTextContent(formatQuota(baseline))
    const toggle = screen.getByRole('button', { name: 'View data table' })
    toggle.focus()
    await user.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    const table = within(
      await screen.findByRole('table', { name: 'Daily trend' })
    )
    expect(table.getByRole('row', { name: /2026-12-01/ })).toHaveTextContent(
      /42.*1,400/
    )
    const refund = within(
      table.getByRole('row', { name: /2026-12-31/ })
    ).getAllByRole('cell')
    expect(refund[3]).toHaveTextContent(formatQuota(-1000000))
    expect(refund[4]).toHaveTextContent(formatQuota(end))
    await user.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
  }
)

it('does not count future cycle days or the exclusive local midnight as a clipped day', async () => {
  const start = Date.parse('2026-11-30T16:00:00Z') / 1000
  vi.mocked(getCodingPlanSubscriptionUsage).mockResolvedValueOnce({
    ...usage,
    start_time: start,
    end_time: Date.parse('2026-12-02T16:00:00Z') / 1000,
    cycle: {
      start_time: start,
      end_time: Date.parse('2027-02-01T00:00:00Z') / 1000,
    },
  })
  renderUsage()
  expect(await screen.findByRole('img')).toHaveTextContent('Cumulative quota')
  expect(screen.queryByText(/includes earlier/)).toBeNull()
})

it('keeps the full model and key lists and drops a conflicting key when switching groups', async () => {
  const user = userEvent.setup()
  const options = {
    models: Array.from({ length: 12 }, (_, i) => `Model ${i + 1}`),
    seats: [
      { seat_id: 11, seat_name: 'Frontend', kind: 'project', status: 'active' },
      {
        seat_id: 12,
        seat_name: 'Backend',
        kind: 'project',
        status: 'archived',
      },
    ],
    tokens: [
      {
        token_id: 21,
        token_name: 'Build',
        seat_id: 11,
        seat_name: 'Frontend',
        status: 'active',
      },
      {
        token_id: 22,
        token_name: 'Build',
        seat_id: 12,
        seat_name: 'Backend',
        status: 'revoked',
      },
    ],
  } as const
  vi.mocked(getCodingPlanSubscriptionUsage).mockResolvedValue({
    ...usage,
    options: {
      models: options.models,
      seats: [...options.seats],
      tokens: [...options.tokens],
    },
  })
  renderUsage()
  const model = await screen.findByLabelText('Model')
  const group = screen.getByLabelText('Key group')
  const token = screen.getByLabelText('Token')
  await user.selectOptions(model, 'Model 12')
  await user.selectOptions(token, '21')
  expect(
    within(token).getByRole('option', { name: /Build.*Backend.*Revoked/ })
  ).toBeVisible()
  await user.selectOptions(token, '22')
  expect(getCodingPlanSubscriptionUsage).toHaveBeenLastCalledWith(
    9,
    expect.objectContaining({ model: 'Model 12', token_id: 22 })
  )
  await user.selectOptions(group, '11')
  expect(token).toHaveValue('0')
  expect(within(token).getAllByRole('option')).toHaveLength(2)
  expect(getCodingPlanSubscriptionUsageLogs).toHaveBeenLastCalledWith(
    9,
    expect.objectContaining({ seat_id: 11, token_id: 0, model: 'Model 12' })
  )
  await user.selectOptions(token, '21')
  await user.selectOptions(model, 'Model 9')
  expect(token).toHaveValue('21')
  await user.selectOptions(
    group,
    within(group).getByRole('option', { name: /Backend.*Archived/ })
  )
  expect(token).toHaveValue('0')
  expect(within(token).getByRole('option', { name: /Revoked/ })).toHaveValue(
    '22'
  )
  expect(within(model).getAllByRole('option')).toHaveLength(13)
  expect(screen.queryByRole('button', { name: /Build.*masked/ })).toBeNull()
})

it.each([
  ['soft', 'Reminder target'],
  ['enforced', 'Enforced budget'],
] as const)(
  'keeps %s progress at 95% when filtering the ranking down to 5%',
  async (mode, name) => {
    const user = userEvent.setup()
    const seat = { ...usage.seats[0], budget_mode: mode }
    vi.mocked(getCodingPlanSubscriptionUsage)
      .mockResolvedValueOnce({ ...usage, seats: [seat] })
      .mockResolvedValueOnce({
        ...usage,
        range: '7d',
        seats: [{ ...seat, consumed: 300000 }],
      })
    renderUsage()
    expect(await screen.findByRole('progressbar', { name })).toHaveAttribute(
      'aria-valuenow',
      '95'
    )
    expect(screen.getByRole('button', { name: /^Frontend/ })).toHaveTextContent(
      formatQuota(summary.consumed)
    )
    await user.click(screen.getByRole('button', { name: 'Last 7 days' }))
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: /^Frontend/ })
      ).toHaveTextContent(formatQuota(300000))
    )
    expect(getCodingPlanSubscriptionUsage).toHaveBeenLastCalledWith(
      9,
      expect.objectContaining({ range: '7d' })
    )
    const bar = screen.getByRole('progressbar', { name })
    expect(bar).toHaveAttribute('aria-valuenow', '95')
    expect(bar).toHaveAttribute(
      'aria-valuetext',
      expect.stringMatching(/95%.*Near target/)
    )
    expect(screen.queryByText(/includes earlier/)).toBeNull()
  }
)

it('hides stale zero data on failed usage and log refreshes and allows independent retries', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSubscriptionUsageLogs).mockResolvedValueOnce({
    rows: [],
    next_cursor: '',
  })
  renderUsage()
  await screen.findByText('No requests match the current filters')
  vi.mocked(getCodingPlanSubscriptionUsageLogs).mockRejectedValueOnce(
    new Error('offline')
  )
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(
    await screen.findByText('Failed to load recent requests')
  ).toBeVisible()
  expect(screen.queryByText('No requests match the current filters')).toBeNull()
  expect(screen.getByRole('img')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('cell', { name: '250 ms' })).toBeVisible()
  vi.mocked(getCodingPlanSubscriptionUsage).mockRejectedValueOnce(
    new Error('offline')
  )
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(await screen.findByText('Unable to load usage')).toBeVisible()
  expect(screen.queryByRole('img')).toBeNull()
  expect(screen.queryByText('42')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('img')).toBeVisible()
})

it('distinguishes unavailable gate readings from actual zeroes without hiding subscription quota', async () => {
  const user = userEvent.setup()
  const budget = {
    ...usage.budget,
    window_week_used: 0,
    concurrency_active: 0,
  }
  vi.mocked(getCodingPlanSubscriptionUsage)
    .mockResolvedValueOnce({
      ...usage,
      budget: { ...budget, gate_available: false },
    })
    .mockResolvedValueOnce({ ...usage, budget })
  renderUsage()
  expect(await screen.findAllByText(/Temporarily unavailable/)).toHaveLength(3)
  expect(screen.getByText('Gate status unavailable')).toBeVisible()
  expect(screen.getByText(/Remaining/)).toHaveTextContent(
    formatQuota(budget.remaining)
  )
  expect(screen.queryByText(/Concurrency limit.*0.*4/)).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(await screen.findByText(/Concurrency limit.*0.*4/)).toBeVisible()
  expect(screen.queryByText(/Temporarily unavailable/)).toBeNull()
  expect(screen.queryByText('Gate status unavailable')).toBeNull()
})

it('hides stale nonzero readings when the gate is unavailable', async () => {
  vi.mocked(getCodingPlanSubscriptionUsage).mockResolvedValueOnce({
    ...usage,
    budget: { ...usage.budget, gate_available: false },
  })
  renderUsage()
  expect(await screen.findByText('Gate status unavailable')).toBeVisible()
  expect(screen.queryByText(/Concurrency limit.*2.*4/)).toBeNull()
})

it('shows unavailable group progress for a non-finite projection', async () => {
  vi.mocked(getCodingPlanSubscriptionUsage).mockResolvedValueOnce({
    ...usage,
    seats: [{ ...usage.seats[0], occupied_quota: Number.NaN }],
  })
  renderUsage()
  expect(
    await screen.findByText('Usage data is temporarily unavailable')
  ).toBeVisible()
  expect(
    screen.queryByRole('progressbar', { name: 'Reminder target' })
  ).toBeNull()
  expect(screen.getByRole('button', { name: /^Frontend/ })).toHaveTextContent(
    formatQuota(summary.consumed)
  )
})

it('retains whole-cycle warnings for an empty selection and updates them after a refund', async () => {
  const user = userEvent.setup()
  const seat = { ...usage.seats[0], ...zero }
  const empty = { ...usage, summary: zero, series: [], models: [], tokens: [] }
  vi.mocked(getCodingPlanSubscriptionUsage)
    .mockResolvedValueOnce({ ...empty, seats: [seat] })
    .mockResolvedValueOnce({
      ...empty,
      seats: [{ ...seat, occupied_quota: 4200000 }],
    })
  renderUsage()
  expect(
    await screen.findByText('No metered usage in this range')
  ).toBeVisible()
  expect(screen.getByText(/95% · Near target/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(await screen.findByText(/70% · On track/)).toBeVisible()
  expect(screen.queryByText(/Near target/)).toBeNull()
})

it('keeps loaded requests and retries the failed cursor when the next page is denied', async () => {
  const user = userEvent.setup()
  vi.mocked(getCodingPlanSubscriptionUsageLogs)
    .mockResolvedValueOnce({ rows: [row], next_cursor: '100:abc' })
    .mockRejectedValueOnce({
      response: {
        status: 403,
        data: {
          error: { code: 'coding_scope_not_allowed', message: 'raw detail' },
        },
      },
    })
    .mockResolvedValueOnce({
      rows: [{ ...row, model: 'Older' }],
      next_cursor: '',
    })
  renderUsage()
  await user.click(await screen.findByRole('button', { name: 'Load more' }))
  await screen.findByText('Failed to load recent requests')
  expect(
    screen.getByText('Coding Plan key is not allowed to access this resource')
  ).toBeVisible()
  expect(screen.getByRole('cell', { name: row.model })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('cell', { name: 'Older' })).toBeVisible()
  expect(getCodingPlanSubscriptionUsageLogs).toHaveBeenLastCalledWith(
    9,
    expect.objectContaining({ cursor: '100:abc' })
  )
})
