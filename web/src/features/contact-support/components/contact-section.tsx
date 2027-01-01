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
import {
  ArrowUpRight,
  Bot,
  Clock,
  Copy,
  ExternalLink,
  Maximize2,
  MessageSquare,
  QrCode,
  RefreshCw,
  ShieldCheck,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'

import { toast } from 'sonner'
import { usePublicContact } from '../api'
import type { ContactItem, ContactSection } from '../types'
import { BrandBadge, FieldCardIcon, SectionIcon } from './brand-icons'
import { copyTextWithToast } from '../lib'
import { InquiryDialog } from './inquiry-dialog'

function fieldStr(it: ContactItem, key: string): string {
  const v = it.fields?.[key]
  if (v == null) return ''
  return String(v)
}

// QrImage 渲染二维码图片：加载失败时展示安全占位提示，绝不显示浏览器破图图标。
export function QrImage({
  url,
  alt,
  className,
}: {
  url: string
  alt: string
  className?: string
}) {
  const { t } = useTranslation()
  const [failed, setFailed] = useState(false)
  if (!url || failed) {
    return (
      <div
        className={`bg-muted text-muted-foreground flex flex-col items-center justify-center gap-1.5 rounded-xl p-3 text-center text-[11px] ${className || 'size-28'}`}
      >
        <QrCode className='size-8' />
        <span>{t('QR image unavailable')}</span>
      </div>
    )
  }
  return (
    <div className={`bg-white p-2 rounded-xl border shadow-xs inline-block ${className || ''}`}>
      <img
        src={url}
        alt={alt}
        className='block aspect-square w-full rounded-lg object-contain'
        loading='lazy'
        referrerPolicy='no-referrer'
        onError={() => setFailed(true)}
      />
    </div>
  )
}

// ContactItemCard 是 Schema 通用渲染器：只按 type / fields 渲染，不认识具体业务名字。
export function ContactItemCard({
  item,
  layout,
  onOpenInquiry,
  onOpenQr,
  onOpenAi,
}: {
  item: ContactItem
  layout: string
  onOpenInquiry: () => void
  onOpenQr: (item: ContactItem) => void
  onOpenAi: (prompt: string) => void
}) {
  const { t } = useTranslation()

  if (item.type === 'ai_entry') {
    const title = fieldStr(item, 'title') || t('AI Assistant')
    const prompts = fieldStr(item, 'prompts')
      .split('|')
      .map((s) => s.trim())
      .filter(Boolean)
      .slice(0, 4)
    return (
      <div className='border-primary/25 from-primary/[0.06] flex flex-col gap-4 rounded-2xl border bg-gradient-to-br to-transparent p-5'>
        <div className='flex items-start gap-3'>
          <span className='bg-primary text-primary-foreground flex size-11 shrink-0 items-center justify-center rounded-xl'>
            <Bot className='size-6' />
          </span>
          <div className='min-w-0'>
            <div className='flex flex-wrap items-center gap-2'>
              <h4 className='text-base font-semibold tracking-tight'>{title}</h4>
              <span className='inline-flex items-center rounded-full bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-600 dark:text-emerald-400'>
                7×24
              </span>
            </div>
            <p className='text-muted-foreground mt-1 text-xs leading-relaxed'>
              {fieldStr(item, 'desc')}
            </p>
          </div>
        </div>
        {prompts.length > 0 && (
          <div className='grid gap-2 sm:grid-cols-2'>
            {prompts.map((p) => (
              <button
                key={p}
                type='button'
                onClick={() => onOpenAi(p)}
                className='bg-background/80 text-foreground/80 hover:border-primary/40 hover:text-foreground rounded-lg border px-3 py-2 text-left text-xs leading-snug transition-colors'
              >
                {p}
              </button>
            ))}
          </div>
        )}
        <div className='mt-auto flex flex-wrap items-center justify-between gap-2'>
          <span className='text-muted-foreground flex items-center gap-1 text-[11px]'>
            <ShieldCheck className='size-3.5' />
            {t('Real-time facts linked to official pages')}
          </span>
          <Button
            size='sm'
            onClick={() => onOpenAi(prompts[0] || '')}
          >
            <MessageSquare className='size-4' />
            {fieldStr(item, 'button_text') || t('Ask AI assistant')}
          </Button>
        </div>
      </div>
    )
  }

  if (item.type === 'wecom_group' || item.type === 'wecom_kf' || item.type === 'qr_card') {
    const qrType = fieldStr(item, 'qr_type') || (item.type === 'wecom_kf' ? 'kf' : 'livecode')
    const isTemp = qrType === 'temp7d'
    const expiry = fieldStr(item, 'expiry_days')
    const tags = fieldStr(item, 'tags')
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
      .slice(0, 4)
    return (
      <div
        className={`flex flex-col gap-3 rounded-xl border p-4 ${
          item.type === 'wecom_group' ? 'border-emerald-500/25' : 'bg-muted/20'
        }`}
      >
        <div className='flex items-start gap-3'>
          <div className='hidden sm:block'>
            <QrImage url={fieldStr(item, 'qr_url')} alt={fieldStr(item, 'name')} className='w-24' />
          </div>
          <div className='min-w-0 flex-1'>
            <div className='flex flex-wrap items-center gap-1.5'>
              <h5 className='text-sm font-semibold'>{fieldStr(item, 'name')}</h5>
              {item.type === 'wecom_group' && (
                <span
                  className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${qrBadgeClass(isTemp)}`}
                >
                  {isTemp
                    ? t('7-day code · ~{{days}}d left', { days: expiry || '?' })
                    : t('Live code')}
                </span>
              )}
            </div>
            {fieldStr(item, 'handle') && (
              <p className='text-muted-foreground font-mono text-xs'>{fieldStr(item, 'handle')}</p>
            )}
            {tags.length > 0 && (
              <div className='mt-1.5 flex flex-wrap gap-1'>
                {tags.map((tag) => (
                  <span key={tag} className='bg-muted text-muted-foreground rounded px-1.5 py-0.5 text-[10px]'>
                    {tag}
                  </span>
                ))}
              </div>
            )}
            {fieldStr(item, 'desc') && (
              <p className='text-muted-foreground mt-1.5 text-xs leading-relaxed'>
                {fieldStr(item, 'desc')}
              </p>
            )}
            {fieldStr(item, 'footer_text') && (
              <p className='text-muted-foreground text-[11px]'>{fieldStr(item, 'footer_text')}</p>
            )}
          </div>
        </div>
        <div className='mt-auto flex flex-wrap items-center justify-between gap-2'>
          <span className='text-muted-foreground text-[11px]'>
            {fieldStr(item, 'members') ? `${fieldStr(item, 'members')} · ` : ''}
            {fieldStr(item, 'updated')}
          </span>
          <Button
            size='sm'
            variant={item.type === 'wecom_group' ? 'default' : 'outline'}
            className={item.type === 'wecom_group' ? 'bg-[#07C160] hover:bg-[#06ad56] text-white' : ''}
            onClick={() => onOpenQr(item)}
          >
            <Maximize2 className='size-3.5' />
            {fieldStr(item, 'button_text') || t('View QR code')}
          </Button>
        </div>
      </div>
    )
  }

  if (item.type === 'social_link' || item.type === 'community_card' || item.type === 'link_card') {
    const url = fieldStr(item, 'url')
    const title = fieldStr(item, 'name') || fieldStr(item, 'title')
    const sub = fieldStr(item, 'handle') || fieldStr(item, 'sub')
    const brand = fieldStr(item, 'brand') || fieldStr(item, 'platform') || (item.type === 'link_card' ? 'globe' : undefined)
    const inner = (
      <>
        <BrandBadge kind={brand} />
        <div className='min-w-0 flex-1'>
          <div className='truncate text-sm font-semibold'>{title}</div>
          {sub && <div className='text-muted-foreground truncate text-xs'>{sub}</div>}
          {item.type !== 'social_link' && fieldStr(item, 'desc') && (
            <p className='text-muted-foreground mt-1 line-clamp-2 text-xs'>{fieldStr(item, 'desc')}</p>
          )}
        </div>
        <ArrowUpRight className='text-muted-foreground size-4 shrink-0' />
      </>
    )
    if (layout === 'social-grid' || item.type === 'social_link') {
      return (
        <a
          href={url}
          target='_blank'
          rel='noopener noreferrer'
          className='hover:border-primary/40 hover:bg-accent/50 flex items-center gap-3 rounded-xl border bg-muted/20 p-3 transition-colors'
        >
          {inner}
        </a>
      )
    }
    return (
      <a
        href={url}
        target='_blank'
        rel='noopener noreferrer'
        className='hover:border-primary/40 flex h-full flex-col justify-between gap-3 rounded-xl border bg-muted/20 p-4 transition-colors'
      >
        {inner}
      </a>
    )
  }

  if (item.type === 'contact_card') {
    const email = fieldStr(item, 'email')
    return (
      <div className='flex flex-col gap-3 rounded-xl border bg-muted/20 p-4'>
        <div className='flex items-start gap-3'>
          <span className='bg-primary/10 text-primary flex size-8 shrink-0 items-center justify-center rounded-lg'>
            <FieldCardIcon name={fieldStr(item, 'icon')} />
          </span>
          <div className='min-w-0'>
            <h5 className='text-sm font-semibold'>{fieldStr(item, 'title')}</h5>
            {fieldStr(item, 'sub') && (
              <p className='text-muted-foreground text-xs'>{fieldStr(item, 'sub')}</p>
            )}
          </div>
        </div>
        <button
          type='button'
          onClick={() => copyTextWithToast(email, t('Email copied'), toast)}
          className='bg-background hover:border-primary/40 flex items-center justify-between gap-2 rounded-lg border px-3 py-2 text-left transition-colors'
        >
          <span className='text-primary truncate font-mono text-xs font-semibold'>{email}</span>
          <Copy className='text-muted-foreground size-3.5 shrink-0' />
        </button>
        {fieldStr(item, 'scope') && (
          <p className='text-muted-foreground text-xs leading-relaxed'>{fieldStr(item, 'scope')}</p>
        )}
        <div className='mt-auto flex items-center justify-between gap-2 pt-1'>
          {fieldStr(item, 'sla') && (
            <span className='text-muted-foreground flex items-center gap-1 text-[11px]'>
              <Clock className='size-3' />
              {fieldStr(item, 'sla')}
            </span>
          )}
          <Button
            size='sm'
            variant='ghost'
            className='h-7 text-xs'
            onClick={() => copyTextWithToast(email, t('Email copied'), toast)}
          >
            {t('Copy email')}
          </Button>
        </div>
      </div>
    )
  }

  if (item.type === 'form_card') {
    return (
      <div className='border-primary/20 from-primary/[0.05] flex flex-col gap-3 rounded-xl border bg-gradient-to-br to-transparent p-4'>
        <div className='flex items-center gap-2.5'>
          <span className='bg-primary text-primary-foreground flex size-8 items-center justify-center rounded-lg'>
            <FieldCardIcon name='fileText' />
          </span>
          <div>
            <h5 className='text-sm font-semibold'>{fieldStr(item, 'title')}</h5>
            {fieldStr(item, 'sub') && <p className='text-muted-foreground text-xs'>{fieldStr(item, 'sub')}</p>}
          </div>
        </div>
        {fieldStr(item, 'desc') && (
          <p className='text-muted-foreground text-xs leading-relaxed'>{fieldStr(item, 'desc')}</p>
        )}
        <Button size='sm' className='mt-auto w-full' onClick={onOpenInquiry}>
          {fieldStr(item, 'button_text') || t('Fill out inquiry form')}
          <ExternalLink className='size-3.5' />
        </Button>
      </div>
    )
  }

  // status_banner / info_card
  if (item.type === 'status_banner') {
    const level = fieldStr(item, 'level') || 'brand'
    const toneCls = bannerToneClass(level)
    const url = fieldStr(item, 'url')
    return (
      <div className={`mb-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border p-4 ${toneCls}`}>
        <div className='min-w-0'>
          <div className='text-sm font-semibold'>{fieldStr(item, 'title')}</div>
          {fieldStr(item, 'desc') && <p className='text-muted-foreground text-xs'>{fieldStr(item, 'desc')}</p>}
        </div>
        {url && (
          <a
            href={url}
            target={url.startsWith('http') ? '_blank' : undefined}
            rel='noopener noreferrer'
            className='bg-primary text-primary-foreground inline-flex items-center gap-1 rounded-lg px-3 py-1.5 text-xs font-semibold'
          >
            {fieldStr(item, 'button_text') || t('View details')}
            <ArrowUpRight className='size-3.5' />
          </a>
        )}
      </div>
    )
  }

  return (
    <div
      className={`flex flex-col gap-2 rounded-xl border p-4 ${
        fieldStr(item, 'tone') === 'warn'
          ? 'border-amber-500/25 bg-amber-500/[0.06]'
          : 'bg-muted/20'
      }`}
    >
      <div className='flex items-center gap-2 text-sm font-semibold'>
        <ShieldCheck className='size-4 shrink-0 text-amber-600' />
        {fieldStr(item, 'title')}
      </div>
      <p className='text-muted-foreground text-xs leading-relaxed'>{fieldStr(item, 'desc')}</p>
    </div>
  )
}

export function ContactSectionsView({
  title,
  subtitle,
  replyHours,
  bizSla,
  sections,
  compact = false,
}: {
  title: string
  subtitle: string
  replyHours: string
  bizSla: string
  sections: ContactSection[]
  compact?: boolean
}) {
  const { t } = useTranslation()
  const [qrItem, setQrItem] = useState<ContactItem | null>(null)
  const [inquiryOpen, setInquiryOpen] = useState(false)
  const [aiOpen, setAiOpen] = useState(false)
  const [aiPrompt, setAiPrompt] = useState('')
  const handleOpenAi = (q: string) => {
    setAiPrompt(q)
    setAiOpen(true)
  }

  const renderSection = (sec: ContactSection) => {
    const banners = sec.items.filter((i) => i.type === 'status_banner')
    const cards = sec.items.filter((i) => i.type !== 'status_banner')
    const aiItems = cards.filter((i) => i.type === 'ai_entry')
    const otherItems = cards.filter((i) => i.type !== 'ai_entry')

    let grid: React.ReactNode
    if (sec.layout === 'hero-qr' && aiItems.length > 0 && otherItems.length > 0) {
      grid = (
        <div className='grid gap-4 lg:grid-cols-[1.2fr_1fr]'>
          <div className='flex flex-col gap-3'>
            {aiItems.map((it) => (
              <ContactItemCard
                key={it.id}
                item={it}
                layout={sec.layout}
                onOpenInquiry={() => setInquiryOpen(true)}
                onOpenQr={setQrItem}
                onOpenAi={handleOpenAi}
              />
            ))}
          </div>
          <div className='grid gap-3'>
            {otherItems.map((it) => (
              <ContactItemCard
                key={it.id}
                item={it}
                layout={sec.layout}
                onOpenInquiry={() => setInquiryOpen(true)}
                onOpenQr={setQrItem}
                onOpenAi={handleOpenAi}
              />
            ))}
          </div>
        </div>
      )
    } else {
      const colsCls = sectionGridColsClass(sec.layout, sec.cols)
      grid = (
        <div className={`grid gap-3 ${colsCls}`}>
          {cards.map((it) => (
            <ContactItemCard
              key={it.id}
              item={it}
              layout={sec.layout}
              onOpenInquiry={() => setInquiryOpen(true)}
              onOpenQr={setQrItem}
              onOpenAi={handleOpenAi}
            />
          ))}
        </div>
      )
    }

    return (
      <section
        key={sec.id}
        id={`contact-sec-${sec.id}`}
        className={`bg-card rounded-2xl border p-5 ${
          sec.accent === 'wecom' ? 'border-emerald-500/25' : ''
        }`}
      >
        <div className='mb-4 flex items-start gap-3'>
          <span
            className={`flex size-10 shrink-0 items-center justify-center rounded-xl ${
              sec.accent === 'wecom' ? 'bg-emerald-500/10 text-emerald-600' : 'bg-primary/10 text-primary'
            }`}
          >
            <SectionIcon name={sec.icon} />
          </span>
          <div>
            <h3 className='text-base font-semibold tracking-tight'>{t(sec.title)}</h3>
            {sec.desc && <p className='text-muted-foreground mt-0.5 text-xs'>{t(sec.desc)}</p>}
          </div>
        </div>
        {banners.map((b) => (
          <ContactItemCard
            key={b.id}
            item={b}
            layout={sec.layout}
            onOpenInquiry={() => setInquiryOpen(true)}
            onOpenQr={setQrItem}
            onOpenAi={handleOpenAi}
          />
        ))}
        {grid}
      </section>
    )
  }

  return (
    <div className={compact ? '' : 'mx-auto w-full max-w-6xl px-4 py-12 md:py-16'}>
      <div className='mb-8 flex flex-wrap items-end justify-between gap-6'>
        <div className='max-w-2xl'>
          <p className='text-primary font-mono text-xs font-semibold tracking-widest uppercase'>
            CONNECT · SUPPORT · COMMUNITY
          </p>
          <h2 className='mt-2 text-2xl font-bold tracking-tight md:text-3xl'>
            {t(title || 'Contact & community, all in one place')}
          </h2>
          {subtitle && (
            <p className='text-muted-foreground mt-2 text-sm leading-relaxed'>{t(subtitle)}</p>
          )}
        </div>
        {(replyHours || bizSla) && (
          <div className='bg-card flex flex-wrap gap-6 rounded-xl border px-4 py-3 text-xs'>
            {replyHours && (
              <div>
                <span className='text-muted-foreground block'>{t('Human support hours')}</span>
                <b className='font-semibold'>{t(replyHours)}</b>
              </div>
            )}
            {bizSla && (
              <div>
                <span className='text-muted-foreground block'>{t('Business inquiry SLA')}</span>
                <b className='font-semibold'>{t(bizSla)}</b>
              </div>
            )}
          </div>
        )}
      </div>

      <div className='space-y-5'>{sections.map(renderSection)}</div>

      {/* 二维码查看弹窗（移动端底部弹层样式，方便长按识别） */}
      <Dialog open={!!qrItem} onOpenChange={(o) => !o && setQrItem(null)}>
        <DialogContent className='max-w-sm text-center sm:rounded-2xl'>
          <DialogHeader>
            <DialogTitle>{qrItem ? fieldStr(qrItem, 'name') : ''}</DialogTitle>
            <DialogDescription className='sr-only'>{t('Scan QR code')}</DialogDescription>
          </DialogHeader>
          {qrItem && (
            <div className='flex flex-col items-center gap-3 py-2'>
              <div className='w-56'>
                <QrImage
                  url={fieldStr(qrItem, 'qr_url')}
                  alt={fieldStr(qrItem, 'name')}
                  className='w-full'
                />
              </div>
              <p className='text-sm font-medium'>
                {t('Long press to scan, or save and use WeChat Scan from album')}
              </p>
              {fieldStr(qrItem, 'desc') && (
                <p className='text-muted-foreground text-xs leading-relaxed'>
                  {fieldStr(qrItem, 'desc')}
                </p>
              )}
              <span className='text-muted-foreground flex items-center gap-1 text-[11px]'>
                <RefreshCw className='size-3' />
                {t('Never share full API keys in group chats')}
              </span>
            </div>
          )}
        </DialogContent>
      </Dialog>

      <InquiryDialog open={inquiryOpen} onOpenChange={setInquiryOpen} />
      <InquiryDialog
        open={aiOpen}
        onOpenChange={setAiOpen}
        defaultInquiryType='support'
        initialDescription={aiPrompt}
        presetTitle={t('AI Assistant')}
        presetHint={t('Submit your question to our support inbox — replies by email or WeCom (not a live-chat queue).')}
      />
    </div>
  )
}

// 读取已发布配置并按展示位过滤渲染。仅在主站（rolled_out && site_key==='main'）渲染。
export function ContactPublicBlock({
  placement,
}: {
  placement: 'home'
}) {
  const { data } = usePublicContact()
  if (!data || !data.enabled || !data.rolled_out || data.site_key !== 'main') return null
  if (placement === 'home' && !data.placements.home) return null
  if (!data.sections.length) return null
  return (
    <ContactSectionsView
      title={data.title}
      subtitle={data.subtitle}
      replyHours={data.reply_hours}
      bizSla={data.biz_sla}
      sections={data.sections}
    />
  )
}


function qrBadgeClass(isTemp: boolean): string {
  return isTemp
    ? 'bg-amber-500/10 text-amber-700 dark:text-amber-400'
    : 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
}

function sectionGridColsClass(layout: string, cols: number): string {
  if (layout === 'stack' || cols <= 1) return 'grid-cols-1'
  if (cols === 3) return 'sm:grid-cols-2 lg:grid-cols-3'
  if (cols === 4) return 'sm:grid-cols-2 lg:grid-cols-4'
  return 'sm:grid-cols-2'
}

function bannerToneClass(level: string): string {
  if (level === 'warn') return 'border-amber-500/30 bg-amber-500/[0.08]'
  if (level === 'success') return 'border-emerald-500/30 bg-emerald-500/[0.08]'
  return 'border-primary/30 bg-primary/[0.06]'
}
