// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import { useSearch } from '@tanstack/react-router'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useDebounce } from '@/hooks/use-debounce'

import {
  getEndpointTypeLabels,
  FILTER_ALL,
  SORT_OPTIONS,
  QUOTA_TYPES,
  ENDPOINT_TYPES,
  DEFAULT_TOKEN_UNIT,
  DEFAULT_PRICING_PAGE_SIZE,
  VIEW_MODES,
  type ViewMode,
} from '../constants'
import { CAPABILITY_LABEL, MODALITY_LABEL } from '../lib/catalog'
import {
  filterAndSortModels,
  extractAllTags,
  normalizeSortOption,
} from '../lib/filters'
import {
  PLAZA_SCENES,
  type ModalityFacetKind,
  type ModalityFacetSelection,
  type PlazaScene,
  type PlazaSceneId,
} from '../lib/plaza'
import { textParam, pricingSearchSchema } from '../lib/search-params'
import type {
  EndpointMap,
  ModelOrder,
  PricingModel,
  TokenUnit,
} from '../types'
import { usePricingTime } from './use-billing-time'

/** 对比表最多 4 列，再多就要横向滚动。 */
const COMPARE_LIMIT = 4

type FilterState = {
  search?: string
  sort?: string
  vendor?: string
  group?: string
  quotaType?: string
  endpointType?: string
  tag?: string
  /** License facet (open/closed), comma-separated for multi-select. */
  license?: string
  /** Kind facet (model/tool/file), comma-separated for multi-select. */
  kind?: string
  /** Price band (`free` / `low` / `medium` / `high`). */
  price?: string
  /** Context band (`short` / `medium` / `long` / `ultra`). */
  ctx?: string
  tokenUnit?: TokenUnit
  view?: ViewMode
  rechargePrice?: boolean
  compare?: string
  // 场景与左栏分面也进 URL：分享出去的链接必须能还原「我刚才看到的那一屏」。
  scene?: string
  out?: string
  in?: string
  caps?: string
  /** 列表页码。进 URL 才能分享「第 2 页」；改筛选时自动回到第 1 页。 */
  page?: number
  pageSize?: number
}

function normalizeViewMode(value: unknown): ViewMode {
  if (value === VIEW_MODES.TABLE) {
    return VIEW_MODES.TABLE
  }
  return VIEW_MODES.CARD
}

const FACET_KEYS: Record<ModalityFacetKind, 'out' | 'in' | 'caps'> = {
  output: 'out',
  input: 'in',
  capabilities: 'caps',
}

/** 逗号串 → 去空白数组；空串得到空数组。 */
function splitList(value?: string): string[] {
  return (value ?? '')
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)
}

type PlazaSearch = {
  search?: string
  sort?: string
  vendor?: string
  group?: string
  quotaType?: string
  endpointType?: string
  tag?: string
  license?: string
  kind?: string
  /** Price band (`free` / `low` / `medium` / `high`). */
  price?: string
  /** Context band (`short` / `medium` / `long` / `ultra`). */
  ctx?: string
  tokenUnit?: TokenUnit
  view?: ViewMode
  rechargePrice?: boolean
  compare?: string
  scene?: string
  out?: string
  in?: string
  caps?: string
  page?: number
  pageSize?: number
}

/** 与路由默认 parseSearch 相同的前缀判据：这些值会被 JSON.parse。 */
const JSON_VALUE_START = /^(?:\s|["[{\d-]|fa|nu|tr)/

/**
 * 地址栏值 → 文本。
 *
 * 路由对每个值先 JSON.parse（`?search=1` 到手是数字 1，`?search=null` 是 null），
 * 回写时又把「看起来像 JSON 的字符串」加引号（`?search=1` 变成 `?search=%221%22`）。
 * 这里和路由读同一份 URL，口径必须一致：数字还原成 "1"，null 当作没有，普通
 * 文本原样。否则搜索框会显示 `"1"`、搜不到东西，或者分享链接里的词直接消失。
 */
function readUrlText(params: URLSearchParams, key: string): string | undefined {
  const raw = params.get(key)
  if (raw === null || raw === '') return undefined
  if (!JSON_VALUE_START.test(raw)) return raw
  try {
    const parsed: unknown = JSON.parse(raw)
    // Keep the user's numeric spelling (`4.0`, `1e3`): String(JSON.parse(...))
    // would turn it into `4` / `1000` and widen the search after navigation.
    if (typeof parsed === 'number') return raw.trim()
    return textParam.parse(parsed)
  } catch {
    return raw
  }
}

/** Valid non-default sort option; unknown or `default` values mean default. */
function readSortParam(value: string | undefined): string | undefined {
  if (!value) return undefined
  const normalized = normalizeSortOption(value)
  return normalized === SORT_OPTIONS.DEFAULT ? undefined : normalized
}

/** Address bar → filter state. The URL is the source; the router only signals. */
export function readPricingFilterQuery(params: URLSearchParams): FilterState {
  const text = (key: string) => readUrlText(params, key)
  const tokenUnit = text('tokenUnit')
  const page = pricingSearchSchema.shape.page.parse(text('page'))
  return {
    search: text('search'),
    sort: readSortParam(text('sort')),
    vendor: text('vendor'),
    group: text('group'),
    quotaType: text('quotaType'),
    endpointType: text('endpointType'),
    tag: text('tag'),
    license: text('license'),
    kind: text('kind'),
    price: text('price'),
    ctx: text('ctx'),
    tokenUnit: tokenUnit === 'K' || tokenUnit === 'M' ? tokenUnit : undefined,
    view: (text('view') as ViewMode | undefined) ?? undefined,
    rechargePrice: text('rechargePrice') === 'true' ? true : undefined,
    compare: text('compare'),
    scene: text('scene'),
    out: text('out'),
    in: text('in'),
    caps: text('caps'),
    page,
    pageSize: pricingSearchSchema.shape.pageSize.parse(text('pageSize')),
  }
}

/** Router search → filter state. Used on mount and whenever the URL changes. */
function readFilterState(search: PlazaSearch): FilterState {
  return {
    search: search.search,
    sort: readSortParam(search.sort),
    vendor: search.vendor,
    group: search.group,
    quotaType: search.quotaType,
    endpointType: search.endpointType,
    tag: search.tag,
    license: search.license,
    kind: search.kind,
    price: search.price,
    ctx: search.ctx,
    tokenUnit: search.tokenUnit,
    view: search.view,
    rechargePrice: search.rechargePrice,
    compare: search.compare,
    scene: search.scene,
    out: search.out,
    in: search.in,
    caps: search.caps,
    page: search.page,
    pageSize: search.pageSize,
  }
}

export function useFilters(
  models: PricingModel[],
  // 内置 + 运营自定义（见 buildPlazaScenes）。传进来而不是直接读常量，
  // 否则 ?scene=<自定义 id> 会被当成未知值退回「全部」。
  scenes: PlazaScene[] = PLAZA_SCENES,
  endpointMap?: EndpointMap,
  catalogReady = true,
  modelOrder?: ModelOrder
) {
  const { t } = useTranslation()
  const search = useSearch({ from: '/pricing/' })
  const billingTime = usePricingTime(models)
  // Keep both the short protocol labels and translated terms searchable.
  const endpointLabels = useMemo(
    () => ({
      ...getEndpointTypeLabels(t),
      openai: `Chat ${t('Chat')}`,
      'openai-response': `Response ${t('Response')}`,
      'openai-response-compact': `Response ${t('Response')} ${t('Compact')}`,
      'jina-rerank': `Rerank ${t('Rerank')} ${t('Reranking')}`,
      'image-generation': `${t('Image')} ${t('Image generation')}`,
      'openai-alpha-search': t('Web search'),
      'deepseek-tools-search': t('Web search'),
      'deepseek-tools-fetch': t('Fetch'),
    }),
    [t]
  )
  const capabilityLabels = useMemo(() => {
    const labels: Record<string, string> = {}
    for (const [key, label] of Object.entries(CAPABILITY_LABEL)) {
      labels[key] = t(label)
    }
    return labels
  }, [t])
  const modalityLabels = useMemo(() => {
    const labels: Record<string, string> = {}
    for (const [key, label] of Object.entries(MODALITY_LABEL)) {
      labels[key] = t(label)
    }
    return labels
  }, [t])
  // Search and facet chips both show translated labels; indexing them means a
  // Chinese user can type 开源 and land on `license: "open"`.
  const licenseLabels = useMemo(
    () => ({
      open: t('Open weights'),
      closed: t('Closed weights'),
    }),
    [t]
  )
  const kindLabels = useMemo(
    () => ({
      model: t('Model'),
      tool: t('Tools'),
      file: t('File'),
    }),
    [t]
  )
  // 首屏直接读地址栏：`useSearch` 在首帧可能还没解析完（拿到的是空对象），
  // 而下面的写回 effect 会立刻用这份空状态覆盖 URL —— 分享链接里的搜索词就
  // 这样消失（2026-12-13 实测：直接打开 ?search=1 显示 336 条、URL 被清空）。
  // 地址栏才是唯一真源，router 的 search 只作「变了」的信号。
  const [filterState, setFilterState] = useState<FilterState>(() =>
    typeof window === 'undefined'
      ? readFilterState(search)
      : readPricingFilterQuery(new URLSearchParams(window.location.search))
  )
  // The address bar is also an input: a shared link, a browser back, or a
  // same-page navigate with new params all must replace what is on screen.
  // `replaceState` below does not notify the router, so only a real search
  // change reaches this effect — our own writes cannot loop.
  const searchKey = JSON.stringify(search)
  // Starts at the URL the page was opened with: the first read below would
  // otherwise re-apply the same query, and a StrictMode double mount would
  // leave the second pass skipping the restore.
  const appliedQuery = useRef(
    typeof window === 'undefined' ? '' : window.location.search
  )
  useEffect(() => {
    // `useSearch` lags a pushState by one tick, so read the address bar
    // itself; the router value is only the signal that it changed.
    const raw = typeof window === 'undefined' ? '' : window.location.search
    if (raw === appliedQuery.current) return
    appliedQuery.current = raw
    setFilterState(readPricingFilterQuery(new URLSearchParams(raw)))
  }, [searchKey])

  // 场景与分面以前是组件 state，链接分享出去会丢掉这一屏。现在它们是 URL 的一部分：
  // 短列表（三个逗号串）读得懂，也换得回完全一样的视图。
  const modalitySelection: ModalityFacetSelection = useMemo(
    () => ({
      output: splitList(filterState.out),
      input: splitList(filterState.in),
      capabilities: splitList(filterState.caps),
    }),
    [filterState.out, filterState.in, filterState.caps]
  )
  const activeScene: PlazaSceneId = useMemo(() => {
    const candidate = scenes.find((scene) => scene.id === filterState.scene)
    return candidate ? candidate.id : 'all'
  }, [scenes, filterState.scene])
  const comparedModels = useMemo(() => {
    const selected = new Set(splitList(filterState.compare))
    if (!selected.size) return []
    const byName = new Map(models.map((model) => [model.model_name, model]))
    const rows: PricingModel[] = []
    for (const name of selected) {
      const model = byName.get(name)
      if (model) rows.push(model)
      if (rows.length === COMPARE_LIMIT) break
    }
    return rows
  }, [filterState.compare, models])
  const compareSelected = useMemo(
    () => comparedModels.map((model) => model.model_name),
    [comparedModels]
  )
  const compare = catalogReady
    ? compareSelected.join(',') || undefined
    : filterState.compare
  const sceneMatch = useMemo(() => {
    const scene = scenes.find((candidate) => candidate.id === activeScene)
    return scene && scene.id !== 'all' ? scene.matches : undefined
  }, [scenes, activeScene])

  // The address bar always equals what is on screen. Without this the share
  // button copies a URL that opens the default view, which looks like a bug.
  // The canonical query is also passed to cards as a reactive prop: reading
  // window.location.search while rendering leaves memoized card links stale
  // for new-tab/middle-click after a filter or sort change.
  const listQuery = useMemo(() => {
    if (typeof window === 'undefined') return ''
    // Update the current query instead of rebuilding it: `tab`, `dPage` and
    // any other page-level param this hook does not own must survive a filter
    // change. Keys this hook owns are deleted when they become empty.
    const params = new URLSearchParams(window.location.search)
    for (const [key, value] of Object.entries({ ...filterState, compare })) {
      if (value === undefined || value === null || value === '') {
        params.delete(key)
        continue
      }
      params.set(key, String(value))
    }
    const query = params.toString()
    return query ? `?${query}` : ''
  }, [filterState, compare])

  useEffect(() => {
    const next = `${window.location.pathname}${listQuery}`
    if (next !== `${window.location.pathname}${window.location.search}`) {
      window.history.replaceState(
        window.history.state,
        '',
        next + window.location.hash
      )
      appliedQuery.current = window.location.search
    }
  }, [listQuery])

  const searchInput = filterState.search || ''
  const debouncedSearchInput = useDebounce(searchInput, 200)
  const sortBy = filterState.sort || SORT_OPTIONS.DEFAULT
  const vendorFilter = filterState.vendor || FILTER_ALL
  const groupFilter = filterState.group || FILTER_ALL
  const quotaTypeFilter = filterState.quotaType || QUOTA_TYPES.ALL
  const endpointTypeFilter = filterState.endpointType || ENDPOINT_TYPES.ALL
  const tagFilter = filterState.tag || FILTER_ALL
  const licenseFilter = filterState.license || FILTER_ALL
  const kindFilter = filterState.kind || FILTER_ALL
  const priceBandFilter = filterState.price || FILTER_ALL
  const contextBandFilter = filterState.ctx || FILTER_ALL
  const tokenUnit: TokenUnit =
    filterState.tokenUnit === 'K' ? 'K' : DEFAULT_TOKEN_UNIT
  const viewMode = normalizeViewMode(filterState.view)
  const showRechargePrice = filterState.rechargePrice === true

  const updateFilters = useCallback((updates: Partial<FilterState>) => {
    setFilterState((prev) => {
      // Keep empty keys so the URL effect can remove stale values.
      return { ...prev, page: undefined, ...updates }
    })
  }, [])

  const setSearchInput = useCallback(
    (v: string) => updateFilters({ search: v || undefined }),
    [updateFilters]
  )
  const setSortBy = useCallback(
    (v: string) =>
      updateFilters({ sort: v === SORT_OPTIONS.DEFAULT ? undefined : v }),
    [updateFilters]
  )
  const setVendorFilter = useCallback(
    (v: string) => updateFilters({ vendor: v === FILTER_ALL ? undefined : v }),
    [updateFilters]
  )
  const setGroupFilter = useCallback(
    (v: string) => updateFilters({ group: v === FILTER_ALL ? undefined : v }),
    [updateFilters]
  )
  const setQuotaTypeFilter = useCallback(
    (v: string) =>
      updateFilters({ quotaType: v === QUOTA_TYPES.ALL ? undefined : v }),
    [updateFilters]
  )
  const setEndpointTypeFilter = useCallback(
    (v: string) =>
      updateFilters({
        endpointType: v === ENDPOINT_TYPES.ALL ? undefined : v,
      }),
    [updateFilters]
  )
  const setTagFilter = useCallback(
    (v: string) => updateFilters({ tag: v === FILTER_ALL ? undefined : v }),
    [updateFilters]
  )
  const setLicenseFilter = useCallback(
    (v: string) => updateFilters({ license: v === FILTER_ALL ? undefined : v }),
    [updateFilters]
  )
  const setKindFilter = useCallback(
    (v: string) => updateFilters({ kind: v === FILTER_ALL ? undefined : v }),
    [updateFilters]
  )
  const setPriceBandFilter = useCallback(
    (v: string) => updateFilters({ price: v === FILTER_ALL ? undefined : v }),
    [updateFilters]
  )
  const setContextBandFilter = useCallback(
    (v: string) => updateFilters({ ctx: v === FILTER_ALL ? undefined : v }),
    [updateFilters]
  )
  const setTokenUnit = useCallback(
    (v: TokenUnit) =>
      updateFilters({ tokenUnit: v === DEFAULT_TOKEN_UNIT ? undefined : v }),
    [updateFilters]
  )
  const setViewMode = useCallback(
    (v: ViewMode) =>
      updateFilters({ view: v === VIEW_MODES.CARD ? undefined : v }),
    [updateFilters]
  )
  const setShowRechargePrice = useCallback(
    (v: boolean) => updateFilters({ rechargePrice: v || undefined }),
    [updateFilters]
  )

  const availableTags = useMemo(() => {
    if (!models || models.length === 0) return []
    return extractAllTags(models)
  }, [models])

  const filteredModels = useMemo(() => {
    if (!models || models.length === 0) return []

    return filterAndSortModels(models, {
      search: debouncedSearchInput,
      vendor: vendorFilter,
      group: groupFilter,
      quotaType: quotaTypeFilter,
      endpointType: endpointTypeFilter,
      tag: tagFilter,
      license: licenseFilter === FILTER_ALL ? undefined : licenseFilter,
      kind: kindFilter === FILTER_ALL ? undefined : kindFilter,
      priceBand: priceBandFilter === FILTER_ALL ? undefined : priceBandFilter,
      contextBand:
        contextBandFilter === FILTER_ALL ? undefined : contextBandFilter,
      sortBy,
      capabilityLabels,
      endpointLabels,
      endpointMap,
      now: billingTime === undefined ? undefined : new Date(billingTime),
      modalityLabels,
      licenseLabels,
      kindLabels,
      outputModalities: modalitySelection.output,
      inputModalities: modalitySelection.input,
      capabilities: modalitySelection.capabilities,
      scene: sceneMatch,
      modelOrder,
    })
  }, [
    models,
    modelOrder,
    debouncedSearchInput,
    vendorFilter,
    groupFilter,
    quotaTypeFilter,
    endpointTypeFilter,
    tagFilter,
    licenseFilter,
    kindFilter,
    priceBandFilter,
    contextBandFilter,
    sortBy,
    capabilityLabels,
    endpointLabels,
    endpointMap,
    billingTime,
    modalityLabels,
    licenseLabels,
    kindLabels,
    modalitySelection,
    sceneMatch,
  ])

  const facetCount =
    modalitySelection.output.length +
    modalitySelection.input.length +
    modalitySelection.capabilities.length

  const hasActiveFilters = useMemo(
    () =>
      vendorFilter !== FILTER_ALL ||
      groupFilter !== FILTER_ALL ||
      quotaTypeFilter !== QUOTA_TYPES.ALL ||
      endpointTypeFilter !== ENDPOINT_TYPES.ALL ||
      tagFilter !== FILTER_ALL ||
      licenseFilter !== FILTER_ALL ||
      kindFilter !== FILTER_ALL ||
      priceBandFilter !== FILTER_ALL ||
      contextBandFilter !== FILTER_ALL ||
      facetCount > 0 ||
      // 场景也是筛选：只切了「写代码」没选分面时，重置也该能点。
      activeScene !== 'all',
    [
      vendorFilter,
      groupFilter,
      quotaTypeFilter,
      endpointTypeFilter,
      tagFilter,
      licenseFilter,
      kindFilter,
      priceBandFilter,
      contextBandFilter,
      facetCount,
      activeScene,
    ]
  )

  const activeFilterCount = useMemo(
    () =>
      (vendorFilter !== FILTER_ALL ? 1 : 0) +
      (groupFilter !== FILTER_ALL ? 1 : 0) +
      (quotaTypeFilter !== QUOTA_TYPES.ALL ? 1 : 0) +
      (endpointTypeFilter !== ENDPOINT_TYPES.ALL ? 1 : 0) +
      (tagFilter !== FILTER_ALL ? 1 : 0) +
      (licenseFilter !== FILTER_ALL ? 1 : 0) +
      (kindFilter !== FILTER_ALL ? 1 : 0) +
      (priceBandFilter !== FILTER_ALL ? 1 : 0) +
      (contextBandFilter !== FILTER_ALL ? 1 : 0) +
      facetCount,
    [
      vendorFilter,
      groupFilter,
      quotaTypeFilter,
      endpointTypeFilter,
      tagFilter,
      licenseFilter,
      kindFilter,
      priceBandFilter,
      contextBandFilter,
      facetCount,
    ]
  )

  const toggleCompare = useCallback(
    (modelName: string) => {
      const selected = compareSelected.includes(modelName)
      if (!selected && compareSelected.length >= COMPARE_LIMIT) {
        toast.error(
          t('You can compare up to {{limit}} models.', { limit: COMPARE_LIMIT })
        )
        return
      }
      const next = selected
        ? compareSelected.filter((name) => name !== modelName)
        : [...compareSelected, modelName]
      setFilterState((prev) => ({
        ...prev,
        compare: next.join(',') || undefined,
      }))
    },
    [compareSelected, t]
  )

  const clearCompare = useCallback(
    () => setFilterState((prev) => ({ ...prev, compare: undefined })),
    []
  )

  const toggleModality = useCallback(
    (kind: ModalityFacetKind, value: string) => {
      const current = modalitySelection[kind]
      const next = current.includes(value)
        ? current.filter((item) => item !== value)
        : [...current, value]
      updateFilters({ [FACET_KEYS[kind]]: next.join(',') || undefined })
    },
    [modalitySelection, updateFilters]
  )

  const clearModality = useCallback(
    (kind: ModalityFacetKind, values?: string[]) => {
      const remaining = values
        ? modalitySelection[kind].filter((value) => !values.includes(value))
        : []
      updateFilters({ [FACET_KEYS[kind]]: remaining.join(',') || undefined })
    },
    [modalitySelection, updateFilters]
  )

  const setActiveScene = useCallback(
    (scene: PlazaSceneId) =>
      updateFilters({ scene: scene === 'all' ? undefined : scene }),
    [updateFilters]
  )

  const clearFilters = useCallback(() => {
    updateFilters({
      vendor: undefined,
      group: undefined,
      quotaType: undefined,
      endpointType: undefined,
      tag: undefined,
      license: undefined,
      kind: undefined,
      price: undefined,
      ctx: undefined,
      scene: undefined,
      out: undefined,
      in: undefined,
      caps: undefined,
    })
  }, [updateFilters])

  const clearSearch = useCallback(() => {
    updateFilters({ search: undefined })
  }, [updateFilters])

  const setPage = useCallback(
    (value: number) => updateFilters({ page: value > 1 ? value : undefined }),
    [updateFilters]
  )

  return {
    searchInput,
    compareSelected,
    comparedModels,
    toggleCompare,
    clearCompare,
    modalitySelection,
    activeScene,
    setActiveScene,
    toggleModality,
    clearModality,
    sortBy,
    listQuery,
    vendorFilter,
    groupFilter,
    quotaTypeFilter,
    endpointTypeFilter,
    tagFilter,
    licenseFilter,
    kindFilter,
    priceBandFilter,
    contextBandFilter,
    tokenUnit,
    viewMode,
    page: filterState.page ?? 1,
    setPage,
    pageSize: filterState.pageSize ?? DEFAULT_PRICING_PAGE_SIZE,
    setPageSize: (value: number) =>
      updateFilters({
        pageSize: pricingSearchSchema.shape.pageSize.parse(value),
      }),
    showRechargePrice,
    setSearchInput,
    setSortBy,
    setVendorFilter,
    setGroupFilter,
    setQuotaTypeFilter,
    setEndpointTypeFilter,
    setTagFilter,
    setLicenseFilter,
    setKindFilter,
    setPriceBandFilter,
    setContextBandFilter,
    setTokenUnit,
    setViewMode,
    setShowRechargePrice,
    filteredModels,
    hasActiveFilters,
    activeFilterCount,
    availableTags,
    clearFilters,
    clearSearch,
  }
}
// APIDUO:plaza:END
