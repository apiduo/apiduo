// APIDUO:plaza:BEGIN
// The model plaza rebuilt this file: hero facts, scene tabs, metadata
// facets, the card layout and the third view. Merge upstream changes by
// hand against this block; the copyright header above stays upstream.
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  BadgeCell,
  BadgeListCell,
  DataTableColumnHeader,
} from '@/components/data-table'
import { GroupBadge } from '@/components/group-badge'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { getLobeIcon } from '@/lib/lobe-icon'

import { formatContext } from '../lib/catalog'
import { parseTags } from '../lib/filters'
import type { PricingModel } from '../types'
import { CachedPriceCell } from './cached-price-cell'
import { ModelBillingModeBadge } from './model-billing-mode-badge'
import { ModelModalityFlow } from './model-catalog-meta'
import { ModelPriceCell, type ModelPriceCellOptions } from './model-price-cell'

// ----------------------------------------------------------------------------
// Pricing Table Columns
// ----------------------------------------------------------------------------

export type PricingColumnsOptions = ModelPriceCellOptions & {
  onModelClick?: (modelName: string) => void
}

type PricingColumnsTranslator = ReturnType<typeof useTranslation>['t']

export function usePricingColumns(
  options: PricingColumnsOptions = {}
): ColumnDef<PricingModel>[] {
  const { t } = useTranslation()

  // Column definitions feed useDataTable's column model: reuse the same array
  // while the translator and options are unchanged instead of rebuilding it
  // (and every cell closure) on each render. The caller must pass a stable
  // options object (memoized by the table).
  return useMemo(() => buildPricingColumns(t, options), [t, options])
}

function buildPricingColumns(
  t: PricingColumnsTranslator,
  options: PricingColumnsOptions
): ColumnDef<PricingModel>[] {
  return [
    // Model column
    {
      accessorKey: 'model_name',
      enableSorting: false,
      enableHiding: false,
      meta: { label: t('Model') },
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Model')} />
      ),
      cell: ({ row }) => {
        const model = row.original
        const modelIconKey = model.icon || model.vendor_icon
        const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 14) : null

        return (
          <div className='flex max-w-full min-w-0 items-center gap-2'>
            {modelIcon}
            <Button
              variant='link'
              className='text-foreground h-auto min-w-0 shrink px-0 font-mono focus-visible:ring-2'
              disabled={!options.onModelClick}
              onClick={(event) => {
                event.stopPropagation()
                options.onModelClick?.(model.model_name)
              }}
            >
              <span className='truncate'>{model.model_name}</span>
            </Button>
          </div>
        )
      },
      minSize: 200,
    },

    // Input → output, the first thing a caller checks after the name
    {
      id: 'modality',
      header: `${t('Input')} → ${t('Output')}`,
      cell: ({ row }) => <ModelModalityFlow model={row.original} />,
      size: 96,
      enableSorting: false,
    },

    // Context window
    {
      accessorKey: 'context_length',
      header: t('Context'),
      cell: ({ row }) => {
        const context = row.original.context_length ?? 0
        return context > 0 ? (
          <span className='text-muted-foreground text-xs tabular-nums'>
            {formatContext(context)}
          </span>
        ) : (
          <span className='text-muted-foreground/50 text-xs'>—</span>
        )
      },
      size: 78,
      enableSorting: false,
    },

    // Type column
    {
      accessorKey: 'quota_type',
      header: t('Type'),
      cell: ({ row }) => (
        <ModelBillingModeBadge
          model={row.original}
          className='-ml-1.5 whitespace-nowrap'
        />
      ),
      size: 148,
      enableSorting: false,
    },

    // Price column
    {
      accessorKey: 'price',
      meta: { label: t('Price') },
      header: ({ column }) => (
        <DataTableColumnHeader column={column} title={t('Price')} />
      ),
      cell: ({ row }) => (
        <ModelPriceCell model={row.original} options={options} />
      ),
      size: 180,
      enableSorting: false,
    },

    // Cached price column (Vercel AI Gateway style)
    {
      id: 'cached_price',
      header: t('Cached'),
      cell: ({ row }) => (
        <CachedPriceCell model={row.original} options={options} />
      ),
      size: 110,
      enableSorting: false,
    },

    // Vendor column
    {
      accessorKey: 'vendor_name',
      header: t('Vendor'),
      cell: ({ row }) => {
        const model = row.original
        if (!model.vendor_name) {
          return <span className='text-muted-foreground/50 text-xs'>—</span>
        }
        const vendorIcon = model.vendor_icon
          ? getLobeIcon(model.vendor_icon, 12)
          : null
        return (
          <BadgeCell className='gap-1.5 whitespace-nowrap'>
            {vendorIcon}
            <StatusBadge
              label={model.vendor_name}
              autoColor={model.vendor_name}
              size='sm'
              copyable={false}
            />
          </BadgeCell>
        )
      },
      size: 152,
      enableSorting: false,
    },

    // Tags column
    {
      accessorKey: 'tags',
      header: t('Tags'),
      cell: ({ row }) => {
        const tags = parseTags(row.original.tags)
        return (
          <BadgeListCell
            items={tags.map((tag) => (
              <StatusBadge
                key={tag}
                label={tag}
                autoColor={tag}
                size='sm'
                copyable={false}
              />
            ))}
          />
        )
      },
      size: 122,
      enableSorting: false,
    },

    // Endpoints column
    {
      accessorKey: 'supported_endpoint_types',
      header: t('Endpoints'),
      cell: ({ row }) => {
        const endpoints = row.original.supported_endpoint_types || []
        return (
          <BadgeListCell
            items={endpoints.map((ep) => (
              <StatusBadge
                key={ep}
                label={ep}
                autoColor={ep}
                size='sm'
                copyable={false}
              />
            ))}
          />
        )
      },
      size: 168,
      enableSorting: false,
    },

    // Enable Groups column
    {
      accessorKey: 'enable_groups',
      header: t('Groups'),
      cell: ({ row }) => {
        const groups = row.original.enable_groups || []
        return (
          <BadgeListCell
            items={groups.map((group) => (
              <GroupBadge key={group} group={group} size='sm' />
            ))}
            tooltipClassName='max-w-[280px] p-2'
          />
        )
      },
      size: 130,
      enableSorting: false,
    },
  ]
}
// APIDUO:plaza:END
