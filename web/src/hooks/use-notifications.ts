import { useQuery } from '@tanstack/react-query'
import { useState, useMemo } from 'react'

/* APIDUO:announcement:BEGIN */
import { useConsoleAnnouncements } from '@/hooks/use-console-announcements'
import { useStatus } from '@/hooks/use-status'
import { getNotice } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
/* APIDUO:announcement:END */
import { useNotificationStore } from '@/stores/notification-store'

function hashString(input: string): string {
  let hash = 0
  if (!input) return '0'

  for (let i = 0; i < input.length; i += 1) {
    const chr = input.charCodeAt(i)
    hash = (hash << 5) - hash + chr
    hash |= 0
  }

  return hash.toString(36)
}

/**
 * Generate a unique key for an announcement
 * Prefer backend id, fall back to a content hash so edits register
 */
export function getAnnouncementKey(item: Record<string, unknown>): string {
  if (!item) return ''

  if (item.id !== undefined && item.id !== null) {
    // 公告改过内容要重新变未读。updatedAt 是版本键；没有它的存量数据必须
    // 保持原来的 key —— 否则升级当天所有公告会集体重新弹一次。
    const version =
      typeof item.updatedAt === 'string' ? item.updatedAt.trim() : ''
    return version ? `id:${item.id}:${version}` : `id:${item.id}`
  }

  const fingerprint = JSON.stringify({
    publishDate: (item?.publishDate as string) || '',
    content: ((item?.content as string) || '').trim(),
    extra: ((item?.extra as string) || '').trim(),
    type: (item?.type as string) || '',
    title: ((item?.title as string) || '').trim(),
    link: ((item?.link as string) || '').trim(),
  })
  return `hash:${hashString(fingerprint)}`
}

/**
 * Hook to manage notifications (Notice + Announcements)
 * Provides unread counts and read status management
 */
export function useNotifications() {
  const [popoverOpen, setPopoverOpen] = useState(false)
  const [activeTab, setActiveTab] = useState<'notice' | 'announcements'>(
    'notice'
  )

  // Fetch Notice from API
  const {
    data: noticeResponse,
    isLoading: noticeLoading,
    refetch: refetchNotice,
  } = useQuery({
    queryKey: ['notice'],
    queryFn: async () => requireServerSuccess(await getNotice()),
    staleTime: 1000 * 60 * 5, // 5 minutes
  })

  const { loading: statusLoading } = useStatus()
  /* APIDUO:announcement:BEGIN */
  // 公告不再走 /api/status：那个接口匿名可读，会把带计费与内部信息的公告
  // 发给未登录访客。现在从需要登录的 /api/announcements/feed 取，
  // 由一个共享 hook 管缓存，面板、铃铛、横幅读到的是同一份数据。
  const {
    announcements,
    changelogs,
    loading: announcementsLoading,
  } = useConsoleAnnouncements()

  // Notification store
  const {
    lastReadNotice,
    readAnnouncementKeys,
    markNoticeRead,
    markAnnouncementsRead,
  } = useNotificationStore()

  // Extract notice content
  const noticeContent = noticeResponse?.success
    ? (noticeResponse.data || '').trim()
    : ''

  // 未读的功能更新条目本身也要给横幅用，不只是数量
  // 依赖 readAnnouncementKeys 而不是 isAnnouncementRead：后者的函数引用在
  // store 里是稳定的，用它做依赖会让这个 memo 永远不重算 ——
  // 点「关闭」标记已读后横幅不消失，就是这个原因。
  const unreadChangelogs = useMemo(
    () =>
      changelogs.filter(
        (item) => !readAnnouncementKeys.includes(getAnnouncementKey(item))
      ),
    [changelogs, readAnnouncementKeys]
  )

  // Calculate unread counts
  const unreadCounts = useMemo(() => {
    const noticeUnread =
      noticeContent && noticeContent !== lastReadNotice ? 1 : 0

    const announcementsUnread = announcements.filter(
      (item: Record<string, unknown>) =>
        !readAnnouncementKeys.includes(getAnnouncementKey(item))
    ).length

    // 功能更新不进 total：铃铛每次发版都变红，两周后用户就无视它了。
    // 它的提示位是顶部横幅，只报数量。
    return {
      notice: noticeUnread,
      announcements: announcementsUnread,
      changelog: unreadChangelogs.length,
      total: noticeUnread + announcementsUnread,
    }
  }, [
    noticeContent,
    lastReadNotice,
    announcements,
    unreadChangelogs,
    readAnnouncementKeys,
  ])
  // 首屏横幅只认 critical：这是唯一会改变账单或条款的级别。
  // 取最新一条未读的 type=error；key 与铃铛、面板完全一致，ack 后三处同时消失。
  const criticalAnnouncement = useMemo<Record<string, unknown> | null>(() => {
    const hit = announcements.find(
      (item) =>
        item.type === 'error' &&
        !readAnnouncementKeys.includes(getAnnouncementKey(item))
    )
    return hit ?? null
  }, [announcements, readAnnouncementKeys])
  // 首页大屏公告：正在发生或必须确认的那一条。
  //
  // 只认 error / ongoing。其余级别（warning/success/default/功能更新）进面板
  // 就够 —— 首屏是拿来干活的，一条「新增了某个功能」不值得占那块地方。
  const featuredAnnouncement = useMemo<Record<string, unknown> | null>(() => {
    const hit = announcements.find((item) => {
      if (item.type !== 'error' && item.type !== 'ongoing') return false
      return !readAnnouncementKeys.includes(getAnnouncementKey(item))
    })
    return hit ?? null
  }, [announcements, readAnnouncementKeys])
  /* APIDUO:announcement:END */

  /* APIDUO:announcement:BEGIN */
  const markAnnouncementsAsRead = () => {
    if (announcements.length > 0) {
      const allKeys = announcements.map((item: Record<string, unknown>) =>
        getAnnouncementKey(item)
      )
      markAnnouncementsRead(allKeys)
    }
  }

  // 单条已读：横幅的「我已阅读」走这里
  const markAnnouncementAsRead = (item: Record<string, unknown>) => {
    if (item) markAnnouncementsRead([getAnnouncementKey(item)])
  }

  // 「全部标为已读」要名副其实：公告与上游 notice 一起清，否则只有 notice
  // 未读时按钮点了没反应。
  const markAllAsRead = () => {
    markAnnouncementsAsRead()
    if (noticeContent) markNoticeRead(noticeContent)
  }

  // 打开 popover 不置读：看见列表不等于看过内容。
  // 只有显式「全部标为已读」或单条 ack 才清未读。
  const handleOpenPopover = (tab?: 'notice' | 'announcements') => {
    const nextTab = tab || activeTab

    if (noticeContent) {
      markNoticeRead(noticeContent)
    }

    setActiveTab(nextTab)
    setPopoverOpen(true)
  }

  const handlePopoverOpenChange = (open: boolean) => {
    if (open) {
      handleOpenPopover(activeTab)
      return
    }

    setPopoverOpen(false)
  }

  // 切 tab 同样不置读，理由同上
  const handleTabChange = (tab: 'notice' | 'announcements') => {
    setActiveTab(tab)
  }
  /* APIDUO:announcement:END */

  return {
    // Data
    notice: noticeContent,
    announcements,
    loading: noticeLoading || statusLoading || announcementsLoading,

    // Unread counts
    unreadCount: unreadCounts.total,
    unreadNoticeCount: unreadCounts.notice,
    unreadAnnouncementsCount: unreadCounts.announcements,

    /* APIDUO:announcement:BEGIN */
    // 功能更新：只服务顶部横幅，与铃铛分开计数
    unreadChangelogs,
    unreadChangelogCount: unreadCounts.changelog,
    markChangelogsAsRead: () => {
      const keys = unreadChangelogs.map((item) => getAnnouncementKey(item))
      if (keys.length > 0) markAnnouncementsRead(keys)
    },

    // critical 公告：顶栏横幅优先于功能更新
    criticalAnnouncement,
    // 首页大屏：error / ongoing 里最新的一条未读
    featuredAnnouncement,
    markAnnouncementAsRead,
    markAnnouncementsAsRead,
    markAllAsRead,

    /* APIDUO:announcement:END */
    // Popover state
    popoverOpen,
    setPopoverOpen: handlePopoverOpenChange,
    activeTab,
    setActiveTab: handleTabChange,

    // Actions
    openPopover: handleOpenPopover,
    closePopover: () => setPopoverOpen(false),
    refetchNotice,
  }
}
