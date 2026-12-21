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
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'

import { PricingSidebar } from '../components/pricing-sidebar'
import type { PricingModel } from '../types'

const BASE: PricingModel = {
  id: 1,
  model_name: 'text-model',
  vendor_name: 'Vendor A',
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 1,
  enable_groups: ['default'],
  supported_endpoint_types: ['openai'],
}

function sidebarProps() {
  return {
    quotaTypeFilter: 'all',
    endpointTypeFilter: 'all',
    vendorFilter: 'all',
    groupFilter: 'all',
    tagFilter: 'all',
    licenseFilter: 'all',
    kindFilter: 'all',
    priceBandFilter: 'all',
    contextBandFilter: 'all',
    onQuotaTypeChange: vi.fn(),
    onEndpointTypeChange: vi.fn(),
    onVendorChange: vi.fn(),
    onGroupChange: vi.fn(),
    onTagChange: vi.fn(),
    onLicenseChange: vi.fn(),
    onKindChange: vi.fn(),
    onPriceBandChange: vi.fn(),
    onContextBandChange: vi.fn(),
    vendors: [],
    groups: ['default'],
    tags: [],
    models: [BASE],
    hasActiveFilters: false,
    onClearFilters: vi.fn(),
    onModalityToggle: vi.fn(),
    onModalityClear: vi.fn(),
  }
}

describe('capability facets', () => {
  it('puts model selection facets first and licensing last in keyboard order', () => {
    render(
      <PricingSidebar
        {...sidebarProps()}
        showGroups={false}
        vendors={[{ id: 1, name: 'Vendor A' }]}
        tags={['coding']}
        models={[
          {
            ...BASE,
            vendor_id: 1,
            kind: 'model',
            context_length: 128000,
            license: 'open',
            tags: 'coding',
          },
        ]}
        modalityFacets={{
          output: [{ value: 'text', count: 1 }],
          input: [{ value: 'image', count: 1 }],
          capabilities: [
            { value: 'vision', count: 1 },
            { value: 'streaming', count: 1 },
          ],
        }}
      />
    )

    expect(
      screen
        .getAllByRole('button', { expanded: true })
        .map((button) => button.textContent?.trim())
    ).toEqual([
      'Vendor',
      'Output modality',
      'Input modality',
      'Capabilities',
      'Price range',
      'Context length',
      'Endpoint Type',
      'Call protocol',
      'Pricing Type',
      'Type',
      'Model Tags',
      'License',
    ])
  })

  it('separates call-protocol facets from model capabilities', () => {
    render(
      <PricingSidebar
        {...sidebarProps()}
        modalityFacets={{
          input: [],
          output: [],
          capabilities: [
            { value: 'vision', count: 2 },
            { value: 'streaming', count: 2 },
            { value: 'json_mode', count: 2 },
          ],
        }}
        modalitySelection={{ input: [], output: [], capabilities: [] }}
      />
    )

    // 两段标题都在，且顺序是「能力」在前、「调用协议」在后。
    const labels = screen
      .getAllByRole('button')
      .map((button) => button.textContent?.trim() ?? '')
    const capabilityHeading = labels.findIndex((label) =>
      label.startsWith('Capabilities')
    )
    const protocolHeading = labels.findIndex((label) =>
      label.startsWith('Call protocol')
    )
    expect(capabilityHeading).toBeGreaterThanOrEqual(0)
    expect(protocolHeading).toBeGreaterThan(capabilityHeading)

    // vision 落在能力段（两标题之间），streaming/json 落在协议段（标题之后）。
    const vision = labels.findIndex((label) => /^Vision\s*2$/.test(label))
    const streaming = labels.findIndex((label) => /^Streaming\s*2$/.test(label))
    const jsonMode = labels.findIndex((label) => /^JSON mode\s*2$/.test(label))
    expect(vision).toBeGreaterThan(capabilityHeading)
    expect(vision).toBeLessThan(protocolHeading)
    expect(streaming).toBeGreaterThan(protocolHeading)
    expect(jsonMode).toBeGreaterThan(protocolHeading)
  })
})

it('reflects independent capability and protocol selections and resets only the selected section', async () => {
  const props = sidebarProps()
  function Sidebar() {
    const [caps, setCaps] = useState<string[]>([])
    return (
      <PricingSidebar
        {...props}
        modalityFacets={{
          output: [],
          input: [],
          capabilities: [
            { value: 'vision', count: 1 },
            { value: 'streaming', count: 1 },
          ],
        }}
        modalitySelection={{ output: [], input: [], capabilities: caps }}
        onModalityToggle={(_, value) => setCaps([...caps, value])}
        onModalityClear={(_, values) =>
          setCaps(caps.filter((v) => !values?.includes(v)))
        }
      />
    )
  }
  render(<Sidebar />)
  const user = userEvent.setup()
  const vision = screen.getByRole('button', { name: /^Vision/ })
  const stream = screen.getByRole('button', { name: /^Streaming/ })
  const [, reset, protocolReset] = screen.getAllByRole('button', {
    name: 'Reset',
  })
  const [all] = screen.getAllByRole('button', { name: 'All', pressed: true })
  await user.click(vision)
  expect(vision).toHaveAttribute('aria-pressed', 'true')
  expect(all).toHaveAttribute('aria-pressed', 'false')
  expect(reset).toBeEnabled()
  expect(protocolReset).toBeDisabled()
  await user.click(stream)
  expect(stream).toHaveAttribute('aria-pressed', 'true')
  await user.click(reset)
  expect(all).toHaveAttribute('aria-pressed', 'true')
  expect(vision).toHaveAttribute('aria-pressed', 'false')
  expect(stream).toHaveAttribute('aria-pressed', 'true')
})
