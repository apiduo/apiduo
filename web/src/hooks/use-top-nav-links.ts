/* APIDUO:legacy-unmarked:BEGIN */
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

/* APIDUO:coding-plan-nav:BEGIN */
import { useCodingPlanDisplayName } from '@/features/apiduo-coding-plan/lib/display-name'
import {
  codingPlanPath,
  useCodingSurface,
} from '@/features/apiduo-coding-plan/lib/surface'
/* APIDUO:coding-plan-nav:END */
import {
  navAppPlacementTop,
  navAppPlacementBoth,
} from '@/features/nav-apps/constants'
import { useNavApps } from '@/features/nav-apps/hooks'
import { navAppToTopLink } from '@/features/nav-apps/lib/top-link'
import { useStatus } from '@/hooks/use-status'
import { parseHeaderNavModulesFromStatus } from '@/lib/nav-modules'
import { useAuthStore } from '@/stores/auth-store'
/* APIDUO:coding-plan-nav:BEGIN */
import { useSystemConfigStore } from '@/stores/system-config-store'
/* APIDUO:coding-plan-nav:END */

export type TopNavLink = {
  title: string
  href: string
  disabled?: boolean
  requiresAuth?: boolean
  external?: boolean
  // APIDUO:dynamic-nav:BEGIN
  /** Client deep link: hand the address off without opening a tab. */
  appLink?: boolean
  // APIDUO:dynamic-nav:END
}

/**
 * Generate top navigation links based on HeaderNavModules configuration from backend /api/status
 * Backend format example (stringified JSON):
 * {
 *   home: true,
 *   console: true,
 *   pricing: { enabled: true, requireAuth: false },
 *   rankings: { enabled: true, requireAuth: false },
 *   docs: true,
 *   about: true
 * }
 */
export function useTopNavLinks(): TopNavLink[] {
  const { t, i18n } = useTranslation()
  const { status } = useStatus()
  const { auth } = useAuthStore()
  /* APIDUO:coding-plan-nav:BEGIN */
  // 订阅套餐（Token Plan）入口：开关打开时才出现在主导航；登录用户直达工作区，
  // 匿名访客先看落地页的档位与价格，再由落地页 CTA 去登录/控制台。
  const codingPlanDisplayName = useCodingPlanDisplayName()
  const codingPlanEnabled = useSystemConfigStore(
    (state) => state.config.codingPlanEnabled === true
  )
  const codingSurface = useCodingSurface()
  /* APIDUO:coding-plan-nav:END */

  // Parse HeaderNavModules
  const modules = useMemo(() => {
    return parseHeaderNavModulesFromStatus(
      status as Record<string, unknown> | null
    )
  }, [status])

  // Documentation link (may be external)
  const docsLink: string | undefined = status?.docs_link as string | undefined

  const isAuthed = !!auth?.user

  const links: TopNavLink[] = []

  // Home
  if (modules?.home !== false) {
    links.push({ title: t('Home'), href: '/' })
  }

  // Console -> /dashboard (new console path)
  if (modules?.console !== false) {
    links.push({ title: t('Console'), href: '/dashboard' })
  }

  /* APIDUO:coding-plan-nav:BEGIN */
  if (codingPlanEnabled) {
    links.push({
      title: codingPlanDisplayName,
      href: codingPlanPath(codingSurface, isAuthed ? 'console' : 'landing'),
    })
  }
  /* APIDUO:coding-plan-nav:END */

  // Pricing
  const pricing = modules?.pricing
  if (pricing && typeof pricing === 'object' && pricing.enabled) {
    const requiresAuth = pricing.requireAuth && !isAuthed
    links.push({ title: t('Model Square'), href: '/pricing', requiresAuth })
  }

  // Rankings
  const rankings = modules?.rankings
  if (rankings && typeof rankings === 'object' && rankings.enabled) {
    const requiresAuth = rankings.requireAuth && !isAuthed
    links.push({ title: t('Rankings'), href: '/rankings', requiresAuth })
  }

  // Docs (supports external links)
  if (modules?.docs !== false) {
    if (docsLink) {
      links.push({ title: t('Docs'), href: docsLink, external: true })
    } else {
      links.push({ title: t('Docs'), href: '/docs' })
    }
  }

  // APIDUO:dynamic-nav:BEGIN
  const customApps = useNavApps()
  const customLinks = useMemo(
    () =>
      customApps
        .filter(
          (app) =>
            app.placement === navAppPlacementTop ||
            app.placement === navAppPlacementBoth
        )
        .map((app) => navAppToTopLink(app, i18n.languages)),
    [customApps, i18n.languages]
  )
  // APIDUO:dynamic-nav:END

  // About
  if (modules?.about !== false) {
    links.push({ title: t('About'), href: '/about' })
  }

  // APIDUO:dynamic-nav:BEGIN
  // Configured entries are appended after the built-in links, matching the
  // header's capacity assumption: the fixed set is short, configuration adds
  // to the end rather than reordering what every deployment already shows.
  // 文档入口修正：未配置 docs_link 时上游默认回退到站内 `/docs`（若无该路由会渲染空壳页），
  // 与首页 Hero 的文档按钮统一回退到官方文档站，避免出现顶栏「文档」与首屏「文档」指向两个不同页面。
  const normalizedLinks = links.map((link) =>
    link.href === '/docs' && link.title === t('Docs')
      ? { ...link, href: 'https://docs.newapi.pro', external: true }
      : link
  )
  return [...normalizedLinks, ...customLinks]
  // APIDUO:dynamic-nav:END
}
/* APIDUO:legacy-unmarked:END */
