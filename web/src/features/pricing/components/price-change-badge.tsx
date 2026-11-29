import dayjs from 'dayjs'
import { TrendingDown, TrendingUp } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

export interface PriceChangeBadgeProps {
  /** Negative is a drop. Undefined or 0 renders nothing. */
  percent?: number
  /** Unix seconds of the change. */
  changedAt?: number
  className?: string
}

/**
 * "↓30%" with the effective date in the tooltip.
 *
 * A price move is the only reason a caller who already knows the catalog comes
 * back, so it sits next to the number instead of in a detail page. A drop reads
 * as good news (emerald); a rise is stated plainly rather than as a warning,
 * because the operator may have had no choice.
 */
export function PriceChangeBadge(props: PriceChangeBadgeProps) {
  const { t } = useTranslation()
  if (props.percent == null) return null

  const exact = Math.round(Math.abs(props.percent) * 100)
  if (exact === 0) return null
  // 换计费口径或历史基准不可比时，百分比会到几千（实测见过 5669%）。徽章只保证
  // 「方向 + 大致幅度」，超过 100% 就统一显示 >100%，精确值放 tooltip。
  const capped = exact > 100
  const shown = capped ? '>100' : String(exact)

  const dropped = props.percent < 0
  const Icon = dropped ? TrendingDown : TrendingUp
  const movement = dropped
    ? t('Price cut {{percent}}%', { percent: exact })
    : t('Price raised {{percent}}%', { percent: exact })
  const when =
    props.changedAt && props.changedAt > 0
      ? dayjs.unix(props.changedAt).format('YYYY-MM-DD')
      : ''

  return (
    <span
      className={cn(
        'inline-flex items-center gap-0.5 rounded px-1 py-px text-[10.5px] font-medium tabular-nums',
        dropped
          ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
          : 'bg-amber-500/10 text-amber-700 dark:text-amber-400',
        props.className
      )}
      title={
        when
          ? t('{{change}} since {{date}}', { change: movement, date: when })
          : movement
      }
    >
      <Icon className='size-3' aria-hidden />
      {shown}%
    </span>
  )
}
