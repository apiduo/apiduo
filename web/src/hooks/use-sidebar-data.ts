import {
  Activity,
  Boxes,
  ClipboardList,
  CreditCard,
  FileText,
  FlaskConical,
  Key,
  LayoutDashboard,
  ListTodo,
  MessageSquare,
  /* APIDUO:mcp-entry:BEGIN */
  Plug,
  /* APIDUO:mcp-entry:END */
  PlugZap,
  Radio,
  ServerCog,
  Settings,
  ShieldCheck,
  Ticket,
  /* APIDUO:coding-plan-entry:BEGIN */
  Layers,
  /* APIDUO:coding-plan-entry:END */
  /* APIDUO:growth-entry:BEGIN */
  TrendingUp,
  /* APIDUO:growth-entry:END */
  /* APIDUO:billing-entry:BEGIN */
  Receipt,
  /* APIDUO:billing-entry:END */
  /* APIDUO:announcement-entry:BEGIN */
  Megaphone,
  /* APIDUO:announcement-entry:END */
  User,
  Users,
  Wallet,
  Workflow,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { SidebarBadges, SidebarData } from '@/components/layout/types'
/* APIDUO:coding-plan-entry:BEGIN */
import { useCodingPlanDisplayName } from '@/features/apiduo-coding-plan/lib/display-name'
/* APIDUO:coding-plan-entry:END */
/* APIDUO:mcp-entry:BEGIN */
import {
  CLIENTS as MCP_CLIENTS,
  CLIENT_ICONS as MCP_CLIENT_ICONS,
} from '@/features/apiduo-mcp/clients'
/* APIDUO:mcp-entry:END */
import { ROLE } from '@/lib/roles'

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(badges: SidebarBadges = {}): SidebarData {
  const { t } = useTranslation()
  /* APIDUO:coding-plan-entry:BEGIN */
  // 订阅套餐对外显示名（默认 Token Plan），与系统状态下发保持一致。
  const codingPlanDisplayName = useCodingPlanDisplayName()
  /* APIDUO:coding-plan-entry:END */

  return {
    navGroups: [
      {
        id: 'chat',
        title: t('Chat'),
        items: [
          {
            title: t('Playground'),
            url: '/playground',
            icon: FlaskConical,
          },
          {
            title: t('Chat'),
            icon: MessageSquare,
            type: 'chat-presets',
          },
        ],
      },
      {
        id: 'general',
        title: t('General'),
        items: [
          {
            title: t('Overview'),
            url: '/dashboard/overview',
            icon: Activity,
          },
          {
            title: t('Dashboard'),
            url: '/dashboard/models',
            icon: LayoutDashboard,
          },
          {
            title: t('API Keys'),
            url: '/keys',
            icon: Key,
          },
          /* APIDUO:mcp-entry:BEGIN */
          {
            title: t('MCP'),
            icon: Plug,
            items: MCP_CLIENTS.map((client) => ({
              title: client.name,
              url: `/connect/${client.id}`,
              icon: MCP_CLIENT_ICONS[client.id],
            })),
          },
          /* APIDUO:mcp-entry:END */
          {
            title: t('Usage Logs'),
            url: '/usage-logs/common',
            icon: FileText,
          },
          {
            title: t('Audit Logs'),
            url: '/usage-logs/audit',
            icon: ClipboardList,
          },
          {
            title: t('Task Logs'),
            url: '/usage-logs/task',
            activeUrls: ['/usage-logs/drawing'],
            configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
            icon: ListTodo,
          },
          /* APIDUO:billing-entry:BEGIN */
          // 月度账单是独立账期视图，不放进「数据看板」：看板答「用量怎么变」，
          // 账单答「这个月该付多少」。
          {
            title: t('Billing statement'),
            url: '/billing',
            icon: Receipt,
          },
          /* APIDUO:billing-entry:END */
          /* APIDUO:announcement-entry:BEGIN */
          // 进一级导航而不是只挂铃铛：公告是平台对用户的正式沟通，和账单同属
          // 「事后要能查」的东西。铃铛只承载「现在需要你知道」那部分。
          {
            title: t('Announcements'),
            url: '/announcements',
            icon: Megaphone,
          },
          /* APIDUO:announcement-entry:END */
        ],
      },
      {
        id: 'personal',
        title: t('Personal'),
        items: [
          {
            title: t('Wallet'),
            url: '/wallet',
            icon: Wallet,
          },
          /* APIDUO:coding-plan-entry:BEGIN */
          // Coding Plan 与钱包同属个人账务入口：订阅额度与钱包余额是两套账，
          // 放在 Wallet 之后方便用户对照，不混进 admin 组。
          {
            title: codingPlanDisplayName,
            url: '/coding-plan/console',
            icon: Layers,
          },
          /* APIDUO:coding-plan-entry:END */
          {
            title: t('Profile'),
            url: '/profile',
            icon: User,
          },
          {
            title: t('Security & Access'),
            url: '/security',
            icon: ShieldCheck,
          },
        ],
      },
      {
        id: 'admin',
        title: t('Admin'),
        items: [
          {
            title: t('Channels'),
            url: '/channels',
            icon: Radio,
          },
          {
            title: t('Models'),
            url: '/models/metadata',
            icon: Boxes,
          },
          {
            title: t('Users'),
            url: '/users',
            icon: Users,
          },
          /* APIDUO:growth-entry:BEGIN */
          {
            title: t('Growth'),
            url: '/growth',
            icon: TrendingUp,
          },
          {
            title: t('Service health'),
            url: '/service-health',
            icon: Activity,
          },
          /* APIDUO:growth-entry:END */
          {
            title: t('Redemption Codes'),
            url: '/redemption-codes',
            icon: Ticket,
          },
          /* APIDUO:coding-plan-entry:BEGIN */
          // 旧订阅管理页退场：普通订阅已停售，Coding Plan 配置在系统设置里维护；
          // 侧栏入口改为直达 Coding Plan 配置页，历史订阅页仅保留路由给运维处理存量数据。
          {
            title: codingPlanDisplayName,
            url: '/system-settings/site/coding-plan',
            icon: CreditCard,
          },
          /* APIDUO:coding-plan-entry:END */
          {
            title: t('System Info'),
            url: '/system-info',
            icon: ServerCog,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Plugins'),
            url: '/task-plugins',
            icon: PlugZap,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Request processing'),
            url: '/request-processing',
            icon: Workflow,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('System Settings'),
            url: '/system-settings/site',
            activeUrls: ['/system-settings'],
            icon: Settings,
            requiredRole: ROLE.SUPER_ADMIN,
            // Model pricing lives in System Settings.
            badge: badges.modelPricing,
          },
        ],
      },
    ],
  }
}
