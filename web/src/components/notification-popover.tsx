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
/* APIDUO:legacy-unmarked:BEGIN */
/* APIDUO:announcement:BEGIN */
import { Link } from '@tanstack/react-router'
/* APIDUO:announcement:END */
import type { TFunction } from 'i18next'
/* APIDUO:announcement:BEGIN */
import { ArrowRight, Bell, Megaphone } from 'lucide-react'
/* APIDUO:announcement:END */
/* APIDUO:announcement:BEGIN */
import { useState } from 'react'
/* APIDUO:announcement:END */
import { useTranslation } from 'react-i18next'

/* APIDUO:announcement:BEGIN */
import { ErrorState } from '@/components/error-state'
/* APIDUO:announcement:END */
import { RichContent } from '@/components/rich-content'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import {
  Popover,
  PopoverContent,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Separator } from '@/components/ui/separator'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
/* APIDUO:announcement:BEGIN */
import { AnnouncementDetailModal } from '@/features/dashboard/components/overview/announcement-detail-dialog'
/* APIDUO:announcement:END */
/* APIDUO:announcement:BEGIN */
import { ANNOUNCEMENT_DOT_COLORS, type AnnouncementType } from '@/lib/colors'
/* APIDUO:announcement:END */
import { formatDateTimeObject } from '@/lib/time'
import { cn } from '@/lib/utils'

/* APIDUO:announcement:BEGIN */
interface AnnouncementItem {
  id?: number | string
  title?: string
  type?: string
  content?: string
  extra?: string
  publishDate?: string | Date
  phases?: { at: string; title: string; desc?: string }[]
}
/* APIDUO:announcement:END */

interface NotificationPopoverProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  unreadCount: number
  activeTab: 'notice' | 'announcements'
  onTabChange: (tab: 'notice' | 'announcements') => void
  notice: string
  announcements: AnnouncementItem[]
  loading: boolean
  /* APIDUO:announcement:BEGIN */
  // 打开 popover 不再自动置读，这里是唯一的显式清角标入口
  onMarkAllRead: () => void
  onRetry?: () => void
  onMarkAnnouncementRead?: (item: AnnouncementItem) => void
  /* APIDUO:announcement:END */
  className?: string
}

/**
 * Get relative time string from a date
 */
function getRelativeTime(publishDate: string | Date, t: TFunction): string {
  if (!publishDate) return ''

  const now = new Date()
  const pubDate = new Date(publishDate)

  // If invalid date, return original string
  if (Number.isNaN(pubDate.getTime())) {
    return typeof publishDate === 'string' ? publishDate : ''
  }

  const diffMs = now.getTime() - pubDate.getTime()
  const diffSeconds = Math.floor(diffMs / 1000)
  const diffMinutes = Math.floor(diffSeconds / 60)
  const diffHours = Math.floor(diffMinutes / 60)
  const diffDays = Math.floor(diffHours / 24)
  const diffWeeks = Math.floor(diffDays / 7)
  const diffMonths = Math.floor(diffDays / 30)
  const diffYears = Math.floor(diffDays / 365)

  // If future time, show specific date
  if (diffMs < 0) return formatDateTimeObject(pubDate)

  // Return relative time based on difference
  if (diffSeconds < 60) return t('Just now')
  if (diffMinutes < 60) {
    return diffMinutes === 1
      ? t('1 minute ago')
      : t('{{count}} minutes ago', { count: diffMinutes })
  }
  if (diffHours < 24) {
    return diffHours === 1
      ? t('1 hour ago')
      : t('{{count}} hours ago', { count: diffHours })
  }
  if (diffDays < 7) {
    return diffDays === 1
      ? t('1 day ago')
      : t('{{count}} days ago', { count: diffDays })
  }
  if (diffWeeks < 4) {
    return diffWeeks === 1
      ? t('1 week ago')
      : t('{{count}} weeks ago', { count: diffWeeks })
  }
  if (diffMonths < 12) {
    return diffMonths === 1
      ? t('1 month ago')
      : t('{{count}} months ago', { count: diffMonths })
  }
  if (diffYears < 2) return t('1 year ago')

  // Over 2 years, show specific date
  return formatDateTimeObject(pubDate)
}

/**
 * Announcement status dot indicator
 */
function AnnouncementDot({ type }: { type?: string }) {
  /* APIDUO:announcement:BEGIN */
  const kind = (type || 'default') as AnnouncementType
  return (
    <span
      className='mt-1.5 inline-block size-2 shrink-0 rounded-full'
      // 与仪表盘面板的色条取同一组颜色，避免同一条公告在两处显示成两种色
      style={{ background: ANNOUNCEMENT_DOT_COLORS[kind] }}
      /* APIDUO:announcement:END */
    />
  )
}

function getAnnouncementRenderKey(announcement: AnnouncementItem): string {
  if (announcement.id !== undefined && announcement.id !== null) {
    return `id:${announcement.id}`
  }

  return JSON.stringify({
    content: announcement.content ?? '',
    extra: announcement.extra ?? '',
    publishDate: announcement.publishDate ?? '',
    type: announcement.type ?? '',
  })
}

/**
 * Empty state component
 */
function EmptyState({
  icon,
  title,
  description,
}: {
  icon: React.ReactNode
  title: string
  description?: string
}) {
  return (
    <Empty className='min-h-48 border-0 p-4'>
      <EmptyHeader>
        <EmptyMedia variant='icon'>{icon}</EmptyMedia>
        <EmptyTitle>{title}</EmptyTitle>
        {description ? (
          <EmptyDescription>{description}</EmptyDescription>
        ) : null}
      </EmptyHeader>
    </Empty>
  )
}

/**
 * Notice tab content
 */
function NoticeContent({
  notice,
  loading,
  t,
}: {
  notice: string
  loading: boolean
  t: TFunction
}) {
  if (loading) {
    return (
      <EmptyState
        icon={<Bell />}
        title={t('Loading...')}
        description={t('Latest platform updates and notices')}
      />
    )
  }

  if (!notice) {
    return (
      <EmptyState icon={<Bell />} title={t('No announcements at this time')} />
    )
  }

  return (
    <ScrollArea className='h-[min(52vh,28rem)] pr-3'>
      <RichContent breaks content={notice} />
    </ScrollArea>
  )
}

/* APIDUO:announcement:BEGIN */
/**
 * Announcements tab content
 */
function AnnouncementsContent({
  announcements,
  loading,
  t,
  onSelect,
}: {
  announcements: AnnouncementItem[]
  loading: boolean
  t: TFunction
  onSelect: (item: AnnouncementItem) => void
}) {
  if (loading) {
    return (
      <EmptyState
        icon={<Megaphone />}
        title={t('Loading...')}
        description={t('Latest platform updates and notices')}
      />
    )
  }

  if (announcements.length === 0) {
    return (
      <EmptyState icon={<Megaphone />} title={t('No system announcements')} />
    )
  }

  return (
    <ScrollArea className='h-[min(52vh,28rem)] pr-3'>
      <div className='flex flex-col'>
        {announcements.map((item, idx) => {
          const announcementKey = getAnnouncementRenderKey(item)
          const publishDate = item.publishDate
            ? new Date(item.publishDate)
            : null
          const relativeTime = publishDate
            ? getRelativeTime(publishDate, t)
            : ''
          const absoluteTime = publishDate
            ? formatDateTimeObject(publishDate)
            : ''

          const title = item.title?.trim() || ''
          const label =
            title ||
            (item.content || '').replaceAll(/\s+/g, ' ').trim().slice(0, 120) ||
            t('Announcement Details')

          return (
            <div key={announcementKey}>
              <div className='group hover:bg-muted/40 relative rounded-md py-3 transition-colors'>
                {/* 整行可点：铃铛里只放摘要，点开用详情弹窗读全文，并与面板
                    点击一样把当前版本标为已读。用覆盖按钮而不是把正文包进
                    <button>：正文是 Markdown，可能渲染链接，嵌套交互元素不合法。 */}
                <button
                  type='button'
                  onClick={() => onSelect(item)}
                  aria-label={label}
                  className='focus-visible:ring-ring absolute inset-0 rounded-md focus-visible:ring-2 focus-visible:outline-none'
                />
                <div className='pointer-events-none relative flex items-start gap-3'>
                  <AnnouncementDot type={item.type} />
                  <div className='flex min-w-0 flex-1 flex-col gap-2'>
                    {/* 有标题就用标题当主行：铃铛里塞整段正文，读者扫不出
                        哪条是哪条。正文退成两行摘要，完整内容去详情看。 */}
                    {title ? (
                      <div className='flex min-w-0 flex-col gap-1'>
                        <div className='text-sm font-medium'>{title}</div>
                        <div className='text-muted-foreground line-clamp-2 text-xs'>
                          {item.content || ''}
                        </div>
                      </div>
                    ) : (
                      <div className='text-sm'>
                        <RichContent breaks content={item.content || ''} />
                      </div>
                    )}

                    {item.extra ? (
                      <div className='text-muted-foreground text-xs'>
                        <RichContent breaks content={item.extra} />
                      </div>
                    ) : null}

                    {absoluteTime ? (
                      <div className='text-muted-foreground text-xs'>
                        {relativeTime ? `${relativeTime} • ` : null}
                        {absoluteTime}
                      </div>
                    ) : null}
                  </div>
                </div>
              </div>
              {idx < announcements.length - 1 ? <Separator /> : null}
            </div>
          )
        })}
      </div>
    </ScrollArea>
  )
}
/* APIDUO:announcement:END */

/**
 * Notification popover with Notice and Announcements tabs
 */
export function NotificationPopover({
  open,
  onOpenChange,
  unreadCount,
  activeTab,
  onTabChange,
  notice,
  announcements,
  loading,
  onMarkAllRead,
  /* APIDUO:announcement:BEGIN */
  onRetry,
  onMarkAnnouncementRead,
  /* APIDUO:announcement:END */
  className,
}: NotificationPopoverProps) {
  const { t } = useTranslation()
  /* APIDUO:announcement:BEGIN */
  const [selectedAnnouncement, setSelectedAnnouncement] =
    useState<AnnouncementItem | null>(null)
  const [detailOpen, setDetailOpen] = useState(false)
  const handleSelectAnnouncement = (item: AnnouncementItem) => {
    onMarkAnnouncementRead?.(item)
    setSelectedAnnouncement(item)
    setDetailOpen(true)
    onOpenChange(false)
  }
  /* APIDUO:announcement:END */
  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger
        render={
          <Button
            variant='ghost'
            size='icon'
            className={cn('relative size-9', className)}
            aria-label={t('Notifications')}
          />
        }
      >
        <Bell className='size-[1.2rem]' />
        {unreadCount > 0 ? (
          <Badge
            variant='destructive'
            className='absolute -top-1 -right-1 flex h-5 min-w-5 items-center justify-center px-1 text-[10px] font-semibold tabular-nums'
          >
            {unreadCount > 99 ? '99+' : unreadCount}
          </Badge>
        ) : null}
      </PopoverTrigger>

      <PopoverContent
        align='end'
        sideOffset={8}
        className='w-[min(26rem,calc(100vw-1rem))] gap-3 p-3'
      >
        <PopoverHeader className='gap-1 px-1'>
          <PopoverTitle>{t('System Announcements')}</PopoverTitle>
          <p className='text-muted-foreground text-xs'>
            {t('Latest platform updates and notices')}
          </p>
        </PopoverHeader>

        <Tabs
          value={activeTab}
          onValueChange={onTabChange as (value: string) => void}
        >
          <TabsList className='grid w-full grid-cols-2'>
            <TabsTrigger value='notice' className='gap-1.5'>
              <Bell className='size-3.5' />
              {t('Notice')}
            </TabsTrigger>
            <TabsTrigger value='announcements' className='gap-1.5'>
              <Megaphone className='size-3.5' />
              {t('Announcements')}
            </TabsTrigger>
          </TabsList>

          {/* APIDUO:announcement:BEGIN */}
          <TabsContent value={activeTab} className='mt-2'>
            {onRetry && <ErrorState onRetry={onRetry} className='min-h-48' />}
            {!onRetry && activeTab === 'notice' && (
              <NoticeContent notice={notice} loading={loading} t={t} />
            )}
            {!onRetry && activeTab === 'announcements' && (
              <AnnouncementsContent
                announcements={announcements}
                loading={loading}
                t={t}
                onSelect={handleSelectAnnouncement}
              />
            )}
          </TabsContent>
          {/* APIDUO:announcement:END */}
        </Tabs>

        {/* APIDUO:announcement:BEGIN */}
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div className='flex min-w-0 flex-wrap items-center gap-1'>
            {unreadCount > 0 ? (
              <Button size='sm' variant='ghost' onClick={onMarkAllRead}>
                {t('Mark all as read')}
              </Button>
            ) : null}
            <Button
              size='sm'
              variant='ghost'
              render={
                <Link to='/announcements' onClick={() => onOpenChange(false)} />
              }
            >
              {t('View all announcements')}
              <ArrowRight data-icon='inline-end' />
            </Button>
          </div>
          <Button size='sm' onClick={() => onOpenChange(false)}>
            {t('Close')}
          </Button>
        </div>
        {/* APIDUO:announcement:END */}
      </PopoverContent>
      {/* APIDUO:announcement:BEGIN */}
      <AnnouncementDetailModal
        open={detailOpen}
        onOpenChange={setDetailOpen}
        announcement={selectedAnnouncement}
      />
      {/* APIDUO:announcement:END */}
    </Popover>
  )
}
/* APIDUO:legacy-unmarked:END */
