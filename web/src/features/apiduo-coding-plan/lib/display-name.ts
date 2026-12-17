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
