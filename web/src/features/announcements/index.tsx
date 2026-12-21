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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import dayjs from 'dayjs'
import { Megaphone, Rss } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { Skeleton } from '@/components/ui/skeleton'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { AnnouncementTimeline } from '@/features/dashboard/components/overview/announcement-timeline'
import type { AnnouncementItem } from '@/features/dashboard/types'
import { api, getAnnouncementArchive } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

/* APIDUO:announcement:BEGIN */

// 级别的文字色。与铃铛、面板同一组混色比例：亮色 foreground 是深色所以变深，
// 暗色是浅色所以变亮，不需要 dark: 变体。
const TYPE_TONE: Record<string, string> = {
  error: 'color-mix(in oklab, var(--destructive) 90%, var(--foreground))',
  warning: 'color-mix(in oklab, var(--warning) 74%, var(--foreground))',
  success: 'var(--success)',
  ongoing: 'var(--info)',
  default: 'var(--muted-foreground)',
}

// 骨架屏用固定 key：数量是常量，不需要 index
const SKELETON_KEYS = ['s1', 's2', 's3', 's4', 's5'] as const

const FILTERS = ['all', 'error', 'warning', 'success', 'ongoing'] as const

type Filter = (typeof FILTERS)[number]

function filterLabel(filter: Filter): string {
  switch (filter) {
    case 'all':
      return 'All'
    case 'error':
      return 'Critical'
    case 'warning':
      return 'Warning'
    case 'success':
      return 'Success'
    case 'ongoing':
      return 'Ongoing'
  }
}

function typeLabel(type: string | undefined): string {
  switch (type) {
    case 'error':
      return 'Critical'
    case 'warning':
      return 'Warning'
    case 'success':
      return 'Success'
    case 'ongoing':
      return 'Ongoing'
    default:
      return 'Info'
  }
}

/**
 * 公告归档。
 *
 * 与仪表盘面板的分工：面板回答「现在有什么需要我知道」，归档回答「这个平台
 * 发过什么」。所以这里**包含已过期的**，也保留失效时间——「这条什么时候
 * 结束的」本身就是归档要提供的信息。
 *
 * 不做服务端筛选：一年不到 120 条，一次取回 200 条在前端筛，比给筛选再开
 * 一组查询参数简单。超过这个规模再说。
 */
/* APIDUO:notice-merge:BEGIN */
const LEGACY_DISMISSED_KEY = 'apiduo:legacy-notice-dismissed'
/* APIDUO:notice-merge:END */

export function AnnouncementsPage() {
  const { t } = useTranslation()
  const [filter, setFilter] = useState<Filter>('all')
  /* APIDUO:notice-merge:BEGIN */
  // 旧的单条「系统公告」：读到非空且未导入时，给一次性的导入入口。
  const queryClient = useQueryClient()
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const [dismissed, setDismissed] = useState(
    () => localStorage.getItem(LEGACY_DISMISSED_KEY) === '1'
  )
  const [importing, setImporting] = useState(false)
  const { data: legacy } = useQuery({
    queryKey: ['legacy-notice'],
    enabled: isRoot && !dismissed,
    staleTime: 1000 * 60 * 5,
    retry: false,
    queryFn: async () => {
      const response = await api.get('/api/announcements/legacy-notice')
      return (requireServerSuccess(response.data)?.data ?? {
        notice: '',
        imported: false,
      }) as {
        notice: string
        imported: boolean
      }
    },
  })

  const handleImportLegacy = async () => {
    setImporting(true)
    try {
      const response = await api.post('/api/announcements/import-notice')
      requireServerSuccess(response.data)
      toast.success(t('Imported as an announcement'))
      setDismissed(true)
      await Promise.all(
        ['announcement-archive', 'console-announcements', 'legacy-notice'].map(
          (key) => queryClient.invalidateQueries({ queryKey: [key] })
        )
      )
    } catch (error) {
      handleServerError(error, t('Import failed'))
    } finally {
      setImporting(false)
    }
  }

  const dismissLegacy = () => {
    localStorage.setItem(LEGACY_DISMISSED_KEY, '1')
    setDismissed(true)
  }
  /* APIDUO:notice-merge:END */

  const { data, isLoading, isLoadingError, refetch } = useQuery({
    queryKey: ['announcement-archive'],
    meta: { errorPage: false, errorToast: false },
    queryFn: async () =>
      requireServerSuccess(await getAnnouncementArchive({ limit: 200 })),
    staleTime: 1000 * 60,
  })

  const { groups, total } = useMemo(() => {
    const items = (data?.data ?? []) as unknown as AnnouncementItem[]
    // 功能更新不是公告，归档里也不该出现
    const announcements = items.filter((item) => item.category !== 'changelog')
    const filtered =
      filter === 'all'
        ? announcements
        : announcements.filter((item) => (item.type ?? 'default') === filter)

    const byMonth = new Map<string, AnnouncementItem[]>()
    for (const item of filtered) {
      const key = item.publishDate
        ? dayjs(item.publishDate).format('YYYY-MM')
        : '—'
      const bucket = byMonth.get(key)
      if (bucket) bucket.push(item)
      else byMonth.set(key, [item])
    }
    // total 是「公告总数」而不是接口返回条数：接口里还混着功能更新，
    // 它们在归档页不显示，算进总数会让人以为丢了两条
    return { groups: [...byMonth.entries()], total: announcements.length }
  }, [data, filter])

  return (
    <SectionPageLayout stackActionsOnMobile>
      <SectionPageLayout.Title>{t('Announcements')}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <ToggleGroup
          aria-label={t('Type')}
          className='max-w-full flex-wrap'
          value={[filter]}
          onValueChange={(values) => {
            const next = values.find((value) => value !== filter)
            if (next) setFilter(next as Filter)
          }}
          variant='outline'
          size='sm'
          spacing={1}
        >
          {FILTERS.map((value) => (
            <ToggleGroupItem key={value} value={value}>
              {t(filterLabel(value))}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        {/* 订阅源是这一页唯一能让外部读者「不用来」也跟上的出口 */}
        <Button
          variant='outline'
          size='sm'
          render={
            <a
              href='/api/announcements/rss'
              target='_blank'
              rel='noreferrer'
              aria-label={t('RSS feed')}
            />
          }
        >
          <Rss className='size-3.5' />
          RSS
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        {/* APIDUO:notice-merge:BEGIN */}
        {isRoot && legacy?.notice && !legacy.imported && !dismissed && (
          <div className='border-primary/40 bg-primary/5 mb-4 rounded-lg border border-dashed p-4'>
            <p className='text-primary text-sm font-medium'>
              {t('Found a legacy system notice')}
            </p>
            <p className='text-muted-foreground mt-2 max-h-24 overflow-y-auto font-mono text-xs whitespace-pre-wrap'>
              {legacy.notice}
            </p>
            <div className='mt-3 flex gap-2'>
              <Button
                size='sm'
                onClick={handleImportLegacy}
                disabled={importing}
              >
                {importing ? t('Importing…') : t('Import as announcement')}
              </Button>
              <Button size='sm' variant='ghost' onClick={dismissLegacy}>
                {t('Ignore')}
              </Button>
            </div>
          </div>
        )}
        {/* APIDUO:notice-merge:END */}
        {isLoadingError && <ErrorState onRetry={() => void refetch()} />}
        {isLoading && (
          <div className='space-y-3'>
            {SKELETON_KEYS.map((key) => (
              <Skeleton key={key} className='h-20 w-full' />
            ))}
          </div>
        )}
        {!isLoading && !isLoadingError && groups.length === 0 && (
          <Empty className='min-h-64'>
            <EmptyHeader>
              <EmptyMedia variant='icon'>
                <Megaphone />
              </EmptyMedia>
              <EmptyTitle>
                {filter === 'all'
                  ? t('No announcements yet')
                  : t('Nothing at this level')}
              </EmptyTitle>
              <EmptyDescription>
                {t(
                  'Platform notices show up here and are kept after they expire.'
                )}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        )}
        {!isLoading && groups.length > 0 && (
          <div className='space-y-8'>
            {groups.map(([month, items]) => (
              <section key={month}>
                <h3 className='text-muted-foreground mb-3 font-mono text-[13px] font-medium tracking-wide tabular-nums'>
                  {month}
                </h3>
                <div className='divide-border divide-y rounded-lg border'>
                  {items.map((item, index) => {
                    const type = item.type ?? 'default'
                    const expired =
                      item.expiresAt &&
                      new Date(item.expiresAt).getTime() <= Date.now()
                    return (
                      <article
                        key={item.id ?? `${month}-${index}`}
                        className='flex gap-5 px-5 py-5 wrap-anywhere'
                        // 左侧色条是扫视用的，级别文字仍在 —— 色觉障碍下靠字
                        style={{
                          boxShadow: `inset 3px 0 0 0 ${TYPE_TONE[type]}`,
                        }}
                      >
                        <div className='text-muted-foreground w-16 shrink-0 pt-0.5 font-mono text-[13px] tabular-nums'>
                          {item.publishDate
                            ? dayjs(item.publishDate).format('MM-DD')
                            : '—'}
                          <div className='mt-0.5 text-[10px] opacity-70'>
                            {item.publishDate
                              ? dayjs(item.publishDate).format('HH:mm')
                              : ''}
                          </div>
                        </div>
                        <div className='min-w-0 flex-1'>
                          <div className='flex flex-wrap items-center gap-x-2 gap-y-1'>
                            <span className='text-[15.5px] leading-snug font-semibold'>
                              {item.title?.trim() || item.content}
                            </span>
                            {/* 级别是文字不是色块：灰度或红绿色觉障碍下仍然可读 */}
                            <span
                              className='rounded-full px-2 py-0.5 text-[11px] font-semibold'
                              style={{
                                color: TYPE_TONE[type],
                                backgroundColor: `color-mix(in oklab, ${TYPE_TONE[type]} 12%, transparent)`,
                              }}
                            >
                              {t(typeLabel(type))}
                            </span>
                            {expired && (
                              <span className='text-muted-foreground text-[11px]'>
                                {t('Ended')}
                              </span>
                            )}
                            {/* 编辑过才显示：发布同小时的微调是录入，不是修订 */}
                            {item.updatedAt &&
                              item.publishDate &&
                              new Date(item.updatedAt).getTime() -
                                new Date(item.publishDate).getTime() >
                                3600_000 && (
                                <span className='text-muted-foreground text-[11px]'>
                                  {t('Updated')}{' '}
                                  {dayjs(item.updatedAt).format('MM-DD HH:mm')}
                                </span>
                              )}
                          </div>
                          {item.title?.trim() && (
                            <p className='text-muted-foreground mt-1.5 text-[13.5px] leading-relaxed whitespace-pre-line'>
                              {item.content}
                            </p>
                          )}
                          {item.extra && (
                            <p className='text-muted-foreground mt-1 text-[11px] whitespace-pre-line'>
                              {item.extra}
                            </p>
                          )}
                          {item.phases && item.phases.length > 0 && (
                            <div className='mt-2.5'>
                              <AnnouncementTimeline phases={item.phases} />
                            </div>
                          )}
                        </div>
                      </article>
                    )
                  })}
                </div>
              </section>
            ))}
            {total > 0 && (
              <p className='text-muted-foreground text-center text-xs'>
                {t('{{count}} entries in total', { count: total })}
              </p>
            )}
          </div>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
/* APIDUO:announcement:END */
