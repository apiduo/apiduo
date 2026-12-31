import { create } from 'zustand'
import { persist } from 'zustand/middleware'

/* APIDUO:coding-plan-currency:BEGIN */
import type { CodingPlanCurrencySetting } from '@/features/apiduo-coding-plan/lib/currency'
import type { WorkBuddyLinkTemplate } from '@/features/apiduo-coding-plan/lib/workbuddy-deeplink'
import { DEFAULT_SYSTEM_NAME, DEFAULT_LOGO } from '@/lib/constants'
/* APIDUO:coding-plan-currency:END */

export type CurrencyDisplayType = 'USD' | 'CNY' | 'TOKENS' | 'CUSTOM'

export interface CurrencyConfig {
  /** Whether to render quota values as currency instead of raw units */
  displayInCurrency: boolean
  /** Currency presentation strategy configured by the admin */
  quotaDisplayType: CurrencyDisplayType
  /** Number of quota units that equal one USD */
  quotaPerUnit: number
  /** Exchange rate from USD to the configured local currency */
  usdExchangeRate: number
  /** Custom currency symbol configured by the admin (used when type === CUSTOM) */
  customCurrencySymbol: string
  /** Exchange rate from USD to the custom currency (used when type === CUSTOM) */
  customCurrencyExchangeRate: number
}

export interface SystemConfig {
  systemName: string
  logo: string
  footerHtml?: string
  demoSiteEnabled?: boolean
  displayTokenStatEnabled?: boolean
  /* APIDUO:coding-plan-display-name:BEGIN */
  /** 订阅套餐对外显示名（默认 Token Plan）；由 /api/status 下发。 */
  codingPlanDisplayName?: string
  /** 订阅套餐全局开关；由 /api/status 下发，控制主导航入口是否展示。 */
  codingPlanEnabled?: boolean
  /** 独立页面（Token Plan 落地页与控制台）展示币种覆盖配置；缺省跟随站点币种。 */
  codingPlanCurrency?: CodingPlanCurrencySetting
  /* APIDUO:coding-plan-display-name:END */
  /* APIDUO:coding-surface:BEGIN */
  /** 实例门面：full=apiduo 全站，coding=独立运营极简门面；由 /api/status 下发。 */
  surface?: string
  /** coding 门面对外公开 origin（接入命令与回跳展示）。 */
  codingPublicOrigin?: string
  siteContext?: unknown
  /* APIDUO:coding-surface:END */
  /* APIDUO:workbuddy-link:BEGIN */
  /** WorkBuddy 接入深链模板覆盖（后台配置）；空字段回落内置默认。 */
  codingPlanWorkBuddyLink?: WorkBuddyLinkTemplate
  /* APIDUO:workbuddy-link:END */
  currency: CurrencyConfig
}

export const DEFAULT_CURRENCY_CONFIG: CurrencyConfig = {
  displayInCurrency: true,
  quotaDisplayType: 'USD',
  quotaPerUnit: 500000,
  usdExchangeRate: 1,
  customCurrencySymbol: '¤',
  customCurrencyExchangeRate: 1,
}

interface SystemConfigState {
  config: SystemConfig
  loading: boolean
  loadedLogoUrl: string
  setConfig: (config: Partial<SystemConfig>) => void
  setLoadedLogoUrl: (url: string) => void
  setLoading: (loading: boolean) => void
}

/**
 * System configuration store with automatic persistence
 * Manages system name, logo, footer HTML and loading states
 */
export const useSystemConfigStore = create<SystemConfigState>()(
  persist(
    (set) => ({
      config: {
        systemName: DEFAULT_SYSTEM_NAME,
        logo: DEFAULT_LOGO,
        /* APIDUO:coding-plan-display-name:BEGIN */
        codingPlanDisplayName: 'Token Plan',
        codingPlanEnabled: false,
        codingPlanCurrency: { mode: 'inherit' },
        /* APIDUO:coding-plan-display-name:END */
        /* APIDUO:coding-surface:BEGIN */
        surface: 'full',
        codingPublicOrigin: '',
        /* APIDUO:coding-surface:END */
        /* APIDUO:workbuddy-link:BEGIN */
        codingPlanWorkBuddyLink: { url_template: '', prompt_template: '' },
        /* APIDUO:workbuddy-link:END */
        currency: { ...DEFAULT_CURRENCY_CONFIG },
      },
      loading: true,
      loadedLogoUrl: DEFAULT_LOGO,
      setConfig: (newConfig) =>
        set((state) => ({
          config: {
            ...state.config,
            ...newConfig,
            currency: {
              ...state.config.currency,
              ...(newConfig.currency ?? {}),
            },
          },
        })),
      setLoadedLogoUrl: (url) => set({ loadedLogoUrl: url }),
      setLoading: (loading) => set({ loading }),
    }),
    {
      name: 'system-config-storage',
      partialize: (state) => ({
        config: state.config,
        loadedLogoUrl: state.loadedLogoUrl,
      }),
    }
  )
)

// Selector helpers for convenience
export const getSystemName = () =>
  useSystemConfigStore.getState().config.systemName

export const getLogo = () => useSystemConfigStore.getState().config.logo

export const getFooterHtml = () =>
  useSystemConfigStore.getState().config.footerHtml
