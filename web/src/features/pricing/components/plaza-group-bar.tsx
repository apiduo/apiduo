import { Layers3 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { FILTER_ALL } from '../constants'

export interface PlazaGroupBarProps {
  groups: string[]
  activeGroup: string
  groupRatios?: Record<string, number>
  onChange: (group: string) => void
}

function formatMultiplier(ratio: number | undefined): string {
  if (ratio == null || Number.isNaN(ratio)) return '—'
  return `×${ratio.toFixed(2)}`
}

/**
 * Billing group switch.
 *
 * A group is a price multiplier, not a filter: switching it re-prices every
 * card in place, so it sits above the list rather than inside the filter rail.
 * The hint on the right states the multiplier, because "default" alone does not
 * tell a caller whether they are looking at list price.
 */
export function PlazaGroupBar(props: PlazaGroupBarProps) {
  const { t } = useTranslation()
  const activeRatio =
    props.activeGroup === FILTER_ALL
      ? 1
      : (props.groupRatios?.[props.activeGroup] ?? 1)

  return (
    <div className='bg-card grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-1 rounded-xl border px-3 py-2 min-[1700px]:px-4 min-[1700px]:py-2.5 sm:flex sm:gap-3'>
      <div className='flex shrink-0 items-center gap-1.5 text-xs font-medium min-[1700px]:text-[13px]'>
        <Layers3
          aria-hidden='true'
          className='size-3.5 text-indigo-600 dark:text-indigo-300'
        />
        {t('Billing group')}
      </div>
      <div
        className='hover-scrollbar order-last col-span-2 flex min-w-0 flex-1 items-center gap-1 overflow-x-auto py-0.5 sm:order-none sm:border-l sm:pl-3'
        role='group'
        aria-label={t('Billing group')}
      >
        {[FILTER_ALL, ...props.groups].map((group) => {
          const label = group === FILTER_ALL ? t('All Groups') : group
          return (
            <Button
              key={group}
              type='button'
              aria-pressed={props.activeGroup === group}
              onClick={() => props.onChange(group)}
              variant='ghost'
              size='sm'
              title={label}
              className='text-muted-foreground h-7 max-w-[90%] px-2 text-xs aria-pressed:bg-indigo-50 aria-pressed:text-indigo-700 min-[1700px]:h-8 min-[1700px]:px-2.5 min-[1700px]:text-[13px] dark:aria-pressed:bg-indigo-400/15 dark:aria-pressed:text-indigo-200'
            >
              <span className='truncate'>{label}</span>
            </Button>
          )
        })}
      </div>
      <span className='text-muted-foreground shrink-0 text-xs min-[1700px]:text-[13px]'>
        {t('Group multiplier')}{' '}
        <span className='text-foreground font-mono font-medium tabular-nums'>
          {formatMultiplier(activeRatio)}
        </span>
      </span>
    </div>
  )
}
