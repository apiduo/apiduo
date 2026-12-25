// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import {
  AudioLines,
  ChevronDown,
  FileText,
  Image as ImageIcon,
  RotateCcw,
  SlidersHorizontal,
  Type,
  Video,
} from 'lucide-react'
import { memo, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

import {
  ENDPOINT_TYPES,
  FILTER_ALL,
  QUOTA_TYPES,
  getEndpointTypeLabels,
  getQuotaTypeLabels,
} from '../constants'
import { usePricingTime } from '../hooks/use-billing-time'
import {
  CAPABILITY_LABEL,
  MODALITY_LABEL,
  isProtocolCapability,
} from '../lib/catalog'
import { formatFold, usesFoldNotation } from '../lib/discount-format'
import {
  getModelQuotaType,
  getPriceBand,
  parseTags,
  splitFilterValues,
} from '../lib/filters'
import type {
  FacetCount,
  ModalityFacetKind,
  ModalityFacetSelection,
} from '../lib/plaza'
import type {
  Modality,
  ModelCapability,
  PricingModel,
  PricingVendor,
} from '../types'

export type { ModalityFacetKind, ModalityFacetSelection }

export type ModalityFacetProps = {
  /** Facet values with their catalog-wide counts; absent hides the sections. */
  modalityFacets?: Record<ModalityFacetKind, FacetCount[]>
  modalitySelection?: ModalityFacetSelection
  onModalityToggle?: (kind: ModalityFacetKind, value: string) => void
  onModalityClear?: (kind: ModalityFacetKind, values?: string[]) => void
}

type FilterOption = {
  value: string
  label: string
  count?: number
  suffix?: string
  icon?: ReactNode
}

type FilterSectionProps = {
  title: string
  value?: string
  values?: string[]
  options: FilterOption[]
  /**
   * Multi-select. A chip toggles instead of replacing, and the value handed to
   * onChange stays a comma-separated string so the URL and the state keep one
   * shape. "All" clears the group.
   */
  multi?: boolean
  /** Modality facets arrive pre-filtered; never hide them as "empty". */
  alwaysShow?: boolean
  onChange: (value: string) => void
  onReset?: () => void
  resetDisabled?: boolean
}

export interface PricingSidebarProps extends ModalityFacetProps {
  quotaTypeFilter: string
  endpointTypeFilter: string
  vendorFilter: string
  groupFilter: string
  tagFilter: string
  /** License facet (open/closed), comma-separated. */
  licenseFilter: string
  /** Kind facet (model/tool/file), comma-separated. */
  kindFilter: string
  /** Price band (free/low/medium/high). */
  priceBandFilter: string
  /** Context band (short/medium/long/ultra). */
  contextBandFilter: string
  onQuotaTypeChange: (value: string) => void
  onEndpointTypeChange: (value: string) => void
  onVendorChange: (value: string) => void
  onGroupChange: (value: string) => void
  onTagChange: (value: string) => void
  onLicenseChange: (value: string) => void
  onKindChange: (value: string) => void
  onPriceBandChange: (value: string) => void
  onContextBandChange: (value: string) => void
  vendors: PricingVendor[]
  groups: string[]
  groupRatios?: Record<string, number>
  tags: string[]
  models: PricingModel[]
  hasActiveFilters: boolean
  onClearFilters: () => void
  /**
   * The plaza renders the billing group above the list, because switching it
   * re-prices every card instead of hiding rows. Console callers keep the rail
   * entry, so this defaults to on.
   */
  showGroups?: boolean
  className?: string
}

function formatGroupRatio(
  ratio: number | undefined,
  fold?: (ratio: number) => string
): string | undefined {
  if (ratio == null) return undefined
  // 中文语境下低于 1 的组倍率直接写「折」：折扣由倍率算出，不靠手写描述。
  if (fold && ratio > 0 && ratio < 1 - 1e-9) return fold(ratio)
  const formatted = Number.isInteger(ratio)
    ? ratio.toString()
    : ratio.toFixed(3).replace(/0+$/, '').replace(/\.$/, '')
  return `x${formatted}`
}

function FilterChip(props: {
  option: FilterOption
  active: boolean
  onClick: () => void
}) {
  return (
    <Button
      type='button'
      variant={props.active ? 'secondary' : 'ghost'}
      size='sm'
      onClick={props.onClick}
      aria-pressed={props.active}
      className={cn(
        'h-7 max-w-full justify-start gap-1.5 rounded-md px-2 text-[12.5px] font-normal aria-pressed:bg-indigo-50 aria-pressed:text-indigo-700 dark:aria-pressed:bg-indigo-400/15 dark:aria-pressed:text-indigo-200 min-[1700px]:h-8 min-[1700px]:text-[max(var(--text-xs),0.84375rem)]',
        props.active ? 'text-foreground' : 'text-muted-foreground'
      )}
      title={props.option.label}
    >
      {props.option.icon && (
        <span className='shrink-0 opacity-70'>{props.option.icon}</span>
      )}
      <span className='truncate'>{props.option.label}</span>
      {(props.option.suffix || props.option.count != null) && (
        <span
          className={cn(
            'ml-auto rounded px-1 text-[11px] tabular-nums min-[1700px]:text-[max(var(--text-xs),0.75rem)]',
            props.active
              ? 'bg-foreground/10 text-foreground'
              : 'text-muted-foreground'
          )}
        >
          {props.option.suffix ?? props.option.count}
        </span>
      )}
    </Button>
  )
}

function FilterSection(props: FilterSectionProps) {
  const { t } = useTranslation()
  const selected = useMemo(() => {
    if (!props.multi && !props.values) return []
    const source =
      props.values ??
      (props.value && props.value !== FILTER_ALL
        ? splitFilterValues(props.value)
        : [])
    return source.filter((value) => value !== FILTER_ALL)
  }, [props.multi, props.values, props.value])

  const isActive = (value: string) => {
    if (props.multi || props.values) {
      return value === FILTER_ALL
        ? selected.length === 0
        : selected.includes(value)
    }
    return props.value === value
  }

  const handleChange = (value: string) => {
    if (!props.multi) {
      props.onChange(value)
      return
    }
    if (value === FILTER_ALL) {
      props.onChange(FILTER_ALL)
      return
    }
    const next = selected.includes(value)
      ? selected.filter((item) => item !== value)
      : [...selected, value]
    // Empty selection is spelled as "all", which the caller turns back into
    // "no param": a link with `?vendor=all` would be noise.
    props.onChange(next.length > 0 ? next.join(',') : FILTER_ALL)
  }

  // Zero-count values are noise ("Free models 0" under a catalog with none).
  // Drop them, and drop the whole group when nothing but "All" is left — a
  // header plus a single chip filters nothing. A selected value survives at
  // zero so it can still be cleared.
  const visibleOptions = props.options.filter((option) => {
    if (option.value === FILTER_ALL) return true
    // No count means "not countable here" (groups carry a ratio instead).
    if (option.count === undefined || option.count > 0) return true
    return selected.includes(option.value) || props.value === option.value
  })
  if (!props.alwaysShow && visibleOptions.length <= 1) return null

  return (
    <Collapsible
      defaultOpen
      className='border-border/60 border-b py-1 last:border-b-0'
    >
      <div className='flex items-center justify-between gap-2'>
        <CollapsibleTrigger className='group hover:bg-muted/40 -mx-1.5 flex flex-1 items-center justify-between rounded-lg px-1.5 py-2 text-left transition-colors'>
          <span className='text-foreground text-[12.5px] font-semibold min-[1700px]:text-[max(var(--text-xs),0.84375rem)]'>
            {props.title}
          </span>
          <ChevronDown className='text-muted-foreground/60 size-3.5 transition-transform group-data-[panel-open]:rotate-180' />
        </CollapsibleTrigger>
        {props.onReset && (
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={props.onReset}
            disabled={props.resetDisabled}
            className='text-muted-foreground h-6 px-1 text-[11px] min-[1700px]:text-[max(var(--text-xs),0.75rem)]'
          >
            {t('Reset')}
          </Button>
        )}
      </div>
      <CollapsibleContent>
        <div className='flex flex-col gap-0.5 pb-2'>
          {visibleOptions.map((option) => (
            <FilterChip
              key={option.value}
              option={option}
              active={isActive(option.value)}
              onClick={() => handleChange(option.value)}
            />
          ))}
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}

const MODALITY_ICON: Record<Modality, ReactNode> = {
  text: <Type className='size-3.5' />,
  image: <ImageIcon className='size-3.5' />,
  audio: <AudioLines className='size-3.5' />,
  video: <Video className='size-3.5' />,
  file: <FileText className='size-3.5' />,
}

export const PricingSidebar = memo(function PricingSidebar(
  props: PricingSidebarProps
) {
  const { t, i18n } = useTranslation()
  const showFold = usesFoldNotation(i18n.resolvedLanguage || i18n.language)
  const groupFold = (ratio: number) =>
    t('{{fold}} fold', { fold: formatFold(ratio) })
  const billingTime = usePricingTime(props.models)
  const counts = useMemo(() => {
    const now = billingTime === undefined ? undefined : new Date(billingTime)
    const vendors = new Map<string, number>()
    const tags = new Map<string, number>()
    const endpoints = new Map<string, number>()
    const quotas = { token: 0, request: 0, task: 0 }
    const licenses = { open: 0, closed: 0 }
    const kinds = { model: 0, tool: 0, file: 0 }
    const priceBands = { all: 0, free: 0, low: 0, medium: 0, high: 0 }
    const contextBands = { short: 0, medium: 0, long: 0, ultra: 0 }
    for (const model of props.models) {
      if (model.vendor_name) {
        vendors.set(
          model.vendor_name,
          (vendors.get(model.vendor_name) ?? 0) + 1
        )
      }
      for (const tag of new Set(
        parseTags(model.tags).map((tag) => tag.toLowerCase())
      )) {
        tags.set(tag, (tags.get(tag) ?? 0) + 1)
      }
      for (const endpoint of new Set(model.supported_endpoint_types ?? [])) {
        endpoints.set(endpoint, (endpoints.get(endpoint) ?? 0) + 1)
      }
      const quotaType = getModelQuotaType(model)
      if (quotaType) quotas[quotaType]++
      if (model.license === 'open' || model.license === 'closed') {
        licenses[model.license]++
      }
      const kind = model.kind ?? 'model'
      if (kind === 'model' || kind === 'tool' || kind === 'file') {
        kinds[kind]++
      }
      // Same bands the filter uses; counting them here keeps the chip count
      // and the result count from drifting.
      if (
        props.groupFilter === FILTER_ALL ||
        model.enable_groups?.includes(props.groupFilter)
      ) {
        priceBands.all++
        const band = getPriceBand(model, props.groupFilter, now)
        if (band) priceBands[band]++
      }
      const context = model.context_length ?? 0
      if (context > 0) {
        if (context <= 8_000) contextBands.short++
        else if (context <= 32_000) contextBands.medium++
        else if (context < 128_000) contextBands.long++
        else contextBands.ultra++
      }
    }
    return {
      vendors,
      tags,
      endpoints,
      quotas,
      licenses,
      kinds,
      priceBands,
      contextBands,
    }
  }, [props.models, props.groupFilter, billingTime])
  const quotaTypeLabels = getQuotaTypeLabels(t)
  const endpointTypeLabels = getEndpointTypeLabels(t)

  const vendorOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Vendors'),
      count: props.models.length,
    },
    ...props.vendors
      .map((vendor) => ({
        value: vendor.name,
        label: vendor.name,
        count: counts.vendors.get(vendor.name) ?? 0,
        icon: vendor.icon ? getLobeIcon(vendor.icon, 14) : undefined,
      }))
      .filter((vendor) => vendor.count > 0),
  ]

  const groupOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Groups'),
    },
    ...props.groups.map((group) => ({
      value: group,
      label: group,
      suffix: formatGroupRatio(
        props.groupRatios?.[group],
        showFold ? groupFold : undefined
      ),
    })),
  ]

  const quotaOptions: FilterOption[] = [
    {
      value: QUOTA_TYPES.ALL,
      label: quotaTypeLabels[QUOTA_TYPES.ALL],
      count: props.models.length,
    },
    {
      value: QUOTA_TYPES.TOKEN,
      label: quotaTypeLabels[QUOTA_TYPES.TOKEN],
      count: counts.quotas.token,
    },
    {
      value: QUOTA_TYPES.REQUEST,
      label: quotaTypeLabels[QUOTA_TYPES.REQUEST],
      count: counts.quotas.request,
    },
    {
      value: QUOTA_TYPES.TASK,
      label: quotaTypeLabels[QUOTA_TYPES.TASK],
      count: counts.quotas.task,
    },
  ]

  const tagOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Tags'),
      count: props.models.length,
    },
    ...props.tags.map((tag) => ({
      value: tag,
      label: tag,
      count: counts.tags.get(tag.toLowerCase()) ?? 0,
    })),
  ]

  const licenseOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All'),
      count: props.models.length,
    },
    {
      value: 'open',
      label: t('Open weights'),
      count: counts.licenses.open,
    },
    {
      value: 'closed',
      label: t('Closed weights'),
      count: counts.licenses.closed,
    },
  ]

  const kindOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All'),
      count: props.models.length,
    },
    { value: 'model', label: t('Model'), count: counts.kinds.model },
    { value: 'tool', label: t('Tools'), count: counts.kinds.tool },
    { value: 'file', label: t('File'), count: counts.kinds.file },
  ]

  const priceBandOptions: FilterOption[] = [
    { value: FILTER_ALL, label: t('All'), count: counts.priceBands.all },
    { value: 'free', label: t('Free models'), count: counts.priceBands.free },
    {
      value: 'low',
      label: t('Cheap (≤$1/M)'),
      count: counts.priceBands.low,
    },
    {
      value: 'medium',
      label: t('Mid-price ($1–$10/M)'),
      count: counts.priceBands.medium,
    },
    {
      value: 'high',
      label: t('Expensive (≥$10/M)'),
      count: counts.priceBands.high,
    },
  ]

  const contextBandOptions: FilterOption[] = [
    { value: FILTER_ALL, label: t('All'), count: props.models.length },
    {
      value: 'short',
      label: t('Short (≤8K)'),
      count: counts.contextBands.short,
    },
    {
      value: 'medium',
      label: t('Medium (8K–32K)'),
      count: counts.contextBands.medium,
    },
    {
      value: 'long',
      label: t('Long (32K–128K)'),
      count: counts.contextBands.long,
    },
    {
      value: 'ultra',
      label: t('Ultra (≥128K)'),
      count: counts.contextBands.ultra,
    },
  ]

  const endpointOptions: FilterOption[] = [
    {
      value: ENDPOINT_TYPES.ALL,
      label: endpointTypeLabels[ENDPOINT_TYPES.ALL],
      count: props.models.length,
    },
    ...Object.entries(endpointTypeLabels)
      .filter(([value]) => value !== ENDPOINT_TYPES.ALL)
      .map(([value, label]) => ({
        value,
        label,
        count: counts.endpoints.get(value) ?? 0,
      })),
  ]

  // Modality and capability sections only exist when the catalog carries
  // metadata; an empty facet list would render a header with nothing under it.
  const modalitySections: {
    /** React key；能力与协议两段共用 kind='capabilities'，所以 key 不能只靠 kind。 */
    id: string
    kind: ModalityFacetKind
    title: string
    options: FilterOption[]
  }[] = []
  if (props.modalityFacets) {
    const output = props.modalityFacets.output
    const input = props.modalityFacets.input
    const capabilities = props.modalityFacets.capabilities
    if (output.length > 0) {
      modalitySections.push({
        id: 'output',
        kind: 'output',
        title: t('Output modality'),
        options: output.map((facet) => ({
          value: facet.value,
          label: t(MODALITY_LABEL[facet.value as Modality] ?? facet.value),
          count: facet.count,
          icon: MODALITY_ICON[facet.value as Modality],
        })),
      })
    }
    if (input.length > 0) {
      modalitySections.push({
        id: 'input',
        kind: 'input',
        title: t('Input modality'),
        options: input.map((facet) => ({
          value: facet.value,
          label: t(MODALITY_LABEL[facet.value as Modality] ?? facet.value),
          count: facet.count,
          icon: MODALITY_ICON[facet.value as Modality],
        })),
      })
    }
    // 模型能力与调用协议分两段：`streaming` 这类是请求参数层面的契约，
    // 和「视觉」「推理」混在一组会让恒真的项占满首屏（45/49 都声明流式）。
    const toOption = (facet: FacetCount): FilterOption => ({
      value: facet.value,
      label: t(CAPABILITY_LABEL[facet.value as ModelCapability] ?? facet.value),
      count: facet.count,
    })
    const modelCapabilities = capabilities.filter(
      (facet) => !isProtocolCapability(facet.value)
    )
    const protocolCapabilities = capabilities.filter((facet) =>
      isProtocolCapability(facet.value)
    )
    if (modelCapabilities.length > 0) {
      modalitySections.push({
        id: 'capabilities',
        kind: 'capabilities',
        title: t('Capabilities'),
        options: modelCapabilities.map(toOption),
      })
    }
    if (protocolCapabilities.length > 0) {
      modalitySections.push({
        id: 'protocol',
        kind: 'capabilities',
        title: t('Call protocol'),
        options: protocolCapabilities.map(toOption),
      })
    }
  }

  const catalogFilters = new Map(
    modalitySections.map((section) => {
      const selected = (props.modalitySelection?.[section.kind] ?? []).filter(
        (value) => section.options.some((option) => option.value === value)
      )
      const reset = () => props.onModalityClear?.(section.kind, selected)
      return [
        section.id,
        <FilterSection
          key={section.id}
          title={section.title}
          alwaysShow
          values={selected}
          options={[{ value: FILTER_ALL, label: t('All') }, ...section.options]}
          onChange={(value) =>
            value === FILTER_ALL
              ? reset()
              : props.onModalityToggle?.(section.kind, value)
          }
          onReset={reset}
          resetDisabled={selected.length === 0}
        />,
      ] as const
    })
  )

  return (
    <aside className={cn('flex flex-col', props.className)}>
      <div className='mb-1 flex items-center justify-between gap-2'>
        <h2 className='text-foreground flex items-center gap-1.5 text-sm font-semibold min-[1700px]:text-[max(var(--text-sm),0.9375rem)]'>
          <SlidersHorizontal
            aria-hidden='true'
            className='size-3.5 text-indigo-600 dark:text-indigo-300'
          />
          {t('Filter')}
        </h2>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={props.onClearFilters}
          disabled={!props.hasActiveFilters}
          className='text-muted-foreground h-6 gap-1 px-1 text-[11px] min-[1700px]:text-[max(var(--text-xs),0.75rem)]'
        >
          <RotateCcw className='size-3' />
          {t('Reset')}
        </Button>
      </div>

      <div>
        {/* 多选组：任选其一命中即可（OR），组与组之间仍是 AND。 */}
        <FilterSection
          title={t('Vendor')}
          multi
          value={props.vendorFilter}
          values={splitFilterValues(props.vendorFilter)}
          options={vendorOptions}
          onChange={props.onVendorChange}
        />
        {catalogFilters.get('output')}
        {catalogFilters.get('input')}
        {catalogFilters.get('capabilities')}
        <FilterSection
          title={t('Price range')}
          value={props.priceBandFilter}
          options={priceBandOptions}
          onChange={props.onPriceBandChange}
        />
        <FilterSection
          title={t('Context length')}
          value={props.contextBandFilter}
          options={contextBandOptions}
          onChange={props.onContextBandChange}
        />
        <FilterSection
          title={t('Endpoint Type')}
          multi
          value={props.endpointTypeFilter}
          values={splitFilterValues(props.endpointTypeFilter)}
          options={endpointOptions}
          onChange={props.onEndpointTypeChange}
        />
        {catalogFilters.get('protocol')}
        <FilterSection
          title={t('Pricing Type')}
          multi
          value={props.quotaTypeFilter}
          values={splitFilterValues(props.quotaTypeFilter)}
          options={quotaOptions}
          onChange={props.onQuotaTypeChange}
        />
        {props.showGroups !== false && (
          <FilterSection
            title={t('Groups')}
            value={props.groupFilter}
            options={groupOptions}
            onChange={props.onGroupChange}
          />
        )}
        <FilterSection
          title={t('Type')}
          multi
          value={props.kindFilter}
          values={splitFilterValues(props.kindFilter)}
          options={kindOptions}
          onChange={props.onKindChange}
        />
        <FilterSection
          title={t('Model Tags')}
          multi
          value={props.tagFilter}
          values={splitFilterValues(props.tagFilter)}
          options={tagOptions}
          onChange={props.onTagChange}
        />
        <FilterSection
          title={t('License')}
          multi
          value={props.licenseFilter}
          values={splitFilterValues(props.licenseFilter)}
          options={licenseOptions}
          onChange={props.onLicenseChange}
        />
      </div>
    </aside>
  )
})
// APIDUO:plaza:END
