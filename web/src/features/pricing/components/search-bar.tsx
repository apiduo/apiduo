/* APIDUO:legacy-unmarked:BEGIN */
import { Search, X } from 'lucide-react'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'
import { cn } from '@/lib/utils'

export interface SearchBarProps {
  value: string
  onChange: (value: string) => void
  onClear: () => void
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

  // APIDUO:plaza:BEGIN
  return (
    <InputGroup
      className={cn(
        'border-border bg-background text-foreground hover:border-foreground/20 h-11 rounded-xl shadow-xs transition-colors dark:border-input dark:bg-background dark:hover:border-foreground/25 min-[1700px]:h-12',
        props.className
      )}
    >
      <InputGroupAddon className='text-muted-foreground pl-3'>
        <Search aria-hidden='true' className='size-4' />
      </InputGroupAddon>
      <InputGroupInput
        ref={inputRef}
        type='search'
        placeholder={t(
          'Search model, vendor, capability or endpoint — try "video" or "function calling"'
        )}
        value={props.value}
        onChange={(e) => props.onChange(e.target.value)}
        aria-label={t('Search models')}
        aria-keyshortcuts='/ Control+k Meta+k'
        className='placeholder:text-muted-foreground h-full text-sm min-[1700px]:text-[max(var(--text-base),1rem)]! sm:text-[15px] [&::-webkit-search-cancel-button]:hidden'
      />
      <InputGroupAddon align='inline-end' className='pr-3'>
        {props.value ? (
          <>
            {props.hint && (
              <span className='text-muted-foreground hidden text-xs tabular-nums sm:inline'>
                {props.hint}
              </span>
            )}
            <InputGroupButton
              size='icon-sm'
              onClick={() => {
                props.onClear()
                inputRef.current?.focus()
              }}
              aria-label={t('Clear search')}
            >
              <X aria-hidden='true' className='size-4' />
            </InputGroupButton>
          </>
        ) : (
          <kbd className='border-border bg-muted text-muted-foreground hidden rounded-md border px-1.5 py-0.5 font-mono text-xs sm:inline-block'>
            /
          </kbd>
        )}
      </InputGroupAddon>
    </InputGroup>
  )
  // APIDUO:plaza:END
}
/* APIDUO:legacy-unmarked:END */
