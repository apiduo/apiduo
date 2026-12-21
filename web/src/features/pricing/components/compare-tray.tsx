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
import { Columns2, X } from 'lucide-react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

export interface CompareTrayProps {
  selected: string[]
  onRemove: (modelName: string) => void
  onClear: () => void
  onCompare: () => void
  /** Below this many picks the compare button stays disabled. */
  minItems?: number
  className?: string
}

/**
 * Sticky bar that appears once something is picked.
 *
 * It only exists while there is a selection, so it never competes with the
 * page content; the tray is the state, not a permanent toolbar.
 */
export function CompareTray(props: CompareTrayProps) {
  const { t } = useTranslation()
  if (props.selected.length === 0) return null

  const min = props.minItems ?? 2
  const ready = props.selected.length >= min

  // 浮条是 fixed，但页面外层是 motion 容器（带 transform）。带 transform 的祖先会
  // 把 fixed 变成相对它的绝对定位，浮条就被推到视口外面去。挂到 body 上最稳。
  return createPortal(
    <div
      className={cn(
        'bg-popover/95 supports-[backdrop-filter]:bg-popover/90 fixed inset-x-3 bottom-[max(0.75rem,env(safe-area-inset-bottom))] z-40 mx-auto max-w-3xl rounded-xl border shadow-lg backdrop-blur sm:inset-x-6',
        props.className
      )}
      role='region'
      aria-label={t('Compare selection')}
    >
      {/* 单行布局：以前这里是 flex-wrap，窄屏或 chip 多时「清空/对比」会被挤到
          下一行，落在视口之外看起来像没有按钮。chip 区改成横向滚动。 */}
      <div className='flex flex-wrap items-center justify-between gap-x-2 gap-y-1.5 px-2.5 py-2 sm:gap-x-3 sm:px-3'>
        <span className='text-foreground flex shrink-0 items-center gap-1.5 text-xs font-medium'>
          <Columns2
            className='size-4 text-indigo-600 dark:text-indigo-300'
            aria-hidden='true'
          />
          {t('{{count}} selected', { count: props.selected.length })}
        </span>
        <div className='hover-scrollbar order-last flex w-full min-w-0 items-center gap-1.5 overflow-x-auto sm:order-none sm:w-auto sm:flex-1'>
          {props.selected.map((name) => (
            <span
              key={name}
              className='bg-muted inline-flex max-w-48 shrink-0 items-center gap-1 rounded-md py-0.5 pl-2 text-xs'
            >
              <span className='truncate' title={name}>
                {name}
              </span>
              <Button
                type='button'
                variant='ghost'
                size='icon-xs'
                onClick={() => props.onRemove(name)}
                className='text-muted-foreground'
                aria-label={t('Remove {{model}}', { model: name })}
              >
                <X className='size-3' aria-hidden='true' />
              </Button>
            </span>
          ))}
        </div>
        <div className='flex shrink-0 items-center gap-2'>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            className='h-7 text-xs'
            onClick={props.onClear}
          >
            {t('Clear')}
          </Button>
          <Button
            type='button'
            size='sm'
            className='h-7 text-xs'
            disabled={!ready}
            onClick={props.onCompare}
            title={
              ready
                ? undefined
                : t('Pick at least {{count}} models', { count: min })
            }
          >
            {t('Compare')}
          </Button>
        </div>
      </div>
    </div>,
    document.body
  )
}
