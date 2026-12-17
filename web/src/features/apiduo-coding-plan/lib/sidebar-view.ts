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
import type { SidebarView } from '@/components/layout/types'

export const CODING_PLAN_VIEW_ID = 'coding-plan'

export const CODING_PLAN_CONSOLE_PATH = '/coding-plan/console'

/**
 * Token Plan 的侧边栏钻取视图（与「系统设置」同一套 Vercel/Cloudflare drill-in 模式）：
 * 进入 `/coding-plan/console` 后侧边栏顶部给出「← 返回控制台」，下方是四个分栏。
 * 顶栏主导航（主页 / 控制台 / 模型广场 …）保持原样，随时可回到主控制台。
 *
 * 分栏列表由 `CodingPlanSidebarNav` 自绘（分栏是 `?tab=` 状态而非路由，不能走通用
 * NavLink），`getNavGroups` 留空。
 */
export const CODING_PLAN_VIEW: SidebarView = {
  id: CODING_PLAN_VIEW_ID,
  pathPattern: /^\/coding-plan\/console(\/|$)/,
  parent: {
    to: '/dashboard/overview',
    label: 'Back to Dashboard',
  },
  getNavGroups: () => [],
}
