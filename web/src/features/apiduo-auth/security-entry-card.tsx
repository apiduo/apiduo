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
import { Smartphone } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { api } from '@/lib/http-client'

import { AccountSecurityDialog } from './account-security-dialog'
import { AuthHandoffBridge } from './handoff-bridge'

interface MeSummary {
  has_phone?: boolean
  phone_masked?: string
  wechat_bound?: boolean
  has_password?: boolean
}

export function PhoneWechatSecurityEntryCard() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(() => {
    if (typeof window === 'undefined') return false
    const params = new URLSearchParams(window.location.search)
    return params.has('wx_bind_done') || params.has('open_phone_wechat')
  })
  const [summary, setSummary] = useState<MeSummary | null>(null)

  const loadSummary = useCallback(async () => {
    try {
      const { data } = await api.get('/api/apiduo/auth/me', {
        skipAuthRefresh: true,
        skipErrorHandler: true,
      })
      if (data?.success && data.data) {
        setSummary(data.data as MeSummary)
      }
    } catch {}
  }, [])

  useEffect(() => {
    void (async () => {
      await loadSummary()
    })()
  }, [loadSummary])

  return (
    <div
      className='mt-3 flex flex-wrap items-center justify-between gap-3 border-t pt-3'
      data-apiduo='text'
    >
      <div className='flex items-start gap-2.5'>
        <Smartphone className='text-muted-foreground mt-0.5 size-4 shrink-0' />
        <div>
          <div className='text-sm font-medium'>
            {t('Phone & WeChat login')}
          </div>
          <div className='text-muted-foreground text-xs'>
            {summary?.has_phone
              ? `${t('Bound phone')}: ${summary.phone_masked}`
              : t('Not bound to a phone number yet')}
            {' · '}
            {summary?.wechat_bound
              ? t('WeChat linked')
              : t('WeChat not linked')}
          </div>
        </div>
      </div>
      <Button
        type='button'
        variant='outline'
        size='sm'
        onClick={() => setOpen(true)}
      >
        {t('Manage')}
      </Button>
      <AccountSecurityDialog
        open={open}
        onOpenChange={(next) => {
          setOpen(next)
          if (!next) void loadSummary()
        }}
      />
      <AuthHandoffBridge />
    </div>
  )
}
