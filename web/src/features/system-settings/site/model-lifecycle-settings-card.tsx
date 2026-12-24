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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ScanSearch } from 'lucide-react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useLifecycleScan } from '@/features/models/hooks/use-lifecycle-scan'
import {
  settingsSchema,
  type LifecycleSettings,
} from '@/features/models/lib/lifecycle'
import {
  getLifecycleSettings,
  lifecycleKeys,
  refreshLifecycle,
  saveLifecycleSettings,
} from '@/features/models/lifecycle-api'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

export function ModelLifecycleSettingsCard() {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: lifecycleKeys.settings,
    queryFn: getLifecycleSettings,
  })
  return (
    <section className='border-border flex flex-col gap-4 border-t pt-8'>
      <h3 className='text-base font-semibold'>{t('Lifecycle settings')}</h3>
      {query.isPending && <LoadingState />}
      {query.isError && (
        <ErrorState
          description={query.error.message}
          onRetry={() => void query.refetch()}
        />
      )}
      {query.data && <SettingsForm settings={query.data} />}
    </section>
  )
}

function SettingsForm(props: { settings: LifecycleSettings }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scan = useLifecycleScan()
  const settings = props.settings
  const form = useForm({
    resolver: zodResolver(settingsSchema),
    values: settings.options,
    resetOptions: { keepDirtyValues: true },
  })
  const save = useMutation({
    mutationFn: saveLifecycleSettings,
    onError: (error) => handleServerError(error),
    onSuccess: async (data) => {
      await client.cancelQueries({ queryKey: lifecycleKeys.settings })
      client.setQueryData(lifecycleKeys.settings, data)
      form.reset(data.options, { keepDirtyValues: false })
      toast.success(t('Setting updated successfully'))
      await refreshLifecycle(client)
    },
  })
  const fields = [
    ['new_days', t('New model badge')],
    ['warn_days', t('Retirement notice')],
    ['urgent_days', t('Urgent notice')],
    ['unused_days', t('Inactivity threshold')],
    ['grace_days', t('Grace period')],
  ] as const
  const busy = save.isPending || scan.pending
  const ready = settings.tracking_ready
  return (
    <form
      className='space-y-4'
      onSubmit={form.handleSubmit((values) => save.mutate(values))}
    >
      <div className='grid gap-4 sm:grid-cols-2 xl:grid-cols-5'>
        {fields.map(([key, label]) => (
          <div className='space-y-2' key={key}>
            <Label htmlFor={key}>
              {label} ({t('days')})
            </Label>
            <Controller
              control={form.control}
              name={key}
              render={({ field, fieldState }) => (
                <Input
                  {...field}
                  id={key}
                  type='number'
                  required
                  min={1}
                  max={3650}
                  step={1}
                  disabled={save.isPending}
                  placeholder={String(settings.defaults[key])}
                  aria-invalid={fieldState.invalid}
                  value={Number.isNaN(field.value) ? '' : field.value}
                  onChange={(event) =>
                    field.onChange(event.target.valueAsNumber)
                  }
                />
              )}
            />
          </div>
        ))}
      </div>
      {form.formState.errors.urgent_days && (
        <p role='alert' className='text-destructive text-sm'>
          {t('The urgent notice cannot exceed the retirement notice.')}
        </p>
      )}
      <div className='space-y-2'>
        <Label htmlFor='auto_retire_mode'>{t('Automatic retirement')}</Label>
        <NativeSelect
          id='auto_retire_mode'
          disabled={save.isPending}
          {...form.register('auto_retire_mode')}
        >
          <NativeSelectOption value='execute'>
            {t('Execute automatically (default)')}
          </NativeSelectOption>
          <NativeSelectOption value='recommend'>
            {t('Recommend only')}
          </NativeSelectOption>
        </NativeSelect>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Automatic mode hides the model and blocks calls after the grace period. Recommendations require admin confirmation.'
          )}
        </p>
      </div>
      <div className='bg-muted/50 space-y-2 rounded-lg p-3 text-sm'>
        <div className='flex flex-wrap items-center gap-2'>
          <StatusBadge
            variant={ready ? 'success' : 'warning'}
            copyable={false}
            label={ready ? t('Ready') : t('Not ready')}
          />
          <span>
            {t('Last scan')} ·{' '}
            {settings.idle_scan_at
              ? formatTimestampToDate(settings.idle_scan_at)
              : t('Never scanned')}
          </span>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={busy}
            onClick={scan.run}
          >
            <ScanSearch />
            {scan.pending ? t('Scanning...') : t('Scan now')}
          </Button>
        </div>
        <p className='text-muted-foreground'>
          {t(
            'Automatic retirement requires a successful scan within the last 48 hours.'
          )}
        </p>
        {scan.result && <p role='status'>{scan.result}</p>}
      </div>
      <Button
        type='submit'
        size='sm'
        disabled={busy || !form.formState.isDirty}
      >
        {save.isPending ? t('Saving...') : t('Save')}
      </Button>
    </form>
  )
}
