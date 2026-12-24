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
import { Plus, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  discountRate,
  promotionInput,
  splitScope,
  type Promotion,
} from '../lib/lifecycle'
import {
  deletePromotion,
  getPromotions,
  lifecycleKeys,
  refreshLifecycle,
  savePromotion,
} from '../lifecycle-api'
import { PromotionDialog } from './promotion-dialog'

export function ModelPromotions() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language) ?? 'en'
  const client = useQueryClient()
  const query = useQuery({
    queryKey: lifecycleKeys.promotions,
    queryFn: getPromotions,
  })
  const [editor, setEditor] = useState<Promotion | 'new' | null>(null)
  const [removing, setRemoving] = useState<Promotion | null>(null)
  async function refresh() {
    await Promise.all([
      client.invalidateQueries({ queryKey: lifecycleKeys.promotions }),
      refreshLifecycle(client),
    ])
  }
  const save = useMutation({
    mutationFn: savePromotion,
    onError: (error) => handleServerError(error),
    onSuccess: async () => {
      setEditor(null)
      toast.success(t('Operation successful'))
      await refresh()
    },
  })
  const remove = useMutation({
    mutationFn: deletePromotion,
    onError: (error) => handleServerError(error),
    onSuccess: async () => {
      setRemoving(null)
      toast.success(t('Deleted successfully'))
      await refresh()
    },
  })
  const busy = save.isPending || remove.isPending || query.isFetching
  const columns: StaticDataTableColumn<Promotion>[] = [
    {
      id: 'name',
      header: t('Name'),
      cell: (row) => (
        <div className='max-w-56 break-words whitespace-normal'>
          {row.name}
          {row.copy && (
            <p className='text-muted-foreground' data-table-text='secondary'>
              {row.copy}
            </p>
          )}
        </div>
      ),
    },
    { id: 'theme', header: t('Theme'), cell: (row) => row.theme || '—' },
    {
      id: 'discount',
      header: t('Discount'),
      cell: (row) =>
        t('{{rate}}× list price', { rate: discountRate(row.factor, locale) }),
    },
    {
      id: 'scope',
      header: t('Models'),
      cell: (row) => {
        const models = splitScope(row.scope_models)
        if (!models.length) return t('All models')
        return (
          <div className='max-w-52 break-all whitespace-normal'>
            {models.slice(0, 3).join(', ')}
            {models.length > 3 && (
              <span> … ({formatNumber(models.length, locale)})</span>
            )}
          </div>
        )
      },
    },
    {
      id: 'groups',
      header: t('Groups'),
      cellClassName: 'max-w-48 whitespace-normal break-words',
      cell: (row) => row.groups || t('All groups'),
    },
    {
      id: 'period',
      header: `${t('Start Time')} / ${t('End Time')}`,
      cell: (row) => (
        <div>
          {formatTimestampToDate(row.start_at)}
          <div>{formatTimestampToDate(row.end_at)}</div>
        </div>
      ),
    },
    {
      id: 'enabled',
      header: t('Enabled'),
      cell: (row) => (
        <Switch
          checked={row.enabled}
          disabled={busy}
          aria-label={t('Enable promotion {{name}}', { name: row.name })}
          onCheckedChange={(enabled) =>
            save.mutate({
              id: row.id,
              body: { ...promotionInput(row), enabled },
            })
          }
        />
      ),
    },
    {
      id: 'priority',
      header: t('Priority'),
      cell: (row) => formatNumber(row.priority, locale),
    },
    {
      id: 'actions',
      header: t('Actions'),
      cell: (row) => (
        <div className='flex gap-1'>
          <Button
            disabled={busy}
            size='sm'
            variant='outline'
            onClick={() => setEditor(row)}
          >
            {t('Edit')}
          </Button>
          <Button
            disabled={busy}
            size='sm'
            variant='ghost'
            className='text-destructive'
            onClick={() => setRemoving(row)}
          >
            {t('Delete')}
          </Button>
        </div>
      ),
    },
  ]
  if (query.isPending) return <LoadingState />
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap justify-end gap-2'>
        <Button
          size='sm'
          disabled={busy}
          variant='outline'
          onClick={() => void query.refetch()}
        >
          <RefreshCw />
          {t('Refresh')}
        </Button>
        <Button
          size='sm'
          disabled={busy || query.isError}
          onClick={() => setEditor('new')}
        >
          <Plus />
          {t('Create promotion')}
        </Button>
      </div>
      {query.isError && (
        <ErrorState
          description={query.error.message}
          onRetry={() => void query.refetch()}
        />
      )}
      {query.isSuccess && (
        <StaticDataTable
          data={query.data}
          columns={columns}
          getRowKey={(row) => row.id}
          emptyContent={<EmptyState title={t('No promotions')} />}
        />
      )}
      {editor && (
        <PromotionDialog
          promotion={editor === 'new' ? undefined : editor}
          saving={save.isPending}
          onClose={() => setEditor(null)}
          onSave={(body) =>
            save.mutate({ id: editor === 'new' ? undefined : editor.id, body })
          }
        />
      )}
      {removing && (
        <ConfirmDialog
          open
          destructive
          isLoading={remove.isPending}
          title={t('Delete promotion?')}
          desc={removing.name}
          confirmText={t('Delete')}
          onOpenChange={(open) => {
            if (!open && !remove.isPending) setRemoving(null)
          }}
          handleConfirm={() => remove.mutate(removing.id)}
        />
      )}
    </div>
  )
}
