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
import {
  skipToken,
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
  FieldDescription,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  listCodingPlanUncertainReservations,
  rebuildCodingPlanGate,
} from '../api'
import { useCodingPlanMoney } from '../lib/currency'
import {
  gateRebuildSchema,
  subscriptionLookupSchema,
  type GateRebuildValues,
  type SubscriptionLookupValues,
} from '../lib/subscription-ops'
import type {
  CodingPlanGateRebuild,
  CodingPlanUncertainReservation,
} from '../types'
import { CodingPlanResolutionDialog } from './coding-plan-resolution-dialog'

export function CodingPlanSubscriptionOpsSection() {
  const { t } = useTranslation()
  const id = useId()
  const client = useQueryClient()
  const [subscriptionId, setSubscriptionId] = useState<number | null>(null)
  const [selected, setSelected] =
    useState<CodingPlanUncertainReservation | null>(null)
  const form = useForm<SubscriptionLookupValues>({
    resolver: zodResolver(subscriptionLookupSchema),
    defaultValues: { subscriptionId: '' },
  })
  const invalid = !!form.formState.errors.subscriptionId
  const queryKey = ['coding-plan-uncertain', subscriptionId]
  const reservations = useInfiniteQuery({
    queryKey,
    initialPageParam: 0,
    queryFn:
      subscriptionId === null
        ? skipToken
        : ({ pageParam }) =>
            listCodingPlanUncertainReservations(subscriptionId, pageParam),
    getNextPageParam: (page) =>
      page.next_cursor > 0 ? page.next_cursor : undefined,
    gcTime: 0,
    meta: { errorPage: false },
  })
  const rows = reservations.data?.pages.flatMap((page) => page.items) ?? []
  const refresh = () => client.resetQueries({ queryKey, exact: true })
  const lookup = form.handleSubmit((values) => {
    const next = Number(values.subscriptionId)
    if (next === subscriptionId) return refresh()
    setSubscriptionId(next)
  })

  return (
    <section className='flex min-w-0 flex-col gap-4 rounded-xl border p-4'>
      <h3 className='text-sm font-semibold'>{t('Subscription operations')}</h3>
      <form onSubmit={lookup} noValidate>
        <Field data-invalid={invalid}>
          <FieldLabel htmlFor={id}>{t('Subscription ID')}</FieldLabel>
          <div className='flex flex-wrap gap-2'>
            <Input
              id={id}
              className='max-w-xs'
              required
              inputMode='numeric'
              aria-invalid={invalid}
              aria-describedby={invalid ? `${id}-error` : undefined}
              {...form.register('subscriptionId', {
                onChange: () => {
                  setSelected(null)
                  setSubscriptionId(null)
                },
              })}
            />
            <Button
              type='submit'
              size='sm'
              variant='outline'
              disabled={reservations.isFetching}
            >
              {t('Load reservations')}
            </Button>
          </div>
          {invalid && (
            <FieldError id={`${id}-error`}>
              {t('Invalid subscription ID')}
            </FieldError>
          )}
        </Field>
      </form>

      {subscriptionId !== null && (
        <>
          <div className='flex min-w-0 flex-col gap-3'>
            <h4 className='text-sm font-medium'>
              {t('Uncertain reservations')} · #{subscriptionId}
            </h4>
            {reservations.isPending && <LoadingState className='min-h-24' />}
            {reservations.isError && (
              <ErrorState
                className='min-h-24'
                title={t('Could not load reservations.')}
                onRetry={() =>
                  reservations.isFetchNextPageError
                    ? reservations.fetchNextPage()
                    : refresh()
                }
              />
            )}
            {reservations.isSuccess && rows.length === 0 && (
              <EmptyState
                className='min-h-24'
                title={t('No uncertain reservations.')}
              />
            )}
            {rows.length > 0 && !reservations.isRefetchError && (
              <ReservationTable
                rows={rows}
                disabled={reservations.isFetching}
                onResolve={setSelected}
              />
            )}
            {reservations.hasNextPage && !reservations.isError && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={reservations.isFetching}
                className='self-start'
                onClick={() => void reservations.fetchNextPage()}
              >
                {reservations.isFetchingNextPage
                  ? t('Loading...')
                  : t('Load more')}
              </Button>
            )}
          </div>
          <GateRebuildForm
            key={subscriptionId}
            subscriptionId={subscriptionId}
          />
          {selected && (
            <CodingPlanResolutionDialog
              subscriptionId={subscriptionId}
              reservation={selected}
              onClose={() => setSelected(null)}
              onRefresh={refresh}
            />
          )}
        </>
      )}
    </section>
  )
}

function ReservationTable(props: {
  rows: CodingPlanUncertainReservation[]
  disabled: boolean
  onResolve: (row: CodingPlanUncertainReservation) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const money = useCodingPlanMoney()
  return (
    <StaticDataTable
      data={props.rows}
      getRowKey={(row) => row.id}
      tableProps={{ 'aria-label': t('Uncertain reservations') }}
      columns={[
        {
          id: 'request',
          header: t('Request ID'),
          cell: (row) => (
            <div className='max-w-64 wrap-anywhere whitespace-normal'>
              <span className='font-mono'>{row.request_id}</span>
              <div
                className='text-muted-foreground'
                data-table-text='secondary'
              >
                {t('User')} #{row.user_id} · {t('Token')} #{row.token_id}
                {row.seat_id > 0 && (
                  <>
                    {' '}
                    · {t('Key group')} #{row.seat_id}
                  </>
                )}
              </div>
            </div>
          ),
        },
        {
          id: 'model',
          header: t('Model'),
          cellClassName: 'max-w-48',
          cell: (row) => row.model_name,
        },
        {
          id: 'quota',
          header: t('Reserved quota'),
          cell: (row) => (
            <div>
              {formatNumber(row.reserved_quota, locale)}
              <div
                className='text-muted-foreground'
                data-table-text='secondary'
              >
                {money.formatQuota(row.reserved_quota)}
              </div>
            </div>
          ),
        },
        {
          id: 'revision',
          header: t('Revision'),
          cell: (row) => formatNumber(row.revision, locale),
        },
        {
          id: 'time',
          header: t('Reserved at'),
          cell: (row) => (
            <div>
              {formatTimestampToDate(row.reserved_at)}
              <div
                className='text-muted-foreground'
                data-table-text='secondary'
              >
                {t('Updated At')} · {formatTimestampToDate(row.updated_at)}
              </div>
            </div>
          ),
        },
        {
          id: 'action',
          header: t('Actions'),
          cell: (row) => (
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.disabled || row.settlement_pending}
              onClick={() => props.onResolve(row)}
            >
              {row.settlement_pending
                ? t('Settlement pending')
                : t('Resolve reservation')}
            </Button>
          ),
        },
      ]}
    />
  )
}

function GateRebuildForm(props: { subscriptionId: number }) {
  const { t } = useTranslation()
  const id = useId()
  const [confirmation, setConfirmation] =
    useState<CodingPlanGateRebuild | null>(null)
  const form = useForm<GateRebuildValues>({
    resolver: zodResolver(gateRebuildSchema),
    defaultValues: { operation_id: '', reason: '' },
  })
  const { errors } = form.formState
  const rebuild = useMutation({
    mutationFn: (payload: CodingPlanGateRebuild) =>
      rebuildCodingPlanGate(props.subscriptionId, payload),
    onSuccess: () => form.reset(),
    onError: (error) => handleServerError(error, t('Operation failed')),
    onSettled: () => setConfirmation(null),
  })
  const onSubmit = form.handleSubmit((values) => {
    setConfirmation({
      ...(values.operation_id && { operation_id: values.operation_id }),
      ...(values.reason && { reason: values.reason }),
    })
  })

  return (
    <form
      className='flex flex-col items-start gap-3 border-t pt-4'
      onSubmit={onSubmit}
      noValidate
    >
      <h4 className='text-sm font-medium'>
        {t('Rebuild Gate')} · #{props.subscriptionId}
      </h4>
      <FieldGroup className='grid gap-3 sm:grid-cols-2'>
        <Field data-invalid={!!errors.operation_id}>
          <FieldLabel htmlFor={`${id}-operation`}>
            {t('Operation ID')} · {t('Optional')}
          </FieldLabel>
          <Input
            id={`${id}-operation`}
            aria-invalid={!!errors.operation_id}
            aria-describedby={
              errors.operation_id ? `${id}-operation-error` : `${id}-hint`
            }
            {...form.register('operation_id')}
          />
          <FieldDescription id={`${id}-hint`}>
            {t(
              'Reuse an ID to replay the same operation. Leave it blank to generate one.'
            )}
          </FieldDescription>
          {errors.operation_id && (
            <FieldError id={`${id}-operation-error`}>
              {t('Use 1–64 letters (A–Z, a–z), digits or . _ : -')}
            </FieldError>
          )}
        </Field>
        <Field data-invalid={!!errors.reason}>
          <FieldLabel htmlFor={`${id}-reason`}>
            {t('Reason')} · {t('Optional')}
          </FieldLabel>
          <Input
            id={`${id}-reason`}
            aria-invalid={!!errors.reason}
            aria-describedby={errors.reason ? `${id}-reason-error` : undefined}
            {...form.register('reason')}
          />
          {errors.reason && (
            <FieldError id={`${id}-reason-error`}>
              {t('The reason cannot exceed 200 characters.')}
            </FieldError>
          )}
        </Field>
      </FieldGroup>
      <Button
        type='submit'
        variant='outline'
        size='sm'
        disabled={rebuild.isPending}
      >
        {t('Rebuild Gate')}
      </Button>
      {rebuild.data && (
        <p role='status' className='max-w-full text-sm wrap-anywhere'>
          {t('Gate rebuilt')} · {t('Operation ID')}{' '}
          <code>{rebuild.data.operation_id}</code>
        </p>
      )}
      {confirmation && (
        <ConfirmDialog
          open
          destructive
          isLoading={rebuild.isPending}
          title={t('Rebuild Gate for subscription #{{id}}?', {
            id: props.subscriptionId,
          })}
          desc={t(
            'This rebuilds the subscription’s quota and concurrency state.'
          )}
          confirmText={t('Rebuild Gate')}
          onOpenChange={(open) => {
            if (!open && !rebuild.isPending) setConfirmation(null)
          }}
          handleConfirm={() => rebuild.mutate(confirmation)}
        />
      )}
    </form>
  )
}
