// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import { useNavigate } from '@tanstack/react-router'
import { lazy, Suspense, useCallback, useMemo, useState } from 'react'

import { PublicLayout } from '@/components/layout/components/public-layout'
import { LoadingState } from '@/components/loading-state'
import { PageTransition } from '@/components/page-transition'
import { cn } from '@/lib/utils'

import { CompareTray } from './components/compare-tray'
import { EmptyState } from './components/empty-state'
import { ModelDetailsDrawer } from './components/lazy-details'
import { LoadingSkeleton } from './components/loading-skeleton'
import { ModelCardGrid } from './components/model-card-grid'
import { PlazaGroupBar } from './components/plaza-group-bar'
import { PlazaHero } from './components/plaza-hero'
import { plazaGrid } from './components/plaza-layout'
import { PlazaTicker } from './components/plaza-ticker'
import { PricingError } from './components/pricing-error'
import { PricingSidebar } from './components/pricing-sidebar'
import { PricingToolbar } from './components/pricing-toolbar'
import { EXCLUDED_GROUPS, VIEW_MODES } from './constants'

import './components/plaza-wide.css'
import { readPricingFilterQuery, useFilters } from './hooks/use-filters'
import { usePricingData } from './hooks/use-pricing-data'
import {
  releasedWithinDays,
  buildPlazaScenes,
  countFacet,
  isModelKind,
  hasCatalogFacets,
  plazaStats,
  sceneCount,
} from './lib/plaza'
import type { PricingModel } from './types'

const CompareDialog = lazy(() =>
  import('./components/compare-dialog').then((module) => ({
    default: module.CompareDialog,
  }))
)
const PricingTable = lazy(() =>
  import('./components/pricing-table').then((module) => ({
    default: module.PricingTable,
  }))
)

/** Stable empty array: `models || []` would hand useMemo a new identity every render. */
const NO_MODELS: PricingModel[] = []

export function Pricing() {
  const navigate = useNavigate()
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
    hasPricingData,
    catalogSettled,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
    catalogScenes,
    catalogSceneOrder,
    plazaBanner,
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
    comparedModels,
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
    pageSize,
    setPageSize,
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
  } = useFilters(
    models,
    plazaScenes,
    endpointMap,
    hasPricingData && catalogSettled
  )

  const allModels = models ?? NO_MODELS
  // Keep the dialog mounted after first use to preserve its comparison filters.
  const [compareOpen, setCompareOpen] = useState<boolean | null>(null)

  const handleModelClick = useCallback((modelName: string) => {
    setSelectedModelName(modelName)
  }, [])

  // 「接入」直接落到详情页的 API tab：卡片上少一次「进详情再切页」。
  const handleOpenApi = useCallback(
    (modelName: string) => {
      const filters = readPricingFilterQuery(
        new URLSearchParams(window.location.search)
      )
      void navigate({
        to: '/pricing/$modelId',
        params: { modelId: modelName },
        search: { ...filters, tab: 'api' },
      })
    },
    [navigate]
  )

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

  // 近期上新：与卡片的 NEW 同口径（未来日期不算），没有数据就整条不显示。
  const tickerItems = useMemo(() => {
    return allModels
      .filter((model) => releasedWithinDays(model))
      .map((model) => ({
        key: model.model_name,
        date: model.release_date ?? '',
        text: model.vendor_name
          ? `${model.model_name} · ${model.vendor_name}`
          : model.model_name,
      }))
      .sort((a, b) => b.date.localeCompare(a.date))
      .slice(0, 12)
  }, [allModels])

  const handleClearAll = useCallback(() => {
    clearFilters()
    clearSearch()
  }, [clearFilters, clearSearch])

  const hasAnyNarrowing =
    hasActiveFilters || Boolean(searchInput.trim()) || activeScene !== 'all'

  const renderPricingContent = () => {
    if (filteredModels.length === 0) {
      return (
        <EmptyState
          searchQuery={searchInput}
          hasActiveFilters={hasAnyNarrowing}
          onClearFilters={handleClearAll}
        />
      )
    }

    if (viewMode === VIEW_MODES.TABLE) {
      return (
        <Suspense fallback={<LoadingState />}>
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
            pageSize={pageSize}
            onPageSizeChange={setPageSize}
          />
        </Suspense>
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

  // Wide screens get a wider container: 1440 up to 1699, then 1800 / 2120 /
  // 2480, so the card grid (auto-fill) grows from 3 to 4 / 5 / 6 columns
  // instead of leaving half of a 2560px display empty.
  const layoutClassName =
    'mx-auto w-full max-w-[1440px] px-3 pt-[4.5rem] pb-10 sm:px-6 sm:pt-20 xl:px-8 min-[1700px]:max-w-[1800px] min-[2200px]:max-w-[2120px] min-[2560px]:max-w-[2480px]'

  const mainProps = {
    'data-plaza-root': '',
    className: cn(layoutClassName, compareSelected.length > 0 && 'pb-28'),
  }

  if (isLoading || (error && !hasPricingData)) {
    return (
      <PublicLayout showMainContainer={false}>
        <main {...mainProps}>
          {isLoading ? (
            <LoadingSkeleton viewMode={viewMode} />
          ) : (
            <PricingError onRetry={refetch} />
          )}
        </main>
      </PublicLayout>
    )
  }

  return (
    <PublicLayout showMainContainer={false}>
      <main {...mainProps}>
        <PageTransition>
          {error && <PricingError cached onRetry={refetch} />}
          <PlazaHero
            stats={stats}
            resultCount={filteredModels.length}
            search={searchInput}
            onSearchChange={setSearchInput}
            onSearchClear={clearSearch}
            scenes={scenes}
            activeScene={activeScene}
            onSceneChange={setActiveScene}
            banner={plazaBanner}
          />

          <PlazaTicker items={tickerItems} className='mt-3' />

          <div className={cn('mt-4', plazaGrid)}>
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
              className='hover-scrollbar bg-card sticky top-20 hidden max-h-[calc(100dvh-6rem)] self-start overflow-y-auto rounded-xl border px-3.5 py-3 shadow-xs xl:flex'
            />

            <div className='min-w-0 space-y-3'>
              <PricingToolbar
                filteredCount={filteredModels.length}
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
                hasAnyNarrowing={hasAnyNarrowing}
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
                  models={allModels}
                  groupRatios={groupRatio}
                  onChange={setGroupFilter}
                />
              )}

              {renderPricingContent()}
            </div>
          </div>

          <CompareTray
            selected={compareSelected}
            onRemove={toggleCompare}
            onClear={clearCompare}
            onCompare={() => setCompareOpen(true)}
          />

          {compareOpen !== null && (
            <Suspense fallback={null}>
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
            </Suspense>
          )}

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
              endpointMap={endpointMap}
              autoGroups={autoGroups || []}
              priceRate={priceRate ?? 1}
              usdExchangeRate={usdExchangeRate ?? 1}
              tokenUnit={tokenUnit}
              showRechargePrice={showRechargePrice}
            />
          )}
        </PageTransition>
      </main>
    </PublicLayout>
  )
}
// APIDUO:plaza:END
