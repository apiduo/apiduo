import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { FILTER_ALL } from '../constants'

export interface PlazaGroupBarProps {
  groups: string[]
  activeGroup: string
  groupRatios?: Record<string, number>
  onChange: (group: string) => void
  className?: string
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
    <div
      className={cn(
        'bg-card/60 flex flex-wrap items-center gap-2 rounded-lg border px-2.5 py-1.5 text-[12.5px]',
        props.className
      )}
    >
      <span className='text-muted-foreground'>{t('Billing group')}</span>
      <div className='flex flex-wrap items-center gap-1' role='group'>
        <button
          type='button'
          aria-pressed={props.activeGroup === FILTER_ALL}
          onClick={() => props.onChange(FILTER_ALL)}
          className={cn(
            'rounded-md px-2 py-0.5 text-[12px] transition-colors',
            props.activeGroup === FILTER_ALL
              ? 'bg-foreground text-background font-medium'
              : 'text-muted-foreground hover:text-foreground'
          )}
        >
          {t('All Groups')}
        </button>
        {props.groups.map((group) => (
          <button
            key={group}
            type='button'
            aria-pressed={props.activeGroup === group}
            onClick={() => props.onChange(group)}
            className={cn(
              'rounded-md px-2 py-0.5 text-[12px] transition-colors',
              props.activeGroup === group
                ? 'bg-foreground text-background font-medium'
                : 'text-muted-foreground hover:text-foreground'
            )}
          >
            {group}
          </button>
        ))}
      </div>
      <span className='text-muted-foreground/70 ml-auto text-[11.5px]'>
        {t('Group multiplier')}{' '}
        <span className='text-foreground/80 font-medium tabular-nums'>
          {formatMultiplier(activeRatio)}
        </span>
      </span>
    </div>
  )
}
