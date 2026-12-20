/* APIDUO:announcement:BEGIN */
import { useConsoleAnnouncements } from '@/hooks/use-console-announcements'
/* APIDUO:announcement:END */
import { useStatus } from '@/hooks/use-status'

import type { AnnouncementItem, ApiInfoItem, FAQItem } from '../types'

/**
 * Get specific list from status data
 */
export function useStatusData<T = unknown>(
  enabledKey: string,
  dataKey: string
): { items: T[]; loading: boolean } {
  const { status, loading } = useStatus()
  const enabled = status ? status[enabledKey] !== false : false
  const items = (enabled ? status?.[dataKey] || [] : []) as T[]

  return { items, loading }
}

/**
 * Get API info list
 */
export function useApiInfo() {
  return useStatusData<ApiInfoItem>('api_info_enabled', 'api_info')
}

/**
 * Get announcements list
 */
export function useAnnouncements() {
  /* APIDUO:announcement:BEGIN */
  // 不走 /api/status：那个接口匿名可读，公告已经摘到需要登录的
  // /api/announcements/feed。过滤 changelog 也移进了共享 hook，
  // 这里拿到什么就是公告面板要显示的东西。
  const { announcements, loading, retry } = useConsoleAnnouncements()
  return {
    items: announcements as unknown as AnnouncementItem[],
    loading,
    retry,
  }
  /* APIDUO:announcement:END */
}

/**
 * Get FAQ list
 */
export function useFAQ() {
  return useStatusData<FAQItem>('faq_enabled', 'faq')
}

/**
 * Get dashboard content panel visibility
 */
export function useDashboardContentVisibility() {
  const { status } = useStatus()
  const hasStatus = Boolean(status)

  return {
    apiInfo: hasStatus && status?.api_info_enabled !== false,
    announcements: hasStatus && status?.announcements_enabled !== false,
    faq: hasStatus && status?.faq_enabled !== false,
    uptimeKuma: hasStatus && status?.uptime_kuma_enabled !== false,
  }
}
