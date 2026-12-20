import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:perf-sections:BEGIN */
import {
  SITE_DEFAULT_SECTION,
  SITE_SECTION_IDS,
} from '@/features/system-settings/section-meta'
import { SiteSettings } from '@/features/system-settings/site'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/site/$section'
)({
  beforeLoad: ({ params }) => {
    /* APIDUO:notice-merge:BEGIN */
    // 旧「系统公告」已并入公告中心。收藏夹里的链接不该 404，也不该静默落到
    // 默认节让人以为页面没了 —— 直接送到公告页，那里有一次性导入入口。
    if (params.section === 'notice') {
      throw redirect({
        to: '/system-settings/content/$section',
        params: { section: 'announcements' },
      })
    }
    /* APIDUO:notice-merge:END */
    /* APIDUO:plaza-settings:BEGIN */
    // 模型广场的横幅与场景配置已合并为同一页；旧书签直接送到合并页。
    if (
      params.section === 'plaza-scenes' ||
      params.section === 'plaza-banner'
    ) {
      throw redirect({
        to: '/system-settings/site/$section',
        params: { section: 'plaza' },
      })
    }
    /* APIDUO:plaza-settings:END */
    const validSections = SITE_SECTION_IDS as unknown as string[]
    if (!validSections.includes(params.section)) {
      throw redirect({
        to: '/system-settings/site/$section',
        params: { section: SITE_DEFAULT_SECTION },
      })
    }
  },
  component: SiteSettings,
})
