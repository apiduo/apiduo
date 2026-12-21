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
import { Link, useRouterState } from '@tanstack/react-router'
import { AlertCircle, Megaphone, X } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { getPreviewText } from '@/features/dashboard/lib'
import {
  changelogKind,
  isFreshUpdate,
  type ChangelogKind,
} from '@/features/dashboard/lib/announcement-category'
import { getAnnouncementKey, useNotifications } from '@/hooks/use-notifications'
import { CHANGELOG_KIND_COLORS } from '@/lib/colors'
import { formatShortDateTime } from '@/lib/time'

const KIND_LABELS: Record<ChangelogKind, string> = {
  feature: 'New feature',
  improvement: 'Improvement',
  fix: 'Fix',
}

/**
 * 一条公告的标题，没有就用正文摘要。
 */
function announcementTitle(item: Record<string, unknown>): string {
  const title = typeof item.title === 'string' ? item.title.trim() : ''
  if (title) return title
  return getPreviewText(typeof item.content === 'string' ? item.content : '')
}

/**
 * 顶部横幅。两个职责共用一个位置，优先级明确：
 *
 *   1. critical 公告 —— 「会改变你账单或条款的事」，必须 ack
 *   2. 功能更新 —— 「有什么新东西」，出现一次、看过即消失，不进未读总数
 *
 * 两者不同时渲染：并行两条横幅等于没有横幅。功能更新晚一天看不会死。
 */
export function AnnouncementBanner() {
  const { t } = useTranslation()
  const {
    unreadChangelogs,
    markChangelogsAsRead,
    criticalAnnouncement,
    featuredAnnouncement,
    markAnnouncementAsRead,
  } = useNotifications()
  const [expanded, setExpanded] = useState(false)
  // 首页有自己的大屏卡，同一条公告不该在一屏里出现两次。
  // 判断放在组件内而不是让 layout 传参：横幅挂在两处（控制台/公开页），
  // 让两个调用点各自记住这条规则迟早会漏一个。
  const onOverview = useRouterState({
    select: (state) =>
      /^\/dashboard(?:\/overview)?\/?$/.test(state.location.pathname),
  })

  // 较新的 ongoing 或面板的 20 条上限都可能让紧急公告没有对应卡片。
  const shownInCard =
    onOverview &&
    !!criticalAnnouncement &&
    !!featuredAnnouncement &&
    getAnnouncementKey(criticalAnnouncement) ===
      getAnnouncementKey(featuredAnnouncement)

  // critical 公告优先占用这一条：它描述的是会改变账单或条款的事，
  // 功能更新晚一天看不会死。两者不在同一屏并行 —— 两条横幅等于没有横幅。
  if (criticalAnnouncement && !shownInCard) {
    const rawTitle =
      typeof criticalAnnouncement.title === 'string'
        ? criticalAnnouncement.title.trim()
        : ''
    const content =
      typeof criticalAnnouncement.content === 'string'
        ? criticalAnnouncement.content
        : ''
    const title = rawTitle || getPreviewText(content)

    return (
      <div className='border-destructive/25 bg-destructive/10 border-b'>
        <div className='flex items-start gap-3 px-4 py-2.5 sm:px-6'>
          <AlertCircle
            className='text-destructive mt-0.5 size-4 shrink-0'
            aria-hidden
          />
          <div className='min-w-0 flex-1'>
            <p className='flex flex-wrap items-center gap-x-2 text-sm font-medium'>
              <span>{title}</span>
              <span className='text-muted-foreground text-xs font-normal'>
                {t('Needs your confirmation')}
              </span>
            </p>
            {/* 标题已用正文摘要时不再重复正文 */}
            {rawTitle && content && (
              <p className='text-muted-foreground mt-0.5 line-clamp-2 text-xs whitespace-pre-line'>
                {content}
              </p>
            )}
          </div>
          <Button
            size='sm'
            variant='outline'
            className='shrink-0'
            render={<Link to='/announcements' />}
          >
            {t('View details')}
          </Button>
          <Button
            size='sm'
            className='shrink-0'
            onClick={() => markAnnouncementAsRead(criticalAnnouncement)}
          >
            {t('I have read')}
          </Button>
        </div>
      </div>
    )
  }

  if (unreadChangelogs.length === 0) return null

  const latest = unreadChangelogs[0]

  return (
    <div className='bg-muted/40 border-b'>
      <div className='flex items-center gap-3 px-4 py-1.5 sm:px-6'>
        <Megaphone
          className='text-muted-foreground size-4 shrink-0'
          aria-hidden
        />
        <p className='min-w-0 flex-1 truncate text-sm'>
          <span className='font-medium'>
            {t('{{count}} new feature updates', {
              count: unreadChangelogs.length,
            })}
          </span>
          <span className='text-muted-foreground ml-2 text-xs'>
            {announcementTitle(latest)}
          </span>
        </p>
        <Button
          size='sm'
          variant='ghost'
          className='shrink-0'
          onClick={() => setExpanded((value) => !value)}
        >
          {expanded ? t('Hide') : t('View')}
        </Button>
        <Button
          size='icon'
          variant='ghost'
          className='size-7 shrink-0'
          aria-label={t('Close')}
          onClick={() => {
            markChangelogsAsRead()
            setExpanded(false)
          }}
        >
          <X className='size-4' />
        </Button>
      </div>
      {expanded && (
        <ul className='max-h-64 overflow-y-auto border-t px-4 py-1 sm:px-6'>
          {unreadChangelogs.map((item, index) => {
            const published =
              typeof item.publishDate === 'string' ? item.publishDate : ''
            const body = typeof item.content === 'string' ? item.content : ''
            const kind = changelogKind(item)
            return (
              <li
                key={typeof item.id === 'number' ? item.id : index}
                className='flex items-start gap-2.5 border-b py-2 last:border-0'
              >
                {/* 色点表达变更性质：新增蓝、优化绿、修复灰。没分类就不画点，
                    不替作者选一个。 */}
                <span
                  aria-hidden
                  className='mt-1.5 size-1.5 shrink-0 rounded-full'
                  style={{
                    backgroundColor: kind
                      ? CHANGELOG_KIND_COLORS[kind]
                      : 'var(--muted-foreground)',
                    opacity: kind ? 1 : 0.4,
                  }}
                />
                <time className='text-muted-foreground mt-0.5 shrink-0 font-mono text-xs whitespace-nowrap tabular-nums'>
                  {published ? formatShortDateTime(new Date(published)) : ''}
                </time>
                <div className='min-w-0 flex-1'>
                  <p className='flex flex-wrap items-center gap-x-1.5 text-sm font-medium'>
                    <span>{announcementTitle(item)}</span>
                    {kind && (
                      <span
                        className='rounded px-1 py-px text-[10px] font-medium'
                        style={{
                          color: CHANGELOG_KIND_COLORS[kind],
                          backgroundColor: `color-mix(in oklab, ${CHANGELOG_KIND_COLORS[kind]} 14%, transparent)`,
                        }}
                      >
                        {t(KIND_LABELS[kind])}
                      </span>
                    )}
                    {isFreshUpdate(item) && (
                      <span className='bg-primary text-primary-foreground rounded px-1 py-px text-[10px] font-semibold'>
                        NEW
                      </span>
                    )}
                  </p>
                  {body && (
                    <p className='text-muted-foreground mt-0.5 text-xs whitespace-pre-line'>
                      {body}
                    </p>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
