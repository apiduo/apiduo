import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { AxiosError } from 'axios'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  deleteModelContract,
  getModelContract,
  listContractTemplates,
  previewModelContract,
  saveModelContract,
  type ContractDelta,
  type ContractError,
  type ContractTemplate,
  type ContractView,
} from '../../api-contracts'
import type { Model } from '../../types'
import { contractDelta, contractDraft } from './model-contract-delta'
import { ModelContractFields } from './model-contract-fields'
import { ContractIssues, ModelContractPreview } from './model-contract-preview'

function ContractSummary({ detail }: { detail: ContractView }) {
  const { t } = useTranslation()
  const { contract, inherited_from, template_id } = detail
  let summary
  if (contract) {
    summary = t('Saved · revision {{revision}} · {{template}}', {
      revision: contract.revision,
      template: contract.template,
    })
  } else if (!inherited_from) {
    summary = template_id
      ? t(
          "Using template {{template_id}} from this model's endpoints; no per-model overrides saved.",
          { template_id }
        )
      : t(
          "No template matches this model's endpoints. Pick a template to declare parameters."
        )
  }
  return (
    <div className='text-muted-foreground grid gap-1 text-xs break-words'>
      {summary && <p>{summary}</p>}
      {inherited_from && (
        <p>
          {t('Inherited from the primary model {{name}}.', {
            name: inherited_from,
          })}
        </p>
      )}
      {inherited_from && !contract && (
        <p>
          {t(
            'Saving creates a local override for this alias and replaces the inherited contract.'
          )}
        </p>
      )}
      {detail.outdated && (
        <Badge variant='warning'>{t('Template has a newer version')}</Badge>
      )}
    </div>
  )
}

type ContractAction =
  | { action: 'preview' | 'save'; delta: ContractDelta }
  | { action: 'reset' }

function ContractEditor(props: {
  modelId: number
  readOnly: boolean
  detail: ContractView
  templates: ContractTemplate[]
  initial: ContractTemplate
  fetching: boolean
  reload: () => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const queryClient = useQueryClient()
  const { modelId, detail, templates } = props
  const { contract } = detail
  const [template, setTemplate] = useState(props.initial)
  const [draft, setDraft] = useState(() =>
    contractDraft(props.initial, contract?.delta)
  )
  const [confirm, setConfirm] = useState(false)
  const result = contractDelta(template, draft)
  const revision = contract?.revision ?? 0
  const mutation = useMutation({
    meta: { errorToast: false },
    mutationFn: async (request: ContractAction) => {
      if (request.action === 'reset') {
        await deleteModelContract(modelId, revision)
        return
      }
      const body = { template: template.id, delta: request.delta }
      if (request.action === 'preview') {
        return previewModelContract({ model_id: modelId, ...body })
      }
      await saveModelContract(modelId, { expected_revision: revision, ...body })
    },
    onSuccess: async (_, request) => {
      if (request.action === 'preview') return
      toast.success(
        request.action === 'save'
          ? t('Operation contract saved')
          : t('Contract overrides reset')
      )
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: ['model-contract', modelId],
        }),
        queryClient.invalidateQueries({ queryKey: ['pricing'] }),
      ])
    },
  })
  const error = mutation.error as AxiosError<ContractError> | null
  const failure = error?.response?.data
  const conflict = failure?.code === 'MODEL_CONTRACT_CONFLICT'
  const issues =
    failure?.code === 'MODEL_CONTRACT_INVALID' ? failure.errors : undefined
  const busy = props.fetching || mutation.isPending
  const blocked = busy || conflict
  const disabled = blocked || props.readOnly
  let validation
  if (result.error === 'extra') {
    validation = t('Enter a JSON object with one object per extra parameter.')
  }
  if (result.error === 'model') {
    validation = t('The model parameter is read-only.')
  }
  if (result.error === 'boolean') {
    validation = t('Enter true or false for {{field}}.', {
      field: result.field,
    })
  }
  if (result.error === 'number') {
    validation = t('Enter a number for {{field}}.', { field: result.field })
  }
  if (result.error === 'array') {
    validation = t('Enter a JSON array for {{field}}.', { field: result.field })
  }

  return (
    <>
      <ContractSummary detail={detail} />
      {/* form="" on the controls isolates Enter and native validation from the metadata form. */}
      <fieldset
        className='grid min-w-0 grid-cols-1 gap-3'
        disabled={disabled}
        aria-busy={busy}
      >
        <div className='grid gap-2'>
          <Label htmlFor={id}>{t('Template')}</Label>
          <NativeSelect
            id={id}
            form=''
            className='w-full'
            value={template.id}
            onChange={(event) => {
              const next = templates.find(
                (item) => item.id === event.target.value
              )
              if (!next) return
              mutation.reset()
              setTemplate(next)
              setDraft(contractDraft(next))
            }}
          >
            {templates.map((item) => (
              <NativeSelectOption key={item.id} value={item.id}>
                {item.id} — {item.title}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <ModelContractFields
          template={template}
          draft={draft}
          savedAsync={
            template.id === contract?.template
              ? contract.delta?.async
              : undefined
          }
          disabled={disabled}
          invalidField={result.error ? result.field : undefined}
          invalidExtra={result.error === 'extra' || result.error === 'model'}
          onChange={(value) => {
            mutation.reset()
            setDraft(value)
          }}
        />
        {result.error && (
          <p className='text-destructive text-sm' role='alert'>
            {validation}
          </p>
        )}
      </fieldset>
      <div className='flex flex-wrap items-center gap-2'>
        <Button
          type='button'
          variant='secondary'
          disabled={blocked || !result.delta}
          onClick={() =>
            result.delta &&
            mutation.mutate({ action: 'preview', delta: result.delta })
          }
        >
          {t('Preview')}
        </Button>
        {!props.readOnly && (
          <Button
            type='button'
            disabled={blocked || !result.delta}
            onClick={() =>
              result.delta &&
              mutation.mutate({ action: 'save', delta: result.delta })
            }
          >
            {t('Save contract')}
          </Button>
        )}
        {!props.readOnly && contract && (
          <Button
            type='button'
            variant='outline'
            disabled={blocked}
            onClick={() => setConfirm(true)}
          >
            {t('Reset overrides')}
          </Button>
        )}
        {busy && <LoadingState inline size='sm' />}
      </div>
      {conflict && (
        <Alert className='border-warning'>
          <AlertDescription className='flex flex-wrap items-center gap-2'>
            {t(
              'The contract changed meanwhile (revision {{current_revision}}). Reload before saving.',
              { current_revision: failure.current_revision }
            )}
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={busy}
              onClick={props.reload}
            >
              {t('Reload')}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      {issues?.length ? <ContractIssues issues={issues} /> : null}
      {error && !conflict && !issues?.length && (
        <Alert variant='destructive'>
          <AlertDescription>{getServerErrorMessage(error)}</AlertDescription>
        </Alert>
      )}
      {mutation.data && <ModelContractPreview result={mutation.data} />}
      <ConfirmDialog
        open={confirm && !props.readOnly}
        onOpenChange={setConfirm}
        title={t('Reset overrides?')}
        desc={t(
          'This removes the saved contract for {{name}} and discards unsaved contract changes.',
          { name: detail.model_name }
        )}
        confirmText={t('Reset overrides')}
        destructive
        disabled={disabled}
        handleConfirm={() => {
          setConfirm(false)
          mutation.mutate({ action: 'reset' })
        }}
      />
    </>
  )
}

export function ModelContractPanel({ model }: { model: Model }) {
  const { t } = useTranslation()
  const readOnly = (model.name_rule ?? 0) !== 0
  const detail = useQuery({
    queryKey: ['model-contract', model.id],
    queryFn: () => getModelContract(model.id),
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false, errorPage: false },
  })
  const templates = useQuery({
    queryKey: ['model-contract-templates'],
    queryFn: listContractTemplates,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false, errorPage: false },
  })
  const error = detail.error ?? templates.error
  const selected = detail.data?.contract?.template || detail.data?.template_id
  const initial = selected
    ? templates.data?.find((item) => item.id === selected)
    : templates.data?.[0]
  let content
  if (detail.isPending || templates.isPending) {
    content = <LoadingState inline size='sm' message={t('Loading...')} />
  } else if (error || !initial || !detail.data || !templates.data) {
    content = (
      <ErrorState
        className='min-h-0 p-2'
        title={t('Could not load the operation contract.')}
        description={
          error
            ? getServerErrorMessage(error)
            : t('No matching contract template is available.')
        }
        onRetry={() => {
          void detail.refetch()
          void templates.refetch()
        }}
      />
    )
  } else {
    content = (
      <ContractEditor
        key={`${model.id}-${detail.dataUpdatedAt}`}
        modelId={model.id}
        readOnly={readOnly}
        detail={detail.data}
        templates={templates.data}
        initial={initial}
        fetching={detail.isFetching}
        reload={() => void detail.refetch()}
      />
    )
  }
  return (
    <SideDrawerSection className='min-w-0 gap-3'>
      <SideDrawerSectionHeader
        title={t('Operation contract')}
        description={
          readOnly
            ? t('Contracts are read-only for model matching rules.')
            : t('Save contract changes separately from model metadata.')
        }
      />
      {content}
    </SideDrawerSection>
  )
}
