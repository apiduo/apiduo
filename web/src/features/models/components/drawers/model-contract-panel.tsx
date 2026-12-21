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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { AxiosError } from 'axios'
import { useId, useState, type ReactNode } from 'react'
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
import {
  NativeSelect,
  NativeSelectOption,
  NativeSelectOptGroup,
} from '@/components/ui/native-select'
import {
  evidenceLabel,
  operationTitle,
  protocolLabel,
  sourceLabel,
} from '@/lib/operation-contract-labels'
import {
  getServerErrorMessage,
  translateServerText,
} from '@/lib/server-error-message'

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
import {
  ContractIssues,
  ModelContractPreview,
  PublishedOperation,
} from './model-contract-preview'

function ContractSummary({ detail }: { detail: ContractView }) {
  const { t } = useTranslation()
  const { contract, template_id } = detail
  const inherited =
    detail.inherited_from ||
    (detail.operations?.some((op) => op.source === 'alias') && detail.alias_of)
  let summary
  if (contract) {
    summary = t('Saved · revision {{revision}} · {{template}}', {
      revision: contract.revision,
      template: contract.template,
    })
  } else if (template_id && !inherited) {
    summary = t('Automatically matched')
  }
  return (
    <div className='text-muted-foreground grid gap-1 text-xs break-words'>
      {summary && <p>{summary}</p>}
      {inherited && (
        <p>
          {t('Inherited from the primary model {{name}}.', {
            name: inherited,
          })}
        </p>
      )}
      {inherited && !contract && (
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

type SelectionProps = {
  detail: ContractView
  templates: ContractTemplate[]
  readOnly: boolean
  onSelect: (template: ContractTemplate) => void
}

function OperationSelector(
  props: SelectionProps & { current?: ContractTemplate; blocked: boolean }
) {
  const { t } = useTranslation()
  const id = useId()
  const groups = new Map<string, ContractTemplate[]>()
  for (const template of props.templates) {
    const versions = groups.get(template.operation) ?? []
    versions.push(template)
    groups.set(template.operation, versions)
  }
  const select = (value: string) => {
    const next = props.templates.find((item) => item.id === value)
    if (next && next.id !== props.current?.id) props.onSelect(next)
  }
  return (
    <div className='grid min-w-0 gap-2'>
      {props.detail.operations?.map((op) => (
        <Button
          key={op.operation}
          type='button'
          className='h-auto flex-wrap justify-start whitespace-normal'
          variant={
            op.operation === props.current?.operation ? 'secondary' : 'outline'
          }
          aria-pressed={op.operation === props.current?.operation}
          disabled={props.blocked || !groups.has(op.operation)}
          onClick={() => select(op.template_id)}
        >
          {operationTitle(op.operation, t)}
          <Badge variant='outline'>{sourceLabel(op.source, t)}</Badge>
          {op.evidence && (
            <Badge variant='outline'>{evidenceLabel(op.evidence, t)}</Badge>
          )}
          {op.protocol_mode && (
            <span className='text-xs'>
              {protocolLabel(op.protocol_mode, t)}
            </span>
          )}
        </Button>
      ))}
      <Label htmlFor={id}>{t('Standard request format')}</Label>
      <NativeSelect
        id={id}
        form=''
        className='w-full'
        value={props.current?.id ?? ''}
        disabled={props.readOnly || props.blocked}
        onChange={(event) => select(event.target.value)}
      >
        {!props.current && (
          <NativeSelectOption value='' disabled>
            {t('Select an operation')}
          </NativeSelectOption>
        )}
        {Array.from(groups, ([operation, versions]) => (
          <NativeSelectOptGroup
            key={operation}
            label={operationTitle(operation, t)}
          >
            {versions
              .sort((a, b) => b.version - a.version)
              .map((item) => (
                <NativeSelectOption key={item.id} value={item.id}>
                  {item.id} — {translateServerText(t, item.title)}
                </NativeSelectOption>
              ))}
          </NativeSelectOptGroup>
        ))}
      </NativeSelect>
    </div>
  )
}

type ContractAction =
  | { action: 'preview' | 'save'; delta: ContractDelta }
  | { action: 'reset' }

function ContractEditor(
  props: SelectionProps & {
    modelId: number
    initial: ContractTemplate
    fetching: boolean
    reload: () => Promise<boolean>
    onEdit: () => void
    onSaved: () => void
  }
) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { modelId, detail, initial: template } = props
  const { contract } = detail
  const published = detail.operations?.find(
    (op) => op.template_id === template.id
  )
  const saved = contract?.template === template.id ? contract.delta : undefined
  const [draft, setDraft] = useState(() => contractDraft(template, saved))
  const [confirm, setConfirm] = useState<
    'reset' | 'replace' | ContractTemplate
  >()
  const override = detail.override_operation || contract?.template.split('@')[0]
  const replacing =
    override &&
    (override !== template.operation || detail.can_save_independently === false)
  const warning = replacing
    ? t(
        'Only one override can be stored. Saving will replace the settings for {{operation}}.',
        {
          operation: operationTitle(override, t),
        }
      )
    : ''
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
      props.onSaved()
    },
  })
  const error = mutation.error as AxiosError<ContractError> | null
  const failure = error?.response?.data
  const conflict =
    failure?.code === 'MODEL_CONTRACT_CONFLICT' ||
    error?.response?.status === 409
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
      <OperationSelector
        {...props}
        current={template}
        blocked={busy}
        onSelect={(next) => {
          if (
            JSON.stringify(draft) !==
            JSON.stringify(contractDraft(template, saved))
          ) {
            setConfirm(next)
          } else props.onSelect(next)
        }}
      />
      <ContractSummary detail={detail} />
      {published && <PublishedOperation operation={published} />}
      {warning && (
        <Alert className='border-warning'>
          <AlertDescription>{warning}</AlertDescription>
        </Alert>
      )}
      {/* form="" on the controls isolates Enter and native validation from the metadata form. */}
      <fieldset
        className='grid min-w-0 grid-cols-1 gap-3'
        disabled={disabled}
        aria-busy={busy}
      >
        <ModelContractFields
          template={template}
          draft={draft}
          savedAsync={saved?.async}
          disabled={disabled}
          invalidField={result.error ? result.field : undefined}
          invalidExtra={result.error === 'extra' || result.error === 'model'}
          onChange={(value) => {
            mutation.reset()
            props.onEdit()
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
          {t('Preview customer documentation')}
        </Button>
        {!props.readOnly && (
          <Button
            type='button'
            disabled={blocked || !result.delta}
            onClick={() => {
              if (!result.delta) return
              if (warning) setConfirm('replace')
              else mutation.mutate({ action: 'save', delta: result.delta })
            }}
          >
            {t('Save special limits')}
          </Button>
        )}
        {!props.readOnly && contract && override === template.operation && (
          <Button
            type='button'
            variant='outline'
            disabled={blocked}
            onClick={() => setConfirm('reset')}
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
              { current_revision: failure?.current_revision }
            )}
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={busy}
              onClick={async () => {
                if (await props.reload()) mutation.reset()
              }}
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
        open={confirm === 'reset' && !props.readOnly}
        onOpenChange={() => setConfirm(undefined)}
        title={t('Reset overrides?')}
        desc={t(
          'This removes the saved contract for {{name}} and discards unsaved contract changes.',
          { name: detail.model_name }
        )}
        confirmText={t('Reset overrides')}
        destructive
        disabled={disabled}
        handleConfirm={() => {
          setConfirm(undefined)
          mutation.mutate({ action: 'reset' })
        }}
      />
      <ConfirmDialog
        open={confirm === 'replace' && !props.readOnly}
        onOpenChange={() => setConfirm(undefined)}
        title={t('Replace saved settings?')}
        desc={warning}
        confirmText={t('Replace')}
        destructive
        disabled={disabled}
        handleConfirm={() => {
          setConfirm(undefined)
          if (result.delta && warning) {
            mutation.mutate({ action: 'save', delta: result.delta })
          }
        }}
      />
      <ConfirmDialog
        open={typeof confirm === 'object'}
        onOpenChange={() => setConfirm(undefined)}
        title={t('Discard unsaved changes?')}
        desc={t(
          'Switching operations will discard your unsaved parameter changes.'
        )}
        confirmText={t('Discard changes')}
        destructive
        disabled={busy}
        handleConfirm={() => {
          setConfirm(undefined)
          if (typeof confirm === 'object') props.onSelect(confirm)
        }}
      />
    </>
  )
}

function useModelContract(modelId: number, operation?: string) {
  return useQuery({
    queryKey: operation
      ? ['model-contract', modelId, operation]
      : ['model-contract', modelId],
    queryFn: () => getModelContract(modelId, operation),
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false, errorPage: false },
  })
}

type PanelProps = {
  model: Model
  renderOperations?: (detail?: ContractView) => ReactNode
}

export function ModelContractPanel(props: PanelProps) {
  return <ModelOperations key={props.model.id} {...props} />
}

function ModelOperations({ model, renderOperations }: PanelProps) {
  const { t } = useTranslation()
  const readOnly = (model.name_rule ?? 0) !== 0
  const [selection, setSelection] = useState<{
    id: string
    operation?: string
  }>()
  const [editing, setEditing] = useState<ContractView>()
  const detail = useModelContract(model.id, selection?.operation)
  const templates = useQuery({
    queryKey: ['model-contract-templates'],
    queryFn: listContractTemplates,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false, errorPage: false },
  })
  const error = detail.error ?? templates.error
  // Keep the revision that the draft was based on, even after a metadata refresh.
  const view = editing ?? detail.data
  let content
  if (detail.isPending || templates.isPending) {
    content = <LoadingState inline size='sm' message={t('Loading...')} />
  } else if (!view || !templates.data?.length) {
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
    const matched = view.operations?.find(
      (op) => op.operation === view.selected_operation
    )
    const selected =
      selection?.id ||
      matched?.template_id ||
      view.template_id ||
      view.contract?.template ||
      view.operations?.[0]?.template_id
    const initial = templates.data.find((item) => item.id === selected)
    const select = (template: ContractTemplate) => {
      setEditing(undefined)
      const known =
        view.operations?.some((op) => op.operation === template.operation) ||
        view.candidates?.some(
          (candidate) => candidate.operation === template.operation
        )
      setSelection({
        id: template.id,
        operation: known ? template.operation : undefined,
      })
    }
    const shared = {
      detail: view,
      templates: templates.data,
      readOnly,
      onSelect: select,
    }
    content = (
      <>
        {view.diagnostics?.map((item) => (
          <Alert
            key={`${item.operation}/${item.field}/${item.code}`}
            variant={item.severity === 'blocker' ? 'destructive' : 'default'}
          >
            <AlertDescription>
              {item.operation && (
                <strong>{operationTitle(item.operation, t)} · </strong>
              )}
              {item.field} {translateServerText(t, item.message)}{' '}
              {item.hint && translateServerText(t, item.hint)}
            </AlertDescription>
          </Alert>
        ))}
        {initial ? (
          <ContractEditor
            {...shared}
            key={`${initial.id}/${view.contract?.revision ?? 0}`}
            modelId={model.id}
            initial={initial}
            fetching={detail.isFetching}
            onEdit={() => setEditing(view)}
            onSaved={() => {
              setEditing(undefined)
              setSelection(undefined)
            }}
            reload={async () => {
              const fresh = await detail.refetch()
              if (fresh.isSuccess) setEditing(undefined)
              return fresh.isSuccess
            }}
          />
        ) : (
          <OperationSelector {...shared} blocked={detail.isFetching} />
        )}
      </>
    )
  }
  return (
    <>
      {renderOperations?.(detail.data)}
      <SideDrawerSection className='min-w-0 gap-3'>
        <SideDrawerSectionHeader
          title={t('Operation parameters')}
          description={
            readOnly
              ? t('Contracts are read-only for model matching rules.')
              : t(
                  'Save special limits only when the standard format needs to change.'
                )
          }
        />
        {content}
      </SideDrawerSection>
    </>
  )
}
