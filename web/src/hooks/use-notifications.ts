/* APIDUO:legacy-unmarked:BEGIN */
import { useQuery } from '@tanstack/react-query'
import { useState, useMemo } from 'react'

/* APIDUO:announcement:BEGIN */
import { useConsoleAnnouncements } from '@/hooks/use-console-announcements'
import { getAnnouncementKey } from '@/lib/announcement-key'
import { getNotice } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

export { getAnnouncementKey }
/* APIDUO:announcement:END */

/**
 * Hook to manage notifications (Notice + Announcements)
 * Provides unread counts and read status management
 */
export function useNotifications() {
  const [popoverOpen, setPopoverOpen] = useState(false)
  const [activeTab, setActiveTab] = useState<'notice' | 'announcements'>(
    'notice'
  )

  /* APIDUO:announcement:BEGIN */
  // 铃铛只对登录用户展示，匿名访问公开页时不再白跑一次 /api/notice。
  const authenticated = useAuthStore((state) => Boolean(state.auth.user))
  /* APIDUO:announcement:END */
  // Fetch Notice from API
  const {
    data: noticeResponse,
    isLoading: noticeLoading,
    /* APIDUO:announcement:BEGIN */
    isLoadingError: noticeFailed,
    /* APIDUO:announcement:END */
    refetch: refetchNotice,
  } = useQuery({
    queryKey: ['notice'],
    /* APIDUO:announcement:BEGIN */
    enabled: authenticated,
    meta: { errorPage: false, errorToast: false },
    /* APIDUO:announcement:END */
    queryFn: async () => requireServerSuccess(await getNotice()),
    staleTime: 1000 * 60 * 5, // 5 minutes
  })

  /* APIDUO:announcement:BEGIN */
  // 公告不再走 /api/status：那个接口匿名可读，会把带计费与内部信息的公告
  // 发给未登录访客。现在从需要登录的 /api/announcements/feed 取，
  // 由一个共享 hook 管缓存，面板、铃铛、横幅读到的是同一份数据。
  const {
    announcements: dashboard,
    popover: announcements,
    critical,
    changelogs,
    loading: announcementsLoading,
    retry: retryAnnouncements,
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
  // 弹窗与横幅读同一组未确认的紧急公告，只有横幅需要显式投放。
  const unreadCriticalAnnouncements = useMemo(
    () =>
      critical.filter(
        (item) => !readAnnouncementKeys.includes(getAnnouncementKey(item))
      ),
    [critical, readAnnouncementKeys]
  )
  const criticalAnnouncement =
    unreadCriticalAnnouncements.find(
      (item) =>
        Array.isArray(item.placements) && item.placements.includes('banner')
    ) ?? null
  // 首页大屏公告：正在发生或必须确认的那一条。
  //
  // 只认 error / ongoing。其余级别（warning/success/default/功能更新）进面板
  // 就够 —— 首屏是拿来干活的，一条「新增了某个功能」不值得占那块地方。
  const featuredAnnouncement = useMemo<Record<string, unknown> | null>(() => {
    const hit = dashboard.find((item) => {
      if (item.type !== 'error' && item.type !== 'ongoing') return false
      return !readAnnouncementKeys.includes(getAnnouncementKey(item))
    })
    return hit ?? null
  }, [dashboard, readAnnouncementKeys])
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

  // 单条已读：横幅的「我已阅读」、面板与铃铛点击都走这里
  const markAnnouncementAsRead = (
    item: Parameters<typeof getAnnouncementKey>[0]
  ) => {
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
  const retryNotice = noticeFailed ? () => void refetchNotice() : undefined
  return {
    // Data
    notice: noticeContent,
    announcements,
    loading: activeTab === 'notice' ? noticeLoading : announcementsLoading,
    retry: activeTab === 'notice' ? retryNotice : retryAnnouncements,
    /* APIDUO:announcement:END */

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
    unreadCriticalAnnouncements,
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
/* APIDUO:legacy-unmarked:END */
