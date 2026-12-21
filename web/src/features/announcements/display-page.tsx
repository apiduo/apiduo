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
import { useQuery } from '@tanstack/react-query'
import { AlertTriangle, Info, RadioTower, Sparkles } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { AnnouncementPhase } from '@/features/dashboard/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { formatShortDateTime } from '@/lib/time'
import { cn } from '@/lib/utils'

import { screenPollIntervalMs } from './lib/screen-poll-interval'

interface ScreenAnnouncement {
  id?: number
  title?: string
  content?: string
  type?: string
  publishDate?: string
  expiresAt?: string
  phases?: AnnouncementPhase[]
}

interface ScreenPayload {
  site_name?: string
  server_time?: number
  items?: ScreenAnnouncement[]
  poll_seconds?: number
}

const ROTATE_MS = 10_000
const RETRY_MS = 10_000
const REQUEST_TIMEOUT_MS = 15_000

function useScreenWakeLock() {
  useEffect(() => {
    if (
      window.isSecureContext === false ||
      !('wakeLock' in navigator) ||
      typeof navigator.wakeLock?.request !== 'function'
    ) {
      return
    }

    let lock: WakeLockSentinel | undefined
    let generation = 0

    async function updateWakeLock(visible: boolean) {
      const current = ++generation
      try {
        if (!visible) {
          const previous = lock
          lock = undefined
          await previous?.release()
          return
        }
        if (lock && !lock.released) return
        const next = await navigator.wakeLock.request('screen')
        // 申请期间可能已切到后台、重新可见或卸载。
        if (current === generation) lock = next
        else await next.release()
      } catch {
        // 设备节电策略可能拒绝唤醒锁，不影响公告展示。
      }
    }

    const onVisibilityChange = () => {
      void updateWakeLock(document.visibilityState === 'visible')
    }
    onVisibilityChange()
    document.addEventListener('visibilitychange', onVisibilityChange)
    return () => {
      document.removeEventListener('visibilitychange', onVisibilityChange)
      void updateWakeLock(false)
    }
  }, [])
}

const LEVEL_STYLE: Record<
  string,
  { label: string; color: string; icon: typeof Info }
> = {
  error: { label: 'Critical', color: '#ff5f52', icon: AlertTriangle },
  ongoing: { label: 'Ongoing', color: '#4a9eff', icon: RadioTower },
  warning: { label: 'Warning', color: '#f5a524', icon: AlertTriangle },
  success: { label: 'Completed', color: '#35c46a', icon: Sparkles },
  default: { label: 'Announcement', color: '#78838f', icon: Info },
}

/**
 * TV 大屏公告页。
 *
 * 挂在物理空间的屏上：无人操作、远距离观看、长时间常开。三条设计约束
 * 都由这个场景推导出来 —— 字号用 vw 跟着屏走（不看像素密度）、
 * 每 10 秒自动轮播（没人会点下一页）、深色底（长时间亮屏不刺眼）。
 *
 * 免登录，靠 URL 里的 screen_key 授权。四种状态分开呈现：
 * 链接缺 key（本地判定，不发请求）、key 无效或大屏停用（后端统一 404）、
 * 首次加载失败（自动重试）、正常展示（轮询失败保留上次内容并提示重连）。
 */
export function AnnouncementDisplayPage({ screenKey }: { screenKey: string }) {
  useScreenWakeLock()
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [now, setNow] = useState(() => new Date())
  const [index, setIndex] = useState(0)
  const key = screenKey.trim()
  const hasKey = key.length > 0

  const { data, dataUpdatedAt, isPending, isError } =
    useQuery<ScreenPayload | null>({
      queryKey: ['screen-announcements', key],
      enabled: hasKey,
      // 大屏在后台标签 / 非聚焦窗口也要继续拉取。
      refetchInterval: (query) =>
        query.state.status === 'error'
          ? RETRY_MS
          : screenPollIntervalMs(query.state.data?.poll_seconds),
      refetchIntervalInBackground: true,
      retry: false,
      // 失败状态全部由本页呈现：不要让全局 toast 在大屏上弹英文错误，
      // 也不要把整页翻成错误页。
      meta: { errorToast: false, errorPage: false },
      queryFn: async ({ signal }) => {
        // 手动组合超时与 Query 的取消信号：老款 TV 浏览器没有
        // AbortSignal.timeout / AbortSignal.any。
        const controller = new AbortController()
        const abort = () => controller.abort()
        const timer = setTimeout(abort, REQUEST_TIMEOUT_MS)
        if (signal.aborted) controller.abort()
        else signal.addEventListener('abort', abort)
        try {
          const response = await fetch(
            `/api/display/announcements?k=${encodeURIComponent(key)}`,
            {
              headers: { Accept: 'application/json' },
              signal: controller.signal,
            }
          )
          // 后端对「未配置 / 缺失 / 错误 key」统一回 404：key 失效或
          // 停用是权威结论，返回 null 切到「不可用」；其它失败抛错，
          // 让 React Query 保留上一次成功的数据。
          if (response.status === 404) return null
          if (!response.ok) {
            throw new Error(`Display request failed (${response.status})`)
          }
          const body = await response.json()
          const payload = body?.data as ScreenPayload | undefined
          if (!payload) throw new Error('Display payload missing')
          return payload
        } finally {
          clearTimeout(timer)
          signal.removeEventListener('abort', abort)
        }
      },
    })

  useEffect(() => {
    const timer = setInterval(() => setNow(new Date()), 1000)
    return () => clearInterval(timer)
  }, [])

  const items = data?.items ?? []
  const total = items.length

  useEffect(() => {
    if (total <= 1) return
    const timer = setInterval(() => {
      setIndex((current) => (current + 1) % total)
    }, ROTATE_MS)
    return () => clearInterval(timer)
  }, [total])

  // 不做 memo：items 每次轮询都是新数组，memo 的依赖永远不会命中，
  // 反而让人以为这里做了优化。
  const active = items[index % Math.max(total, 1)]

  if (!hasKey) {
    return (
      <ScreenMessage
        title={t('Missing screen key')}
        description={t(
          'Open this page with the complete display link generated under Settings → Content → Announcements.'
        )}
      />
    )
  }

  if (isPending) {
    return (
      <ScreenShell>
        <p className='text-muted text-lg'>{t('Loading…')}</p>
      </ScreenShell>
    )
  }

  if (isError && data === undefined) {
    return (
      <ScreenMessage
        title={t('Display failed to load. Retrying automatically.')}
        description={t('Check the network connection on the display device.')}
      />
    )
  }

  if (data === null) {
    return (
      <ScreenMessage
        title={t('Display unavailable')}
        description={t(
          'The screen key is invalid, or the display has been turned off. Generate a new link under Settings → Content → Announcements.'
        )}
      />
    )
  }

  if (!data) {
    return (
      <ScreenShell>
        <p className='text-muted text-lg'>{t('Loading…')}</p>
      </ScreenShell>
    )
  }

  let statusText = ''
  if (isError) {
    statusText = t('Reconnecting…')
  } else if (total === 1) {
    statusText = t('1 announcement')
  } else if (total > 1) {
    statusText = t(
      '{{total}} announcements · Rotates every {{seconds}} seconds',
      {
        total: formatNumber(total, locale),
        seconds: formatNumber(ROTATE_MS / 1000, locale),
      }
    )
  }

  const footer = (
    <footer className='mt-[2vw] flex items-center justify-between border-t border-[#242b34] pt-[1vw] text-[0.95vw] text-[#5c6672]'>
      <span className='flex items-center gap-[0.5vw]'>
        <span
          className={cn(
            'size-[0.5vw] rounded-full',
            isError ? 'bg-[#f5a524]' : 'bg-[#35c46a]'
          )}
        />
        {statusText}
      </span>
      <span className='tabular-nums'>
        {t('Last synced at {{time}}', {
          time: new Date(dataUpdatedAt).toLocaleTimeString(locale, {
            hour12: false,
          }),
        })}
      </span>
    </footer>
  )

  if (!active) {
    return (
      <ScreenShell siteName={data.site_name} now={now}>
        <div className='flex flex-1 items-center justify-center'>
          <p className='text-muted text-2xl'>{t('No announcements')}</p>
        </div>
        {footer}
      </ScreenShell>
    )
  }

  const level = LEVEL_STYLE[active.type ?? 'default'] ?? LEVEL_STYLE.default
  const LevelIcon = level.icon
  const title =
    active.title?.trim() || active.content?.slice(0, 40) || t('Announcement')

  return (
    <ScreenShell siteName={data.site_name} now={now}>
      <div className='flex min-h-0 flex-1 gap-[3vw]'>
        {/* 主区：当前这条说完整，不截断到看不见 */}
        <div className='flex min-w-0 flex-1 flex-col justify-center gap-[2.4vw]'>
          <div className='flex items-center gap-[1vw]'>
            <span
              className='flex items-center gap-[0.5vw] rounded-full px-[1vw] py-[0.4vw] text-[1.1vw] font-medium'
              style={{
                backgroundColor: `${level.color}1f`,
                color: level.color,
              }}
            >
              <LevelIcon className='size-[1.3vw]' />
              {t(level.label)}
            </span>
            {active.publishDate && (
              <span className='text-muted text-[1.1vw] tabular-nums'>
                {formatShortDateTime(new Date(active.publishDate))}
              </span>
            )}
          </div>

          <h1
            className='text-[4.4vw] leading-[1.1] font-semibold tracking-tight'
            style={{ color: level.color }}
          >
            {title}
          </h1>

          {active.content && active.content !== title && (
            <p className='text-[1.9vw] leading-[1.55] whitespace-pre-line text-[#c9d1d9]'>
              {active.content}
            </p>
          )}

          {active.phases && active.phases.length > 0 && (
            <ol className='mt-[1vw] flex flex-wrap gap-x-[2.5vw] gap-y-[1vw]'>
              {active.phases.map((phase) => {
                const reached = new Date(phase.at).getTime() <= now.getTime()
                return (
                  <li
                    key={`${phase.at}-${phase.title}`}
                    className='flex items-center gap-[0.7vw]'
                  >
                    <span
                      className='size-[0.8vw] rounded-full'
                      style={{
                        backgroundColor: reached ? level.color : '#3a434e',
                      }}
                    />
                    <span className='text-muted text-[1.1vw] tabular-nums'>
                      {formatShortDateTime(new Date(phase.at))}
                    </span>
                    <span className='text-[1.2vw]'>
                      {phase.title}
                      {phase.desc && (
                        <span className='block max-w-[24vw] text-[1vw] text-[#c9d1d9]'>
                          {phase.desc}
                        </span>
                      )}
                    </span>
                  </li>
                )
              })}
            </ol>
          )}
        </div>

        {/* 侧栏：其余公告。屏上不滚动，超过 5 条只显示前 5 条 */}
        {total > 1 && (
          <aside className='flex w-[26vw] shrink-0 flex-col gap-[0.8vw] border-l border-[#242b34] pl-[2vw]'>
            {items
              .filter((_, position) => position !== index % total)
              .slice(0, 5)
              .map((item) => {
                const itemLevel =
                  LEVEL_STYLE[item.type ?? 'default'] ?? LEVEL_STYLE.default
                return (
                  <div
                    key={item.id ?? item.title}
                    className='flex items-start gap-[0.6vw] py-[0.4vw]'
                  >
                    <span
                      className='mt-[0.6vw] size-[0.5vw] shrink-0 rounded-full'
                      style={{ backgroundColor: itemLevel.color }}
                    />
                    <span className='line-clamp-2 text-[1.15vw] leading-[1.4] text-[#c9d1d9]'>
                      {item.title?.trim() || item.content?.slice(0, 30)}
                    </span>
                  </div>
                )
              })}
          </aside>
        )}
      </div>

      {footer}
    </ScreenShell>
  )
}

function ScreenMessage({
  title,
  description,
}: {
  title: string
  description: string
}) {
  return (
    <ScreenShell>
      <div className='flex flex-1 flex-col items-center justify-center gap-3 text-center'>
        <p className='text-2xl font-medium'>{title}</p>
        <p className='text-muted max-w-[60vw] text-base'>{description}</p>
      </div>
    </ScreenShell>
  )
}

function ScreenShell({
  children,
  siteName,
  now,
}: {
  children: React.ReactNode
  siteName?: string
  now?: Date
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <div className='flex min-h-screen w-full flex-col bg-[#0d1014] px-[3vw] py-[2.5vw] text-[#f2f5f8]'>
      <header className='mb-[2vw] flex items-baseline justify-between'>
        <span className='text-[1.4vw] font-medium tracking-wide text-[#f2f5f8]'>
          {siteName || t('Announcement display')}
        </span>
        {now && (
          <span
            className={cn(
              'text-[2.2vw] font-light tabular-nums text-[#8b96a3]'
            )}
          >
            {now.toLocaleTimeString(locale, { hour12: false })}
          </span>
        )}
      </header>
      {children}
    </div>
  )
}
