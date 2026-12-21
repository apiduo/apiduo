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
import { History } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

export type PlazaTickerItem = {
  key: string
  /** ISO date the row is about; rendered as MM-DD. */
  date: string
  text: string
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
        'bg-card flex min-w-0 items-center gap-3 rounded-xl border px-3 sm:gap-4 sm:px-4 min-[1700px]:px-5!',
        props.className
      )}
    >
      <span className='text-foreground flex shrink-0 items-center gap-1.5 text-xs font-medium min-[1700px]:text-[max(var(--text-xs),0.8125rem)]'>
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
              className='flex shrink-0 items-center gap-1.5 text-xs whitespace-nowrap min-[1700px]:text-[max(var(--text-xs),0.8125rem)]'
            >
              <span className='rounded-md bg-indigo-500/10 px-1.5 py-0.5 font-medium text-indigo-700 dark:text-indigo-300'>
                {t('New')}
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
