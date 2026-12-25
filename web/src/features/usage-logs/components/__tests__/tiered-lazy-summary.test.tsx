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
import { flexRender, type CellContext } from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { pricingQueryKey } from '@/features/pricing/hooks/use-pricing-data'
import en from '@/i18n/locales/en.json'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { UsageLog } from '../../data/schema'
import { getTieredBillingSummary } from '../../lib/format'
import type { LogOtherData } from '../../types'
import { useCommonLogsColumns } from '../columns/common-logs-columns'

vi.mock('@lobehub/icons', () => ({}))
vi.mock('../../lib/format', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/format')>()
  return {
    ...actual,
    getTieredBillingSummary: vi.fn(actual.getTieredBillingSummary),
  }
})
vi.hoisted(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

function makeLog(other: LogOtherData): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type: 2,
    content: '',
    username: 'user',
    token_name: 'token',
    model_name: 'wan2.5-i2v-preview',
    quota: 5000,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: '',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: 'req-1',
    upstream_request_id: '',
  }
}

function DetailPreview(props: { other: LogOtherData }) {
  const columns = useCommonLogsColumns(false, false)
  const contentColumn = columns.find(
    (column) => 'accessorKey' in column && column.accessorKey === 'content'
  )
  if (!contentColumn?.cell) {
    throw new Error('The log must have a content column')
  }
  // DetailsCell only reads row.original, so the column definition can render
  // without building a full table instance in the fixture.
  const context = {
    row: { original: makeLog(props.other) },
  } as unknown as CellContext<UsageLog, unknown>
  return <>{flexRender(contentColumn.cell, context)}</>
}

const previousConfig = useSystemConfigStore.getState().config
let client: QueryClient
const i18n = createInstance()
const summaryMock = vi.mocked(getTieredBillingSummary)

beforeEach(async () => {
  await i18n.init({
    lng: 'en',
    resources: { en },
    interpolation: { escapeValue: false },
  })
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  client.setQueryData(
    pricingQueryKey(),
    { data: [], vendors: [] },
    { updatedAt: Date.now() + 60_000 }
  )
  summaryMock.mockClear()
})

afterEach(() => {
  client.clear()
  useSystemConfigStore.getState().setConfig(previousConfig)
})

function renderPreview(other: LogOtherData) {
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <DetailPreview other={other} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  return screen.getByRole('button', { name: /./ })
}

// Task rows parse their own tier table from the expression; the generic
// getTieredBillingSummary lookup used to run for them too and decoded the same
// expression twice. Pin both branches so the lazy call cannot drift.
test('tiered task rows render their task tier table without the generic summary', () => {
  client.setQueryData(pricingQueryKey(), {
    data: [
      {
        model_name: 'wan2.5-i2v-preview',
        billing_expr: 'tier("current", u("clips") * 99)',
        billing_usage_schema: {
          clips: { type: 'number', unit: 'count' },
        },
      },
    ],
    vendors: [],
  })

  const preview = renderPreview({
    is_task: true,
    billing_mode: 'tiered_expr',
    expr_b64: btoa('tier("music", u("clips") * 0.25)'),
    matched_tier: 'music',
    model_price: 0,
  })

  expect(preview.textContent).toBe('music · clips $0.25/unit')
  expect(summaryMock).not.toHaveBeenCalled()
})

test('tiered non-task rows still resolve their summary once', () => {
  const preview = renderPreview({
    billing_mode: 'tiered_expr',
    matched_tier: 'standard',
    expr_b64: btoa('tier("standard", p * 2 + c * 10)'),
  })

  expect(preview.textContent).toBe('standard · $2 / $10/M')
  expect(summaryMock).toHaveBeenCalledTimes(1)
})

test('plain rows never ask for the tiered summary', () => {
  const preview = renderPreview({ model_price: 0.25 })

  expect(preview.textContent).toBe('Per-call · $0.25')
  expect(summaryMock).not.toHaveBeenCalled()
})
