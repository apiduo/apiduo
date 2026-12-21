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
import { Check, Copy, Minus, Search } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

import { buildCodingPlanModelMatrix, isModelRule } from '../lib/plan-compare'
import type { CodingPlanLandingPlan } from '../types'

/**
 * 模型清单与套餐对比表：
 * - 行 = 各在售套餐的模型并集；列 = 套餐（✓ 表示该档包含此模型）；
 * - 支持按模型名过滤，单行「复制模型名」与「复制可见模型」（剪贴板失败时给出提示）；
 * - 条目是白名单通配规则（`qwen3*`，后端未解析出具体模型名时的回退）时标注为规则；
 * - 只有一个套餐时退化为「模型清单」两列表格。
 */
export function PlanModelTable(props: { plans: CodingPlanLandingPlan[] }) {
  const { t } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard({ notify: false })
  const [query, setQuery] = useState('')
  // 复制成功态按「操作来源 + 条目」记录：只剩一行时行复制与「复制全部」文本相同，
  // 不能只比较文本，否则两个按钮会同时显示已复制。
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const [copyFailed, setCopyFailed] = useState(false)
  const resetTimer = useRef<number | undefined>(undefined)

  useEffect(
    () => () => {
      if (resetTimer.current) window.clearTimeout(resetTimer.current)
    },
    []
  )

  const matrix = useMemo(
    () => buildCodingPlanModelMatrix(props.plans),
    [props.plans]
  )
  if (matrix.columns.length === 0 || matrix.rows.length === 0) return null

  const normalizedQuery = query.trim().toLowerCase()
  const rows = normalizedQuery
    ? matrix.rows.filter((row) =>
        row.model.toLowerCase().includes(normalizedQuery)
      )
    : matrix.rows
  const visibleModelsText = rows.map((row) => row.model).join('\n')
  const tableLabel = t('Model list and plan comparison')

  const copy = async (key: string, text: string) => {
    const ok = await copyToClipboard(text)
    if (resetTimer.current) window.clearTimeout(resetTimer.current)
    if (!ok) {
      setCopiedKey(null)
      setCopyFailed(true)
      return
    }
    setCopyFailed(false)
    setCopiedKey(key)
    resetTimer.current = window.setTimeout(() => setCopiedKey(null), 2000)
  }

  const allCopied = copiedKey === 'all' && rows.length > 0

  return (
    <div className='cpl-mt'>
      <div className='cpl-mt-bar'>
        <label className='cpl-mt-search'>
          <Search size={15} aria-hidden='true' />
          <input
            type='search'
            className='cpl-mt-input'
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder={t('Search models')}
            aria-label={t('Search models')}
            autoComplete='off'
            spellCheck={false}
          />
        </label>
        <span className='cpl-mt-count' role='status' aria-live='polite'>
          {rows.length} / {matrix.rows.length}
        </span>
        <button
          type='button'
          className='cpl-mt-copyall'
          disabled={rows.length === 0}
          onClick={() => void copy('all', visibleModelsText)}
        >
          {allCopied ? (
            <Check size={14} aria-hidden='true' />
          ) : (
            <Copy size={14} aria-hidden='true' />
          )}
          {allCopied ? t('Copied') : t('Copy all models')}
        </button>
      </div>
      {copyFailed ? (
        <p className='cpl-mt-error' role='alert'>
          {t('Failed to copy to clipboard')}
        </p>
      ) : null}
      {rows.length === 0 ? (
        <p className='cpl-mt-empty'>{t('No matching models')}</p>
      ) : (
        <div
          className='cpl-mt-scroll'
          tabIndex={0}
          role='region'
          aria-label={tableLabel}
        >
          <table className='cpl-mt-table'>
            <caption className='sr-only'>{tableLabel}</caption>
            <thead>
              <tr>
                <th scope='col' className='cpl-mt-th-model'>
                  {t('Model')}
                </th>
                {matrix.columns.map((column) => (
                  <th key={column.id} scope='col' className='cpl-mt-th-plan'>
                    {column.title}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => {
                const rowCopyKey = `row:${row.model}`
                const rowCopied = copiedKey === rowCopyKey
                const rule = isModelRule(row.model)
                return (
                  <tr key={row.model}>
                    <th scope='row' className='cpl-mt-model'>
                      <span className='cpl-mt-model-in'>
                        <span className='cpl-mt-name'>{row.model}</span>
                        {rule ? (
                          <span className='cpl-mt-rule'>
                            {t('Allowlist rule')}
                          </span>
                        ) : null}
                        <button
                          type='button'
                          className='cpl-mt-copy'
                          onClick={() => void copy(rowCopyKey, row.model)}
                          aria-label={
                            rowCopied
                              ? t('Copied')
                              : t('Copy {{name}}', { name: row.model })
                          }
                        >
                          {rowCopied ? (
                            <Check size={13} aria-hidden='true' />
                          ) : (
                            <Copy size={13} aria-hidden='true' />
                          )}
                        </button>
                      </span>
                    </th>
                    {matrix.columns.map((column) => {
                      const included = row.planIds.includes(column.id)
                      return (
                        <td
                          key={column.id}
                          className={`cpl-mt-cell${included ? ' is-in' : ''}`}
                        >
                          {included ? (
                            <Check size={15} aria-hidden='true' />
                          ) : (
                            <Minus size={15} aria-hidden='true' />
                          )}
                          <span className='sr-only'>
                            {included
                              ? t('Included in this plan')
                              : t('Not included in this plan')}
                          </span>
                        </td>
                      )
                    })}
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}
