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
  className?: string
}

/**
 * Three-way view switch for the plaza.
 *
 * Not `DataTableViewModeToggle`: that control is shared by every console table
 * and has two modes. Adding a third here keeps the shared one honest.
 */
export function PlazaViewToggle(props: PlazaViewToggleProps) {
  const { t } = useTranslation()

  return (
    <div
      role='group'
      aria-label={t('View mode')}
      className={cn(
        'bg-muted/60 inline-flex h-8 items-center rounded-lg border p-0.5',
        props.className
      )}
    >
      {SEGMENTS.map((segment) => {
        const Icon = segment.icon
        const active = segment.value === props.value
        return (
          <Tooltip key={segment.value}>
            <TooltipTrigger
              render={
                <Button
                  type='button'
                  variant={active ? 'default' : 'ghost'}
                  size='icon-sm'
                  onClick={() => props.onChange(segment.value)}
                  aria-label={t(segment.label)}
                  aria-pressed={active}
                  className='h-full w-7'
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
