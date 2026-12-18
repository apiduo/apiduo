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
import { render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { CodingPlanLandingPlan } from '../../types'
import { PlanPriceAnchor } from '../plan-price-anchor'

function makePlan(
  price: number,
  title = 'Plan',
  overrides: Partial<CodingPlanLandingPlan> = {}
): CodingPlanLandingPlan {
  return {
    id: price,
    title,
    subtitle: '',
    price_amount: price,
    currency: 'USD',
    total_amount: 100000,
    sort_order: 1,
    coding_protocols: [],
    coding_model_prefixes: [],
    coding_window_5h_quota: 10000,
    coding_window_week_quota: 100000,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    coding_concurrency_limit: 2,
    coding_token_limit: 2,
    coding_rpm_limit: 0,
    coding_reset_limit: 0,
    duration_unit: 'month',
    duration_value: 1,
    custom_seconds: 0,
    ...overrides,
  }
}

afterEach(() => {
  useSystemConfigStore.getState().setConfig({
    codingPlanCurrency: { mode: 'inherit' },
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
})

describe('PlanPriceAnchor', () => {
  it('marks the starting price as a first-month offer with a struck original', () => {
    render(
      <PlanPriceAnchor
        groups={[
          { base: makePlan(39, 'Lite'), promo: makePlan(9.9, 'Lite 首月特价') },
          { base: makePlan(100, 'Pro') },
        ]}
      />
    )
    expect(screen.getByText('First-month offer')).toBeInTheDocument()
    expect(screen.getByText('From $9.9/month')).toBeInTheDocument()
    const original = screen.getByText('$39')
    expect(original.tagName).toBe('S')
  })

  it('ignores non-monthly offers when picking the starting monthly price', () => {
    render(
      <PlanPriceAnchor
        groups={[
          {
            base: makePlan(5, 'Yearly', { duration_unit: 'year' }),
            promo: makePlan(1, 'Yearly 首月特价', { duration_unit: 'year' }),
          },
          { base: makePlan(39, 'Lite') },
          { base: makePlan(100, 'Pro') },
        ]}
      />
    )
    expect(screen.getByText('From $39/month')).toBeInTheDocument()
    expect(screen.queryByText('First-month offer')).not.toBeInTheDocument()
  })

  it('shows the plain starting price when the cheapest offer has no promo', () => {
    render(
      <PlanPriceAnchor
        groups={[
          { base: makePlan(39, 'Lite') },
          { base: makePlan(100, 'Pro') },
        ]}
      />
    )
    expect(screen.getByText('From $39/month')).toBeInTheDocument()
    expect(screen.queryByText(/^\$/)).not.toBeInTheDocument()
  })

  it('renders nothing when only one plan is on sale', () => {
    const { container } = render(
      <PlanPriceAnchor groups={[{ base: makePlan(39, 'Lite') }]} />
    )
    expect(container).toBeEmptyDOMElement()
  })
})
