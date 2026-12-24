/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import { ArrowUpDown, Check, Link2, SlidersHorizontal } from 'lucide-react'
import { Fragment, useState } from 'react'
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
  DropdownMenuSeparator,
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
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  SORT_OPTIONS,
  getSortLabels,
  MODEL_ORDER_SORTS,
  type SortOption,
  type ViewMode,
} from '../constants'
import type { PricingModel, PricingVendor, TokenUnit } from '../types'
import { PlazaViewToggle } from './plaza-view-toggle'
import { PricingSidebar, type ModalityFacetProps } from './pricing-sidebar'

export interface PricingToolbarProps extends ModalityFacetProps {
  filteredCount: number
  totalCount?: number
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
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [mobileFiltersOpen, setMobileFiltersOpen] = useState(false)
  const { copyToClipboard } = useCopyToClipboard()
  const sortLabels = getSortLabels(t)
  // 没有热度数据时隐藏「按热度」（apiduo 既有行为）；上游新增的分组排序照常展示。
  const sortEntries = Object.entries(sortLabels).filter(
    ([value]) =>
      props.usageAvailable !== false || value !== SORT_OPTIONS.POPULAR
  )
  const sortGroups = [
    {
      id: 'order',
      entries: sortEntries.filter(([value]) => MODEL_ORDER_SORTS.has(value)),
    },
    {
      id: 'other',
      entries: sortEntries.filter(([value]) => !MODEL_ORDER_SORTS.has(value)),
    },
  ]

  return (
    <div className='bg-card rounded-xl border px-3 py-2.5 shadow-xs min-[1700px]:px-4 min-[1700px]:py-3'>
      <div className='flex flex-wrap items-center gap-x-3 gap-y-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={() => setMobileFiltersOpen(true)}
          className='h-8 gap-1.5 xl:hidden'
        >
          <SlidersHorizontal aria-hidden='true' className='size-3.5' />
          {t('Filter')}
          {props.activeFilterCount > 0 && (
            <Badge className='ml-0.5 size-5 justify-center p-0 text-[10px]'>
              {props.activeFilterCount}
            </Badge>
          )}
        </Button>

        <p
          role='status'
          className='text-foreground text-sm font-semibold tabular-nums min-[1700px]:text-[max(var(--text-sm),0.9375rem)]'
        >
          {t('Found {{count}} models', {
            count: props.filteredCount,
          })}
          {props.totalCount != null &&
            props.filteredCount !== props.totalCount && (
              <span className='text-muted-foreground ml-1 text-xs font-normal'>
                / {formatNumber(props.totalCount, locale)}
              </span>
            )}
        </p>

        {props.hasAnyNarrowing && props.onClearAll && (
          <Button
            type='button'
            variant='ghost'
            size='sm'
            onClick={props.onClearAll}
            className='text-muted-foreground h-7 px-2 text-xs'
          >
            {t('Clear all filters')}
          </Button>
        )}

        <PlazaViewToggle
          value={props.viewMode}
          onChange={props.onViewModeChange}
          className='ml-auto'
        />

        <div className='flex min-w-0 basis-full flex-wrap items-center gap-2 sm:basis-auto'>
          <ToggleGroup
            value={[props.showRechargePrice ? 'recharge' : 'standard']}
            onValueChange={(values) => {
              if (values.length > 0) {
                props.onRechargePriceChange(values[0] === 'recharge')
              }
            }}
            variant='outline'
            size='sm'
            aria-label={t('Price display mode')}
          >
            <ToggleGroupItem value='standard'>{t('Standard')}</ToggleGroupItem>
            <ToggleGroupItem value='recharge'>{t('Recharge')}</ToggleGroupItem>
          </ToggleGroup>
          <ToggleGroup
            value={[props.tokenUnit]}
            onValueChange={(values) => {
              if (values[0] === 'M' || values[0] === 'K') {
                props.onTokenUnitChange(values[0])
              }
            }}
            variant='outline'
            size='sm'
            aria-label={t('Token unit')}
          >
            <ToggleGroupItem value='M'>/1M</ToggleGroupItem>
            <ToggleGroupItem value='K'>/1K</ToggleGroupItem>
          </ToggleGroup>

          <Button
            type='button'
            variant='outline'
            size='sm'
            className='h-8 gap-1.5 px-2.5 text-xs'
            onClick={() => void copyToClipboard(window.location.href)}
            title={t('Copy link to this view')}
            aria-label={t('Copy link to this view')}
          >
            <Link2 aria-hidden='true' className='size-3.5' />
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
            <DropdownMenuContent align='end' className='w-44'>
              {sortGroups.map((group, index) => (
                <Fragment key={group.id}>
                  {index > 0 && <DropdownMenuSeparator />}
                  <DropdownMenuGroup>
                    {group.entries.map(([value, label]) => (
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
                </Fragment>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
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
