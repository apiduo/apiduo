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
import { Link } from '@tanstack/react-router'
import { AlertTriangle, Check } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { RichContent } from '@/components/rich-content'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { getAnnouncementKey, useNotifications } from '@/hooks/use-notifications'
import { formatShortDateTime } from '@/lib/time'

/** 本次会话已经弹过的 key。刷新同一标签页不再弹，关掉标签页就重新算。 */
const SHOWN_PREFIX = 'announcement-modal-shown:'
/** 让首屏先渲染完再弹：页面还没画出来就盖一层遮罩，像是加载失败。 */
const OPEN_DELAY_MS = 900

/**
 * 登录后的强制公告弹窗。
 *
 * 只认 `type=error`：这是唯一会改变账单或条款的级别，一年两三次的量级。
 * 其余级别都有各自的落点（横幅、首屏大卡、右栏面板），不该用全屏遮罩去拦。
 *
 * 三种关闭方式，语义不同：
 *   - 「我已阅读」→ 写已读 key，横幅、大卡、铃铛同时消失，当前浏览器记住已读状态
 *   - ✕ / Esc → 只关掉这次，本会话不再弹，下次打开站点仍会弹（没确认过）
 *   - 「查看详情」→ 跳归档页，同样不算确认
 *
 * 刻意不做「不再提示」：没确认就是没确认，给一个永久关闭的入口，
 * 这个弹窗就退化成用户学会闭眼点掉的东西。
 */
export function AnnouncementModal() {
  const { t } = useTranslation()
  const { unreadCriticalAnnouncements, markAnnouncementAsRead } =
    useNotifications()
  const [openKey, setOpenKey] = useState<string | null>(null)
  const item = unreadCriticalAnnouncements.find(
    (entry) => getAnnouncementKey(entry) === openKey
  )

  useEffect(() => {
    if (item) return
    // 本会话跳过的公告不能挡住排在后面的紧急公告。
    const next = unreadCriticalAnnouncements.find(
      (entry) =>
        !sessionStorage.getItem(SHOWN_PREFIX + getAnnouncementKey(entry))
    )
    if (!next) return
    const key = getAnnouncementKey(next)
    const timer = setTimeout(() => {
      sessionStorage.setItem(SHOWN_PREFIX + key, '1')
      setOpenKey(key)
    }, OPEN_DELAY_MS)
    return () => clearTimeout(timer)
  }, [item, unreadCriticalAnnouncements])

  if (!item) return null

  const content = typeof item.content === 'string' ? item.content : ''
  const rawTitle = typeof item.title === 'string' ? item.title.trim() : ''
  const title = rawTitle || t('Important notice')
  const publishDate =
    typeof item.publishDate === 'string' ? item.publishDate : ''

  const acknowledge = () => {
    markAnnouncementAsRead(item)
    setOpenKey(null)
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) setOpenKey(null)
      }}
      // 图标放在标题里而不是正文顶部：弹窗只有两行字时，
      // 一个 40px 的图标是唯一能把「这是一件严重的事」说清楚的东西，
      // 光靠红色小徽标在深色模式下不够。
      title={
        <span className='flex items-start gap-3'>
          <IconBadge tone='destructive' size='lg'>
            <AlertTriangle />
          </IconBadge>
          <span className='min-w-0 pt-0.5 text-lg leading-snug sm:text-xl'>
            {title}
          </span>
        </span>
      }
      titleClassName='text-lg leading-snug sm:text-xl'
      headerClassName='gap-3'
      description={
        <span className='flex flex-wrap items-center gap-x-2 gap-y-1'>
          <Badge variant='destructive'>{t('Critical')}</Badge>
          <span>{t('Needs your confirmation')}</span>
          {publishDate && (
            <span className='tabular-nums'>
              · {formatShortDateTime(new Date(publishDate))}
            </span>
          )}
        </span>
      }
      // 顶部一条 4px 级别色：弹窗浮在遮罩上，边界本身不明确，
      // 这条边把它压成一张「告警卡」而不是普通对话框
      contentClassName='border-t-4 border-t-destructive sm:max-w-3xl'
      contentHeight='auto'
      bodyClassName='space-y-4'
      footerClassName='sm:justify-end'
      footer={
        <div className='flex w-full flex-col-reverse gap-2 sm:flex-row sm:justify-end'>
          <Button
            variant='outline'
            render={
              <Link to='/announcements' onClick={() => setOpenKey(null)} />
            }
          >
            {t('View details')}
          </Button>
          <Button onClick={acknowledge}>
            <Check data-icon='inline-start' />
            {t('I have read')}
          </Button>
        </div>
      }
    >
      {content && (
        <div className='max-h-[min(52vh,440px)] overflow-y-auto pr-1 text-[15px] leading-relaxed'>
          <RichContent breaks content={content} />
        </div>
      )}
    </Dialog>
  )
}
