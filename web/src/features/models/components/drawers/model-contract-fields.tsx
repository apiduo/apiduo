import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import type { ContractParamSpec, ContractTemplate } from '../../api-contracts'
import type { ContractDraft, ParamDraft } from './model-contract-delta'

function ParameterRow(props: {
  name: string
  spec: ContractParamSpec
  required: boolean
  value: ParamDraft
  disabled: boolean
  onChange: (value: ParamDraft) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const { name, spec, value } = props
  const fields: (keyof Omit<ParamDraft, 'required'>)[] = []
  if (spec.enum?.length) fields.push('enum')
  if (spec.type === 'integer' || spec.type === 'number') {
    fields.push('min', 'max')
  }
  if (spec.type === 'string') fields.push('max_chars')
  if (spec.type === 'array') fields.push('max_items')
  fields.push('default', 'note')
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
        <span className='text-muted-foreground'>{spec.type}</span>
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
          </div>
        )}
      </div>
      {name !== 'model' && (
        <div className='flex flex-wrap items-center gap-2'>
          {fields.map((key) => {
            const numeric =
              key !== 'enum' && key !== 'note' && key !== 'default'
            const placeholder =
              key === 'enum' ? spec.enum?.join(', ') : String(spec[key] ?? '')
            const current = value[key]
            return (
              <Label
                key={key}
                className={
                  numeric
                    ? 'min-w-32 flex-1 text-xs'
                    : 'min-w-40 flex-[2] text-xs'
                }
              >
                <span className='text-muted-foreground shrink-0'>
                  {labels[key]}
                </span>
                <Input
                  form=''
                  aria-label={`${name}.${key}`}
                  className='h-7 px-2 md:text-xs'
                  type={numeric ? 'number' : 'text'}
                  step={numeric ? 'any' : undefined}
                  placeholder={placeholder}
                  value={
                    Array.isArray(current)
                      ? JSON.stringify(current)
                      : (current ?? '')
                  }
                  onChange={(event) =>
                    props.onChange({ ...value, [key]: event.target.value })
                  }
                />
              </Label>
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
            required={template.required.includes(name)}
            value={draft.params[name] ?? {}}
            disabled={props.disabled}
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
        <Label>
          {t('Max prompt characters')}
          <Input
            form=''
            className='w-28'
            type='number'
            value={draft.promptLimit}
            onChange={(event) =>
              onChange({ ...draft, promptLimit: event.target.value })
            }
          />
        </Label>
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
