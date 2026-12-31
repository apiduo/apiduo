import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { MetadataHealthPanel } from '../components/metadata-health-panel'
import {
  isDiagnosticCodeReason,
  normalizeBuckets,
  reasonTranslationKey,
  totalPages,
} from '../metadata-health-api'

vi.mock('../components/drawers/model-mutate-drawer', () => ({
  ModelMutateDrawer: (props: {
    open: boolean
    currentRow?: { model_name?: string } | null
  }) =>
    props.open ? (
      <div data-testid='mock-mutate-drawer'>{props.currentRow?.model_name}</div>
    ) : null,
}))

afterEach(() => {
  vi.restoreAllMocks()
})

function renderPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <MetadataHealthPanel />
    </QueryClientProvider>
  )
}

const report = {
  buckets: { ready: 80, needs_facts: 15, needs_review: 5, misclassified: 2 },
  items: [
    {
      model_id: 101,
      model_name: 'flux-test',
      kind: 'model',
      bucket: 'needs_facts',
      reasons: ['missing_size_facts'],
      operations: ['images.generate'],
      sources: ['template'],
      template_id: 'images.generate@1',
    },
  ],
  total: 15,
  limit: 20,
  offset: 0,
}

describe('metadata-health helpers', () => {
  it('normalizes missing or invalid bucket counts to zero', () => {
    expect(
      normalizeBuckets({ ready: 3, needs_review: -1, needs_facts: Number.NaN })
    ).toEqual({ ready: 3, needs_facts: 0, needs_review: 0, misclassified: 0 })
  })

  it('maps reason codes to registered translation keys and pages correctly', () => {
    expect(reasonTranslationKey('missing_size_facts')).not.toBe(
      'missing_size_facts'
    )
    expect(isDiagnosticCodeReason('diag:PARAM_X')).toBe(true)
    expect(reasonTranslationKey('diag:PARAM_X')).toBe('PARAM_X')
    expect(totalPages(0)).toBe(1)
    expect(totalPages(21)).toBe(2)
  })
})

describe('MetadataHealthPanel', () => {
  it('renders four bucket cards, filters by bucket, searches, and opens edit drawer', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: report },
    })
    const user = userEvent.setup()
    renderPanel()

    expect(await screen.findByText('flux-test')).toBeInTheDocument()
    expect(screen.getByTestId('metadata-health-bucket-ready')).toHaveTextContent(
      '80'
    )
    expect(
      screen.getByTestId('metadata-health-bucket-needs_facts')
    ).toHaveAttribute('aria-pressed', 'false')

    // Click needs_facts card -> bucket filter sent, then card aria-pressed true
    await user.click(screen.getByTestId('metadata-health-bucket-needs_facts'))
    await waitFor(() => {
      expect(screen.getByTestId('metadata-health-bucket-needs_facts')).toHaveAttribute(
        'aria-pressed',
        'true'
      )
    })
    await waitFor(() => {
      expect(get).toHaveBeenCalledWith(
        '/api/apiduo/model-authoring/gaps',
        expect.objectContaining({
          params: expect.objectContaining({ bucket: 'needs_facts', view: 'metadata-health' }),
        })
      )
    })

    // Search model name via form submit
    await user.type(screen.getByLabelText('Search model name...'), 'flux')
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() => {
      expect(get).toHaveBeenCalledWith(
        '/api/apiduo/model-authoring/gaps',
        expect.objectContaining({
          params: expect.objectContaining({ search: 'flux' }),
        })
      )
    })

    // Open model edit drawer
    await user.click(screen.getByRole('button', { name: /Edit metadata/i }))
    expect(await screen.findByTestId('mock-mutate-drawer')).toHaveTextContent(
      'flux-test'
    )
  })
})
