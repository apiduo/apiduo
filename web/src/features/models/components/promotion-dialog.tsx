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
import { zodResolver } from '@hookform/resolvers/zod'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import {
  localDateTime,
  promotionInput,
  promotionSchema,
  type Promotion,
  type PromotionForm,
  type PromotionInput,
} from '../lib/lifecycle'

export function PromotionDialog(props: {
  promotion?: Promotion
  saving: boolean
  onClose: () => void
  onSave: (body: PromotionInput) => void
}) {
  const { t } = useTranslation()
  const row = props.promotion
  const form = useForm<PromotionForm>({
    resolver: zodResolver(promotionSchema),
    defaultValues: {
      name: row?.name ?? '',
      theme: row?.theme ?? '',
      copy: row?.copy ?? '',
      factor: row?.factor ?? 0.8,
      priority: row?.priority ?? 0,
      scope_models: row?.scope_models ?? '',
      groups: row?.groups ?? '',
      start_at: localDateTime(row?.start_at ?? 0),
      end_at: localDateTime(row?.end_at ?? 0),
      enabled: row?.enabled ?? false,
      per_user_day_quota: row?.per_user_day_quota ?? 0,
      total_budget: row?.total_budget ?? 0,
    },
  })
  const errors = form.formState.errors
  const fields = [
    ['name', t('Name'), 'text'],
    ['theme', t('Theme'), 'text'],
    ['factor', t('Discount factor (0.01–1, e.g. 0.8 for 20% off)'), 'number'],
    ['priority', t('Priority'), 'number'],
    ['scope_models', t('Models'), 'textarea'],
    ['groups', t('Groups'), 'textarea'],
    ['start_at', t('Start Time'), 'datetime-local'],
    ['end_at', t('End Time'), 'datetime-local'],
    ['per_user_day_quota', t('Daily quota per user'), 'number'],
    ['total_budget', t('Total budget'), 'number'],
    ['copy', t('Promotion text'), 'textarea'],
  ] as const
  const messages: Partial<Record<keyof PromotionForm, string>> = {
    name: t('Please enter a name'),
    end_at: t('End time must be after start time'),
    factor: t('Discount factor (0.01–1, e.g. 0.8 for 20% off)'),
  }
  const submit = form.handleSubmit(
    (values) => props.onSave(promotionInput(values)),
    (invalid) => {
      const key = Object.keys(invalid)[0] as keyof PromotionForm
      toast.error(messages[key] ?? t('Invalid parameters'))
    }
  )
  return (
    <Dialog
      open
      title={row ? t('Edit promotion') : t('Create promotion')}
      description={t(
        'Use commas or new lines to separate models and groups. Leave blank to include all. Free promotions are not available yet.'
      )}
      onOpenChange={(open) => {
        if (!open && !props.saving) props.onClose()
      }}
      footer={
        <>
          <Button
            variant='outline'
            disabled={props.saving}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form='promotion-form' disabled={props.saving}>
            {props.saving ? t('Saving...') : t('Save')}
          </Button>
        </>
      }
    >
      <form id='promotion-form' onSubmit={submit} noValidate>
        <fieldset
          disabled={props.saving}
          className='grid min-w-0 gap-4 sm:grid-cols-2'
        >
          {fields.map(([key, label, type]) => {
            const id = `promotion-${key}`
            const error = errors[key]
            const scope = key === 'scope_models' || key === 'groups'
            return (
              <div
                key={key}
                className={
                  key === 'copy'
                    ? 'space-y-2 sm:col-span-2'
                    : 'min-w-0 space-y-2'
                }
              >
                <Label htmlFor={id}>{label}</Label>
                {type === 'textarea' ? (
                  <Textarea
                    id={id}
                    rows={2}
                    {...form.register(key)}
                    placeholder={
                      scope
                        ? t(key === 'groups' ? 'All groups' : 'All models')
                        : undefined
                    }
                  />
                ) : (
                  <Input
                    id={id}
                    type={type}
                    step={key === 'factor' ? 'any' : 1}
                    aria-invalid={!!error}
                    required={
                      key === 'name' ||
                      type === 'datetime-local' ||
                      key === 'factor'
                    }
                    {...form.register(key, {
                      valueAsNumber: type === 'number',
                    })}
                  />
                )}
                {error && (
                  <p role='alert' className='text-destructive text-xs'>
                    {messages[key] ?? t('Invalid parameters')}
                  </p>
                )}
              </div>
            )
          })}
          <Controller
            name='enabled'
            control={form.control}
            render={({ field }) => (
              <div className='flex items-center gap-2'>
                <Switch
                  id='promotion-enabled'
                  checked={field.value}
                  onCheckedChange={field.onChange}
                  disabled={props.saving}
                />
                <Label htmlFor='promotion-enabled'>{t('Enabled')}</Label>
              </div>
            )}
          />
        </fieldset>
      </form>
    </Dialog>
  )
}
