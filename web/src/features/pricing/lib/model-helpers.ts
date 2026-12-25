import { EXCLUDED_GROUPS, FILTER_ALL, QUOTA_TYPE_VALUES } from '../constants'
// APIDUO:plaza:BEGIN
import type { ModelPromo, PricingModel, UsableGroups } from '../types'
// APIDUO:plaza:END

// ----------------------------------------------------------------------------
// Model Helper Utilities
// ----------------------------------------------------------------------------

/**
 * Get available groups for a model
 */
export function getAvailableGroups(
  model: PricingModel,
  // APIDUO:plaza:BEGIN
  usableGroup: UsableGroups
  // APIDUO:plaza:END
): string[] {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []

  return Object.keys(usableGroup)
    .filter((g) => !EXCLUDED_GROUPS.includes(g))
    .filter((g) => modelEnableGroups.includes(g))
}

/**
 * Read a configured group ratio while preserving valid zero ratios.
 */
export function getConfiguredGroupRatio(
  groupRatio: Record<string, number>,
  group: string
): number {
  const ratio = groupRatio[group]
  return typeof ratio === 'number' && Number.isFinite(ratio) ? ratio : 1
}

/**
 * Resolve the group ratio used by model square summary prices.
 *
 * When no specific group is selected, the model square shows the best price
 * available to the viewer. When a group filter is active, it shows that
 * group's price instead.
 */
export function getDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  // APIDUO:discount:BEGIN
  return getDisplayPricing(model, selectedGroup).effectiveRatio
}
// APIDUO:discount:END
// APIDUO:discount:BEGIN
// 上游这两个小函数与折扣块相邻，diff 对齐后归入本块（内容与上游一致）。
/**
 * Replace model placeholder in endpoint path
 */
export function replaceModelInPath(path: string, modelName: string): string {
  return path.replaceAll('{model}', modelName)
}

/**
 * Check if model is token-based pricing
 */
export function isTokenBasedModel(model: PricingModel): boolean {
  return model.quota_type === QUOTA_TYPE_VALUES.TOKEN
}
// APIDUO:discount:END

// APIDUO:discount:BEGIN
/** 决定实付倍率的来源：分组基础倍率 / 限时活动 / 个人折扣 / 活动限免 */
export type DiscountSource = 'group' | 'promo' | 'personal' | 'free'

/**
 * 取某模型在某组下的个人折扣率；没有折扣或倍率非法时返回 null。
 *
 * 抽成函数是因为「全部」视图要在多个组上重复做同一件事：
 * 先看该组有没有折扣，没有才回落到组价。
 */
function discountRateForModelGroup(
  model: PricingModel,
  group: string
): number | null {
  const discountByGroup = model.user_discount_ratios?.[group]
  const rate = discountByGroup?.[model.model_name] ?? discountByGroup?.['*']
  if (typeof rate !== 'number' || !Number.isFinite(rate)) return null
  if (rate <= 0 || rate >= 1) return null
  return rate
}

type DisplayPricing = {
  baseRatio: number
  effectiveRatio: number
  promo?: ModelPromo
  /** 胜出的分组：指定分组时就是该组，全部视图是最终最低价的组 */
  group?: string
  /** 谁决定了实付倍率：分组基础倍率 / 限时活动 / 个人折扣 */
  source?: DiscountSource
  /** 活动胜出时使用的因子（0 为限免）；仅用于拆解展示 */
  promoFactor?: number
  /** 个人折扣胜出时的绝对倍率 */
  personalRate?: number
  /** 个人折扣高于该组基础倍率：实付比组价更贵，必须提示 */
  aboveGroupPrice?: boolean
}

/** Keep the winning group, original multiplier and offer together for prices and badges. */
export function getDisplayPricing(
  model: PricingModel,
  selectedGroup?: string
): DisplayPricing {
  const groups = Array.isArray(model.enable_groups) ? model.enable_groups : []
  const selected =
    selectedGroup &&
    selectedGroup !== FILTER_ALL &&
    groups.includes(selectedGroup)
  const ratios = model.group_ratio ?? {}
  const promo = model.promo
  const factor = promo?.kind === 'free' ? 0 : promo?.factor
  const active =
    promo &&
    !model.price_missing &&
    Number.isFinite(promo.ends_at) &&
    promo.ends_at > (model.serverNow ?? Date.now() / 1000) &&
    factor != null &&
    factor >= 0 &&
    factor <= 1
  let best: DisplayPricing | undefined
  for (const group of selected ? [selectedGroup] : groups) {
    const personal = discountRateForModelGroup(model, group)
    const eligible =
      active && (!promo.groups?.length || promo.groups.includes(group))
    // In the all-groups view an unconfigured group must not undercut a known price.
    if (
      !selected &&
      !eligible &&
      personal == null &&
      !Number.isFinite(ratios[group])
    ) {
      continue
    }
    const baseRatio = getConfiguredGroupRatio(ratios, group)
    const promoPath = eligible ? baseRatio * factor : Infinity
    // Match the server's tolerance for decimal ties such as 0.75 × 0.8 and 0.6.
    const wins = eligible && (personal == null || promoPath <= personal + 1e-9)
    const effectiveRatio = wins ? promoPath : (personal ?? baseRatio)
    let source: DiscountSource = 'group'
    if (wins) {
      source = factor <= 0 ? 'free' : 'promo'
    } else if (personal != null) {
      source = 'personal'
    }
    const candidate: DisplayPricing = {
      baseRatio,
      effectiveRatio,
      promo: wins ? promo : undefined,
      group,
      source,
      promoFactor: eligible ? factor : undefined,
      personalRate: personal ?? undefined,
      aboveGroupPrice:
        source === 'personal' &&
        personal != null &&
        baseRatio > 0 &&
        personal > baseRatio + 1e-9,
    }
    if (!best || effectiveRatio < best.effectiveRatio - 1e-9) {
      best = candidate
      continue
    }
    if (Math.abs(effectiveRatio - best.effectiveRatio) > 1e-9) continue
    if (Boolean(best.promo) !== Boolean(wins)) {
      if (wins) best = candidate
      continue
    }
    // 同价并列：折后倍率取小即可（标准价基准下折扣幅度与基准无关，不需要歧义标记）。
    best.effectiveRatio = Math.min(best.effectiveRatio, effectiveRatio)
  }
  return best ?? { baseRatio: 1, effectiveRatio: 1 }
}

/**
 * 综合折扣：一律以「标准价」为基准（倍率 1，不含分组、活动、个人折扣）。
 *
 * 对外展示只认这个口径：折 = 10r，降幅 = 1 − r。
 */
export type StandardOffer = {
  /** 实付倍率 r */
  ratio: number
  /** 报价所属分组（全部视图 = 最低价组） */
  group?: string
  /** 该组基础倍率 g */
  baseRatio: number
  source: DiscountSource
  /** 胜出的活动（仅活动路径） */
  promo?: ModelPromo
  promoFactor?: number
  personalRate?: number
  /** 1 − r：正数为相对标准价的降幅，负数为加价 */
  offPercent: number
  isIncrease: boolean
  /** 限免或零价：只显示 FREE，不写 0 折 / -100% */
  isFree: boolean
  /** 0 < r < 1：相对标准价确有优惠 */
  hasDiscount: boolean
  /** 个人折扣高于该组基础倍率 */
  aboveGroupPrice: boolean
}

export function getStandardOffer(
  model: PricingModel,
  selectedGroup?: string
): StandardOffer {
  const pricing = getDisplayPricing(model, selectedGroup)
  const ratio = pricing.effectiveRatio
  const source = pricing.source ?? 'group'
  return {
    ratio,
    group: pricing.group,
    baseRatio: pricing.baseRatio,
    source,
    promo: pricing.promo,
    promoFactor: pricing.promoFactor,
    personalRate: pricing.personalRate,
    offPercent: 1 - ratio,
    isIncrease: ratio > 1 + 1e-9,
    isFree: ratio <= 0,
    hasDiscount: ratio > 0 && ratio < 1 - 1e-9,
    aboveGroupPrice: Boolean(pricing.aboveGroupPrice),
  }
}

/** 视图落在某个具体分组（而不是「全部」） */
export function isSpecificGroup(group?: string): group is string {
  return Boolean(group) && group !== FILTER_ALL
}

/** 具体分组的筛选下，该模型不在此组：不得回退到其它组报价（对比弹窗会遇到） */
export function isGroupUnavailable(
  model: PricingModel,
  selectedGroup?: string
): boolean {
  return (
    isSpecificGroup(selectedGroup) &&
    !(model.enable_groups ?? []).includes(selectedGroup)
  )
}

/**
 * 能不能展示折扣 / 划线价：缺价或标准价本身为 0（免费模型）时不展示——
 * 0 元模型挂「-44%」既没信息量，划掉的价和现价也同为 0。
 */
export function hasQuotablePrice(model: PricingModel): boolean {
  if (model.price_missing) return false
  const perRequest = model.quota_type === QUOTA_TYPE_VALUES.REQUEST
  const base = perRequest
    ? model.model_price
    : (model.price?.base_input ?? model.model_ratio)
  return typeof base === 'number' && Number.isFinite(base) && base > 0
}
// APIDUO:discount:END
