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
import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'

import {
  fetchContactReleases,
  publishContactDraft,
  rollbackContactToRevision,
} from '../api'

export function PublishDialog({
  open,
  onOpenChange,
  currentRevision,
  diffSummary,
  onPublished,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  currentRevision: number
  diffSummary: Record<string, string[]>
  onPublished: () => Promise<void> | void
}) {
  const { t } = useTranslation()
  const [note, setNote] = useState('')
  const [err, setErr] = useState('')

  const publish = useMutation({
    mutationFn: () => publishContactDraft({ expected_revision: currentRevision, note: note.trim() }),
    onSuccess: async () => {
      setNote('')
      setErr('')
      onOpenChange(false)
      await onPublished()
      toast.success(t('Published to live site'))
    },
    onError: async (errObj: unknown) => {
      const status = (errObj as { response?: { status?: number; data?: { message?: string } } })?.response?.status
      if (status === 409) {
        setErr(t('Another session has published a new version. Reload the latest config before publishing.'))
        await onPublished()
      } else {
        const msg = (errObj as { response?: { data?: { message?: string } } })?.response?.data?.message
        setErr(msg || t('Publish failed'))
      }
    },
  })

  const lines = Object.values(diffSummary || {}).flat()

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t('Publish to live site')}</DialogTitle>
          <DialogDescription>
            {t('Publishing overwrites live contact settings atomically and creates an immutable version snapshot.')}
          </DialogDescription>
        </DialogHeader>
        <div className='space-y-4'>
          <div className='bg-muted/40 rounded-lg p-3 text-xs'>
            <p className='mb-2 font-semibold'>{t('Expected changes vs current online version')}:</p>
            {lines.length ? (
              <ul className='list-disc space-y-1 pl-4'>
                {lines.map((l) => (
                  <li key={l}>{l}</li>
                ))}
              </ul>
            ) : (
              <p className='text-muted-foreground'>{t('Draft matches current online version.')}</p>
            )}
          </div>
          <div className='space-y-1.5'>
            <label className='text-xs font-semibold'>{t('Release note')} *</label>
            <Input value={note} onChange={(e) => setNote(e.target.value)} placeholder={t('e.g. Updated WeCom group live code')} />
          </div>
          {err && <p className='text-destructive text-xs font-medium'>{err}</p>}
        </div>
        <DialogFooter>
          <Button variant='outline' onClick={() => onOpenChange(false)}>
            {t('Cancel')}
          </Button>
          <Button disabled={!note.trim() || publish.isPending} onClick={() => publish.mutate()}>
            {t('Confirm publish')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function ReleasesPanel({ currentRevision }: { currentRevision: number }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const { data } = useQuery({
    queryKey: ['contact-support', 'releases'],
    queryFn: () => fetchContactReleases(1),
    meta: { errorPage: false },
  })

  const rollback = useMutation({
    mutationFn: (target: number) =>
      rollbackContactToRevision({ target_revision: target, expected_revision: currentRevision }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['contact-support'] })
      toast.success(t('Rollback completed as new version v{{rev}}', { rev: res.revision }))
    },
    onError: () => toast.error(t('Rollback failed or revision conflict. Please refresh.')),
  })

  const items = data?.items || []

  return (
    <div className='space-y-4'>
      <div>
        <h3 className='text-base font-semibold'>{t('Release history & rollback')}</h3>
        <p className='text-muted-foreground text-xs'>
          {t('Snapshots are immutable. Rolling back creates a new revision and never rewrites history.')}
        </p>
      </div>
      {items.length === 0 ? (
        <div className='bg-card text-muted-foreground rounded-xl border p-8 text-center text-sm'>
          {t('No published versions yet. Publish your draft to create v1.')}
        </div>
      ) : (
        <div className='bg-card divide-y rounded-xl border'>
          {items.map((r) => {
            const isCurrent = r.revision === currentRevision
            return (
              <div key={r.revision} className='flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-xs'>
                <div className='min-w-0'>
                  <div className='flex items-center gap-2'>
                    <span className='font-mono text-sm font-bold'>v{r.revision}</span>
                    {isCurrent && <Badge>{t('Current live')}</Badge>}
                  </div>
                  <p className='mt-1 text-sm font-medium'>{r.note}</p>
                  <p className='text-muted-foreground font-mono text-[11px]'>
                    {new Date(r.published_at * 1000).toLocaleString()} · {r.operator}
                  </p>
                </div>
                {!isCurrent && (
                  <Button
                    size='sm'
                    variant='outline'
                    disabled={rollback.isPending}
                    onClick={() => {
                      if (window.confirm(t('Roll back live settings to v{{rev}}?', { rev: r.revision }))) {
                        rollback.mutate(r.revision)
                      }
                    }}
                  >
                    {t('Rollback to this version')}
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
