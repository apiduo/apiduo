// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import { ArrowUpDown, Check, Filter, Link2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { cn } from '@/lib/utils'

import {
  SORT_OPTIONS,
  getSortLabels,
  type SortOption,
  type ViewMode,
} from '../constants'
import type { PricingModel, PricingVendor, TokenUnit } from '../types'
import { PlazaViewToggle } from './plaza-view-toggle'
import { PricingSidebar, type ModalityFacetProps } from './pricing-sidebar'

/**
 * Segmented-control item shared by the toolbar switches. The track is the
 * group; the selected item is the raised surface, the same language as the
 * view toggle.
 */
const SEGMENT_ITEM =
  // spacing=0 时 ToggleGroupItem 自带 rounded-none，必须用同一个 group-data
  // 变体把它盖掉，否则选中段是一个方角块，在圆角轨道里露出缺口。
  'h-7 rounded-[8px] px-2.5 text-xs group-data-[spacing=0]/toggle-group:rounded-[8px] aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-[0_1px_2px_rgba(0,0,0,0.08)]'

export interface PricingToolbarProps extends ModalityFacetProps {
  filteredCount: number
  totalCount?: number
  /** False hides the capability matrix: nothing to compare without facets. */
  showMatrix?: boolean
  /** False hides "most used": an ordering nothing can satisfy reads as broken. */
  usageAvailable?: boolean
  /**
   * True when anything narrows the list — filters, a scene, or a search term.
   * The sidebar's own reset sits under four sections, so the toolbar needs one.
   */
  hasAnyNarrowing?: boolean
  onClearAll?: () => void
  sortBy: string
  onSortChange: (value: string) => void
  tokenUnit: TokenUnit
  onTokenUnitChange: (value: TokenUnit) => void
  showRechargePrice: boolean
  onRechargePriceChange: (value: boolean) => void
  viewMode: ViewMode
  onViewModeChange: (value: ViewMode) => void
  quotaTypeFilter: string
  endpointTypeFilter: string
  vendorFilter: string
  groupFilter: string
  tagFilter: string
  licenseFilter: string
  kindFilter: string
  priceBandFilter: string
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
  activeFilterCount: number
  onClearFilters: () => void
  showGroups?: boolean
}

export function PricingToolbar(props: PricingToolbarProps) {
  const { t } = useTranslation()
  const [mobileFiltersOpen, setMobileFiltersOpen] = useState(false)
  const sortLabels = getSortLabels(t)

  return (
    <div className='flex flex-col gap-3'>
      <div className='flex flex-wrap items-center gap-x-3 gap-y-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => setMobileFiltersOpen(true)}
          className='gap-1.5 xl:hidden'
        >
          <Filter className='size-4' />
          {t('Filter')}
          {props.activeFilterCount > 0 && (
            <Badge className='ml-0.5 size-5 justify-center p-0 text-[10px]'>
              {props.activeFilterCount}
            </Badge>
          )}
        </Button>

        <p className='text-muted-foreground text-[13px]'>
          {t('Found {{count}} models', {
            count: props.filteredCount,
          })}
          {props.totalCount != null &&
            props.filteredCount !== props.totalCount && (
              <span className='text-muted-foreground/60 ml-1 text-xs'>
                / {props.totalCount.toLocaleString()}
              </span>
            )}
        </p>

        {props.hasAnyNarrowing && props.onClearAll && (
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={props.onClearAll}
            className='text-muted-foreground/80 h-6 px-1.5 text-[12px]'
          >
            {t('Clear all filters')}
          </Button>
        )}

        <div className='ml-auto flex min-w-0 flex-wrap items-center gap-2'>
          <ToggleGroup
            value={[props.showRechargePrice ? 'recharge' : 'standard']}
            onValueChange={(values) => {
              if (values.length > 0) {
                props.onRechargePriceChange(values[0] === 'recharge')
              }
            }}
            variant='default'
            size='sm'
            aria-label={t('Price display mode')}
            className='bg-muted/70 border-border/60 h-8 rounded-[11px] border p-0.5'
          >
            <ToggleGroupItem value='standard' className='h-7 rounded-[8px] px-2.5 text-xs aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-[0_1px_2px_rgba(0,0,0,0.08)]'>
              {t('Standard')}
            </ToggleGroupItem>
            <ToggleGroupItem value='recharge' className='h-7 rounded-[8px] px-2.5 text-xs aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-[0_1px_2px_rgba(0,0,0,0.08)]'>
              {t('Recharge')}
            </ToggleGroupItem>
          </ToggleGroup>
          <ToggleGroup
            value={[props.tokenUnit]}
            onValueChange={(values) => {
              if (values[0] === 'M' || values[0] === 'K') {
                props.onTokenUnitChange(values[0])
              }
            }}
            variant='default'
            size='sm'
            aria-label={t('Token unit')}
            className='bg-muted/70 border-border/60 h-8 rounded-[11px] border p-0.5'
          >
            <ToggleGroupItem value='M' className={SEGMENT_ITEM}>
              /1M
            </ToggleGroupItem>
            <ToggleGroupItem value='K' className={SEGMENT_ITEM}>
              /1K
            </ToggleGroupItem>
          </ToggleGroup>

          <Button
            type='button'
            variant='outline'
            size='sm'
            className='h-8 gap-1.5 px-2.5 text-xs'
            onClick={() => {
              // Share the exact view, not just the page: filters and the group
              // live in the query string, so the URL is the state.
              void navigator.clipboard?.writeText(window.location.href)
            }}
            title={t('Copy link to this view')}
          >
            <Link2 className='size-3.5' />
            <span className='hidden sm:inline'>{t('Copy link')}</span>
          </Button>

          <DropdownMenu modal={false}>
            <DropdownMenuTrigger
              render={
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='h-8 gap-1.5 px-3 text-xs'
                />
              }
            >
              <ArrowUpDown className='size-3.5' />
              <span>{sortLabels[props.sortBy as SortOption] || t('Sort')}</span>
            </DropdownMenuTrigger>
            <DropdownMenuContent align='end' className='w-48'>
              <DropdownMenuGroup>
                {Object.entries(sortLabels)
                  .filter(
                    ([value]) =>
                      props.usageAvailable !== false ||
                      value !== SORT_OPTIONS.POPULAR
                  )
                  .map(([value, label]) => (
                    <DropdownMenuItem
                      key={value}
                      onClick={() => props.onSortChange(value)}
                      className='gap-2'
                    >
                      <Check
                        className={cn(
                          'size-4 shrink-0',
                          props.sortBy === value ? 'opacity-100' : 'opacity-0'
                        )}
                      />
                      {label}
                    </DropdownMenuItem>
                  ))}
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>

          <PlazaViewToggle
            value={props.viewMode}
            onChange={props.onViewModeChange}
            showMatrix={props.showMatrix}
          />
        </div>
      </div>

      <Sheet open={mobileFiltersOpen} onOpenChange={setMobileFiltersOpen}>
        <SheetContent
          side='left'
          className={sideDrawerContentClassName('sm:max-w-md')}
        >
          <SheetHeader className={sideDrawerHeaderClassName()}>
            <SheetTitle>{t('Filter')}</SheetTitle>
            <SheetDescription>
              {t('Filter models by provider, group, type, endpoint, and tags.')}
            </SheetDescription>
          </SheetHeader>
          <div className={sideDrawerFormClassName('gap-0')}>
            <PricingSidebar
              quotaTypeFilter={props.quotaTypeFilter}
              endpointTypeFilter={props.endpointTypeFilter}
              vendorFilter={props.vendorFilter}
              groupFilter={props.groupFilter}
              tagFilter={props.tagFilter}
              licenseFilter={props.licenseFilter}
              kindFilter={props.kindFilter}
              priceBandFilter={props.priceBandFilter}
              contextBandFilter={props.contextBandFilter}
              onQuotaTypeChange={props.onQuotaTypeChange}
              onEndpointTypeChange={props.onEndpointTypeChange}
              onVendorChange={props.onVendorChange}
              onGroupChange={props.onGroupChange}
              onTagChange={props.onTagChange}
              onLicenseChange={props.onLicenseChange}
              onKindChange={props.onKindChange}
              onPriceBandChange={props.onPriceBandChange}
              onContextBandChange={props.onContextBandChange}
              vendors={props.vendors}
              groups={props.groups}
              groupRatios={props.groupRatios}
              tags={props.tags}
              models={props.models}
              hasActiveFilters={props.hasActiveFilters}
              onClearFilters={props.onClearFilters}
              modalityFacets={props.modalityFacets}
              modalitySelection={props.modalitySelection}
              onModalityToggle={props.onModalityToggle}
              onModalityClear={props.onModalityClear}
              showGroups={props.showGroups}
              className='border-0 bg-transparent p-0 shadow-none'
            />
          </div>
        </SheetContent>
      </Sheet>
    </div>
  )
}
// APIDUO:plaza:END
