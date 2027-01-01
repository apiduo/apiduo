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
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { fetchAdminInquiries, updateAdminInquiry } from '../api'
import type { BizInquiry } from '../types'

const STATUSES = ['all', 'new', 'contacted', 'negotiating', 'won', 'closed'] as const

export function InquiriesPanel() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const [status, setStatus] = useState<string>('all')
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [note, setNote] = useState('')

  const { data, isLoading } = useQuery({
    queryKey: ['contact-support', 'inquiries', status],
    queryFn: () => fetchAdminInquiries({ status, page: 1 }),
    meta: { errorPage: false },
  })

  const mutation = useMutation({
    mutationFn: ({ id, body }: { id: number; body: Parameters<typeof updateAdminInquiry>[1] }) =>
      updateAdminInquiry(id, body),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['contact-support', 'inquiries'] })
      setNote('')
      toast.success(t('Inquiry updated'))
    },
    onError: (err: unknown) => {
      const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
      toast.error(msg || t('Failed to update inquiry'))
    },
  })

  const items = data?.items || []
  const selected: BizInquiry | undefined =
    items.find((i) => i.id === selectedId) || items[0]

  const statusLabel = (s: string) => {
    switch (s) {
      case 'new':
        return t('New')
      case 'contacted':
        return t('Contacted')
      case 'negotiating':
        return t('Negotiating')
      case 'won':
        return t('Won')
      case 'closed':
        return t('Closed')
      default:
        return s
    }
  }

  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div>
          <h3 className='text-base font-semibold'>{t('Business inquiry inbox')}</h3>
          <p className='text-muted-foreground text-xs'>
            {t('Customer contact details are restricted to root sessions and contact:read PAT scopes.')}
          </p>
        </div>
        <Select value={status} onValueChange={(v) => setStatus(v ?? 'all')}>
          <SelectTrigger className='w-40'>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {STATUSES.map((s) => (
              <SelectItem key={s} value={s}>
                {s === 'all' ? t('All statuses') : statusLabel(s)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      {isLoading && (
        <div className='text-muted-foreground flex items-center gap-2 py-10 text-sm'>
          <Loader2 className='size-4 animate-spin' /> {t('Loading...')}
        </div>
      )}
      {!isLoading && items.length === 0 && (
        <div className='bg-card text-muted-foreground rounded-xl border p-10 text-center text-sm'>
          {t('No business inquiries yet. Submitted forms on /contact will appear here.')}
        </div>
      )}
      {!isLoading && items.length > 0 && (
        <div className='grid items-start gap-4 lg:grid-cols-[1.3fr_1fr]'>
          <div className='bg-card overflow-hidden rounded-xl border'>
            {items.map((it) => (
              <button
                key={it.id}
                type='button'
                onClick={() => setSelectedId(it.id)}
                className={`flex w-full items-center justify-between gap-3 border-b px-4 py-3 text-left text-xs last:border-b-0 transition-colors ${
                  selected?.id === it.id ? 'bg-primary/5' : 'hover:bg-muted/40'
                }`}
              >
                <div className='min-w-0'>
                  <div className='truncate text-sm font-semibold'>
                    {it.company || t('Unnamed company')} · {it.contact_name}
                  </div>
                  <div className='text-muted-foreground mt-0.5 truncate'>
                    {it.ticket_no} · {it.contact_way}
                  </div>
                </div>
                <Badge variant={badgeVariantForStatus(it.status)}>
                  {statusLabel(it.status)}
                </Badge>
              </button>
            ))}
          </div>

          {selected && (
            <div className='bg-card space-y-4 rounded-xl border p-4'>
              <div>
                <div className='font-mono text-muted-foreground text-xs'>{selected.ticket_no}</div>
                <h4 className='mt-1 text-base font-semibold'>{selected.company || selected.contact_name}</h4>
                <p className='text-xs text-muted-foreground'>
                  {selected.contact_name} · {selected.contact_way} {selected.scale ? `· ${selected.scale}` : ''}
                </p>
              </div>
              <p className='bg-muted/40 rounded-lg p-3 text-xs leading-relaxed'>{selected.description}</p>

              <div className='grid gap-3 sm:grid-cols-2'>
                <div className='space-y-1'>
                  <label className='text-xs font-semibold'>{t('Status')}</label>
                  <Select
                    value={selected.status}
                    onValueChange={(v) => mutation.mutate({ id: selected.id, body: { status: v ?? selected.status } })}
                  >
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {STATUSES.filter((s) => s !== 'all').map((s) => (
                        <SelectItem key={s} value={s}>
                          {statusLabel(s)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                <div className='space-y-1'>
                  <label className='text-xs font-semibold'>{t('Assignee')}</label>
                  <Input
                    defaultValue={selected.assignee}
                    key={`assignee-${selected.id}`}
                    placeholder={t('Owner name')}
                    onBlur={(e) => {
                      const v = e.target.value.trim()
                      if (v !== selected.assignee) mutation.mutate({ id: selected.id, body: { assignee: v } })
                    }}
                  />
                </div>
              </div>

              <div className='space-y-1.5'>
                <label className='text-xs font-semibold'>{t('Add follow-up note (internal only)')}</label>
                <div className='flex gap-2'>
                  <Input value={note} onChange={(e) => setNote(e.target.value)} placeholder={t('e.g. Sent quotation via email')} />
                  <Button
                    size='sm'
                    disabled={!note.trim() || mutation.isPending}
                    onClick={() => mutation.mutate({ id: selected.id, body: { note: note.trim() } })}
                  >
                    {t('Add')}
                  </Button>
                </div>
              </div>

              <div className='space-y-2'>
                <p className='text-xs font-semibold'>{t('Follow-up history')}</p>
                {(selected.notes || []).length === 0 ? (
                  <p className='text-muted-foreground text-xs'>{t('No notes yet.')}</p>
                ) : (
                  [...selected.notes].reverse().map((n) => (
                    <div key={`${n.at}-${n.by}-${n.text.slice(0, 20)}`} className='border-b pb-2 text-xs last:border-b-0'>
                      <span className='text-muted-foreground font-mono text-[10px]'>{n.at} · {n.by}</span>
                      <p className='mt-0.5'>{n.text}</p>
                    </div>
                  ))
                )}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

function badgeVariantForStatus(status: string): 'destructive' | 'default' | 'secondary' {
  if (status === 'new') return 'destructive'
  if (status === 'won') return 'default'
  return 'secondary'
}
