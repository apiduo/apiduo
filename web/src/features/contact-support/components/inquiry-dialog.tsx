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
import { CheckCircle2, Loader2, Send } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Turnstile } from '@/components/turnstile'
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
import { Textarea } from '@/components/ui/textarea'
import { useTurnstile } from '@/features/auth/hooks/use-turnstile'

import { submitPublicInquiry } from '../api'

function makeClientToken(): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) {
    return crypto.randomUUID()
  }
  return `ct-${Date.now()}-${Math.random().toString(36).slice(2, 14)}`
}

interface InquiryDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  defaultInquiryType?: string
  initialDescription?: string
  presetTitle?: string
  presetHint?: string
}

export function InquiryDialog(props: InquiryDialogProps) {
  const handleOpenChange = (next: boolean) => {
    props.onOpenChange(next)
  }
  return (
    <Dialog open={props.open} onOpenChange={handleOpenChange}>
      {props.open && (
        <InquiryDialogBody
          key={`${props.defaultInquiryType || 'business'}|${props.initialDescription || ''}`}
          onClose={() => props.onOpenChange(false)}
          defaultInquiryType={props.defaultInquiryType}
          initialDescription={props.initialDescription}
          presetTitle={props.presetTitle}
          presetHint={props.presetHint}
        />
      )}
    </Dialog>
  )
}

function InquiryDialogBody({
  onClose,
  defaultInquiryType = 'business',
  initialDescription = '',
  presetTitle,
  presetHint,
}: {
  onClose: () => void
  defaultInquiryType?: string
  initialDescription?: string
  presetTitle?: string
  presetHint?: string
}) {
  const { t } = useTranslation()
  const ts = useTurnstile()
  const [form, setForm] = useState({
    inquiry_type: defaultInquiryType,
    company: '',
    contact_name: '',
    contact_way: '',
    scale: '',
    description: initialDescription,
    website: '',
  })
  const [clientToken, setClientToken] = useState(makeClientToken)
  const [submitting, setSubmitting] = useState(false)
  const [ticketNo, setTicketNo] = useState('')
  const [errorMsg, setErrorMsg] = useState('')

  const setField = (k: string, v: string) =>
    setForm((prev) => ({ ...prev, [k]: v }))

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setErrorMsg('')
    if (!form.contact_name.trim() || !form.contact_way.trim() || !form.description.trim()) {
      setErrorMsg(t('Please fill in your name, contact info and description.'))
      return
    }
    const token = ts.consumeTurnstileToken()
    if (token === null) return
    setSubmitting(true)
    try {
      const result = await submitPublicInquiry({ ...form, client_token: clientToken }, token || undefined)
      setTicketNo(result.ticket_no)
    } catch (err: unknown) {
      const data = (err as { response?: { data?: { message?: string; code?: string } } })?.response?.data
      if (data?.code === 'PLAINTEXT_KEY_DETECTED') {
        setErrorMsg(t('Please remove full API keys from your message. Revoke leaked keys in console instead.'))
      } else if (data?.message) {
        setErrorMsg(data.message)
      } else {
        setErrorMsg(t('Failed to submit. Please try again or email us directly.'))
      }
      setClientToken(makeClientToken())
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <DialogContent className='sm:max-w-lg'>
      <DialogHeader>
        <DialogTitle>{presetTitle || t('Submit a partnership inquiry')}</DialogTitle>
        <DialogDescription>
          {presetHint || t('Our business team will review and contact you. This is not a live-chat queue.')}
        </DialogDescription>
      </DialogHeader>

      {ticketNo ? (
        <div className='space-y-4 py-4 text-center'>
          <CheckCircle2 className='text-primary mx-auto size-11' />
          <div>
            <h4 className='text-base font-semibold'>{t('Inquiry received')}</h4>
            <p className='text-muted-foreground mt-1 text-sm'>
              {t('Ticket number:')} <span className='font-mono font-semibold'>{ticketNo}</span>
            </p>
          </div>
          <Button onClick={onClose}>{t('Done')}</Button>
        </div>
      ) : (
        <form onSubmit={submit} className='space-y-4'>
          <div className='grid gap-4 sm:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label htmlFor='inq-type'>{t('Inquiry type')}</Label>
              <Select value={form.inquiry_type} onValueChange={(v) => setField('inquiry_type', v ?? defaultInquiryType)}>
                <SelectTrigger id='inq-type'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='business'>{t('Business & pricing')}</SelectItem>
                  <SelectItem value='enterprise'>{t('Enterprise & team procurement')}</SelectItem>
                  <SelectItem value='invoice'>{t('Invoice & billing')}</SelectItem>
                  <SelectItem value='partnership'>{t('Channel partnership')}</SelectItem>
                  <SelectItem value='media'>{t('Media & content collaboration')}</SelectItem>
                  <SelectItem value='support'>{t('Technical support & usage questions')}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='inq-company'>{t('Company or team')}</Label>
              <Input id='inq-company' value={form.company} onChange={(e) => setField('company', e.target.value)} />
            </div>
          </div>
          <div className='grid gap-4 sm:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label htmlFor='inq-name'>{t('Your name')} *</Label>
              <Input id='inq-name' required value={form.contact_name} onChange={(e) => setField('contact_name', e.target.value)} />
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='inq-way'>{t('Contact (email / phone / WeChat)')} *</Label>
              <Input id='inq-way' required value={form.contact_way} onChange={(e) => setField('contact_way', e.target.value)} />
            </div>
          </div>
          <div className='space-y-1.5'>
            <Label htmlFor='inq-scale'>{t('Estimated monthly scale (optional)')}</Label>
            <Input id='inq-scale' value={form.scale} onChange={(e) => setField('scale', e.target.value)} placeholder={t('e.g. 5-20 team seats or monthly budget')} />
          </div>
          <div className='space-y-1.5'>
            <Label htmlFor='inq-desc'>{t('What do you need?')} *</Label>
            <Textarea id='inq-desc' required rows={3} value={form.description} onChange={(e) => setField('description', e.target.value)} placeholder={t('Describe your scenario. Never paste full API keys.')} />
          </div>
          {/* 蜜罐字段：正常用户不可见 */}
          <input
            type='text'
            tabIndex={-1}
            autoComplete='off'
            className='hidden'
            aria-hidden='true'
            value={form.website}
            onChange={(e) => setField('website', e.target.value)}
          />
          {ts.isTurnstileEnabled && (
            <Turnstile key={ts.turnstileWidgetKey} {...ts.turnstileProps} />
          )}
          {errorMsg && <p className='text-destructive text-sm'>{errorMsg}</p>}
          <DialogFooter>
            <Button type='button' variant='outline' onClick={onClose}>
              {t('Cancel')}
            </Button>
            <Button type='submit' disabled={submitting || !ts.turnstileReady}>
              {submitting ? <Loader2 className='size-4 animate-spin' /> : <Send className='size-4' />}
              {t('Submit')}
            </Button>
          </DialogFooter>
        </form>
      )}
    </DialogContent>
  )
}

