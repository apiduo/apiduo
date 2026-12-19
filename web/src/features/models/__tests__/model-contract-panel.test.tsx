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

import {
  deleteModelContract,
  getModelContract,
  listContractTemplates,
  previewModelContract,
  saveModelContract,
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
    n: { type: 'integer', min: 1 },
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
  template_id: image.id,
  template_source: 'template',
}
function saved(revision: number, max: number): ContractView {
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
      delta: { params: { n: { max } }, async: true },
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

function renderPanel() {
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
        <ModelContractPanel model={model} />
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
    expect(screen.queryByText('Operation contract')).not.toBeInTheDocument()
    expect(getModelContract).not.toHaveBeenCalled()
    expect(listContractTemplates).not.toHaveBeenCalled()
    rerender(catalog(model.id))
    const max = await screen.findByLabelText('n.max')
    const metadata = result.current.getValues()
    fireEvent.change(max, { target: { value: '3' } })
    expect(max).toHaveValue(3)
    expect(result.current.getValues()).toEqual(metadata)
    expect(result.current.formState.isDirty).toBe(false)
  })

  it('uses the inferred template and shows controls only for editable constraints', async () => {
    renderPanel()
    expect(
      await screen.findByText(
        /Using template images.generate@1 from this model's endpoints/
      )
    ).toBeVisible()
    expect(screen.getByRole('combobox', { name: 'Template' })).toHaveValue(
      image.id
    )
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
    expect(screen.getByLabelText('image.max_items')).toHaveValue(null)
    expect(screen.getByLabelText('n.min')).toHaveAttribute('placeholder', '1')
  })

  it('falls back to the first template and clears overrides when switching templates', async () => {
    vi.mocked(getModelContract).mockResolvedValueOnce({
      ...detail,
      template_id: undefined,
      template_source: undefined,
    })
    const { user } = renderPanel()
    expect(await screen.findByText(/No template matches/)).toBeVisible()
    const select = screen.getByRole('combobox')
    expect(select).toHaveValue(speech.id)
    expect(
      screen.queryByRole('checkbox', { name: 'Async' })
    ).not.toBeInTheDocument()
    await user.type(screen.getByLabelText('speed.default'), '1.5')
    await user.selectOptions(select, image.id)
    expect(screen.getByLabelText('n.max')).toBeVisible()
    await user.click(screen.getByRole('checkbox', { name: 'Async' }))
    await user.type(screen.getByLabelText('Max prompt characters'), '123')
    await user.selectOptions(select, speech.id)
    expect(screen.getByLabelText('speed.default')).toHaveValue('')
    expect(screen.getByLabelText('Max prompt characters')).toHaveValue(null)
    expect(screen.queryByLabelText('n.max')).not.toBeInTheDocument()
    await user.selectOptions(select, image.id)
    expect(screen.getByRole('checkbox', { name: 'Async' })).not.toBeChecked()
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
        example: { model: 'demo' },
        mcp_parameters: { n: { max: 4, required: false } },
        json_schema: { type: 'object' },
      },
    })
    const { user, submit, client } = renderPanel()
    const max = await screen.findByLabelText('n.max')
    await user.type(max, '4{Enter}')
    await user.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('Valid')).toBeVisible()
    const delta = { params: { n: { max: 4 } } }
    expect(previewModelContract).toHaveBeenCalledWith({
      model_id: 7,
      template: image.id,
      delta,
    })
    const table = within(screen.getByRole('table'))
    expect(table.getByText('Override')).toBeVisible()
    expect(table.getByText('Template')).toBeVisible()
    expect(table.getByText(/max=4/)).toBeVisible()
    expect(table.getByText('Image count')).toBeVisible()
    expect(screen.getByText(/"model": "demo"/)).toBeVisible()
    expect(screen.getByText(/"max": 4/)).toBeVisible()
    const schema = screen.getByText(/"type": "object"/)
    expect(schema).not.toBeVisible()
    await user.click(screen.getByText('JSON schema'))
    expect(schema).toBeVisible()
    vi.mocked(saveModelContract).mockResolvedValueOnce(saved(1, 4))
    vi.mocked(getModelContract).mockResolvedValueOnce(saved(1, 4))
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    await user.click(screen.getByRole('button', { name: 'Save contract' }))
    expect(await screen.findByText(/Saved · revision 1/)).toBeVisible()
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 0,
      template: image.id,
      delta,
    })
    expect(toast.success).toHaveBeenCalledWith('Operation contract saved')
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['model-contract', 7] })
    expect(screen.queryByText('Valid')).not.toBeInTheDocument()
    expect(submit).not.toHaveBeenCalled()
  })

  it.each(['Preview', 'Save contract'])(
    'shows structured validation errors from %s',
    async (action) => {
      if (action === 'Preview') {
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
    expect(screen.getByRole('button', { name: 'Preview' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save contract' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Save metadata' }))
    expect(submit).toHaveBeenCalledOnce()
    expect(saveModelContract).not.toHaveBeenCalled()
    fireEvent.change(extra, {
      target: { value: '{"seed":{"type":"integer"}}' },
    })
    expect(screen.getByRole('button', { name: 'Preview' })).toBeEnabled()
  })

  it('sends the read revision and explicit async false, then reloads the conflicting revision into the draft', async () => {
    vi.mocked(getModelContract)
      .mockResolvedValueOnce(saved(2, 4))
      .mockResolvedValueOnce(saved(3, 6))
    vi.mocked(saveModelContract).mockRejectedValueOnce({
      response: {
        status: 409,
        data: { code: 'MODEL_CONTRACT_CONFLICT', current_revision: 3 },
      },
    })
    const { user } = renderPanel()
    expect(await screen.findByLabelText('n.max')).toHaveValue(4)
    await user.click(screen.getByRole('checkbox', { name: 'Async' }))
    await user.click(screen.getByRole('button', { name: 'Save contract' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('revision 3')
    expect(saveModelContract).toHaveBeenCalledWith(7, {
      expected_revision: 2,
      template: image.id,
      delta: { async: false, params: { n: { max: 4 } } },
    })
    expect(screen.getByRole('button', { name: 'Save contract' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Reload' }))
    expect(await screen.findByText(/Saved · revision 3/)).toBeVisible()
    expect(screen.getByLabelText('n.max')).toHaveValue(6)
    expect(screen.getByRole('checkbox', { name: 'Async' })).toBeChecked()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('confirms deletion with the saved revision and refreshes inherited state', async () => {
    vi.mocked(getModelContract)
      .mockResolvedValueOnce(saved(4, 2))
      .mockResolvedValueOnce({
        ...detail,
        template_source: 'alias',
        inherited_from: 'demo-primary',
        outdated: true,
      })
    vi.mocked(deleteModelContract).mockResolvedValueOnce({ deleted: true })
    const { user, submit } = renderPanel()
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
    expect(screen.getByText('Template has a newer version')).toBeVisible()
    expect(screen.getByLabelText('n.max')).toHaveValue(null)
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
      await screen.findByRole('button', { name: 'Save contract' })
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Exact matches only'
    )
    expect(submit).not.toHaveBeenCalled()
  })
})
