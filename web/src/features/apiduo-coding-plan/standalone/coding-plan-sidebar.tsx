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
  Terminal,
  Users,
  type LucideIcon,
} from 'lucide-react'
import type { MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'

import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from '@/components/ui/sidebar'

import {
  CODING_PLAN_TABS,
  setCodingPlanTab,
  useCodingPlanTab,
  type CodingPlanTab,
} from '../lib/console-tab'
import { useCodingPlanDisplayName } from '../lib/display-name'
import { CODING_PLAN_CONSOLE_PATH } from '../lib/sidebar-view'

const TAB_ICONS: Record<CodingPlanTab, LucideIcon> = {
  overview: LayoutDashboard,
  usage: ChartColumn,
  team: Users,
  tokens: KeyRound,
  guide: Terminal,
  plans: CreditCard,
}

function tabHref(tab: CodingPlanTab): string {
  return tab === 'overview'
    ? CODING_PLAN_CONSOLE_PATH
    : `${CODING_PLAN_CONSOLE_PATH}?tab=${tab}`
}

/** 侧边栏里的 Token Plan 分栏（`?tab=` 与移动端兜底条 / 控制台共用同一状态）。 */
export function CodingPlanSidebarNav() {
  const { t } = useTranslation()
  const { setOpenMobile } = useSidebar()
  const tab = useCodingPlanTab()
  const displayName = useCodingPlanDisplayName()

  const handleSelect = (
    event: MouseEvent<HTMLAnchorElement>,
    next: CodingPlanTab
  ) => {
    // 允许新标签页打开 / 复制链接等浏览器默认行为。
    if (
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
    setOpenMobile(false)
  }

  return (
    <SidebarGroup className='px-2 py-1'>
      <SidebarGroupLabel className='text-muted-foreground/70 px-2 text-[11px] font-medium tracking-wider uppercase'>
        {displayName}
      </SidebarGroupLabel>
      <SidebarMenu>
        {CODING_PLAN_TABS.map((item) => {
          const Icon = TAB_ICONS[item.id]
          const active = tab === item.id
          return (
            <SidebarMenuItem key={item.id}>
              <SidebarMenuButton
                isActive={active}
                tooltip={t(item.labelKey)}
                aria-current={active ? 'page' : undefined}
                render={
                  <a
                    href={tabHref(item.id)}
                    onClick={(event) => handleSelect(event, item.id)}
                  />
                }
              >
                <Icon className='shrink-0' />
                <span className='min-w-0 flex-1 truncate'>
                  {t(item.labelKey)}
                </span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          )
        })}
      </SidebarMenu>
    </SidebarGroup>
  )
}
