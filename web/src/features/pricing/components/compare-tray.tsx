import { X } from 'lucide-react'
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
        'bg-popover/95 supports-[backdrop-filter]:bg-popover/80 fixed inset-x-0 bottom-0 z-40 border-t backdrop-blur',
        props.className
      )}
      role='region'
      aria-label={t('Compare selection')}
    >
      {/* 单行布局：以前这里是 flex-wrap，窄屏或 chip 多时「清空/对比」会被挤到
          下一行，落在视口之外看起来像没有按钮。chip 区改成横向滚动。 */}
      <div className='mx-auto flex max-w-[1560px] items-center gap-2 px-3 py-2.5 sm:px-6 xl:px-8'>
        <span className='text-muted-foreground shrink-0 text-[12px]'>
          {t('{{count}} selected', { count: props.selected.length })}
        </span>
        <div className='flex min-w-0 flex-1 items-center gap-1.5 overflow-x-auto'>
          {props.selected.map((name) => (
            <span
              key={name}
              className='bg-muted inline-flex max-w-[220px] items-center gap-1 rounded px-1.5 py-0.5 font-mono text-[11.5px]'
            >
              <span className='truncate' title={name}>
                {name}
              </span>
              <button
                type='button'
                onClick={() => props.onRemove(name)}
                className='text-muted-foreground hover:text-foreground shrink-0'
                aria-label={t('Remove {{model}}', { model: name })}
              >
                <X className='size-3' />
              </button>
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
