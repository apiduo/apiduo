// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import { useNavigate, useSearch } from '@tanstack/react-router'
import { useCallback, useMemo, useState } from 'react'

import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'

import {
  CapabilityMatrix,
  CompareDialog,
  CompareTray,
  EmptyState,
  LoadingSkeleton,
  ModelCardGrid,
  ModelDetailsDrawer,
  PlazaGroupBar,
  PlazaHero,
  PlazaTicker,
  PricingSidebar,
  PricingTable,
  PricingToolbar,
} from './components'
import { EXCLUDED_GROUPS, VIEW_MODES } from './constants'
import { useFilters } from './hooks/use-filters'
import { usePricingData } from './hooks/use-pricing-data'
import {
  NEW_RELEASE_DAYS,
  buildPlazaScenes,
  countFacet,
  isModelKind,
  hasCatalogFacets,
  plazaStats,
  sceneCount,
} from './lib/plaza'
import type { PricingModel } from './types'

/** Stable empty array: `models || []` would hand useMemo a new identity every render. */
const NO_MODELS: PricingModel[] = []

export function Pricing() {
  const navigate = useNavigate()
  // 带类型的搜索参数：直接展开 `prev` 会把 router 的宽泛联合类型带进来。
  const listSearch = useSearch({ from: '/pricing/' })
  const [selectedModelName, setSelectedModelName] = useState<string | null>(
    null
  )

  const {
    models,
    vendors,
    groupRatio,
    usableGroup,
    endpointMap,
    autoGroups,
    isLoading,
    priceRate,
    usdExchangeRate,
    catalogScenes,
    catalogSceneOrder,
  } = usePricingData()

  // 内置场景 + 运营在 console_setting.plaza_scenes 里配的。合并放在这里，
  // 计数、筛选、深链三处读同一份，避免某一处还用常量表。
  const plazaScenes = useMemo(
    () => buildPlazaScenes(catalogScenes, catalogSceneOrder),
    [catalogScenes, catalogSceneOrder]
  )

  const {
    searchInput,
    compareSelected,
    toggleCompare,
    clearCompare,
    modalitySelection,
    activeScene,
    setActiveScene,
    toggleModality,
    clearModality,
    sortBy,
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
    page,
    setPage,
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
  } = useFilters(models || [], plazaScenes)

  const allModels = models ?? NO_MODELS
  const [compareOpen, setCompareOpen] = useState(false)

  const handleModelClick = useCallback((modelName: string) => {
    setSelectedModelName(modelName)
  }, [])

  // 「接入」直接落到详情页的 API tab：卡片上少一次「进详情再切页」。
  const handleOpenApi = useCallback(
    (modelName: string) => {
      void navigate({
        to: '/pricing/$modelId',
        params: { modelId: modelName },
        search: { ...listSearch, tab: 'api' },
      })
    },
    [navigate, listSearch]
  )

  const comparedModels = useMemo(() => {
    const wanted = new Set(compareSelected)
    return allModels.filter((model) => wanted.has(model.model_name))
  }, [allModels, compareSelected])

  const selectedModel = useMemo(
    () =>
      selectedModelName
        ? (models || []).find(
            (model) => model.model_name === selectedModelName
          ) || null
        : null,
    [models, selectedModelName]
  )

  const availableGroups = useMemo(
    () =>
      Object.keys(usableGroup || {}).filter(
        (g) => !EXCLUDED_GROUPS.includes(g)
      ),
    [usableGroup]
  )

  // Facets and headline numbers are counted over the whole catalog, not over
  // the current result set: a facet that shows 0 because another filter is on
  // reads as "no such model" instead of "nothing left after filtering".
  const modalityFacets = useMemo(() => {
    if (!hasCatalogFacets(allModels)) return undefined
    // 搜索、去水印这类工具不是模型：它们没有上下文，也不走 chat 端点，
    // 计进「输入/输出模态」会让「文本 49」这种数字把工具也算进去。
    const modelRows = allModels.filter(isModelKind)
    return {
      output: countFacet(modelRows, (model) => model.output_modalities),
      input: countFacet(modelRows, (model) => model.input_modalities),
      capabilities: countFacet(modelRows, (model) => model.capabilities),
    }
  }, [allModels])

  const scenes = useMemo(
    () =>
      plazaScenes.map((scene) => ({
        id: scene.id,
        label: scene.label,
        translated: scene.translated,
        icon: scene.icon,
        count: sceneCount(allModels, scene),
      })),
    [allModels, plazaScenes]
  )

  const stats = useMemo(
    () => plazaStats(allModels, Object.keys(endpointMap || {}).length),
    [allModels, endpointMap]
  )

  // 条上只放目录自带的事实：发布日期与价格变动，没有数据就整条不显示。
  // 以前只吃发布日期，结果「刚降价 50%」这种最有说服力的信息只在卡片角标里。
  const tickerItems = useMemo(() => {
    const cutoff = Date.now() - NEW_RELEASE_DAYS * 24 * 60 * 60 * 1000
    const releases = allModels
      .filter((model) => {
        if (!model.release_date) return false
        const released = Date.parse(model.release_date)
        return !Number.isNaN(released) && released >= cutoff
      })
      .map((model) => ({
        key: model.model_name,
        date: model.release_date ?? '',
        text: model.vendor_name
          ? `${model.model_name} · ${model.vendor_name}`
          : model.model_name,
        kind: 'release' as const,
      }))

    const drops = allModels
      .filter(
        (model) =>
          (model.price_change_percent ?? 0) < 0 &&
          (model.price_changed_at ?? 0) > 0
      )
      .map((model) => ({
        key: `price-${model.model_name}`,
        date: new Date((model.price_changed_at ?? 0) * 1000)
          .toISOString()
          .slice(0, 10),
        text: `${model.model_name} · ↓${
          Math.abs(Math.round((model.price_change_percent ?? 0) * 100)) > 100
            ? '>100'
            : Math.abs(Math.round((model.price_change_percent ?? 0) * 100))
        }%`,
        kind: 'price' as const,
      }))

    return [...releases, ...drops]
      .sort((a, b) => b.date.localeCompare(a.date))
      .slice(0, 12)
  }, [allModels])

  const handleClearAll = useCallback(() => {
    clearFilters()
    clearSearch()
  }, [clearFilters, clearSearch])

  const renderPricingContent = () => {
    if (filteredModels.length === 0) {
      return (
        <EmptyState
          searchQuery={searchInput}
          hasActiveFilters={hasActiveFilters}
          onClearFilters={handleClearAll}
        />
      )
    }

    // A stale link can still say view=matrix; without capabilities the table
    // would be empty, so fall through to the cards.
    if (viewMode === VIEW_MODES.MATRIX && stats.capabilities > 0) {
      return (
        <CapabilityMatrix
          models={filteredModels}
          onModelClick={handleModelClick}
          activeCapabilities={modalitySelection.capabilities}
          onToggleCapability={(capability) =>
            toggleModality('capabilities', capability)
          }
        />
      )
    }

    if (viewMode === VIEW_MODES.TABLE) {
      return (
        <PricingTable
          models={filteredModels}
          priceRate={priceRate}
          usdExchangeRate={usdExchangeRate}
          tokenUnit={tokenUnit}
          showRechargePrice={showRechargePrice}
          selectedGroup={groupFilter}
          onModelClick={handleModelClick}
          page={page}
          onPageChange={setPage}
        />
      )
    }

    return (
      <ModelCardGrid
        models={filteredModels}
        onModelClick={handleModelClick}
        priceRate={priceRate}
        usdExchangeRate={usdExchangeRate}
        tokenUnit={tokenUnit}
        showRechargePrice={showRechargePrice}
        selectedGroup={groupFilter}
        compareSelected={compareSelected}
        onToggleCompare={toggleCompare}
        page={page}
        onPageChange={setPage}
        onOpenApi={handleOpenApi}
      />
    )
  }

  if (isLoading) {
    return (
      <PublicLayout showMainContainer={false}>
        <div className='mx-auto w-full max-w-[1560px] px-3 pt-16 pb-8 sm:px-6 sm:pt-20 sm:pb-10 xl:px-8'>
          <LoadingSkeleton viewMode={viewMode} />
        </div>
      </PublicLayout>
    )
  }

  return (
    <PublicLayout showMainContainer={false}>
      <div className='relative'>
        <div
          aria-hidden
          className='pointer-events-none absolute inset-x-0 top-0 h-[520px] opacity-[0.14] dark:opacity-[0.08]'
          style={{
            background: [
              'radial-gradient(ellipse 60% 50% at 20% 20%, oklch(0.72 0.18 250 / 80%) 0%, transparent 70%)',
              'radial-gradient(ellipse 50% 40% at 80% 15%, oklch(0.65 0.15 200 / 60%) 0%, transparent 70%)',
              'radial-gradient(ellipse 40% 35% at 50% 70%, oklch(0.70 0.12 280 / 40%) 0%, transparent 70%)',
            ].join(', '),
            maskImage:
              'linear-gradient(to bottom, black 40%, transparent 100%)',
            WebkitMaskImage:
              'linear-gradient(to bottom, black 40%, transparent 100%)',
          }}
        />
        <PageTransition className='relative pt-16 sm:pt-20'>
          <PlazaTicker items={tickerItems} />
          <div className='mx-auto w-full max-w-[1560px] px-3 pt-5 pb-10 sm:px-6 sm:pt-6 xl:px-8'>
            <PlazaHero
              stats={stats}
              resultCount={filteredModels.length}
              search={searchInput}
              onSearchChange={setSearchInput}
              onSearchClear={clearSearch}
              scenes={scenes}
              activeScene={activeScene}
              onSceneChange={setActiveScene}
            />

            <div className='mt-7 grid gap-5 xl:grid-cols-[212px_minmax(0,1fr)] xl:gap-6'>
              <PricingSidebar
                quotaTypeFilter={quotaTypeFilter}
                endpointTypeFilter={endpointTypeFilter}
                vendorFilter={vendorFilter}
                groupFilter={groupFilter}
                tagFilter={tagFilter}
                licenseFilter={licenseFilter}
                kindFilter={kindFilter}
                priceBandFilter={priceBandFilter}
                contextBandFilter={contextBandFilter}
                onQuotaTypeChange={setQuotaTypeFilter}
                onEndpointTypeChange={setEndpointTypeFilter}
                onVendorChange={setVendorFilter}
                onGroupChange={setGroupFilter}
                onTagChange={setTagFilter}
                onLicenseChange={setLicenseFilter}
                onKindChange={setKindFilter}
                onPriceBandChange={setPriceBandFilter}
                onContextBandChange={setContextBandFilter}
                vendors={vendors || []}
                groups={availableGroups}
                groupRatios={groupRatio}
                tags={availableTags}
                models={models || []}
                hasActiveFilters={hasActiveFilters}
                onClearFilters={clearFilters}
                modalityFacets={modalityFacets}
                modalitySelection={modalitySelection}
                onModalityToggle={toggleModality}
                onModalityClear={clearModality}
                showGroups={false}
                className='hover-scrollbar sticky top-20 hidden max-h-[calc(100dvh-6rem)] self-start overflow-y-auto pr-1 xl:flex'
              />

              <main className='min-w-0 space-y-3'>
                <PricingToolbar
                  filteredCount={filteredModels.length}
                  showMatrix={stats.capabilities > 0}
                  totalCount={models?.length}
                  usageAvailable={(models ?? []).some(
                    (model) => model.usage_tokens !== undefined
                  )}
                  sortBy={sortBy}
                  onSortChange={setSortBy}
                  tokenUnit={tokenUnit}
                  onTokenUnitChange={setTokenUnit}
                  showRechargePrice={showRechargePrice}
                  onRechargePriceChange={setShowRechargePrice}
                  viewMode={viewMode}
                  onViewModeChange={setViewMode}
                  quotaTypeFilter={quotaTypeFilter}
                  endpointTypeFilter={endpointTypeFilter}
                  vendorFilter={vendorFilter}
                  groupFilter={groupFilter}
                  tagFilter={tagFilter}
                  licenseFilter={licenseFilter}
                  kindFilter={kindFilter}
                  priceBandFilter={priceBandFilter}
                  contextBandFilter={contextBandFilter}
                  onQuotaTypeChange={setQuotaTypeFilter}
                  onEndpointTypeChange={setEndpointTypeFilter}
                  onVendorChange={setVendorFilter}
                  onGroupChange={setGroupFilter}
                  onTagChange={setTagFilter}
                  onLicenseChange={setLicenseFilter}
                  onKindChange={setKindFilter}
                  onPriceBandChange={setPriceBandFilter}
                  onContextBandChange={setContextBandFilter}
                  vendors={vendors || []}
                  groups={availableGroups}
                  groupRatios={groupRatio}
                  tags={availableTags}
                  models={models || []}
                  hasActiveFilters={hasActiveFilters}
                  activeFilterCount={activeFilterCount}
                  hasAnyNarrowing={
                    hasActiveFilters ||
                    Boolean(searchInput.trim()) ||
                    activeScene !== 'all'
                  }
                  onClearAll={handleClearAll}
                  onClearFilters={clearFilters}
                  modalityFacets={modalityFacets}
                  modalitySelection={modalitySelection}
                  onModalityToggle={toggleModality}
                  onModalityClear={clearModality}
                  showGroups={false}
                />

                {availableGroups.length > 0 && (
                  <PlazaGroupBar
                    groups={availableGroups}
                    activeGroup={groupFilter}
                    groupRatios={groupRatio}
                    onChange={setGroupFilter}
                  />
                )}

                {renderPricingContent()}
              </main>
            </div>

            <CompareTray
              selected={compareSelected}
              onRemove={toggleCompare}
              onClear={clearCompare}
              onCompare={() => setCompareOpen(true)}
            />

            <CompareDialog
              open={compareOpen}
              onOpenChange={setCompareOpen}
              models={comparedModels}
              tokenUnit={tokenUnit}
              priceOptions={{
                tokenUnit,
                priceRate,
                usdExchangeRate,
                showRechargePrice,
                selectedGroup: groupFilter,
              }}
            />

            {selectedModel && (
              <ModelDetailsDrawer
                open={Boolean(selectedModel)}
                onOpenChange={(open) => {
                  if (!open) setSelectedModelName(null)
                }}
                model={selectedModel}
                models={allModels}
                groupRatio={groupRatio || {}}
                usableGroup={usableGroup || {}}
                endpointMap={
                  (endpointMap as Record<
                    string,
                    { path?: string; method?: string }
                  >) || {}
                }
                autoGroups={autoGroups || []}
                priceRate={priceRate ?? 1}
                usdExchangeRate={usdExchangeRate ?? 1}
                tokenUnit={tokenUnit}
                showRechargePrice={showRechargePrice}
              />
            )}
          </div>
        </PageTransition>
      </div>
    </PublicLayout>
  )
}
// APIDUO:plaza:END
