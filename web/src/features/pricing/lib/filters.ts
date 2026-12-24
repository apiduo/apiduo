// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import {
  SORT_OPTIONS,
  MODEL_ORDER_SORTS,
  FILTER_ALL,
  QUOTA_TYPES,
  QUOTA_TYPE_VALUES,
  ENDPOINT_TYPES,
  type QuotaTypeOption,
  type SortOption,
} from '../constants'
import type { EndpointMap, ModelOrder, PricingModel } from '../types'
import { compileBillingExpression } from './billing-expression/parser'
import { visitExpression } from './billing-expression/types'
import { formatContext } from './catalog'
import {
  getCardExamplePrice,
  getDynamicPricingSummary,
  hasTaskUsageSchema,
  isUnconfiguredTaskUsageModel,
} from './dynamic-price'
import { getDisplayPricing, isTokenBasedModel } from './model-helpers'
import { withBasePricing } from './plugin-pricing'
import { displayTokenPrice } from './price'

// ----------------------------------------------------------------------------
// Filter Utilities
// ----------------------------------------------------------------------------

/**
 * Filter models by search query
 */
export function filterBySearch(
  models: PricingModel[],
  query: string,
  extraText?: (model: PricingModel) => string
): PricingModel[] {
  const lowerQuery = query.trim().toLowerCase()
  if (!lowerQuery) return models

  return models.filter((m) => {
    if (
      m.model_name?.toLowerCase().includes(lowerQuery) ||
      m.description?.toLowerCase().includes(lowerQuery) ||
      m.tags?.toLowerCase().includes(lowerQuery) ||
      m.vendor_name?.toLowerCase().includes(lowerQuery)
    ) {
      return true
    }
    return extraText ? extraText(m).toLowerCase().includes(lowerQuery) : false
  })
}

/**
 * Filter models by vendor
 */
/** Comma-separated filter values → list. A single value is the legacy shape. */
export function splitFilterValues(value?: string | null): string[] {
  return (value ?? '')
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)
}

export function filterByVendor(
  models: PricingModel[],
  vendor: string
): PricingModel[] {
  if (vendor === FILTER_ALL) return models
  const wanted = new Set(splitFilterValues(vendor))
  if (wanted.size === 0) return models
  // One value keeps the old single-select link working; several values are the
  // facet multi-select, OR-ed inside the group.
  return models.filter((m) => wanted.has(m.vendor_name ?? ''))
}

/**
 * Filter models by group
 */
export function filterByGroup(
  models: PricingModel[],
  group: string
): PricingModel[] {
  if (group === FILTER_ALL) return models
  return models.filter((m) => m.enable_groups?.includes(group))
}

/** Pricing category of the active configuration, shared by filters and counts. */
export function getModelQuotaType(
  listedModel: PricingModel
): Exclude<QuotaTypeOption, 'all'> | undefined {
  const model = withBasePricing(listedModel)
  // Task-usage models retain their own category.
  if (hasTaskUsageSchema(model)) return QUOTA_TYPES.TASK

  if (model.billing_mode === 'tiered_expr' && model.billing_expr) {
    const compiled = compileBillingExpression(model.billing_expr)
    if (compiled.status === 'ready') {
      if (!compiled.functions.has('fixed')) return QUOTA_TYPES.TOKEN

      // Only models whose pricing leaves are all fixed count as per-request.
      let hasTokenPricing = false
      visitExpression(compiled.ast, (node) => {
        if (node.kind !== 'call' || node.name !== 'tier') return
        const price = node.args[1]
        if (price.kind !== 'call' || price.name !== 'fixed') {
          hasTokenPricing = true
        }
      })
      return hasTokenPricing ? QUOTA_TYPES.TOKEN : QUOTA_TYPES.REQUEST
    }
  }

  // Preserve legacy classification when the expression cannot be parsed.
  if (model.quota_type === QUOTA_TYPE_VALUES.TOKEN) return QUOTA_TYPES.TOKEN
  if (model.quota_type === QUOTA_TYPE_VALUES.REQUEST) {
    return QUOTA_TYPES.REQUEST
  }
  return undefined
}

/**
 * Filter models by quota type
 */
export function filterByQuotaType(
  models: PricingModel[],
  quotaType: string
): PricingModel[] {
  if (quotaType === QUOTA_TYPES.ALL) return models
  const wanted = new Set(splitFilterValues(quotaType))
  if (wanted.size === 0) return models
  return models.filter((model) => {
    const type = getModelQuotaType(model)
    return type ? wanted.has(type) : false
  })
}

/**
 * Filter models by endpoint type
 */
export function filterByEndpointType(
  models: PricingModel[],
  endpointType: string
): PricingModel[] {
  if (endpointType === ENDPOINT_TYPES.ALL) return models
  const wanted = new Set(splitFilterValues(endpointType))
  if (wanted.size === 0) return models
  return models.filter((m) =>
    (m.supported_endpoint_types ?? []).some((type) => wanted.has(type))
  )
}

type SortPriceKind = 'input' | 'output' | 'request'

const SORT_VALUES = new Set<string>(Object.values(SORT_OPTIONS))

/** Validate a URL/state sort value; unknown values fall back to the default. */
export function normalizeSortOption(value: string | undefined): SortOption {
  return value && SORT_VALUES.has(value)
    ? (value as SortOption)
    : SORT_OPTIONS.DEFAULT
}

const PRICE_SORTS: Partial<
  Record<SortOption, { kind: SortPriceKind; dir: 1 | -1 }>
> = {
  [SORT_OPTIONS.INPUT_PRICE_LOW]: { kind: 'input', dir: 1 },
  [SORT_OPTIONS.INPUT_PRICE_HIGH]: { kind: 'input', dir: -1 },
  [SORT_OPTIONS.OUTPUT_PRICE_LOW]: { kind: 'output', dir: 1 },
  [SORT_OPTIONS.OUTPUT_PRICE_HIGH]: { kind: 'output', dir: -1 },
  [SORT_OPTIONS.REQUEST_PRICE_LOW]: { kind: 'request', dir: 1 },
  [SORT_OPTIONS.REQUEST_PRICE_HIGH]: { kind: 'request', dir: -1 },
}

/**
 * Effective USD price shown on the model card: input/output per 1M tokens, request
 * per call (task models use their first usage example). Undefined when the
 * model has no price of that kind.
 */
export function getSortPrice(
  listedModel: PricingModel,
  kind: SortPriceKind,
  selectedGroup?: string,
  now?: Date
): number | undefined {
  if (listedModel.price_missing) return undefined
  const model = withBasePricing(listedModel)
  const pricing = getDisplayPricing(model, selectedGroup)
  const ratio = pricing.effectiveRatio
  const options = { tokenUnit: 'M' as const, groupRatioMultiplier: ratio, now }
  if (kind === 'request') {
    const example = getCardExamplePrice(model, options)
    if (example) return example.total * ratio
  }
  const summary = getDynamicPricingSummary(model, options)
  // Summary values are raw USD. Only the formatted strings already include the ratio.
  if (kind === 'request') {
    const price = summary
      ? summary.entries.find(
          (entry) =>
            entry.field === 'fixedPrice' || entry.field === 'modelPrice'
        )?.value
      : model.model_price
    if (!summary && isTokenBasedModel(model)) return undefined
    return price === undefined ? undefined : price * ratio
  }
  if (summary) {
    const field = kind === 'input' ? 'inputPrice' : 'outputPrice'
    const price = summary.entries.find(
      (entry) => entry.field === field && entry.unit === 'token'
    )?.value
    return price === undefined ? undefined : price * ratio
  }
  if (!isTokenBasedModel(model) || isUnconfiguredTaskUsageModel(model)) {
    return undefined
  }
  return displayTokenPrice(model, kind, pricing)
}

/**
 * Price band, in USD per 1M input tokens — the same number the card prints.
 *
 * Models priced per call or per image have no per-token price and drop out
 * when a band is picked; that is deliberate: a "cheap" claim about a per-image
 * model cannot be compared with $/M.
 */
export function getPriceBand(
  model: PricingModel,
  selectedGroup?: string,
  now?: Date
) {
  const price = getSortPrice(model, 'input', selectedGroup, now)
  if (price === undefined || !Number.isFinite(price) || price < 0) {
    return undefined
  }
  if (price === 0) return 'free'
  if (price <= 1) return 'low'
  if (price < 10) return 'medium'
  return 'high'
}

export function filterByPriceBand(
  models: PricingModel[],
  band: string,
  selectedGroup?: string,
  now?: Date
): PricingModel[] {
  if (!['free', 'low', 'medium', 'high'].includes(band)) return models
  return models.filter(
    (model) => getPriceBand(model, selectedGroup, now) === band
  )
}

/** Context window band. Rows without a context window never match. */
export function filterByContextBand(
  models: PricingModel[],
  band: string
): PricingModel[] {
  if (!band || band === FILTER_ALL) return models
  return models.filter((model) => {
    const context = model.context_length ?? 0
    if (context <= 0) return false
    switch (band) {
      case 'short':
        return context <= 8_000
      case 'medium':
        return context > 8_000 && context <= 32_000
      case 'long':
        return context > 32_000 && context < 128_000
      case 'ultra':
        return context >= 128_000
      default:
        return true
    }
  })
}

function compareModelNames(a: PricingModel, b: PricingModel): number {
  return (a.model_name || '').localeCompare(b.model_name || '')
}

/**
 * Orders models for the usage sorts of the model square: most used first,
 * equal usage in plain string order like the server's list, and models
 * without usage by name like the rest of the square.
 */
export function compareModelUsage(
  a: { name: string; usage: number },
  b: { name: string; usage: number }
): number {
  if (a.usage !== b.usage) return b.usage - a.usage
  if (a.usage === 0) return a.name.localeCompare(b.name)
  if (a.name === b.name) return 0
  return a.name < b.name ? -1 : 1
}

/**
 * Sort models by specified option
 */
export function sortModels(
  models: PricingModel[],
  sortBy: string,
  selectedGroup?: string,
  now?: Date,
  modelOrder?: ModelOrder
): PricingModel[] {
  const sorted = [...models]

  const priceSort = PRICE_SORTS[sortBy as SortOption]
  if (priceSort) {
    // Extracting the price parses the billing expression, so compute once
    const price = new Map(
      sorted.map((m) => [
        m,
        getSortPrice(m, priceSort.kind, selectedGroup, now),
      ])
    )
    // Models without this kind of price stay last in both directions
    sorted.sort((a, b) => {
      const priceA = price.get(a)
      const priceB = price.get(b)
      if (priceA === undefined || priceB === undefined) {
        return Number(priceA === undefined) - Number(priceB === undefined)
      }
      // 同价按名称兜底：并列项没有次级判据时，翻页与刷新会给出不同的顺序，
      // 用户会在两页里同时看到或同时错过同一个模型（2026-12-13 实测）。
      return (
        priceSort.dir * (priceA - priceB) ||
        (a.model_name || '').localeCompare(b.model_name || '')
      )
    })
    return sorted
  }

  if (MODEL_ORDER_SORTS.has(sortBy)) {
    // Models missing from the order follow it by name
    const order = modelOrder?.[sortBy as keyof ModelOrder] ?? []
    const rank = new Map(order.map((name, index) => [name, index]))
    sorted.sort(
      (a, b) =>
        (rank.get(a.model_name) ?? order.length) -
          (rank.get(b.model_name) ?? order.length) || compareModelNames(a, b)
    )
    return sorted
  }

  switch (sortBy) {
    case SORT_OPTIONS.DEFAULT:
    default:
      // Unknown URL values fall through to the same rule instead of returning
      // the backend's map-ordered snapshot unsorted.
      sorted.sort((a, b) => {
        const left = a.sort_order && a.sort_order > 0 ? a.sort_order : Infinity
        const right = b.sort_order && b.sort_order > 0 ? b.sort_order : Infinity
        if (left !== right) return left - right
        return (
          (b.listed_at ?? 0) - (a.listed_at ?? 0) ||
          a.model_name.localeCompare(b.model_name)
        )
      })
      break
    case SORT_OPTIONS.NAME:
      sorted.sort(compareModelNames)
      break
    case SORT_OPTIONS.CONTEXT:
      // Models without a context window sort last: "largest" is a promise the
      // row cannot satisfy, and mixing them into the tail by name would bury
      // real entries.
      sorted.sort((a, b) => {
        const left = a.context_length ?? 0
        const right = b.context_length ?? 0
        return (
          right - left || (a.model_name || '').localeCompare(b.model_name || '')
        )
      })
      break
    case SORT_OPTIONS.POPULAR:
      // 没有调用量的模型（新上架、日志缺失）排在后面，按名字稳定兜底。
      sorted.sort((a, b) => {
        const left = a.usage_tokens
        const right = b.usage_tokens
        if (left === undefined || right === undefined) {
          return Number(left === undefined) - Number(right === undefined)
        }
        return (
          right - left || (a.model_name || '').localeCompare(b.model_name || '')
        )
      })
      break
    case SORT_OPTIONS.NEWEST: {
      // 生产上多数模型没有填 release_date；直接把缺失值当 NaN 比较会让
      // 「最新上线」退化成 map 随机顺序（2026-12-23 实测刷新结果会变）。
      // 缺失时退回平台上架时间 listed_at，都没有则沉底，并按名称稳定兜底。
      const freshness = (model: PricingModel): number => {
        const released = Date.parse(model.release_date ?? '')
        if (!Number.isNaN(released)) return released
        const listed = model.listed_at
        return typeof listed === 'number' && listed > 0 ? listed * 1000 : 0
      }
      sorted.sort(
        (a, b) =>
          freshness(b) - freshness(a) ||
          (b.listed_at ?? 0) - (a.listed_at ?? 0) ||
          (a.model_name || '').localeCompare(b.model_name || '')
      )
      break
    }
  }

  return sorted
}

/**
 * Apply all filters and sorting to models
 */
export function filterAndSortModels(
  models: PricingModel[],
  filters: {
    search: string
    vendor: string
    group: string
    quotaType: string
    endpointType: string
    tag: string
    /** License facet; comma-separated, OR-ed. */
    license?: string
    /** Kind facet; comma-separated, OR-ed. */
    kind?: string
    /** Price band (`free` / `low` / `medium` / `high`). */
    priceBand?: string
    /** Context band (`short` / `medium` / `long` / `ultra`). */
    contextBand?: string
    sortBy: string
    /**
     * Localized capability names, keyed by the catalog enum. Searching for
     * "函数调用" has to find a model whose stored capability is
     * "function_calling", so the search index carries the displayed label.
     */
    capabilityLabels?: Record<string, string>
    endpointLabels?: Record<string, string>
    endpointMap?: EndpointMap
    now?: Date
    /** Localized modality names, same purpose as capabilityLabels. */
    modalityLabels?: Record<string, string>
    /** Localized license/kind names, so "开源" finds `open`. */
    licenseLabels?: Record<string, string>
    kindLabels?: Record<string, string>
    /**
     * Facets picked in the rail. Values inside one array are OR-ed (a model
     * matching any listed capability is in), arrays are AND-ed with each other
     * and with the scalar filters above.
     */
    outputModalities?: string[]
    inputModalities?: string[]
    capabilities?: string[]
    /** Scene predicate from the hero tabs; already resolved by the caller. */
    scene?: (model: PricingModel) => boolean
    modelOrder?: ModelOrder
  }
): PricingModel[] {
  let result = filterBySearch(models, filters.search, (model) => {
    const parts: string[] = []
    for (const capability of model.capabilities ?? []) {
      parts.push(capability, filters.capabilityLabels?.[capability] ?? '')
    }
    for (const modality of [
      ...(model.input_modalities ?? []),
      ...(model.output_modalities ?? []),
    ]) {
      parts.push(modality, filters.modalityLabels?.[modality] ?? '')
    }
    if (model.context_length) {
      parts.push(
        String(model.context_length),
        formatContext(model.context_length)
      )
    }
    // Aliases are hidden from the list but must stay searchable: a caller who
    // knows the upstream name should still land on the model.
    for (const alias of model.aliases ?? []) {
      parts.push(alias)
    }
    // The placeholder promises endpoint search; the index has to deliver it.
    for (const endpoint of model.supported_endpoint_types ?? []) {
      parts.push(
        endpoint,
        filters.endpointLabels?.[endpoint] ?? '',
        filters.endpointMap?.[endpoint]?.path ?? ''
      )
    }
    if (model.license) {
      parts.push(model.license, filters.licenseLabels?.[model.license] ?? '')
    }
    const kind = model.kind ?? 'model'
    parts.push(kind, filters.kindLabels?.[kind] ?? '')
    if (model.max_output_tokens) {
      parts.push(
        String(model.max_output_tokens),
        formatContext(model.max_output_tokens)
      )
    }
    return parts.join(' ')
  })
  result = filterByVendor(result, filters.vendor)
  result = filterByGroup(result, filters.group)
  result = filterByQuotaType(result, filters.quotaType)
  result = filterByEndpointType(result, filters.endpointType)
  result = filterByTag(result, filters.tag)
  if (filters.license) {
    result = filterByLicense(result, filters.license)
  }
  if (filters.kind) {
    result = filterByKind(result, filters.kind)
  }
  if (filters.priceBand) {
    result = filterByPriceBand(
      result,
      filters.priceBand,
      filters.group,
      filters.now
    )
  }
  if (filters.contextBand) {
    result = filterByContextBand(result, filters.contextBand)
  }
  // 分面只统计模型行（工具没有上下文/模态/能力可筛）。一旦按模态或能力筛选，
  // 工具就必须一起出局，否则「输出模态=文本 45」点下去会出现 47 条。
  const facetFilterActive =
    (filters.outputModalities?.length ?? 0) +
      (filters.inputModalities?.length ?? 0) +
      (filters.capabilities?.length ?? 0) >
    0
  if (facetFilterActive) {
    result = result.filter((model) => (model.kind ?? 'model') === 'model')
  }
  result = filterByAnyOf(
    result,
    filters.outputModalities,
    (model) => model.output_modalities ?? []
  )
  result = filterByAnyOf(
    result,
    filters.inputModalities,
    (model) => model.input_modalities ?? []
  )
  result = filterByAnyOf(
    result,
    filters.capabilities,
    (model) => model.capabilities ?? []
  )
  if (filters.scene) {
    result = result.filter(filters.scene)
  }
  result = sortModels(result, filters.sortBy, filters.group, filters.now, filters.modelOrder)
  const exact = filters.search.trim().toLowerCase()
  if (
    exact &&
    (filters.sortBy === SORT_OPTIONS.DEFAULT ||
      filters.sortBy === SORT_OPTIONS.NAME)
  ) {
    const index = result.findIndex(
      (model) => model.model_name.toLowerCase() === exact
    )
    if (index > 0) result.unshift(...result.splice(index, 1))
  }

  return result
}

/** Keep models carrying at least one of `values`; an empty list filters nothing. */
function filterByAnyOf(
  models: PricingModel[],
  values: string[] | undefined,
  of: (model: PricingModel) => readonly string[]
): PricingModel[] {
  if (!values || values.length === 0) return models
  const wanted = new Set(values)
  return models.filter((model) => of(model).some((value) => wanted.has(value)))
}

/**
 * Parse tags from comma-separated string
 */
export function parseTags(tagsString?: string): string[] {
  if (!tagsString) return []
  return tagsString
    .split(/[,;|\s]+/)
    .map((t) => t.trim())
    .filter(Boolean)
}

/**
 * Extract all unique tags from models
 */
export function extractAllTags(models: PricingModel[]): string[] {
  const tagSet = new Set<string>()

  models.forEach((model) => {
    if (model.tags) {
      const tags = parseTags(model.tags)
      tags.forEach((tag) => {
        tagSet.add(tag.toLowerCase())
      })
    }
  })

  return [...tagSet].sort((a, b) => a.localeCompare(b))
}

/**
 * Filter models by tag
 */
export function filterByTag(
  models: PricingModel[],
  tag: string
): PricingModel[] {
  if (tag === FILTER_ALL) return models
  const wanted = new Set(
    splitFilterValues(tag).map((value) => value.toLowerCase())
  )
  if (wanted.size === 0) return models

  return models.filter((m) => {
    if (!m.tags) return false
    return parseTags(m.tags).some((t) => wanted.has(t.toLowerCase()))
  })
}

/** Filter by license. Unknown (empty) rows only match when explicitly asked. */
export function filterByLicense(
  models: PricingModel[],
  license: string
): PricingModel[] {
  if (license === FILTER_ALL) return models
  const wanted = new Set(splitFilterValues(license))
  if (wanted.size === 0) return models
  return models.filter((m) => wanted.has(m.license ?? ''))
}

/** Filter by kind. An empty kind has always meant "model". */
export function filterByKind(
  models: PricingModel[],
  kind: string
): PricingModel[] {
  if (kind === FILTER_ALL) return models
  const wanted = new Set(splitFilterValues(kind))
  if (wanted.size === 0) return models
  return models.filter((m) => wanted.has(m.kind ?? 'model'))
}
// APIDUO:plaza:END
