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
import { useSyncExternalStore } from 'react'

/**
 * Token Plan 控制台的分栏。状态来源是地址栏 `?tab=`，供两处导航共用：
 * - 联合门面：apiduo 侧边栏的钻取视图（`coding-plan-sidebar.tsx`）；
 * - 独立门面：霓虹壳左侧导航（`coding-shell-sidebar.tsx`，<1024px 为抽屉）。
 * 联合门面窄屏另有页面内兜底标签条。
 */
export type CodingPlanTab =
  | 'overview'
  | 'usage'
  | 'team'
  | 'tokens'
  | 'guide'
  | 'plans'

export const CODING_PLAN_TABS: { id: CodingPlanTab; labelKey: string }[] = [
  { id: 'overview', labelKey: 'Plan overview' },
  { id: 'usage', labelKey: 'Usage' },
  { id: 'team', labelKey: 'Team' },
  { id: 'tokens', labelKey: 'API tokens' },
  { id: 'guide', labelKey: 'Integration guide' },
  { id: 'plans', labelKey: 'Plans & renewal' },
]

const TAB_PARAM = 'tab'
const TAB_CHANGE_EVENT = 'apiduo:coding-plan-tab-change'

export function parseCodingPlanTab(
  raw: string | null | undefined
): CodingPlanTab {
  return CODING_PLAN_TABS.find((item) => item.id === raw)?.id ?? 'overview'
}

function readTabFromLocation(): CodingPlanTab {
  if (typeof window === 'undefined') return 'overview'
  return parseCodingPlanTab(
    new URLSearchParams(window.location.search).get(TAB_PARAM)
  )
}

function subscribe(onStoreChange: () => void): () => void {
  if (typeof window === 'undefined') return () => undefined
  window.addEventListener(TAB_CHANGE_EVENT, onStoreChange)
  window.addEventListener('popstate', onStoreChange)
  return () => {
    window.removeEventListener(TAB_CHANGE_EVENT, onStoreChange)
    window.removeEventListener('popstate', onStoreChange)
  }
}

const getServerSnapshot = () => 'overview' as CodingPlanTab

/** 读取当前分栏并订阅变化（`?tab=` 改动或浏览器前进后退时重渲染）。 */
export function useCodingPlanTab(): CodingPlanTab {
  return useSyncExternalStore(subscribe, readTabFromLocation, getServerSnapshot)
}

/** 切换到指定分栏：写回地址栏并通知订阅者（保留其它查询参数如 ?pay= 清理后的状态）。 */
export function setCodingPlanTab(tab: CodingPlanTab): void {
  if (typeof window === 'undefined') return
  const params = new URLSearchParams(window.location.search)
  if (tab === 'overview') params.delete(TAB_PARAM)
  else params.set(TAB_PARAM, tab)
  const query = params.toString()
  window.history.replaceState(
    {},
    '',
    `${window.location.pathname}${query ? `?${query}` : ''}${window.location.hash}`
  )
  window.dispatchEvent(new Event(TAB_CHANGE_EVENT))
}
