import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { CapabilityMatrix } from '../components/capability-matrix'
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

describe('capability taxonomy', () => {
  it('orders matrix columns model-first instead of by frequency', () => {
    // streaming 出现在全部模型上，如果按出现次数排，它会占掉第一列；
    // 固定顺序里它必须排在「视觉」「JSON 模式」之后。
    const models: PricingModel[] = [
      {
        ...BASE,
        model_name: 'wide',
        capabilities: ['streaming', 'vision', 'json_mode'],
      },
      {
        ...BASE,
        model_name: 'narrow',
        capabilities: ['streaming', 'vision'],
      },
    ]

    render(<CapabilityMatrix models={models} onModelClick={vi.fn()} />)

    const headers = screen
      .getAllByRole('columnheader')
      .map((cell) => cell.textContent?.trim())
    const capabilityColumns = headers.filter((header) =>
      ['Vision', 'Reasoning', 'JSON mode', 'Streaming'].includes(header ?? '')
    )

    expect(capabilityColumns).toEqual(['Vision', 'JSON mode', 'Streaming'])
    expect(headers).not.toContain('Tools')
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
