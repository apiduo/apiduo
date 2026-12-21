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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { translateServerText } from '@/lib/server-error-message'

import type { ContractParamSpec, ContractTemplate } from '../../api-contracts'
import {
  paramDraft,
  type ContractDraft,
  type ParamDraft,
} from './model-contract-delta'

function ParameterRow(props: {
  name: string
  spec: ContractParamSpec
  required: boolean
  value: ParamDraft
  disabled: boolean
  invalidField?: string
  onChange: (value: ParamDraft) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const { name, spec, value } = props
  const inherited = paramDraft(spec)
  if (spec.note) inherited.note = translateServerText(t, spec.note)
  const fields: (keyof Omit<ParamDraft, 'required'>)[] = []
  if (spec.enum || value.enum !== undefined) fields.push('enum')
  if (spec.type === 'integer' || spec.type === 'number') {
    fields.push('min', 'max')
  }
  if (spec.type === 'string') fields.push('max_chars')
  if (spec.type === 'array') fields.push('max_items')
  if (spec.type !== 'object') fields.push('default')
  fields.push('note')
  const labels = {
    enum: t('Enum'),
    min: t('Minimum'),
    max: t('Maximum'),
    max_chars: t('Max characters'),
    max_items: t('Max items'),
    default: t('Default'),
    note: t('Note'),
  }

  return (
    <div className='flex flex-col gap-1.5 py-2' role='group' aria-label={name}>
      <div className='flex flex-wrap items-center gap-2 text-xs'>
        <code className='font-semibold'>{name}</code>
        <span className='text-muted-foreground'>
          {spec.type === 'array' && spec.item_type
            ? `${spec.item_type}[]`
            : spec.type}
        </span>
        {spec.min_chars != null && <code>min_chars={spec.min_chars}</code>}
        {spec.min_items != null && <code>min_items={spec.min_items}</code>}
        {(props.required || value.required) && (
          <Badge variant='secondary'>{t('Required')}</Badge>
        )}
        {name !== 'model' && !props.required && (
          <div className='ms-auto flex items-center gap-2'>
            <Checkbox
              id={id}
              checked={value.required ?? false}
              disabled={props.disabled}
              onCheckedChange={(required) =>
                props.onChange({ ...value, required })
              }
            />
            <Label htmlFor={id} className='text-xs'>
              {t('Required')}
            </Label>
            {value.required !== undefined && (
              <Button
                type='button'
                variant='ghost'
                size='xs'
                aria-label={`${t('Inherit')} ${name}.required`}
                disabled={props.disabled}
                onClick={() =>
                  props.onChange({ ...value, required: undefined })
                }
              >
                {t('Inherit')}
              </Button>
            )}
          </div>
        )}
      </div>
      {Object.entries(spec.properties ?? {}).map(([key, child]) => (
        <div key={key} className='text-muted-foreground ps-3 text-xs'>
          <code>
            {name}.{key}
          </code>{' '}
          · {child.type}
          {child.min != null && ` · min=${child.min}`}
          {child.max != null && ` · max=${child.max}`}
        </div>
      ))}
      {name !== 'model' && (
        <div className='flex flex-wrap items-center gap-2'>
          {fields.map((key) => {
            const numeric =
              key !== 'enum' && key !== 'note' && key !== 'default'
            const current = value[key]
            const field = `${name}.${key}`
            // Clearing a note or string default sets "". Only Inherit removes it.
            const allowsEmpty =
              key === 'note' || (key === 'default' && spec.type === 'string')
            const toggle = current === undefined ? t('Set empty') : t('Inherit')
            return (
              <div
                key={key}
                className={
                  numeric
                    ? 'flex min-w-32 flex-1 items-center gap-1'
                    : 'flex min-w-48 flex-[2] flex-wrap items-center gap-1'
                }
              >
                <Label className='min-w-32 flex-1 text-xs'>
                  <span className='text-muted-foreground shrink-0'>
                    {labels[key]}
                  </span>
                  <Input
                    form=''
                    aria-label={field}
                    aria-invalid={props.invalidField === field}
                    className='h-7 px-2 md:text-xs'
                    inputMode={numeric ? 'decimal' : undefined}
                    placeholder={
                      allowsEmpty && current === '' ? '""' : inherited[key]
                    }
                    value={current ?? ''}
                    onChange={(event) =>
                      props.onChange({ ...value, [key]: event.target.value })
                    }
                  />
                </Label>
                {(allowsEmpty ||
                  (key === 'default' && current !== undefined)) && (
                  <Button
                    type='button'
                    variant='ghost'
                    size='xs'
                    aria-label={`${toggle} ${field}`}
                    disabled={props.disabled}
                    onClick={() =>
                      props.onChange({
                        ...value,
                        [key]: current === undefined ? '' : undefined,
                      })
                    }
                  >
                    {toggle}
                  </Button>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

export function ModelContractFields(props: {
  template: ContractTemplate
  draft: ContractDraft
  savedAsync?: boolean
  disabled: boolean
  invalidExtra: boolean
  invalidField?: string
  onChange: (draft: ContractDraft) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const { template, draft, onChange } = props
  return (
    <>
      <div className='divide-y'>
        {Object.entries(template.params).map(([name, spec]) => (
          <ParameterRow
            key={name}
            name={name}
            spec={spec}
            required={template.required?.includes(name) ?? false}
            value={draft.params[name] ?? {}}
            disabled={props.disabled}
            invalidField={props.invalidField}
            onChange={(value) =>
              onChange({ ...draft, params: { ...draft.params, [name]: value } })
            }
          />
        ))}
      </div>
      <div className='grid gap-2'>
        <Label htmlFor={`${id}-extra`}>{t('Extra parameters (JSON)')}</Label>
        <Textarea
          form=''
          id={`${id}-extra`}
          className='font-mono md:text-xs'
          placeholder='{"seed": {"type": "integer", "min": 0}}'
          aria-invalid={props.invalidExtra}
          value={draft.extra}
          onChange={(event) =>
            onChange({ ...draft, extra: event.target.value })
          }
        />
      </div>
      <div className='flex flex-wrap items-center gap-4'>
        {template.params.prompt?.type === 'string' && (
          <Label>
            {t('Max prompt characters')}
            <Input
              form=''
              className='w-28'
              inputMode='numeric'
              aria-invalid={props.invalidField === 'limits.max_prompt_chars'}
              value={draft.promptLimit}
              onChange={(event) =>
                onChange({ ...draft, promptLimit: event.target.value })
              }
            />
          </Label>
        )}
        {template.execution === 'sync_or_async' && (
          <div className='flex items-center gap-2'>
            <Checkbox
              id={`${id}-async`}
              checked={draft.async ?? false}
              disabled={props.disabled}
              onCheckedChange={(checked) =>
                onChange({
                  ...draft,
                  async:
                    checked || props.savedAsync !== undefined
                      ? checked
                      : undefined,
                })
              }
            />
            <Label htmlFor={`${id}-async`}>{t('Async')}</Label>
          </div>
        )}
      </div>
    </>
  )
}
