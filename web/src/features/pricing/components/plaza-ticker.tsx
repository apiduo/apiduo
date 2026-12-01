import { Clock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

export type PlazaTickerItem = {
  key: string
  /** ISO date the row is about; rendered as MM-DD. */
  date: string
  text: string
  /**
   * What the row states. `release` is a new model, `price` is a price move.
   * The badge differs because "上新" on a price drop reads as a product bug.
   */
  kind?: 'release' | 'price'
}

export interface PlazaTickerProps {
  items: PlazaTickerItem[]
  className?: string
}

/**
 * Rolling "what changed" strip above the title.
 *
 * Every item is derived from a model's own `release_date`, so the strip is
 * empty rather than fabricated when the catalog has no dates. The track is
 * duplicated once to make the loop seamless; screen readers read the first
 * copy only.
 *
 * Below MIN_LOOP_ITEMS the strip is static: two or three entries duplicated on
 * one screen read as a content bug, not an animation.
 */
const MIN_LOOP_ITEMS = 6

export function PlazaTicker(props: PlazaTickerProps) {
  const { t } = useTranslation()
  if (props.items.length === 0) return null

  const looping = props.items.length >= MIN_LOOP_ITEMS
  const copies = looping ? [0, 1] : [0]

  const latest = props.items.reduce(
    (newest, item) => (item.date > newest ? item.date : newest),
    props.items[0].date
  )

  return (
    <div
      className={cn('border-y bg-card/40', props.className)}
      aria-label={t('Recent updates')}
    >
      {looping && (
        <style>{`@keyframes plaza-ticker{from{transform:translateX(0)}to{transform:translateX(-50%)}}`}</style>
      )}
      <div className='flex h-8 items-center gap-3 overflow-hidden px-3 text-[12px] sm:px-6 xl:px-8'>
        <span className='text-muted-foreground/70 flex shrink-0 items-center gap-1 text-[11.5px]'>
          <Clock className='size-3' aria-hidden />
          {t('Recent updates')}
        </span>
        <div
          className={cn(
            'relative flex-1 overflow-hidden',
            looping &&
              '[mask-image:linear-gradient(to_right,transparent,black_20px,black_calc(100%-20px),transparent)]'
          )}
        >
          <div
            className={cn(
              'flex gap-6',
              looping
                ? 'w-max [animation:plaza-ticker_52s_linear_infinite] hover:[animation-play-state:paused] motion-reduce:w-auto motion-reduce:[animation:none] motion-reduce:flex-wrap motion-reduce:gap-x-5 motion-reduce:gap-y-1'
                : 'w-full flex-wrap gap-x-5 gap-y-1'
            )}
          >
            {copies.map((copy) => (
              <div
                key={copy}
                className='flex shrink-0 gap-6'
                aria-hidden={copy === 1}
              >
                {props.items.map((item) => (
                  <span
                    key={`${copy}-${item.key}`}
                    className='text-muted-foreground flex shrink-0 items-center gap-1.5 whitespace-nowrap'
                  >
                    <span
                      className={cn(
                        'rounded px-1 py-px text-[10.5px]',
                        item.kind === 'price'
                          ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
                          : 'bg-primary/10 text-primary'
                      )}
                    >
                      {item.kind === 'price' ? t('Price drop') : t('New')}
                    </span>
                    <span className='text-foreground/80'>{item.text}</span>
                    <span className='text-muted-foreground/50 font-mono text-[11px]'>
                      {item.date.slice(5, 10)}
                    </span>
                  </span>
                ))}
              </div>
            ))}
          </div>
        </div>
        <span className='text-muted-foreground/50 hidden shrink-0 font-mono text-[11px] sm:inline'>
          {t('As of')} {latest.slice(5, 10)}
        </span>
      </div>
    </div>
  )
}
