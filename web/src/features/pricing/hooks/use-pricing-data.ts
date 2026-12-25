// APIDUO:plaza:BEGIN
import { queryOptions, useQuery } from '@tanstack/react-query'
// APIDUO:plaza:END
// APIDUO:model-lifecycle:BEGIN
import { useEffect, useMemo, useState } from 'react'
// APIDUO:model-lifecycle:END

// APIDUO:plaza:BEGIN
import { useStatus } from '@/hooks/use-status'
import { takeBootJson } from '@/lib/boot-prefetch'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getModelCatalog, getModelUsage, getPricing } from '../api'
// APIDUO:plaza:END
// APIDUO:async-usage:BEGIN
import { resolveUsageSchema } from '../lib/async-usage'
// APIDUO:async-usage:END
// APIDUO:model-lifecycle:BEGIN
import { promoRemaining } from '../lib/plaza'
import type { ModelCatalogResponse, PricingData } from '../types'
// APIDUO:model-lifecycle:END

// APIDUO:plaza:BEGIN
export function pricingQueryKey(
  sid = useAuthStore.getState().auth.session?.sid ?? 'anonymous'
) {
  return ['pricing', sid] as const
}

export function pricingQueryOptions(sid?: string) {
  const querySid =
    sid ?? useAuthStore.getState().auth.session?.sid ?? 'anonymous'
  return queryOptions({
    queryKey: pricingQueryKey(querySid),
    queryFn: async () => {
      if (querySid === 'anonymous') {
        const bootBody = await takeBootJson('pricing')
        if (bootBody) return requireServerSuccess(bootBody) as PricingData
      }
      return requireServerSuccess(await getPricing())
    },
    meta: { errorPage: false },
    staleTime: 5 * 60 * 1000,
  })
}

export function modelCatalogQueryOptions(sid?: string) {
  const querySid =
    sid ?? useAuthStore.getState().auth.session?.sid ?? 'anonymous'
  return queryOptions({
    queryKey: ['model-catalog', querySid],
    queryFn: async () => {
      if (querySid === 'anonymous') {
        const bootBody = await takeBootJson('catalog')
        if (bootBody) {
          return requireServerSuccess(bootBody) as ModelCatalogResponse
        }
      }
      return requireServerSuccess(await getModelCatalog())
    },
    staleTime: 5 * 60 * 1000,
    retry: false,
    // 目录挂了只降级，不接管整页；否则一个增强接口 500 会让用户看不到价格。
    meta: { errorToast: false, errorPage: false },
  })
}

export function usePricingData(enabled = true, { includeUsage = true } = {}) {
  const { status } = useStatus()
  // APIDUO:plaza:END
  // APIDUO:plaza:BEGIN
  const sid = useAuthStore((state) => state.auth.session?.sid ?? 'anonymous')
  // APIDUO:plaza:END

  // APIDUO:model-lifecycle:BEGIN
  const { data, dataUpdatedAt, isLoading, error, refetch } = useQuery({
    // APIDUO:model-lifecycle:END
    // APIDUO:plaza:BEGIN
    ...pricingQueryOptions(sid),
    // APIDUO:plaza:END
    // APIDUO:plaza:BEGIN
    enabled,
  })
  // APIDUO:plaza:END

  // APIDUO:plaza:BEGIN
  // The catalog is an enhancement, not a dependency: a disabled square or a
  // failing metadata table must not blank the pricing page. Failures fall back
  // to the fields pricing already carries.
  const {
    data: catalog,
    dataUpdatedAt: catalogUpdatedAt,
    isPending: catalogPending,
    isError: catalogFailed,
  } = useQuery({
    ...modelCatalogQueryOptions(sid),
    enabled,
  })
  // 热度是可选的：日志库为空或聚合失败时，页面照常按默认排序，只是没有「按热度」。
  const { data: usageData } = useQuery({
    queryKey: ['model-usage', sid],
    queryFn: async () => requireServerSuccess(await getModelUsage()).data,
    staleTime: 10 * 60 * 1000,
    enabled: enabled && includeUsage,
    retry: false,
    meta: { errorToast: false, errorPage: false },
  })
  const usage = includeUsage ? usageData : undefined
  // APIDUO:plaza:END

  // Ensure rates never reach zero to prevent division errors
  const priceRate = useMemo(
    () => Math.max((status?.price as number) ?? 1, 0.001),
    [status?.price]
  )
  const usdExchangeRate = useMemo(
    () => Math.max((status?.usd_exchange_rate as number) ?? priceRate, 0.001),
    [status?.usd_exchange_rate, priceRate]
  )

  // APIDUO:model-lifecycle:BEGIN
  const [clock, setClock] = useState(() => Date.now())
  const snapshotNow = data?.now ?? (catalogFailed ? undefined : catalog?.now)
  const receivedAt = data?.now != null ? dataUpdatedAt : catalogUpdatedAt
  const serverNow =
    snapshotNow == null
      ? Math.floor(clock / 1000)
      : snapshotNow + Math.max(0, Math.floor((clock - receivedAt) / 1000))
  // APIDUO:model-lifecycle:END

  const models = useMemo(() => {
    if (!data?.data || !data?.vendors) return []

    const vendorMap = new Map(data.vendors.map((v) => [v.id, v]))
    // APIDUO:plaza:BEGIN
    const usageByName = new Map(
      (Array.isArray(usage?.models) ? usage.models : []).map(
        (row): [string, number] => [row.model_name, row.tokens]
      )
    )
    const usageTotal = usage?.total_tokens ?? 0
    // APIDUO:plaza:END
    // APIDUO:plaza:BEGIN
    // Guard the shape, not just the presence: this response is an enhancement,
    // and a backend that answers with an object instead of an array must
    // degrade to "no metadata" rather than blank the page.
    const catalogEntries = Array.isArray(catalog?.data) ? catalog.data : []
    const catalogMap = new Map(
      catalogEntries.map((entry) => [entry.model_name, entry])
    )

    // Aliases fold into their main model so one upstream model is one card.
    // A fold only happens when both ends are sellable: hiding an alias whose
    // main row is gone would silently drop a model from the plaza.
    const pricedNames = new Set(data.data.map((model) => model.model_name))
    // A fresh catalog is authoritative for alias_of; otherwise (catalog empty,
    // still pending, or its refresh failed) the pricing snapshot carries the
    // same field so folding stays consistent.
    const aliasSource = new Map<string, string>()
    if (catalogEntries.length === 0 || catalogFailed) {
      for (const model of data.data) {
        if (model.alias_of) aliasSource.set(model.model_name, model.alias_of)
      }
    } else {
      for (const entry of catalogEntries) {
        if (entry.alias_of) aliasSource.set(entry.model_name, entry.alias_of)
      }
    }
    const aliasesByMain = new Map<string, string[]>()
    const folded = new Set<string>()
    for (const [aliasName, rawTarget] of aliasSource) {
      const aliasTargetName = rawTarget.trim()
      if (!aliasTargetName || aliasTargetName === aliasName) continue
      if (aliasSource.get(aliasTargetName)?.trim()) continue
      if (!pricedNames.has(aliasName)) continue
      if (!pricedNames.has(aliasTargetName)) continue
      folded.add(aliasName)
      const list = aliasesByMain.get(aliasTargetName) ?? []
      list.push(aliasName)
      aliasesByMain.set(aliasTargetName, list)
    }

    return (
      data.data
        // The catalog is the authority on what is callable; pricing is the price
        // table. A deployment with an empty metadata table keeps the old
        // behaviour (pricing is the list), everything else renders the catalog
        // set — that is what drops channel-list pseudo models like
        // "@files/upload/batch", which have a price row but no endpoint.
        .filter(
          (model) =>
            catalogEntries.length === 0 || catalogMap.has(model.model_name)
        )
        .filter((model) => !folded.has(model.model_name))
        .map((model) => {
          const vendor = model.vendor_id
            ? vendorMap.get(model.vendor_id)
            : undefined
          // Catalog is authoritative for selection fields; pricing stays
          // authoritative for money. Absent metadata leaves the pricing value.
          const meta = catalogMap.get(model.model_name)
          const fallback = catalogFailed ? undefined : meta
          // Omission on a current pricing snapshot means no offer, even if a cached catalog still has one.
          const legacyPricing =
            !model.lifecycle &&
            !model.price &&
            !model.promo &&
            (data.now == null ||
              (catalog?.now != null && catalog.now >= data.now))
          // APIDUO:plaza:END
          // APIDUO:async-usage:BEGIN
          // A type 8001 expression prices tasks from the channel's built-in usage
          // facts and declares no plugin schema. Attach the resolved table here so
          // the card, table, details and breakdown read one source. Badge and
          // filter ignore a built-in table on purpose (see hasTaskUsageSchema).
          const usageSchema = resolveUsageSchema(model)
          // APIDUO:async-usage:END
          // APIDUO:plaza:BEGIN
          return {
            ...model,
            // APIDUO:async-usage:BEGIN
            ...(usageSchema && usageSchema !== model.billing_usage_schema
              ? { billing_usage_schema: usageSchema }
              : {}),
            // APIDUO:async-usage:END
            key: model.model_name,
            vendor_name: vendor?.name,
            vendor_icon: vendor?.icon,
            vendor_description: vendor?.description,
            group_ratio: data.group_ratio,
            // APIDUO:plaza:END
            // APIDUO:discount:BEGIN
            user_discount_ratios: data.user_discount_ratios ?? undefined,
            // APIDUO:discount:END
            // APIDUO:plaza:BEGIN
            description: meta?.description || model.description,
            tags: meta?.tags || model.tags,
            context_length: meta?.context_length ?? model.context_length,
            max_output_tokens:
              meta?.max_output_tokens ?? model.max_output_tokens,
            input_modalities: meta?.input_modalities ?? model.input_modalities,
            output_modalities:
              meta?.output_modalities ?? model.output_modalities,
            capabilities: meta?.capabilities ?? model.capabilities,
            // 目录刷新失败时 TanStack Query 会保留旧 data：此时不能拿旧目录的
            // 排序字段覆盖刚刷新的 pricing 快照。显式 0 与旧接口缺字段也要
            // 区分：前者是运营清零，后者应回退到 pricing 的同名字段。
            sort_order: catalogFailed
              ? model.sort_order
              : (meta?.sort_order ?? model.sort_order),
            listed_at: catalogFailed
              ? model.listed_at
              : (meta?.listed_at ?? model.listed_at),
            alias_of: catalogFailed
              ? model.alias_of
              : (meta?.alias_of ?? model.alias_of),
            catalogToday: catalog?.today,
            serverNow,
            lifecycle: model.lifecycle ?? fallback?.lifecycle,
            promo: legacyPricing ? fallback?.promo : model.promo,
            price: legacyPricing ? fallback?.price : model.price,
            release_date: meta?.release_date ?? model.release_date,
            sunset_date: meta?.sunset_date ?? model.sunset_date,
            supported_endpoint_types: meta?.supported_endpoint_types?.length
              ? meta.supported_endpoint_types
              : model.supported_endpoint_types,
            aliases: aliasesByMain.get(model.model_name) ?? [],
            kind: meta?.kind ?? 'model',
            license: meta?.license,
            usage_tokens: usageByName.get(model.model_name),
            usage_share:
              usageTotal > 0 && usageByName.has(model.model_name)
                ? (usageByName.get(model.model_name) ?? 0) / usageTotal
                : undefined,
          }
        })
    )
  }, [data, catalog, catalogFailed, usage, serverNow])

  // One wake-up for the whole plaza at the next visible countdown change or expiry.
  useEffect(() => {
    if (!enabled) return
    let next = Infinity
    for (const model of models) {
      if (!model.promo) continue
      const left = promoRemaining(model.promo.ends_at, serverNow)
      if (left) next = Math.min(next, left.nextChangeAt)
    }
    if (!Number.isFinite(next)) return
    const offset = snapshotNow == null ? 0 : receivedAt - snapshotNow * 1000
    const refresh = () => setClock(Date.now())
    const timer = setTimeout(
      refresh,
      Math.max(0, next * 1000 + offset - Date.now())
    )
    document.addEventListener('visibilitychange', refresh)
    return () => {
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [enabled, models, serverNow, snapshotNow, receivedAt])
  // APIDUO:plaza:END

  return {
    models,
    // APIDUO:plaza:BEGIN
    // APIDUO:model-lifecycle:BEGIN
    serverNow,
    // APIDUO:model-lifecycle:END
    hasPricingData: data !== undefined,
    catalogSettled: !catalogPending,
    /** 运营自定义的场景片；没配置时是空数组，前端只用内置场景。 */
    catalogScenes: catalog?.scenes ?? [],
    /** 显式展示顺序（含内置场景）；没配过就是空数组。 */
    catalogSceneOrder: catalog?.scene_order ?? [],
    /** 顶部横幅自定义背景图；为空时 hero 用内置极光背景。 */
    plazaBanner: catalog?.plaza_banner,
    /** 隐藏优惠票券与划线标准价（console_setting.plaza_hide_offer_display）。 */
    // 目录接口可降级（retry:false）：catalogFailed 时 TanStack 可能还留着旧目录，
    // 这时以定价快照为准（新值），快照缺字段再退回目录；目录正常时目录是权威。
    hideOfferDisplay:
      (catalogFailed
        ? (data?.plaza_hide_offer_display ?? catalog?.plaza_hide_offer_display)
        : (catalog?.plaza_hide_offer_display ??
          data?.plaza_hide_offer_display)) === true,
    // APIDUO:plaza:END
    vendors: data?.vendors ?? [],
    groupRatio: data?.group_ratio ?? {},
    usableGroup: data?.usable_group ?? {},
    endpointMap: data?.supported_endpoint ?? {},
    autoGroups: data?.auto_groups ?? [],
    modelOrder: data?.model_order,
    isLoading,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  }
}
