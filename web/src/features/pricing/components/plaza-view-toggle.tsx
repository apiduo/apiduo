import { Grid2X2, Grid3X3, Table2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import { VIEW_MODES, type ViewMode } from '../constants'

const SEGMENTS: {
  value: ViewMode
  icon: React.ComponentType<{ className?: string }>
  label: string
}[] = [
  { value: VIEW_MODES.CARD, icon: Grid2X2, label: 'Card view' },
  { value: VIEW_MODES.TABLE, icon: Table2, label: 'Table view' },
  { value: VIEW_MODES.MATRIX, icon: Grid3X3, label: 'Capability matrix' },
]

export interface PlazaViewToggleProps {
  value: ViewMode
  onChange: (value: ViewMode) => void
  /**
   * The matrix compares declared capabilities. When no model declares any, the
   * table is blank and the third segment is a dead end, so it stays hidden.
   */
  showMatrix?: boolean
  className?: string
}

/**
 * View switch for the plaza.
 *
 * Not `DataTableViewModeToggle`: that control is shared by every console table
 * and has two modes. The matrix segment is data-driven: it only appears when
 * some model declares a capability, otherwise it compares nothing.
 */
export function PlazaViewToggle(props: PlazaViewToggleProps) {
  const { t } = useTranslation()
  const segments =
    props.showMatrix === false
      ? SEGMENTS.filter((segment) => segment.value !== VIEW_MODES.MATRIX)
      : SEGMENTS

  return (
    <div
      role='group'
      aria-label={t('View mode')}
      className={cn(
        'bg-muted/70 border-border/60 inline-flex h-8 items-center rounded-[11px] border p-0.5',
        props.className
      )}
    >
      {segments.map((segment) => {
        const Icon = segment.icon
        const active = segment.value === props.value
        return (
          <Tooltip key={segment.value}>
            <TooltipTrigger
              render={
                <Button
                  type='button'
                  variant={active ? 'secondary' : 'ghost'}
                  size='icon-sm'
                  onClick={() => props.onChange(segment.value)}
                  aria-label={t(segment.label)}
                  aria-pressed={active}
                  className={cn(
                    'h-full w-7 rounded-[8px] transition-[background-color,color,box-shadow,transform] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)] active:scale-[0.92] motion-reduce:transition-none motion-reduce:active:scale-100',
                    active && 'shadow-[0_1px_2px_rgba(0,0,0,0.08)]'
                  )}
                >
                  <Icon className='size-3.5' />
                </Button>
              }
            />
            <TooltipContent side='bottom' className='text-xs'>
              {t(segment.label)}
            </TooltipContent>
          </Tooltip>
        )
      })}
    </div>
  )
}
