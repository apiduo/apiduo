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
import { useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { ArrowRight, BookOpen, FileText, HelpCircle, MessageSquare } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { useStatus } from '@/hooks/use-status'

import { usePublicContact } from '../api'
import type { ContactItem } from '../types'
import { QrImage } from './contact-section'
import { InquiryDialog } from './inquiry-dialog'

// ContactHelpButton 挂载在控制台顶栏 AppHeader：只在主站且开启 placements.console_help 时出现。
// 控制台只展示任务导向的帮助（接入文档、用量日志、需求单、企微活码），不放社媒入口。
export function ContactHelpButton() {
  const { t } = useTranslation()
  const { data } = usePublicContact()
  const { status } = useStatus()
  const [popoverOpen, setPopoverOpen] = useState(false)
  const [inquiryOpen, setInquiryOpen] = useState(false)
  const [qrDialogOpen, setQrDialogOpen] = useState(false)

  useEffect(() => {
    const handler = () => {
      // 公开页「AI 助手」入口按钮点击后打开帮助弹层
      setPopoverOpen(true)
    }
    window.addEventListener('apiduo:open-contact-help', handler)
    return () => window.removeEventListener('apiduo:open-contact-help', handler)
  }, [])

  if (!data || !data.enabled || !data.rolled_out || data.site_key !== 'main') return null
  if (!data.placements?.console_help) return null

  const docsLink = (status?.['general_setting.docs_link'] as string) || (status?.docs_link as string) || ''

  let firstGroup: ContactItem | undefined
  for (const sec of data.sections) {
    for (const it of sec.items) {
      if (it.enabled && (it.type === 'wecom_group' || it.type === 'wecom_kf')) {
        firstGroup = it
        break
      }
    }
    if (firstGroup) break
  }

  return (
    <>
      <Popover open={popoverOpen} onOpenChange={setPopoverOpen}>
        <PopoverTrigger className='hover:bg-muted inline-flex h-8 items-center gap-1.5 rounded-md px-2.5 text-xs font-medium'>
            <HelpCircle className='size-4' />
            <span className='hidden sm:inline'>{t('Help')}</span>
          </PopoverTrigger>
        <PopoverContent align='end' className='w-80 p-3'>
          <div className='space-y-2'>
            <p className='text-sm font-semibold'>{t('Need help?')}</p>
            <p className='text-muted-foreground text-xs leading-relaxed'>
              {t('Find integration guides, contact support channels or join an official community.')}
            </p>
          </div>
          <div className='mt-3 space-y-1'>
            <Link
              to='/contact'
              onClick={() => setPopoverOpen(false)}
              className='hover:bg-accent flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm transition-colors'
            >
              <MessageSquare className='text-primary size-4' />
              <div className='flex-1'>
                <div className='font-medium'>{t('Contact & community')}</div>
                <div className='text-muted-foreground text-xs'>{t('Business contacts, WeCom groups and social media')}</div>
              </div>
              <ArrowRight className='text-muted-foreground size-3.5' />
            </Link>
            <Link
              to='/usage-logs'
              onClick={() => setPopoverOpen(false)}
              className='hover:bg-accent flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm transition-colors'
            >
              <FileText className='text-primary size-4' />
              <div className='flex-1'>
                <div className='font-medium'>{t('Check my usage logs by request_id')}</div>
                <div className='text-muted-foreground text-xs'>{t('Self-diagnose failed requests in your own account')}</div>
              </div>
            </Link>
            {docsLink && (
              <a
                href={docsLink}
                target='_blank'
                rel='noopener noreferrer'
                onClick={() => setPopoverOpen(false)}
                className='hover:bg-accent flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm transition-colors'
              >
                <BookOpen className='text-primary size-4' />
                <span className='flex-1 font-medium'>{t('Developer documentation')}</span>
              </a>
            )}
            {data.has_form && (
              <button
                type='button'
                onClick={() => {
                  setPopoverOpen(false)
                  setInquiryOpen(true)
                }}
                className='hover:bg-accent flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-sm transition-colors'
              >
                <FileText className='text-primary size-4' />
                <span className='flex-1 font-medium'>{t('Submit a business inquiry')}</span>
              </button>
            )}
          </div>

          {firstGroup && (
            <div className='bg-emerald-500/[0.07] mt-2 flex items-center gap-3 rounded-xl border border-emerald-500/20 p-2.5'>
              <div className='w-16 shrink-0'>
                <QrImage
                  url={String(firstGroup.fields?.qr_url || '')}
                  alt={String(firstGroup.fields?.name || '')}
                  className='w-16'
                />
              </div>
              <div className='min-w-0 flex-1'>
                <p className='truncate text-xs font-semibold'>{String(firstGroup.fields?.name || '')}</p>
                <p className='text-muted-foreground mt-0.5 text-[11px]'>
                  {firstGroup.fields?.qr_type === 'temp7d'
                    ? t('Standard group code (expires every 7 days)')
                    : t('WeCom live code, long-lived')}
                </p>
                <Button
                  variant='link'
                  className='h-auto p-0 text-xs'
                  onClick={() => {
                    setPopoverOpen(false)
                    setQrDialogOpen(true)
                  }}
                >
                  {t('View QR code')}
                </Button>
              </div>
            </div>
          )}
        </PopoverContent>
      </Popover>

      <Dialog open={qrDialogOpen} onOpenChange={setQrDialogOpen}>
        <DialogContent className='max-w-xs text-center'>
          <DialogHeader>
            <DialogTitle>{firstGroup ? String(firstGroup.fields?.name || '') : ''}</DialogTitle>
            <DialogDescription className='sr-only'>{t('QR code')}</DialogDescription>
          </DialogHeader>
          {firstGroup && (
            <div className='mx-auto w-52'>
              <QrImage url={String(firstGroup.fields?.qr_url || '')} alt='' className='w-full' />
            </div>
          )}
        </DialogContent>
      </Dialog>

      <InquiryDialog open={inquiryOpen} onOpenChange={setInquiryOpen} />
    </>
  )
}
