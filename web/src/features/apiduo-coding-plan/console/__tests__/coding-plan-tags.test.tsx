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
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'

import { CodingPlanModelTags } from '../coding-plan-tags'

describe('CodingPlanModelTags', () => {
  const plan = {
    coding_model_prefixes: ['qwen3*', 'glm-5*'],
    // 后端按版本从新到旧返回，折叠预览每族取第一个代表。
    coding_models: [
      'qwen3.8-max',
      'glm-5-4',
      'qwen3.7-max',
      'qwen3.6-plus',
      'qwen3.5-plus',
      'glm-5-3-flash',
      'qwen3.5-omni-plus',
      'qwen3.8-flash-agent',
    ],
  }

  it('collapses a long model list into a preview with +N more', async () => {
    const user = userEvent.setup()
    render(<CodingPlanModelTags plan={plan} />)

    expect(screen.getByText('qwen3.8-max')).toBeInTheDocument()
    expect(screen.getByText('glm-5-4')).toBeInTheDocument()
    expect(screen.queryByText('qwen3.8-flash-agent')).not.toBeInTheDocument()
    const more = screen.getByRole('button', { name: '+2 more' })

    await user.click(more)
    expect(screen.getByText('qwen3.8-flash-agent')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Collapse' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Collapse' }))
    expect(screen.queryByText('qwen3.8-flash-agent')).not.toBeInTheDocument()
  })

  it('renders all models without a toggle when they fit the preview', () => {
    render(
      <CodingPlanModelTags
        plan={{ coding_model_prefixes: ['glm-5*'], coding_models: ['glm-5-4'] }}
      />
    )
    expect(screen.getByText('glm-5-4')).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })
})
