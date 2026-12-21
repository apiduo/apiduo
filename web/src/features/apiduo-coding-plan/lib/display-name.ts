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
import { useSystemConfigStore } from '@/stores/system-config-store'

/** 订阅套餐对外显示名的默认值（后台未配置 / 状态未加载时使用）。 */
export const DEFAULT_CODING_PLAN_DISPLAY_NAME = 'Token Plan'

/** 读取后台配置的订阅套餐对外显示名（/api/status 下发，缺省 Token Plan）。 */
export function useCodingPlanDisplayName(): string {
  return useSystemConfigStore(
    (state) =>
      state.config.codingPlanDisplayName?.trim() ||
      DEFAULT_CODING_PLAN_DISPLAY_NAME
  )
}
