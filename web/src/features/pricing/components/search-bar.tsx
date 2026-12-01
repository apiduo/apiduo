import { Search, X } from 'lucide-react'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

export interface SearchBarProps {
  value: string
  onChange: (value: string) => void
  onClear: () => void
  placeholder?: string
  /** Result count shown inside the box, so typing has feedback right here. */
  hint?: string
  className?: string
}

export function SearchBar(props: SearchBarProps) {
  const { t } = useTranslation()
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    function handleKeyDown(e: KeyboardEvent) {
      // 中文输入法组词过程中会发 keydown（key 常是 Process）：此时抢 "/" 会把
      // 用户正在打的标点吞掉，并把焦点从别处拽走。
      if (e.isComposing || e.key === 'Process') return
      if ((e.metaKey || e.ctrlKey) && e.key === 'k') {
        e.preventDefault()
        inputRef.current?.focus()
      }
      // APIDUO:plaza:BEGIN
      // "/" focuses search the way it does on the sites this page replaces.
      // Skip it while the user is typing somewhere else.
      const target = e.target as HTMLElement | null
      const typing =
        target instanceof HTMLInputElement ||
        target instanceof HTMLTextAreaElement ||
        target?.isContentEditable === true
      if (e.key === '/' && !typing && !e.metaKey && !e.ctrlKey && !e.altKey) {
        e.preventDefault()
        inputRef.current?.focus()
      }
      // APIDUO:plaza:END
      if (e.key === 'Escape' && document.activeElement === inputRef.current) {
        inputRef.current?.blur()
      }
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [])

  return (
    <div className={cn('relative', props.className)}>
      <Search className='text-muted-foreground/60 pointer-events-none absolute top-1/2 left-3.5 size-4 -translate-y-1/2' />
      <input
        ref={inputRef}
        type='text'
        placeholder={props.placeholder || t('Search models...')}
        value={props.value}
        onChange={(e) => props.onChange(e.target.value)}
        className={cn(
          'border-border/50 bg-muted/40 placeholder:text-muted-foreground/50',
          'hover:border-border/80 hover:bg-muted/50',
          // 聚焦是一圈很淡的光晕，不是描边变粗：输入时视觉重量不该跳。
          'focus:border-primary/40 focus:bg-background focus:ring-primary/15 focus:ring-4',
          // APIDUO:plaza:BEGIN
          'h-11 w-full rounded-xl border pr-24 pl-10 text-sm transition-[background-color,border-color,box-shadow] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none motion-reduce:transition-none'
          // APIDUO:plaza:END
        )}
        aria-label={t('Search models')}
      />
      <div className='absolute top-1/2 right-2.5 flex -translate-y-1/2 items-center gap-1'>
        {props.value ? (
          <Button
            variant='ghost'
            size='icon'
            onClick={() => {
              props.onClear()
              // 清空后焦点留在框里：想换词重搜不用再点一次。
              inputRef.current?.focus()
            }}
            className='text-muted-foreground/60 hover:text-foreground size-7'
            aria-label={t('Clear search')}
          >
            <X className='size-4' />
          </Button>
        ) : (
          /* APIDUO:plaza:BEGIN */
          <kbd className='bg-muted text-muted-foreground pointer-events-none hidden rounded border px-1.5 py-0.5 font-mono text-[10px] sm:inline-block'>
            /
          </kbd>
          /* APIDUO:plaza:END */
        )}
        {props.value && props.hint && (
          <span className='text-muted-foreground/70 pointer-events-none hidden pr-1 text-[11.5px] tabular-nums sm:inline'>
            {props.hint}
          </span>
        )}
      </div>
    </div>
  )
}
