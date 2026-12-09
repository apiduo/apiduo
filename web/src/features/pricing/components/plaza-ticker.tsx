import { History } from 'lucide-react'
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

export function PlazaTicker(props: PlazaTickerProps) {
  const { t } = useTranslation()
  if (props.items.length === 0) return null

  return (
    <div
      className={cn(
        'bg-card flex min-w-0 items-center gap-3 rounded-xl border px-3 sm:gap-4 sm:px-4',
        props.className
      )}
    >
      <span className='text-foreground flex shrink-0 items-center gap-1.5 text-xs font-medium'>
        <History
          className='size-4 text-indigo-600 dark:text-indigo-300'
          aria-hidden='true'
        />
        {t('Recent updates')}
      </span>
      <div
        role='region'
        aria-label={t('Recent updates')}
        tabIndex={0}
        className='hover-scrollbar focus-visible:ring-ring/50 min-w-0 overflow-x-auto border-l py-2 pl-3 outline-none focus-visible:ring-2 sm:pl-4'
      >
        <ul className='flex w-max items-center gap-3 pr-1 sm:gap-4' role='list'>
          {props.items.map((item) => (
            <li
              key={item.key}
              className='flex shrink-0 items-center gap-1.5 text-xs whitespace-nowrap'
            >
              <span
                className={cn(
                  'rounded-md px-1.5 py-0.5 font-medium',
                  item.kind === 'price'
                    ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
                    : 'bg-indigo-500/10 text-indigo-700 dark:text-indigo-300'
                )}
              >
                {item.kind === 'price' ? t('Price drop') : t('New')}
              </span>
              <span className='font-medium'>{item.text}</span>
              <time
                dateTime={item.date}
                className='text-muted-foreground font-mono'
              >
                {item.date.slice(5, 10)}
              </time>
            </li>
          ))}
        </ul>
      </div>
    </div>
  )
}
