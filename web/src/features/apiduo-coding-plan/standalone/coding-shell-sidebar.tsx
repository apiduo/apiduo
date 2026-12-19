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
import {
  ChartColumn,
  CreditCard,
  KeyRound,
  LayoutDashboard,
  ShieldCheck,
  Terminal,
  Users,
  type LucideIcon,
} from 'lucide-react'
import type { MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { useSystemConfig } from '@/hooks/use-system-config'

import {
  CODING_PLAN_TABS,
  setCodingPlanTab,
  useCodingPlanTab,
  type CodingPlanTab,
} from '../lib/console-tab'
import { useCodingPlanDisplayName } from '../lib/display-name'

const TAB_ICONS: Record<CodingPlanTab, LucideIcon> = {
  overview: LayoutDashboard,
  usage: ChartColumn,
  team: Users,
  tokens: KeyRound,
  guide: Terminal,
  plans: CreditCard,
}

function codingPlanTabHref(tab: CodingPlanTab): string {
  return tab === 'overview' ? '/console' : `/console?tab=${tab}`
}

/**
 * 独立门面（surface=coding）霓虹壳的左侧导航：
 * - 品牌区（点击回落地页 `/`）
 * - 订阅套餐分栏（与 `?tab=` 共用 `lib/console-tab.ts` 状态，点击就地切换）
 * - 个人分组：安全与访问
 *
 * 移动端（<1024px）由顶栏菜单按钮呼出为抽屉，`onNavigate` 在点击后关闭抽屉。
 */
export function CodingShellSidebar(props: {
  pathname: string
  /** 移动端抽屉打开状态（<1024px 时以固定抽屉呈现）。 */
  open?: boolean
  onNavigate?: () => void
}) {
  const { t } = useTranslation()
  const { systemName, logo } = useSystemConfig()
  const displayName = useCodingPlanDisplayName()
  const tab = useCodingPlanTab()
  const onConsole =
    props.pathname === '/console' || props.pathname === '/console/'
  const onSecurity =
    props.pathname === '/security' || props.pathname.startsWith('/security/')

  const handleTabClick = (
    event: MouseEvent<HTMLAnchorElement>,
    next: CodingPlanTab
  ) => {
    // 已与控制台无关的页面 / 带修饰键点击：交给浏览器正常跳转（新标签/复制链接）。
    if (
      !onConsole ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey ||
      event.button !== 0
    ) {
      return
    }
    event.preventDefault()
    setCodingPlanTab(next)
    props.onNavigate?.()
  }

  return (
    <aside
      className={`cs-sidebar${props.open ? ' is-open' : ''}`}
      aria-label={t('Console')}
    >
      <a href='/' className='cs-brand cs-sidebar-brand'>
        <span className='cs-brand-mark'>
          {logo ? <img src={logo} alt='' /> : 'a·'}
        </span>
        <span className='cs-brand-name'>{systemName}</span>
        <span className='cs-brand-tag'>{displayName}</span>
      </a>

      <nav className='cs-side-group'>
        <div className='cs-side-label'>{displayName}</div>
        {CODING_PLAN_TABS.map((item) => {
          const Icon = TAB_ICONS[item.id]
          const active = onConsole && tab === item.id
          return (
            <a
              key={item.id}
              href={codingPlanTabHref(item.id)}
              aria-current={active ? 'page' : undefined}
              className={`cs-side-item${active ? ' is-active' : ''}`}
              onClick={(event) => handleTabClick(event, item.id)}
            >
              <Icon aria-hidden />
              <span className='min-w-0 flex-1 truncate'>
                {t(item.labelKey)}
              </span>
            </a>
          )
        })}
      </nav>

      <nav className='cs-side-group'>
        <div className='cs-side-label'>{t('Personal')}</div>
        <a
          href='/security'
          aria-current={onSecurity ? 'page' : undefined}
          className={`cs-side-item${onSecurity ? ' is-active' : ''}`}
          onClick={() => props.onNavigate?.()}
        >
          <ShieldCheck aria-hidden />
          <span className='min-w-0 flex-1 truncate'>
            {t('Security & Access')}
          </span>
        </a>
      </nav>
    </aside>
  )
}
