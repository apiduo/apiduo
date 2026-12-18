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
import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

import {
  MAX_MODEL_PREFIXES,
  MAX_MODEL_PREFIX_LENGTH,
  parseModelPrefixes,
} from '../lib/draft'
import {
  modelSelections,
  addModelToPrefixes,
  isExactPrefixModel,
  removeModelFromPrefixes,
} from '../lib/model-scope'

/** 单次最多渲染的模型数：目录很大时避免一次铺满 DOM，仍可通过搜索缩小范围。 */
const MAX_VISIBLE_MODEL_OPTIONS = 60

type Props = {
  catalog: readonly string[]
  inheritedPrefixes?: readonly string[]
  prefixesText: string
  onPrefixesChange: (next: string) => void
  search: string
  onSearchChange: (next: string) => void
  searchLabel: string
  gridLabel: string
  prefixFieldLabel: string
  idPrefix: string
  summary: string
  matched: readonly string[]
  error?: string
  addAriaLabel?: (name: string) => string
  /** 追加模型后清空搜索词（通用模型卡片用；套餐编辑器保持输入以便连续添加）。 */
  clearSearchOnAdd?: boolean
}

export function ModelScopeEditor({
  catalog,
  inheritedPrefixes = [],
  prefixesText,
  onPrefixesChange,
  search,
  onSearchChange,
  searchLabel,
  gridLabel,
  prefixFieldLabel,
  idPrefix,
  summary,
  matched,
  error,
  addAriaLabel,
  clearSearchOnAdd = false,
}: Props) {
  const { t } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard()
  const prefixes = parseModelPrefixes(prefixesText)
  const query = search.trim().toLowerCase()
  const visible = modelSelections(
    catalog
      .filter((name) => name.toLowerCase().includes(query))
      .slice(0, MAX_VISIBLE_MODEL_OPTIONS),
    inheritedPrefixes,
    prefixes
  )
  const chip = (name: string, onRemove: () => void, isPrefix = false) => (
    <span
      key={name}
      className='bg-primary text-primary-foreground inline-flex max-w-full items-center rounded-full text-xs'
    >
      <button
        type='button'
        aria-label={t('Copy {{name}}', { name })}
        onClick={() => copyToClipboard(name)}
        className='truncate py-1.5 pl-3 hover:underline'
      >
        {name}
      </button>
      <button
        type='button'
        aria-label={
          isPrefix
            ? t('Remove {{name}}', { name })
            : t('Remove model {{name}}', { name })
        }
        onClick={onRemove}
        className='p-2'
      >
        <X className='size-3' />
      </button>
    </span>
  )
  return (
    <div className='grid min-w-0 gap-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='text-sm'>{summary}</span>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={!matched.length}
          onClick={() => copyToClipboard(matched.join('\n'))}
        >
          {t('Copy all models')}
        </Button>
      </div>
      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {error}
        </p>
      )}
      {catalog.length > 0 ? (
        <>
          <Input
            type='search'
            aria-label={searchLabel}
            placeholder={t('Search models')}
            value={search}
            onChange={(event) => onSearchChange(event.target.value)}
          />
          <div
            role='group'
            aria-label={gridLabel}
            className='flex max-h-64 flex-wrap gap-2 overflow-y-auto p-1'
          >
            {!visible.length && (
              <span className='text-muted-foreground text-sm'>
                {t('No models match your search.')}
              </span>
            )}
            {visible.map(({ name, selection }) => {
              if (selection === 'common') {
                return (
                  <Button
                    type='button'
                    key={name}
                    size='sm'
                    variant='secondary'
                    className='text-muted-foreground max-w-full rounded-full'
                    title={t('Included via common models')}
                    aria-label={t('Copy {{name}}', { name })}
                    onClick={() => copyToClipboard(name)}
                  >
                    <span className='truncate'>{name}</span>
                  </Button>
                )
              }
              if (selection === 'extra') {
                return chip(name, () =>
                  onPrefixesChange(
                    removeModelFromPrefixes(prefixesText, catalog, name)
                  )
                )
              }
              return (
                <Button
                  type='button'
                  key={name}
                  size='sm'
                  variant='outline'
                  className='max-w-full rounded-full'
                  aria-label={addAriaLabel?.(name)}
                  disabled={!isExactPrefixModel(name)}
                  title={
                    isExactPrefixModel(name)
                      ? undefined
                      : t(
                          'Cannot add: the model name contains separators or ends with *'
                        )
                  }
                  onClick={() => {
                    onPrefixesChange(addModelToPrefixes(prefixesText, name))
                    if (clearSearchOnAdd) onSearchChange('')
                  }}
                >
                  <span className='truncate'>{name}</span>
                </Button>
              )
            })}
          </div>
        </>
      ) : null}
      <details className='min-w-0 space-y-3'>
        <summary className='cursor-pointer text-sm font-medium'>
          {t('Advanced: edit prefixes')}
        </summary>
        <div className='flex flex-wrap gap-2'>
          {prefixes.map((prefix) =>
            chip(
              prefix,
              () =>
                onPrefixesChange(
                  prefixes.filter((item) => item !== prefix).join('\n')
                ),
              true
            )
          )}
        </div>
        <Textarea
          id={`${idPrefix}-prefixes`}
          aria-label={prefixFieldLabel}
          rows={5}
          className='font-mono text-xs'
          spellCheck={false}
          value={prefixesText}
          onChange={(event) => onPrefixesChange(event.target.value)}
        />
        <p className='text-muted-foreground text-xs'>
          {t(
            'One prefix per line. A trailing * means prefix match; without * the name must match exactly. Matching is case-insensitive. Up to {{count}} entries, {{length}} characters each.',
            { count: MAX_MODEL_PREFIXES, length: MAX_MODEL_PREFIX_LENGTH }
          )}
        </p>
        <div className='flex flex-wrap gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={!prefixes.length}
            onClick={() => copyToClipboard(prefixes.join('\n'))}
          >
            {t('Copy all prefixes')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={!prefixes.length}
            onClick={() => onPrefixesChange('')}
          >
            {t('Clear all prefixes')}
          </Button>
        </div>
      </details>
    </div>
  )
}
