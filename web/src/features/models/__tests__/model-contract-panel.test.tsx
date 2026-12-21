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
import {
  fireEvent,
  render,
  renderHook,
  screen,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm } from 'react-hook-form'
import { toast } from 'sonner'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { Form } from '@/components/ui/form'
import type { OperationContractSummary } from '@/lib/operation-contracts'

import {
  deleteModelContract,
  getModelContract,
  listContractTemplates,
  previewModelContract,
  saveModelContract,
  type ContractDelta,
  type ContractTemplate,
  type ContractView,
} from '../api-contracts'
import { ModelCatalogFields } from '../components/drawers/model-catalog-fields'
import { ModelContractPanel } from '../components/drawers/model-contract-panel'
import {
  MODEL_FORM_DEFAULT_VALUES,
  type ModelFormInput,
  type ModelFormValues,
} from '../lib/model-form'

vi.mock('../api-contracts')
vi.mock('sonner', () => ({ toast: { success: vi.fn() } }))

const model = {
  id: 7,
  model_name: 'demo',
  status: 1,
  name_rule: 0,
  created_time: 1,
  updated_time: 1,
  sync_official: 0,
}

const image: ContractTemplate = {
  id: 'images.generate@1',
  operation: 'images.generate',
  version: 1,
  title: 'Image generation',
  description: '',
  method: 'POST',
  path: '/v1/images/generations',
  endpoint_types: ['image-generation'],
  model_selector: 'body',
  response_kind: 'images',
  execution: 'sync_or_async',
  async_operation: {
    method: 'POST',
    path: '/async/v1/images/generations',
    poll: { method: 'GET', path: '/async/v1/images/generations/{id}' },
  },
  required: ['model', 'prompt'],
  params: {
    model: { type: 'string' },
    prompt: { type: 'string', max_chars: 4000 },
    n: { type: 'integer', min: 1, note: 'Image count' },
    image: { type: 'array' },
    response_format: { type: 'string', enum: ['url', 'b64_json'] },
  },
}
const speech: ContractTemplate = {
  ...image,
  id: 'audio.speech@1',
  operation: 'audio.speech',
  title: 'Speech',
  endpoint_types: [],
  path: '/v1/audio/speech',
  response_kind: 'audio',
  execution: 'sync',
  async_operation: undefined,
  required: ['model', 'input'],
  params: {
    model: { type: 'string' },
    input: { type: 'string' },
    speed: { type: 'number', min: 0.25, max: 4 },
  },
}
const detail: ContractView = {
  model_id: 7,
  model_name: 'demo',
  endpoint_types: image.endpoint_types,
  contract: null,
  outdated: false,
  can_save_independently: true,
  template_id: image.id,
  template_source: 'template',
}
const operations: OperationContractSummary[] = [image, speech].map(
  (template) => ({
    template_id: template.id,
    operation: template.operation,
    title: template.title,
    endpoint_type: template.endpoint_types[0] ?? '',
    method: template.method,
    path: template.path,
    async: false,
    source: template === image ? 'contract' : 'template',
    evidence: template === image ? 'explicit' : 'declared',
    protocol_mode: 'native',
    required: template.required,
    params: {},
    example: {},
  })
)

function saved(revision: number, delta: ContractDelta): ContractView {
  return {
    ...detail,
    template_source: 'contract',
    contract: {
      id: 1,
      model_id: 7,
      model_name: 'demo',
      template: image.id,
      created_at: 1,
      updated_at: 1,
      revision,
      delta,
    },
  }
}
const issue = {
  code: 'RANGE_INVALID',
  field: 'params.n.max',
  message: 'Invalid range',
  hint: 'Increase the upper bound.',
}

beforeEach(() => {
  vi.mocked(listContractTemplates).mockResolvedValue([speech, image])
  vi.mocked(getModelContract).mockResolvedValue(detail)
})

function renderPanel(row = model) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: Infinity },
      mutations: { retry: false },
    },
  })
  const submit = vi.fn()
  render(
    <QueryClientProvider client={client}>
      <form
        onSubmit={(event) => {
          event.preventDefault()
          submit()
        }}
      >
        <ModelContractPanel model={row} />
        <button type='submit'>Save metadata</button>
      </form>
    </QueryClientProvider>
  )
  return { client, submit, user: userEvent.setup() }
}

describe('ModelContractPanel', () => {
  it('only mounts for a persisted model and keeps contract edits out of the metadata form', async () => {
    const { result } = renderHook(() =>
      useForm<ModelFormInput, unknown, ModelFormValues>({
        defaultValues: MODEL_FORM_DEFAULT_VALUES,
      })
    )
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const catalog = (id: number) => (
      <QueryClientProvider client={client}>
        <Form {...result.current}>
          <ModelCatalogFields form={result.current} model={{ ...model, id }} />
        </Form>
      </QueryClientProvider>
    )
    const { rerender } = render(catalog(0))
    expect(screen.queryByText('Operation parameters')).not.toBeInTheDocument()
    expect(getModelContract).not.toHaveBeenCalled()
    expect(listContractTemplates).not.toHaveBeenCalled()
    rerender(catalog(model.id))
    const max = await screen.findByLabelText('n.max')
    const metadata = result.current.getValues()
    fireEvent.change(max, { target: { value: '3' } })
    expect(max).toHaveValue('3')
    expect(result.current.getValues()).toEqual(metadata)
    expect(result.current.formState.isDirty).toBe(false)
  })

  it('reads the selected operation without leaking the saved delta and confirms replacement before PUT', async () => {
    const initial = {
      ...saved(4, { params: { n: { max: 3 } } }),
      operations,
      selected_operation: image.operation,
      override_operation: image.operation,
    }
    vi.mocked(getModelContract)
      .mockResolvedValueOnce(initial)
      .mockResolvedValueOnce({
        ...initial,
        selected_operation: speech.operation,
        template_id: speech.id,
        can_save_independently: false,
      })
    vi.mocked(saveModelContract).mockResolvedValueOnce(initial)
    const { user } = renderPanel()
    expect(
      await screen.findByRole('button', { name: /Images/ })
    ).toHaveAttribute('aria-pressed', 'true')
    const choice = screen.getByRole('button', { name: /Speech/ })
    expect(choice).toHaveTextContent('Declared')
    expect(choice).toHaveTextContent('Native protocol')
    await user.click(choice)
    expect(
      await screen.findByText(/Saving will replace the settings for Images/)
    ).toBeVisible()
    expect(getModelContract).toHaveBeenCalledWith(model.id, speech.operation)
    expect(screen.getByLabelText('Extra parameters (JSON)')).toHaveValue('')
    expect(screen.queryByRole('button', { name: 'Reset overrides' })).toBeNull()
    await user.type(screen.getByLabelText('speed.default'), '1.2')
    await user.click(
      screen.getByRole('button', { name: 'Save special limits' })
    )
    expect(saveModelContract).not.toHaveBeenCalled()
    const dialog = within(await screen.findByRole('alertdialog'))
    await user.click(dialog.getByRole('button', { name: 'Replace' }))
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 4,
      template: speech.id,
      delta: { params: { speed: { default: 1.2 } } },
    })
  })

  it('keeps the draft and original revision after metadata invalidation', async () => {
    vi.mocked(getModelContract)
      .mockResolvedValueOnce(saved(2, {}))
      .mockResolvedValueOnce(saved(3, { params: { n: { max: 2 } } }))
    vi.mocked(saveModelContract).mockResolvedValueOnce(saved(4, {}))
    const { user, client } = renderPanel()
    await user.type(await screen.findByLabelText('n.max'), '4')
    await client.invalidateQueries({ queryKey: ['model-contract'] })
    expect(screen.getByLabelText('n.max')).toHaveValue('4')
    await user.click(
      screen.getByRole('button', { name: 'Save special limits' })
    )
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 2,
      template: image.id,
      delta: { params: { n: { max: 4 } } },
    })
  })

  it('keeps object properties read-only and does not offer unsupported fields', async () => {
    const nested: ContractTemplate = {
      ...speech,
      params: {
        generationConfig: {
          type: 'object',
          properties: { maxOutputTokens: { type: 'integer', min: 1 } },
        },
      },
      model_selector: 'path',
      required: [],
    }
    vi.mocked(listContractTemplates).mockResolvedValueOnce([nested])
    vi.mocked(getModelContract).mockResolvedValueOnce({
      ...detail,
      template_id: nested.id,
    })
    renderPanel()
    expect(
      await screen.findByText('generationConfig.maxOutputTokens')
    ).toBeVisible()
    expect(screen.queryByLabelText('generationConfig.default')).toBeNull()
    expect(
      screen.queryByLabelText('generationConfig.maxOutputTokens.default')
    ).toBeNull()
    expect(screen.queryByLabelText('Max prompt characters')).toBeNull()
  })

  it('uses the inferred template and shows controls only for editable constraints', async () => {
    renderPanel()
    expect(await screen.findByText('Automatically matched')).toBeVisible()
    expect(
      screen.getByRole('combobox', { name: 'Standard request format' })
    ).toHaveValue(image.id)
    expect(
      screen.queryByRole('button', { name: 'Reset overrides' })
    ).not.toBeInTheDocument()
    const selector = within(screen.getByRole('group', { name: 'model' }))
    expect(selector.getByText('Required')).toBeVisible()
    expect(selector.queryByRole('textbox')).not.toBeInTheDocument()
    const prompt = within(screen.getByRole('group', { name: 'prompt' }))
    expect(prompt.queryByRole('checkbox')).not.toBeInTheDocument()
    expect(prompt.getByLabelText('prompt.max_chars')).toHaveAttribute(
      'placeholder',
      '4000'
    )
    expect(screen.getByLabelText('response_format.enum')).toHaveAttribute(
      'placeholder',
      'url, b64_json'
    )
    expect(screen.queryByLabelText('prompt.enum')).not.toBeInTheDocument()
    expect(screen.getByLabelText('image.max_items')).toHaveValue('')
    expect(screen.getByLabelText('n.min')).toHaveAttribute('placeholder', '1')
  })

  it('starts without a template for an unmatched model and confirms before losing edits', async () => {
    vi.mocked(getModelContract).mockResolvedValueOnce({
      ...detail,
      template_id: undefined,
      template_source: undefined,
    })
    const { user } = renderPanel()
    const select = await screen.findByRole('combobox')
    expect(select).toHaveValue('')
    expect(
      screen.getByRole('option', { name: 'Select an operation' })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Save special limits' })
    ).not.toBeInTheDocument()
    await user.selectOptions(select, speech.id)
    expect(
      screen.queryByLabelText('Max prompt characters')
    ).not.toBeInTheDocument()
    await user.type(screen.getByLabelText('speed.default'), '1.5')
    await user.selectOptions(screen.getByRole('combobox'), image.id)
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Cancel',
      })
    )
    expect(screen.getByLabelText('speed.default')).toHaveValue('1.5')
    await user.selectOptions(screen.getByRole('combobox'), image.id)
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Discard changes',
      })
    )
    expect(screen.getByLabelText('n.max')).toHaveValue('')
    expect(screen.getByLabelText('Max prompt characters')).toHaveValue('')
  })

  it('previews only n.max, shows the effective table and projections, then saves revision zero independently', async () => {
    vi.mocked(previewModelContract).mockResolvedValueOnce({
      valid: true,
      errors: [],
      template_id: image.id,
      effective: {
        ...image,
        template_id: image.id,
        async: false,
        params: {
          n: {
            type: 'integer',
            min: 1,
            max: 4,
            required: false,
            source: 'override',
            default: 2,
            note: 'Image count',
          },
          prompt: { type: 'string', required: true, source: 'template' },
        },
      },
      projections: {
        example: { model: 'old-example' },
        request_example: {
          method: 'POST',
          path: '/v1/images/generations',
          body: { model: 'demo', n: 2 },
        },
        mcp_parameters: { n: { max: 4, required: false } },
        json_schema: { type: 'object' },
      },
    })
    const { user, submit, client } = renderPanel()
    const max = await screen.findByLabelText('n.max')
    await user.type(max, '4{Enter}')
    await user.click(
      screen.getByRole('button', { name: 'Preview customer documentation' })
    )
    expect(await screen.findByText('Valid contract')).toBeVisible()
    const delta = { params: { n: { max: 4 } } }
    expect(previewModelContract).toHaveBeenCalledWith({
      model_id: 7,
      template: image.id,
      delta,
    })
    const table = within(screen.getByRole('table'))
    expect(table.getByText('Override')).toBeVisible()
    expect(table.getByText('Template')).toBeVisible()
    expect(table.getByText(/1–4/)).toBeVisible()
    expect(table.getByText('Image count')).toBeVisible()
    expect(
      screen.getByText('POST /v1/images/generations', { selector: 'code' })
    ).toBeVisible()
    expect(screen.getByText(/"model": "demo"/)).toBeVisible()
    expect(screen.queryByText(/old-example/)).not.toBeInTheDocument()
    await user.click(screen.getByText('MCP parameters'))
    expect(screen.getByText(/"max": 4/)).toBeVisible()
    const schema = screen.getByText(/"type": "object"/)
    expect(schema).not.toBeVisible()
    await user.click(screen.getByText('JSON schema'))
    expect(schema).toBeVisible()
    vi.mocked(saveModelContract).mockResolvedValueOnce(saved(1, delta))
    vi.mocked(getModelContract).mockResolvedValueOnce(saved(1, delta))
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    await user.click(
      screen.getByRole('button', { name: 'Save special limits' })
    )
    expect(await screen.findByText(/Saved · revision 1/)).toBeVisible()
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 0,
      template: image.id,
      delta,
    })
    expect(toast.success).toHaveBeenCalledWith('Operation contract saved')
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['model-contract', 7] })
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['pricing'] })
    expect(screen.queryByText('Valid contract')).not.toBeInTheDocument()
    expect(submit).not.toHaveBeenCalled()
  })

  it('submits an untouched saved contract with empty strings, a typed enum and async unchanged', async () => {
    const delta = {
      async: true,
      params: {
        n: { note: '', enum: [1, 2], required: false },
        prompt: { default: '' },
      },
    }
    vi.mocked(getModelContract).mockResolvedValueOnce(saved(2, delta))
    vi.mocked(saveModelContract).mockResolvedValueOnce(saved(3, delta))
    const { user } = renderPanel()
    expect(await screen.findByLabelText('n.enum')).toHaveValue('[1,2]')
    expect(screen.getByLabelText('n.note')).toHaveAttribute('placeholder', '""')
    expect(screen.getByLabelText('prompt.default')).toHaveAttribute(
      'placeholder',
      '""'
    )
    await user.click(
      screen.getByRole('button', { name: 'Save special limits' })
    )
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 2,
      template: image.id,
      delta,
    })
  })

  it('can set empty overrides and restore inheritance without discarding sibling edits', async () => {
    vi.mocked(getModelContract).mockResolvedValueOnce(
      saved(1, {
        params: {
          n: {
            max: 4,
            note: 'Limit',
            default: 2,
            enum: [1, 2],
            required: false,
          },
        },
      })
    )
    const { user, submit } = renderPanel()
    await user.clear(await screen.findByLabelText('n.note'))
    await user.clear(screen.getByLabelText('n.max'))
    await user.clear(screen.getByLabelText('n.enum'))
    await user.click(screen.getByRole('button', { name: 'Inherit n.required' }))
    await user.click(screen.getByRole('button', { name: 'Inherit n.default' }))
    screen.getByRole('button', { name: 'Set empty prompt.default' }).focus()
    await user.keyboard('{Enter}')
    await user.click(
      screen.getByRole('button', { name: 'Set empty prompt.note' })
    )
    await user.click(
      screen.getByRole('button', { name: 'Inherit prompt.note' })
    )
    expect(screen.getByLabelText('n.enum')).toHaveValue('')
    expect(screen.getByLabelText('prompt.default')).toHaveAttribute(
      'placeholder',
      '""'
    )
    await user.click(
      screen.getByRole('button', { name: 'Preview customer documentation' })
    )
    expect(previewModelContract).toHaveBeenCalledWith({
      model_id: 7,
      template: image.id,
      delta: { params: { n: { note: '' }, prompt: { default: '' } } },
    })
    expect(submit).not.toHaveBeenCalled()
  })

  it('blocks invalid array and number edits and previews the corrected array as JSON', async () => {
    const { user } = renderPanel()
    const array = await screen.findByLabelText('image.default')
    fireEvent.change(array, { target: { value: '{}' } })
    expect(array).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Enter a JSON array for image.default.'
    )
    expect(
      screen.getByRole('button', { name: 'Save special limits' })
    ).toBeDisabled()
    fireEvent.change(array, { target: { value: '["url"]' } })
    expect(array).toHaveAttribute('aria-invalid', 'false')
    const max = screen.getByLabelText('n.max')
    fireEvent.change(max, { target: { value: '1e' } })
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Enter a number for n.max.'
    )
    expect(
      screen.getByRole('button', { name: 'Preview customer documentation' })
    ).toBeDisabled()
    await user.clear(max)
    await user.click(
      screen.getByRole('button', { name: 'Preview customer documentation' })
    )
    expect(previewModelContract).toHaveBeenCalledWith({
      model_id: 7,
      template: image.id,
      delta: { params: { image: { default: ['url'] } } },
    })
  })

  it('keeps rule rows read-only while allowing preview of the loaded contract', async () => {
    const delta = { async: true, params: { n: { max: 4 } } }
    vi.mocked(getModelContract).mockResolvedValueOnce(saved(1, delta))
    vi.mocked(previewModelContract).mockResolvedValueOnce({
      valid: false,
      errors: [issue],
    })
    const { user, client } = renderPanel({ ...model, name_rule: 1 })
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    expect(await screen.findByLabelText('n.max')).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Set empty n.note' })
    ).toBeDisabled()
    expect(
      screen.getByRole('combobox', { name: 'Standard request format' })
    ).toBeDisabled()
    expect(screen.getByLabelText('Extra parameters (JSON)')).toBeDisabled()
    expect(screen.getByLabelText('Max prompt characters')).toBeDisabled()
    for (const checkbox of screen.getAllByRole('checkbox')) {
      expect(checkbox).toHaveAttribute('aria-disabled', 'true')
    }
    expect(
      screen.queryByRole('button', { name: 'Save special limits' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Reset overrides' })
    ).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: 'Preview customer documentation' })
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(issue.message)
    expect(previewModelContract).toHaveBeenCalledWith({
      model_id: 7,
      template: image.id,
      delta,
    })
    expect(invalidate).not.toHaveBeenCalled()
    expect(saveModelContract).not.toHaveBeenCalled()
    expect(deleteModelContract).not.toHaveBeenCalled()
  })

  it('warns before replacing an inherited contract and creates the first alias override at revision zero', async () => {
    const delta = { params: { n: { max: 3 } } }
    vi.mocked(getModelContract)
      .mockResolvedValueOnce({
        ...detail,
        template_source: 'alias',
        inherited_from: 'demo-primary',
      })
      .mockResolvedValueOnce(saved(1, delta))
    vi.mocked(saveModelContract).mockResolvedValueOnce(saved(1, delta))
    const { user } = renderPanel()
    const hint =
      'Saving creates a local override for this alias and replaces the inherited contract.'
    expect(await screen.findByText(hint)).toBeVisible()
    await user.type(screen.getByLabelText('n.max'), '3')
    await user.click(
      screen.getByRole('button', { name: 'Save special limits' })
    )
    expect(await screen.findByText(/Saved · revision 1/)).toBeVisible()
    expect(screen.queryByText(hint)).not.toBeInTheDocument()
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 0,
      template: image.id,
      delta,
    })
  })

  it.each(['Preview customer documentation', 'Save special limits'])(
    'shows structured validation errors from %s',
    async (action) => {
      if (action === 'Preview customer documentation') {
        vi.mocked(previewModelContract).mockResolvedValueOnce({
          valid: false,
          errors: [issue],
        })
      } else {
        vi.mocked(saveModelContract).mockRejectedValueOnce({
          response: {
            status: 400,
            data: {
              code: 'MODEL_CONTRACT_INVALID',
              errors: [issue],
              message: 'Invalid contract',
            },
          },
        })
      }
      const { user } = renderPanel()
      await user.type(await screen.findByLabelText('n.max'), '0')
      await user.click(screen.getByRole('button', { name: action }))
      const alert = await screen.findByRole('alert')
      for (const text of Object.values(issue)) {
        expect(alert).toHaveTextContent(text)
      }
      await user.clear(screen.getByLabelText('n.max'))
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
      expect(toast.success).not.toHaveBeenCalled()
    }
  )

  it('blocks invalid extra JSON and keeps the outer save independent', async () => {
    const { user, submit } = renderPanel()
    const extra = await screen.findByLabelText('Extra parameters (JSON)')
    fireEvent.change(extra, { target: { value: '{' } })
    expect(extra).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByRole('alert')).toHaveTextContent('JSON')
    expect(
      screen.getByRole('button', { name: 'Preview customer documentation' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Save special limits' })
    ).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Save metadata' }))
    expect(submit).toHaveBeenCalledOnce()
    expect(saveModelContract).not.toHaveBeenCalled()
    fireEvent.change(extra, {
      target: { value: '{"seed":{"type":"integer"}}' },
    })
    expect(
      screen.getByRole('button', { name: 'Preview customer documentation' })
    ).toBeEnabled()
  })

  it('sends the read revision and explicit async false, then reloads the conflicting revision into the draft', async () => {
    vi.mocked(getModelContract)
      .mockResolvedValueOnce(
        saved(2, { params: { n: { max: 4 } }, async: true })
      )
      .mockResolvedValueOnce(
        saved(3, { params: { n: { max: 6 } }, async: true })
      )
    vi.mocked(saveModelContract).mockRejectedValueOnce({
      response: {
        status: 409,
        data: { code: 'MODEL_CONTRACT_CONFLICT', current_revision: 3 },
      },
    })
    const { user } = renderPanel()
    expect(await screen.findByLabelText('n.max')).toHaveValue('4')
    await user.click(screen.getByRole('checkbox', { name: 'Async' }))
    await user.click(
      screen.getByRole('button', { name: 'Save special limits' })
    )
    expect(await screen.findByRole('alert')).toHaveTextContent('revision 3')
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 2,
      template: image.id,
      delta: { async: false, params: { n: { max: 4 } } },
    })
    expect(
      screen.getByRole('button', { name: 'Save special limits' })
    ).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Reload' }))
    expect(await screen.findByText(/Saved · revision 3/)).toBeVisible()
    expect(screen.getByLabelText('n.max')).toHaveValue('6')
    expect(screen.getByRole('checkbox', { name: 'Async' })).toBeChecked()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('confirms deletion with the saved revision and refreshes inherited state', async () => {
    vi.mocked(getModelContract)
      .mockResolvedValueOnce(
        saved(4, { params: { n: { max: 2 } }, async: true })
      )
      .mockResolvedValueOnce({
        ...detail,
        template_source: 'alias',
        inherited_from: 'demo-primary',
        outdated: true,
      })
    vi.mocked(deleteModelContract).mockResolvedValueOnce({ deleted: true })
    const { user, submit, client } = renderPanel()
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    await user.click(
      await screen.findByRole('button', { name: 'Reset overrides' })
    )
    const dialog = within(await screen.findByRole('alertdialog'))
    expect(deleteModelContract).not.toHaveBeenCalled()
    await user.click(dialog.getByRole('button', { name: 'Reset overrides' }))
    expect(
      await screen.findByText(/Inherited from the primary model demo-primary/)
    ).toBeVisible()
    expect(deleteModelContract).toHaveBeenCalledWith(7, 4)
    expect(toast.success).toHaveBeenCalledWith('Contract overrides reset')
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['model-contract', 7] })
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['pricing'] })
    expect(screen.getByText('Template has a newer version')).toBeVisible()
    expect(screen.getByLabelText('n.max')).toHaveValue('')
    expect(
      screen.queryByRole('button', { name: 'Reset overrides' })
    ).not.toBeInTheDocument()
    expect(submit).not.toHaveBeenCalled()
  })

  it('allows retry after a load failure and shows the message of other server errors', async () => {
    vi.mocked(getModelContract).mockRejectedValueOnce(
      new Error('Detail unavailable')
    )
    vi.mocked(saveModelContract).mockRejectedValueOnce({
      response: {
        status: 400,
        data: { code: 'MODEL_NOT_CONCRETE', message: 'Exact matches only' },
      },
    })
    const { user, submit } = renderPanel()
    expect(await screen.findByText('Detail unavailable')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await user.click(
      await screen.findByRole('button', { name: 'Save special limits' })
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Exact matches only'
    )
    expect(submit).not.toHaveBeenCalled()
  })
})

function renderCatalog(endpoints: string, row = { ...model, id: 0 }) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const { result } = renderHook(() =>
    useForm<ModelFormInput, unknown, ModelFormValues>({
      defaultValues: { ...MODEL_FORM_DEFAULT_VALUES, endpoints },
    })
  )
  render(
    <QueryClientProvider client={client}>
      <Form {...result.current}>
        <ModelCatalogFields form={result.current} model={row} />
      </Form>
    </QueryClientProvider>
  )
  return { user: userEvent.setup(), form: result.current }
}

describe('operation presets', () => {
  it('shows published and pending routes while preserving custom names and existing custom paths', async () => {
    vi.mocked(getModelContract).mockResolvedValueOnce({
      ...detail,
      operations,
      candidates: [
        {
          operation: 'messages.create',
          protocol_mode: 'converted',
          publishable: false,
          evidence: 'unknown',
        },
      ],
    })
    const original = {
      internal: { method: 'GET', path: '/custom' },
      openai: '/special/path',
    }
    const { form, user } = renderCatalog(JSON.stringify(original), model)
    expect(await screen.findByText('Protocol conversion')).toBeVisible()
    expect(screen.getByText('Pending confirmation')).toBeVisible()
    expect(
      screen.getByText('POST /v1/images/generations', { selector: 'code' })
    ).toBeVisible()
    expect(
      screen.getByRole('checkbox', { name: /OpenAI Chat/ })
    ).toHaveAttribute('aria-disabled', 'true')
    const claude = screen.getByRole('checkbox', { name: /Claude Messages/ })
    await user.click(claude)
    await user.click(screen.getByRole('checkbox', { name: /Rerank/ }))
    expect(form.getValues('endpoints')).toBe(
      JSON.stringify(
        { ...original, anthropic: '/v1/messages', 'jina-rerank': '/v1/rerank' },
        null,
        2
      )
    )
    expect(form.getFieldState('endpoints').isDirty).toBe(true)
    await user.click(claude)
    expect(form.getValues('endpoints')).toBe(
      JSON.stringify({ ...original, 'jina-rerank': '/v1/rerank' }, null, 2)
    )
    expect(saveModelContract).not.toHaveBeenCalled()
  })
  it('shows template parameter examples for a new model without querying model details', async () => {
    vi.mocked(listContractTemplates).mockResolvedValueOnce([
      {
        ...speech,
        endpoint_types: ['openai'],
        params: { input: { type: 'string', example: 'Hello' } },
      },
    ])
    const { user } = renderCatalog('')
    await user.click(screen.getByRole('checkbox', { name: /OpenAI Chat/ }))
    await user.click(
      await screen.findByText('Standard request format · Example')
    )
    expect(screen.getByText('"Hello"')).toBeVisible()
    expect(getModelContract).not.toHaveBeenCalled()
  })

  it.each(['', '["openai"]'])(
    'merges presets with the supported metadata shape %s',
    async (text) => {
      const { form, user } = renderCatalog(text)
      await user.click(screen.getByRole('checkbox', { name: /Gemini/ }))
      expect(JSON.parse(form.getValues('endpoints') ?? '')).toEqual({
        ...(text ? { openai: '/v1/chat/completions' } : {}),
        gemini: '/v1beta/models/{model}:generateContent',
      })
    }
  )
  it.each(['{', '["unknown"]', 'null', '[{"custom":true}]'])(
    'does not overwrite unrecognized endpoint data %s',
    async (text) => {
      const { form } = renderCatalog(text)
      expect(screen.getByText(/Review the endpoints JSON/)).toBeVisible()
      expect(screen.getByRole('checkbox', { name: /Gemini/ })).toHaveAttribute(
        'aria-disabled',
        'true'
      )
      expect(form.getValues('endpoints')).toBe(text)
    }
  )
})
