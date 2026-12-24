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
  // APIDUO:discount:END
}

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

// APIDUO:discount:BEGIN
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
  ambiguous?: boolean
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
    const candidate = {
      baseRatio,
      effectiveRatio,
      promo: wins ? promo : undefined,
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
    // Equal prices with different originals cannot support a single strike-through.
    best.effectiveRatio = Math.min(best.effectiveRatio, effectiveRatio)
    if (Math.abs(baseRatio - best.baseRatio) > 1e-9) best.ambiguous = true
  }
  return best ?? { baseRatio: 1, effectiveRatio: 1 }
}

export type GroupDiscountInfo = {
  baseRatio: number
  effectiveRatio: number
  /** 负数表示涨价（折扣倍率高于组倍率），正数表示降价 */
  offPercent: number
  /** 折扣倍率高于组倍率：用户支付得更多，必须显式提示而不是静默 */
  isIncrease: boolean
}

export function getGroupDiscountInfo(
  model: PricingModel,
  selectedGroup?: string
): GroupDiscountInfo | null {
  // 免费模型不打折扣标：基准价为 0 时现价和划线价都是 0，
  // 却挂着「-44%」，既是噪音也自相矛盾（划掉的价和现价一样）。
  if (model.price_missing) return null
  const perRequest = model.quota_type === QUOTA_TYPE_VALUES.REQUEST
  const baseUnitPrice = perRequest
    ? model.model_price
    : (model.price?.base_input ?? model.model_ratio)
  if (
    typeof baseUnitPrice !== 'number' ||
    !Number.isFinite(baseUnitPrice) ||
    baseUnitPrice <= 0
  ) {
    return null
  }

  if (
    selectedGroup &&
    selectedGroup !== FILTER_ALL &&
    !model.enable_groups?.includes(selectedGroup)
  ) {
    return null
  }
  const { baseRatio, effectiveRatio, ambiguous } = getDisplayPricing(
    model,
    selectedGroup
  )
  if (ambiguous || baseRatio <= 0) return null
  const offPercent = 1 - effectiveRatio / baseRatio
  if (offPercent === 0) return null

  // 折扣倍率高于组倍率时不能返回 null：那样页面会静默按更贵的价展示，
  // 用户既看不到涨价原因，也无从判断账单。改为标记 isIncrease 交给上层提示。
  return {
    baseRatio,
    effectiveRatio,
    offPercent,
    isIncrease: offPercent < 0,
  }
}
// APIDUO:discount:END
