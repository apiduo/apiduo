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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import type { ChannelFieldSpec, ContactItem } from '../types'
import { clone } from '../tree-utils'
import { QrImage } from '../components/contact-section'

function renderFieldInput(
  f: ChannelFieldSpec,
  val: unknown,
  onChange: (v: unknown) => void,
  t: (s: string) => string
) {
  const strVal = val == null ? '' : String(val)
  if (f.type === 'switch') {
    return (
      <div className='flex items-center justify-between gap-3 rounded-lg border p-3'>
        <Label className='text-sm font-medium'>{t(f.label)}</Label>
        <Switch checked={Boolean(val)} onCheckedChange={onChange} />
      </div>
    )
  }
  if (f.type === 'select') {
    return (
      <Select value={strVal || f.options?.[0]?.[0] || ''} onValueChange={onChange}>
        <SelectTrigger>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {(f.options || []).map(([ov, ol]) => (
            <SelectItem key={ov} value={ov}>
              {t(ol)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    )
  }
  if (f.type === 'textarea') {
    return (
      <Textarea
        rows={f.rows || 3}
        value={strVal}
        placeholder={f.placeholder || ''}
        onChange={(e) => onChange(e.target.value)}
      />
    )
  }
  return (
    <Input
      type={f.type === 'number' ? 'number' : 'text'}
      value={strVal}
      placeholder={f.placeholder || ''}
      onChange={(e) => onChange(f.type === 'number' ? Number(e.target.value || 0) : e.target.value)}
    />
  )
}

export function SchemaItemDialog({
  open,
  onOpenChange,
  item,
  specLabel,
  fields,
  isNew,
  onSave,
  onDelete,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  item: ContactItem
  specLabel: string
  fields: ChannelFieldSpec[]
  isNew: boolean
  onSave: (item: ContactItem) => string | null
  onDelete?: () => void
}) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<ContactItem>(() => clone(item))
  const [err, setErr] = useState('')

  const updateField = (key: string, val: unknown) => {
    setDraft((prev) => ({ ...prev, fields: { ...prev.fields, [key]: val } }))
  }

  const submit = () => {
    const msg = onSave(clone(draft))
    if (msg) {
      setErr(msg)
      return
    }
    onOpenChange(false)
  }

  const qrUrl = String(draft.fields.qr_url || '')

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className='max-h-[90vh] overflow-y-auto sm:max-w-2xl'>
        <DialogHeader>
          <DialogTitle>
            {isNew ? t('Add channel') : t('Edit channel')} · {t(specLabel)}
          </DialogTitle>
          <DialogDescription>
            {t('Changes are saved to your local draft first. Publish to apply them to the live site.')}
          </DialogDescription>
        </DialogHeader>

        <div className='space-y-4'>
          <label className='flex items-center gap-3 text-sm font-medium'>
            <Switch
              checked={draft.enabled}
              onCheckedChange={(v) => setDraft((p) => ({ ...p, enabled: v }))}
            />
            {t('Enabled')}
          </label>

          <div className='grid gap-4 sm:grid-cols-2'>
            {fields.map((f) => (
              <div
                key={f.key}
                className={`space-y-1.5 ${f.span === 'full' || f.type === 'textarea' ? 'sm:col-span-2' : ''}`}
              >
                <Label className='text-xs font-semibold'>
                  {t(f.label)}
                  {f.required ? ' *' : ''}
                </Label>
                {renderFieldInput(f, draft.fields[f.key], (v) => updateField(f.key, v), t)}
                {f.hint && <p className='text-muted-foreground text-[11px] leading-snug'>{t(f.hint)}</p>}
              </div>
            ))}
          </div>

          {qrUrl && (
            <div className='flex items-center gap-4 rounded-xl border p-3'>
              <QrImage url={qrUrl} alt='preview' className='w-20' />
              <p className='text-muted-foreground text-xs'>
                {t('Live QR preview. Only https:// URLs render on the public page.')}
              </p>
            </div>
          )}

          {err && <p className='text-destructive text-sm font-medium'>{err}</p>}
        </div>

        <DialogFooter className='sm:justify-between'>
          <div>
            {!isNew && onDelete && (
              <Button
                variant='ghost'
                className='text-destructive hover:text-destructive'
                onClick={() => {
                  onDelete()
                  onOpenChange(false)
                }}
              >
                {t('Delete')}
              </Button>
            )}
          </div>
          <div className='flex gap-2'>
            <Button variant='outline' onClick={() => onOpenChange(false)}>
              {t('Cancel')}
            </Button>
            <Button onClick={submit}>{t('Save to draft')}</Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

