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
import { Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export interface ModelMappingRow {
  alias: string
  target: string
}

interface KeyModelMappingEditorProps {
  rows: ModelMappingRow[]
  onChange: (rows: ModelMappingRow[]) => void
  /** 目录里的模型名，用作输入提示；不强制选择，客户也可能手写 */
  models: string[]
  idPrefix: string
}

/**
 * Key 级模型映射的表格编辑器。
 *
 * 两列而不是 JSON 文本框：映射错了会按另一个模型计费，让运营对着大括号
 * 检查客户名和目录名，是把最容易出错的一步交给最不适合的人。
 *
 * 空行允许存在（输入到一半），序列化时会被丢掉 —— 见 serializeModelMapping。
 */
export function KeyModelMappingEditor({
  rows,
  onChange,
  models,
  idPrefix,
}: KeyModelMappingEditorProps) {
  const { t } = useTranslation()
  const listId = `${idPrefix}-model-mapping-targets`

  const update = (index: number, patch: Partial<ModelMappingRow>) => {
    onChange(rows.map((row, i) => (i === index ? { ...row, ...patch } : row)))
  }

  const remove = (index: number) => {
    onChange(rows.filter((_, i) => i !== index))
  }

  const add = () => {
    onChange([...rows, { alias: '', target: '' }])
  }

  return (
    <div className='flex flex-col gap-2'>
      <datalist id={listId}>
        {models.map((name) => (
          <option key={name} value={name} />
        ))}
      </datalist>

      {rows.length === 0 ? (
        <p className='text-muted-foreground text-xs'>
          {t('No mapping yet. Add a row to let this key use its own names.')}
        </p>
      ) : (
        <div className='flex flex-col gap-2'>
          {rows.map((row, index) => (
            <div
              key={row.alias || `row-${index}`}
              className='flex items-center gap-2'
            >
              <Input
                value={row.alias}
                onChange={(event) =>
                  update(index, { alias: event.target.value })
                }
                placeholder={t('Client name')}
                aria-label={t('Client name')}
                className='h-8 flex-1 font-mono text-xs'
              />
              <span className='text-muted-foreground shrink-0 text-xs'>→</span>
              <Input
                value={row.target}
                onChange={(event) =>
                  update(index, { target: event.target.value })
                }
                placeholder={t('Catalog model')}
                aria-label={t('Catalog model')}
                list={listId}
                className='h-8 flex-1 font-mono text-xs'
              />
              <Button
                type='button'
                variant='ghost'
                size='icon'
                className='size-8 shrink-0'
                onClick={() => remove(index)}
                aria-label={t('Remove mapping')}
              >
                <Trash2 className='size-3.5' />
              </Button>
            </div>
          ))}
        </div>
      )}

      <Button
        type='button'
        variant='outline'
        size='sm'
        className='w-fit'
        onClick={add}
      >
        <Plus data-icon='inline-start' />
        {t('Add mapping')}
      </Button>
    </div>
  )
}
