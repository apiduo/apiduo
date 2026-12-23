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
import { useQuery } from '@tanstack/react-query'
import { useId } from 'react'
import { useWatch, type UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
} from '@/components/drawer-layout'
import { TagInput } from '@/components/tag-input'
import { Badge } from '@/components/ui/badge'
import { Checkbox } from '@/components/ui/checkbox'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  candidateReason,
  evidenceLabel,
  operationTitle,
  protocolLabel,
} from '@/lib/operation-contract-labels'

import { listContractTemplates, type ContractView } from '../../api-contracts'
import { ENDPOINT_TEMPLATES } from '../../constants'
import type { ModelFormInput, ModelFormValues } from '../../lib/model-form'
import { parseEndpoints } from '../../lib/model-utils'
import type { Model } from '../../types'
import { ModelContractPanel } from './model-contract-panel'

type CatalogProps = {
  form: UseFormReturn<ModelFormInput, unknown, ModelFormValues>
  model?: Model | null
}

function presetPath(key: string) {
  return key === 'jina-rerank' ? '/v1/rerank' : ENDPOINT_TEMPLATES[key].path
}

function endpointMap(text?: string): Record<string, unknown> | undefined {
  if (!text?.trim()) return {}
  const parsed = parseEndpoints(text)
  if (!parsed || typeof parsed !== 'object') return
  if (!Array.isArray(parsed)) return parsed
  if (
    !parsed.every(
      (key): key is string =>
        typeof key === 'string' && Object.hasOwn(ENDPOINT_TEMPLATES, key)
    )
  ) {
    return
  }
  return Object.fromEntries(parsed.map((key) => [key, presetPath(key)]))
}

function OperationFields({
  form,
  model,
  data,
}: CatalogProps & { data?: ContractView }) {
  const { t } = useTranslation()
  const id = useId()
  const operations = data?.operations ?? []
  const pending =
    data?.candidates?.filter(
      (candidate) =>
        !candidate.publishable ||
        !operations.some((op) => op.operation === candidate.operation)
    ) ?? []
  const endpoints = endpointMap(
    useWatch({ control: form.control, name: 'endpoints' })
  )
  const rule = useWatch({ control: form.control, name: 'name_rule' })
  const readOnly = Boolean(model?.name_rule || rule)
  const presets = {
    openai: t('OpenAI Chat'),
    anthropic: t('Claude Messages'),
    'openai-response': t('OpenAI Responses'),
    gemini: t('Gemini'),
    embeddings: t('Embeddings'),
    'jina-rerank': t('Rerank'),
  }
  const templates = useQuery({
    queryKey: ['model-contract-templates'],
    queryFn: listContractTemplates,
    enabled:
      !model?.id &&
      Object.keys(presets).some((key) => endpoints?.[key] !== undefined),
    meta: { errorToast: false, errorPage: false },
  })
  return (
    <SideDrawerSection className='min-w-0 gap-3'>
      <SideDrawerSectionHeader
        title={t('API operations')}
        description={t(
          'Endpoint declarations are saved with model metadata. Save special limits separately below.'
        )}
      />
      {operations.map((op) => (
        <div
          key={op.operation}
          className='flex flex-wrap items-center gap-2 text-xs'
        >
          <strong>{operationTitle(op.operation, t)}</strong>
          <code className='break-all'>
            {op.method} {op.path}
          </code>
          <Badge variant='outline'>{evidenceLabel(op.evidence, t)}</Badge>
          {op.protocol_mode && (
            <span>{protocolLabel(op.protocol_mode, t)}</span>
          )}
        </div>
      ))}
      {pending.map((candidate) => (
        <div
          key={`${candidate.operation}/${candidate.endpoint_type}/${candidate.evidence}`}
          className='flex flex-wrap items-center gap-2 text-xs'
        >
          <strong>
            {operationTitle(
              candidate.operation || candidate.endpoint_type || '',
              t
            )}
          </strong>
          <span>{t('Pending confirmation')}</span>
          {candidate.evidence !== 'unknown' && (
            <Badge variant='warning'>
              {evidenceLabel(candidate.evidence, t)}
            </Badge>
          )}
          {candidate.protocol_mode && (
            <span>{protocolLabel(candidate.protocol_mode, t)}</span>
          )}
          {candidate.reason && (
            <p className='basis-full break-words'>
              {candidateReason(candidate.reason, t)}
            </p>
          )}
        </div>
      ))}
      <div className='grid gap-3'>
        {Object.entries(presets).map(([key, label]) => {
          const path = presetPath(key)
          const value = endpoints?.[key]
          const standard =
            value === path ||
            (typeof value === 'object' &&
              value !== null &&
              'path' in value &&
              value.path === path &&
              (!('method' in value) || value.method === 'POST') &&
              Object.keys(value).every(
                (field) => field === 'method' || field === 'path'
              ))
          const custom = value !== undefined && !standard
          const template =
            !model?.id &&
            standard &&
            templates.data?.find((item) => item.endpoint_types?.includes(key))
          return (
            <div key={key} className='flex flex-wrap items-center gap-2'>
              <Checkbox
                id={`${id}-${key}`}
                checked={standard}
                disabled={readOnly || !endpoints || custom}
                onCheckedChange={(checked) => {
                  if (!endpoints || custom || readOnly) return
                  const next = { ...endpoints }
                  if (checked) next[key] = path
                  else delete next[key]
                  form.setValue('endpoints', JSON.stringify(next, null, 2), {
                    shouldDirty: true,
                  })
                }}
              />
              <Label
                htmlFor={`${id}-${key}`}
                className='flex-wrap gap-x-2 text-xs'
              >
                {label}
                <code className='text-muted-foreground break-all'>
                  {custom ? t('Custom endpoint') : path}
                </code>
              </Label>
              {template && (
                <details className='min-w-0 basis-full ps-6 text-xs'>
                  <summary className='cursor-pointer'>
                    {t('Standard request format')} · {t('Example')}
                  </summary>
                  {Object.entries(template.params).map(([name, param]) => (
                    <div key={name} className='py-1'>
                      <code>{name}</code> · {param.type}{' '}
                      {template.required?.includes(name) && (
                        <Badge variant='outline'>{t('Required')}</Badge>
                      )}
                      {param.example !== undefined && (
                        <pre className='bg-muted mt-1 overflow-auto rounded p-2'>
                          {JSON.stringify(param.example, null, 2)}
                        </pre>
                      )}
                    </div>
                  ))}
                </details>
              )}
            </div>
          )
        })}
      </div>
      {!endpoints && (
        <p className='text-warning text-xs'>
          {t(
            'Review the endpoints JSON before using presets. Your entries have been preserved.'
          )}
        </p>
      )}
      {!model?.id && (
        <p className='text-muted-foreground text-xs'>
          {t('Save model metadata before setting special limits.')}
        </p>
      )}
    </SideDrawerSection>
  )
}

/**
 * Selection fields the public catalog exposes.
 *
 * Kept out of the mutate drawer so the drawer keeps one hook line instead of
 * 150 lines of form markup: this block grows whenever the catalog gains a
 * field, and that growth should not touch an upstream file.
 */
export function ModelCatalogFields(props: CatalogProps) {
  const { form, model } = props
  const { t } = useTranslation()

  const fields = (
    <SideDrawerSection>
      <h3 className='text-sm font-semibold'>{t('Selection fields')}</h3>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Shown on the public model square. Leave a field empty to hide it there.'
        )}
      </p>

      <div className='grid grid-cols-2 gap-3'>
        <FormField
          control={form.control}
          name='context_length'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Context window')}</FormLabel>
              <FormControl>
                <Input
                  type='number'
                  min={0}
                  step={1024}
                  value={field.value ? String(field.value) : ''}
                  onChange={(event) =>
                    field.onChange(Number.parseInt(event.target.value) || 0)
                  }
                  placeholder='131072'
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={form.control}
          name='max_output_tokens'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Max output tokens')}</FormLabel>
              <FormControl>
                <Input
                  type='number'
                  min={0}
                  step={1024}
                  value={field.value ? String(field.value) : ''}
                  onChange={(event) =>
                    field.onChange(Number.parseInt(event.target.value) || 0)
                  }
                  placeholder='8192'
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      </div>

      <FormField
        control={form.control}
        name='input_modalities'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Input modalities')}</FormLabel>
            <FormControl>
              <TagInput
                value={field.value || []}
                onChange={field.onChange}
                placeholder='text, image, audio, video, file'
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='output_modalities'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Output modalities')}</FormLabel>
            <FormControl>
              <TagInput
                value={field.value || []}
                onChange={field.onChange}
                placeholder='text, image, audio, video'
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='capabilities'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Capabilities')}</FormLabel>
            <FormControl>
              <TagInput
                value={field.value || []}
                onChange={field.onChange}
                placeholder='function_calling, vision, reasoning, caching'
              />
            </FormControl>
            <FormDescription>
              {t(
                'Allowed: function_calling, streaming, vision, json_mode, structured_output, reasoning, system_prompt, web_search, code_interpreter, caching, embeddings'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='sort_order'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Square order')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                type='number'
                min={0}
                max={999999}
                step={1}
                value={field.value ?? ''}
                placeholder='0'
                onChange={(event) =>
                  field.onChange(
                    event.target.value === ''
                      ? undefined
                      : event.target.valueAsNumber
                  )
                }
              />
            </FormControl>
            <FormDescription>
              {t(
                'Lower numbers appear first. Leave 0 to sort by listing time.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='release_date'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Release date')}</FormLabel>
            <FormControl>
              <Input
                type='date'
                value={field.value || ''}
                onChange={field.onChange}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='kind'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Kind')}</FormLabel>
            <FormControl>
              <NativeSelect
                value={field.value}
                onChange={(event) => field.onChange(event.target.value)}
              >
                <NativeSelectOption value='model'>
                  {t('Model (answers a model name)')}
                </NativeSelectOption>
                <NativeSelectOption value='tool'>
                  {t('Tool (fixed API sold by name)')}
                </NativeSelectOption>
                <NativeSelectOption value='file'>
                  {t('File (upload purpose)')}
                </NativeSelectOption>
              </NativeSelect>
            </FormControl>
            <FormDescription>
              {t(
                'Tools have no context window and do not answer /v1/chat/completions.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='license'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('License')}</FormLabel>
            <FormControl>
              <NativeSelect
                value={field.value || ''}
                onChange={(event) => field.onChange(event.target.value)}
              >
                <NativeSelectOption value=''>{t('Not set')}</NativeSelectOption>
                <NativeSelectOption value='open'>
                  {t('Open weights')}
                </NativeSelectOption>
                <NativeSelectOption value='closed'>
                  {t('Closed weights')}
                </NativeSelectOption>
              </NativeSelect>
            </FormControl>
            <FormDescription>
              {t('Open means the weights are downloadable and self-hostable.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </SideDrawerSection>
  )

  return (
    <>
      {fields}
      {model?.id ? (
        <ModelContractPanel
          model={model}
          renderOperations={(detail) => (
            <OperationFields form={form} model={model} data={detail} />
          )}
        />
      ) : (
        <OperationFields form={form} model={model} />
      )}
    </>
  )
}
