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
import { useMutation } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import type { UserSubscription } from '@/features/subscriptions/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorSources } from '@/lib/server-error-message'

import { updateCodingPlanConcurrency } from '../api'
import {
  concurrencyFormSchema,
  type ConcurrencyFormValues,
} from '../lib/concurrency'

export function CodingPlanConcurrencyLimit(props: { limit?: number }) {
  const { t, i18n } = useTranslation()
  return (
    <span className='text-muted-foreground text-xs'>
      {t('Concurrency limit')} ·{' '}
      {formatNumber(
        props.limit,
        toIntlLocale(i18n.resolvedLanguage || i18n.language)
      )}
    </span>
  )
}

interface Props {
  subscription: UserSubscription
  username?: string
  planTitle: string
  onClose: () => void
  onRefresh: () => Promise<void>
}

export function CodingPlanConcurrencyDialog(props: Props) {
  const { t, i18n } = useTranslation()
  const formId = useId()
  const sub = props.subscription
  const [expected, setExpected] = useState(sub.coding_concurrency_limit)
  const [conflict, setConflict] = useState<number | null>(null)
  const form = useForm<ConcurrencyFormValues>({
    resolver: zodResolver(concurrencyFormSchema),
    defaultValues: { limit: String(expected ?? ''), reason: '' },
  })
  const { errors } = form.formState
  const save = useMutation({
    mutationFn: (values: ConcurrencyFormValues & { expected: number }) =>
      updateCodingPlanConcurrency(sub.id, {
        coding_concurrency_limit: Number(values.limit),
        expected_concurrency_limit: values.expected,
        reason: values.reason,
      }),
    onSuccess: async () => {
      toast.success(t('Saved successfully'))
      await props.onRefresh()
      props.onClose()
    },
    onError: async (error) => {
      const current = getServerErrorSources(error).find(
        (source) => source.code === 'coding_concurrency_conflict'
      )?.current_concurrency_limit
      if (typeof current === 'number') {
        setConflict(current)
        await props.onRefresh()
        return
      }
      handleServerError(error, t('Operation failed'))
    },
  })
  const disabled = save.isPending || conflict !== null || expected === undefined
  const onSubmit = form.handleSubmit((values) => {
    if (disabled || expected === undefined) return
    save.mutate({ ...values, expected })
  })

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.onClose()
      }}
      showCloseButton={!save.isPending}
      title={t('Adjust concurrency limit')}
      contentClassName='sm:max-w-lg'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            variant='outline'
            disabled={save.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={formId} disabled={disabled}>
            {save.isPending ? t('Processing...') : t('Save changes')}
          </Button>
        </>
      }
    >
      <div className='bg-muted/50 space-y-1 rounded-lg p-3 text-sm wrap-anywhere'>
        <p>
          {t('User')} · {props.username} #{sub.user_id}
        </p>
        <p>
          {t('Subscription #{{id}}', { id: sub.id })} · {props.planTitle}
        </p>
        <CodingPlanConcurrencyLimit limit={conflict ?? expected} />
      </div>
      <div className='text-muted-foreground space-y-1 text-sm'>
        <p>
          {t(
            'This limit applies only to this subscription and all its Coding tokens. The plan template and future purchases stay unchanged.'
          )}
        </p>
        <p>
          {t(
            'Lowering the limit lets running requests finish. New requests can start once the active count falls below the limit.'
          )}
        </p>
      </div>
      <form id={formId} onSubmit={onSubmit} noValidate>
        <FieldGroup className='gap-4'>
          <Field data-invalid={!!errors.limit}>
            <FieldLabel htmlFor={`${formId}-limit`}>
              {t('New concurrency limit')} (1–1000)
            </FieldLabel>
            <Input
              id={`${formId}-limit`}
              inputMode='numeric'
              required
              disabled={save.isPending}
              aria-invalid={!!errors.limit}
              aria-describedby={
                errors.limit ? `${formId}-limit-error` : undefined
              }
              {...form.register('limit')}
            />
            {errors.limit && (
              <FieldError id={`${formId}-limit-error`}>
                {t('Enter an integer from 1 to 1000.')}
              </FieldError>
            )}
          </Field>
          <Field data-invalid={!!errors.reason}>
            <FieldLabel htmlFor={`${formId}-reason`}>
              {t('Reason')} (1–200)
            </FieldLabel>
            <Textarea
              id={`${formId}-reason`}
              required
              rows={2}
              disabled={save.isPending}
              aria-invalid={!!errors.reason}
              aria-describedby={
                errors.reason ? `${formId}-reason-error` : undefined
              }
              {...form.register('reason')}
            />
            {errors.reason && (
              <FieldError id={`${formId}-reason-error`}>
                {t('Enter a reason between 1 and 200 characters.')}
              </FieldError>
            )}
          </Field>
        </FieldGroup>
      </form>
      {conflict !== null && (
        <div className='space-y-2'>
          <FieldError>{t('The concurrency limit has changed.')}</FieldError>
          <Button
            variant='outline'
            type='button'
            className='h-auto whitespace-normal'
            onClick={() => {
              setExpected(conflict)
              setConflict(null)
            }}
          >
            {t('Confirm current limit ({{limit}})', {
              limit: formatNumber(
                conflict,
                toIntlLocale(i18n.resolvedLanguage || i18n.language)
              ),
            })}
          </Button>
        </div>
      )}
    </Dialog>
  )
}
