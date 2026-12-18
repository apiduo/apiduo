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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { copyToClipboard } from '@/lib/copy-to-clipboard'

import type { CodingPlanLandingPlan } from '../../types'
import { PlanModelTable } from '../plan-model-table'

vi.mock('@/lib/copy-to-clipboard', () => ({
  copyToClipboard: vi.fn(),
}))

function makePlan(
  overrides: Partial<CodingPlanLandingPlan> = {}
): CodingPlanLandingPlan {
  return {
    id: 1,
    title: 'Lite',
    subtitle: '',
    price_amount: 10,
    currency: 'USD',
    total_amount: 100000,
    sort_order: 1,
    coding_protocols: ['/v1/messages'],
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

function rowOf(model: string): HTMLElement {
  const row = screen.getByText(model).closest('tr')
  if (!row) throw new Error(`row not found: ${model}`)
  return row
}

/** 按列顺序读出某一行的包含状态：true=该列套餐包含此模型。 */
function inclusionMarks(model: string): boolean[] {
  const cells = rowOf(model).querySelectorAll('td')
  return [...cells].map(
    (cell) => within(cell).queryByText('Included in this plan') !== null
  )
}

beforeEach(() => {
  vi.mocked(copyToClipboard).mockReset()
  vi.mocked(copyToClipboard).mockResolvedValue(true)
})

describe('PlanModelTable', () => {
  const plans = [
    makePlan({
      id: 1,
      title: 'Lite',
      coding_models: ['qwen3.8-max', 'glm-5-4'],
    }),
    makePlan({
      id: 2,
      title: 'Pro',
      coding_models: ['qwen3.8-max', 'glm-5-4', 'deepseek-v4-pro'],
    }),
  ]

  it('marks each plan column in order with in-plan inclusion state', () => {
    render(<PlanModelTable plans={plans} />)

    expect(
      screen.getByRole('columnheader', { name: 'Lite' })
    ).toBeInTheDocument()
    expect(
      screen.getByRole('columnheader', { name: 'Pro' })
    ).toBeInTheDocument()

    expect(inclusionMarks('qwen3.8-max')).toEqual([true, true])
    expect(inclusionMarks('glm-5-4')).toEqual([true, true])
    expect(inclusionMarks('deepseek-v4-pro')).toEqual([false, true])
    expect(screen.getByRole('status')).toHaveTextContent('3 / 3')
  })

  it('labels prefix fallback entries as allowlist rules', () => {
    render(
      <PlanModelTable
        plans={[
          makePlan({ id: 3, title: 'Lite', coding_model_prefixes: ['qwen3*'] }),
        ]}
      />
    )
    expect(screen.getByText('Allowlist rule')).toBeInTheDocument()
    expect(
      screen.getByRole('columnheader', { name: 'Lite' })
    ).toBeInTheDocument()
  })

  it('filters rows by model name and reports an empty search result', async () => {
    const user = userEvent.setup()
    render(<PlanModelTable plans={plans} />)

    await user.type(
      screen.getByRole('searchbox', { name: 'Search models' }),
      'glm'
    )
    expect(screen.getByText('glm-5-4')).toBeInTheDocument()
    expect(screen.queryByText('deepseek-v4-pro')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('1 / 3')

    await user.clear(screen.getByRole('searchbox', { name: 'Search models' }))
    await user.type(
      screen.getByRole('searchbox', { name: 'Search models' }),
      'no-such-model'
    )
    expect(screen.getByText('No matching models')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy all models' })
    ).toBeDisabled()
  })

  it('copies a single model name and switches only that row button to copied', async () => {
    const user = userEvent.setup()
    render(<PlanModelTable plans={plans} />)

    await user.click(screen.getByRole('button', { name: 'Copy qwen3.8-max' }))
    expect(copyToClipboard).toHaveBeenCalledWith('qwen3.8-max')
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy glm-5-4' })
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy all models' })
    ).toBeInTheDocument()
  })

  it('copies every visible model joined by newlines in display order', async () => {
    const user = userEvent.setup()
    render(<PlanModelTable plans={plans} />)

    await user.click(screen.getByRole('button', { name: 'Copy all models' }))
    expect(copyToClipboard).toHaveBeenLastCalledWith(
      'qwen3.8-max\nglm-5-4\ndeepseek-v4-pro'
    )

    await user.type(
      screen.getByRole('searchbox', { name: 'Search models' }),
      '-'
    )
    // 三个模型名都含 '-'，过滤后仍是三项且保持顺序；首轮复制后按钮处于已复制态。
    await user.click(
      screen.getByRole('button', { name: /^(Copy all models|Copied)$/ })
    )
    expect(copyToClipboard).toHaveBeenLastCalledWith(
      'qwen3.8-max\nglm-5-4\ndeepseek-v4-pro'
    )
  })

  it('keeps single-row and copy-all feedback distinct when only one row matches', async () => {
    const user = userEvent.setup()
    render(<PlanModelTable plans={plans} />)

    await user.type(
      screen.getByRole('searchbox', { name: 'Search models' }),
      'glm'
    )
    await user.click(screen.getByRole('button', { name: 'Copy all models' }))
    // 只有一行时文本相同，但行内按钮不能跟着变成已复制。
    expect(
      screen.getByRole('button', { name: 'Copy glm-5-4' })
    ).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Copied' })).toHaveLength(1)

    await user.click(screen.getByRole('button', { name: 'Copy glm-5-4' }))
    expect(copyToClipboard).toHaveBeenLastCalledWith('glm-5-4')
    expect(screen.getAllByRole('button', { name: 'Copied' })).toHaveLength(1)
    expect(
      screen.getByRole('button', { name: 'Copy all models' })
    ).toBeInTheDocument()
  })

  it('announces a copy failure to the user', async () => {
    const user = userEvent.setup()
    vi.mocked(copyToClipboard).mockResolvedValue(false)
    render(<PlanModelTable plans={plans} />)

    await user.click(screen.getByRole('button', { name: 'Copy qwen3.8-max' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Failed to copy to clipboard'
    )
    expect(
      screen.getByRole('button', { name: 'Copy qwen3.8-max' })
    ).toBeInTheDocument()
  })

  it('renders nothing when plans carry no models at all', () => {
    const { container } = render(
      <PlanModelTable
        plans={[makePlan({ coding_models: [], coding_model_prefixes: [] })]}
      />
    )
    expect(container).toBeEmptyDOMElement()
  })
})
