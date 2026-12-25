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
import {
  ArrowDown,
  ArrowUp,
  ChevronDown,
  EyeOff,
  Plus,
  Trash2,
  X,
} from 'lucide-react'
import { createElement, Fragment } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import {
  CAPABILITY_LABEL,
  MODALITY_LABEL,
} from '@/features/pricing/lib/catalog'
import {
  SCENE_ICON_NAMES,
  resolveSceneIcon,
} from '@/features/pricing/lib/scene-icons'
import type { PlazaSceneCondition } from '@/features/pricing/types'
import { cn } from '@/lib/utils'

import {
  SCENE_FIELDS,
  SCENE_OPS,
  defaultValueFor,
  opsFor,
  specFor,
} from './scene-config'
import type { PlazaScenesDraft } from './use-plaza-scenes-draft'

/**
 * Scene chip editor: preview row, built-in scene rows and custom scene cards.
 *
 * Purely presentational over `usePlazaScenesDraft`: the combined model plaza
 * settings page owns the save button so banner and scenes commit together.
 */
export function PlazaScenesEditor(props: { draft: PlazaScenesDraft }) {
  const { t } = useTranslation()
  const {
    rows,
    expanded,
    builtInRows,
    customRows,
    patchRow,
    patchCondition,
    addCondition,
    removeCondition,
    resetConditions,
    toggleExpanded,
    addScene,
    removeScene,
    moveScene,
  } = props.draft

  return (
    <>
      {/* 所见即所得：这一排就是广场价格表上方那排 chip，顺序与显隐同步。 */}
      <div className='bg-muted/20 rounded-lg border p-3'>
        <div className='text-muted-foreground mb-2 text-xs font-medium'>
          {t('Preview')}
        </div>
        <div className='flex flex-wrap gap-2'>
          {rows
            .filter((row) => row.enabled)
            .map((row, previewIndex) => {
              const Icon = resolveSceneIcon(row.icon)
              const label =
                row.kind === 'builtin'
                  ? row.label.trim() || t(row.builtinLabel)
                  : row.label.trim() || row.id.trim() || '—'
              return (
                <span
                  // oxlint-disable-next-line react/no-array-index-key -- 草稿场景的 id 可能为空，预览不需要稳定身份。
                  key={`${row.kind}-${row.id}-${previewIndex}`}
                  className='bg-background inline-flex max-w-[220px] items-center gap-1.5 rounded-full border px-3 py-1 text-xs'
                >
                  {Icon && <Icon className='size-3.5 shrink-0' aria-hidden />}
                  <span className='truncate'>{label}</span>
                </span>
              )
            })}
          {rows.every((row) => !row.enabled) && (
            <span className='text-muted-foreground text-xs'>—</span>
          )}
        </div>
      </div>

      <div className='space-y-2'>
        <h4 className='text-sm font-medium'>
          {t('Built-in scenes')}
          <span className='text-muted-foreground ms-1.5 font-normal tabular-nums'>
            {builtInRows.filter((entry) => entry.row.enabled).length}/
            {builtInRows.length}
          </span>
        </h4>
        <div className='divide-border rounded-lg border'>
          {builtInRows.map(({ row, index }) => (
            <Fragment key={row.id}>
              <div
                className={cn(
                  'hover:bg-muted/30 flex flex-wrap items-center gap-2 border-b p-2.5 transition-colors last:border-b-0',
                  !row.enabled && 'opacity-70'
                )}
              >
                <Switch
                  checked={row.enabled}
                  onCheckedChange={(checked) =>
                    patchRow(index, { enabled: checked })
                  }
                  aria-label={t('Show scene')}
                />
                {/* 固定宽度：id 长短不一时，后面的控件不能左右跳。 */}
                <code className='bg-muted text-muted-foreground w-16 shrink-0 truncate rounded px-1.5 py-0.5 text-center font-mono text-xs'>
                  {row.id}
                </code>
                {/* 名称占满剩余宽度；窄屏时右侧组整体换到第二行。 */}
                <Input
                  value={row.label}
                  onChange={(event) =>
                    patchRow(index, { label: event.target.value })
                  }
                  placeholder={t(row.builtinLabel)}
                  className='h-8 min-w-[120px] flex-1 text-sm'
                  aria-label={t('Display name')}
                />
                <div className='flex shrink-0 items-center gap-1 max-sm:ms-auto'>
                  <IconPicker
                    value={row.icon}
                    onChange={(icon) => patchRow(index, { icon })}
                  />
                  {/* 状态占位槽：隐藏行只加一个图标，不挤动右侧按钮。 */}
                  <span className='flex w-4 shrink-0 justify-center'>
                    {!row.enabled && (
                      <EyeOff
                        className='text-muted-foreground size-4'
                        aria-hidden
                      />
                    )}
                  </span>
                  {row.id !== 'all' ? (
                    <Button
                      type='button'
                      variant='ghost'
                      size='sm'
                      className='text-muted-foreground h-7 w-[110px] shrink-0 justify-start px-1.5 text-xs'
                      onClick={() => toggleExpanded(row.id)}
                      aria-expanded={expanded.has(row.id)}
                    >
                      <ChevronDown
                        className={cn(
                          'mr-1 size-3 transition-transform',
                          expanded.has(row.id) && 'rotate-180'
                        )}
                      />
                      {t('Conditions')} ({row.conditions.length})
                    </Button>
                  ) : (
                    <span className='w-[110px] shrink-0' aria-hidden />
                  )}
                  <div className='flex items-center'>
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon'
                      className='size-7'
                      onClick={() => moveScene(index, -1)}
                      disabled={index === 0}
                      aria-label={t('Move up')}
                    >
                      <ArrowUp className='size-3.5' />
                    </Button>
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon'
                      className='size-7'
                      onClick={() => moveScene(index, 1)}
                      // 末尾是自定义区的起点：内置最后一行仍然可以继续往下换。
                      disabled={index === rows.length - 1}
                      aria-label={t('Move down')}
                    >
                      <ArrowDown className='size-3.5' />
                    </Button>
                  </div>
                </div>
              </div>
              {expanded.has(row.id) && (
                <div className='bg-muted/30 mt-1 space-y-2 rounded-md px-2.5 py-2'>
                  <ConditionRows
                    conditions={row.conditions}
                    onPatch={(conditionIndex, patch) =>
                      patchCondition(index, conditionIndex, patch)
                    }
                    onAdd={() => addCondition(index)}
                    onRemove={(conditionIndex) =>
                      removeCondition(index, conditionIndex)
                    }
                  />
                  <Button
                    type='button'
                    variant='ghost'
                    size='sm'
                    className='text-muted-foreground h-6 px-1 text-[11px]'
                    onClick={() => resetConditions(index)}
                  >
                    {t('Reset to default')}
                  </Button>
                </div>
              )}
            </Fragment>
          ))}
        </div>
      </div>

      <div className='space-y-2'>
        <div className='flex items-center justify-between gap-2'>
          <h4 className='text-sm font-medium'>
            {t('Custom scenes')}
            <span className='text-muted-foreground ms-1.5 font-normal tabular-nums'>
              {customRows.length}
            </span>
          </h4>
          <Button type='button' variant='outline' size='sm' onClick={addScene}>
            <Plus className='mr-1.5 size-3.5' />
            {t('Add scene')}
          </Button>
        </div>

        {customRows.length === 0 ? (
          <p className='text-muted-foreground rounded-lg border border-dashed px-3 py-4 text-center text-xs'>
            {t('No custom scenes yet.')}
          </p>
        ) : (
          customRows.map(({ row, index }) => (
            <div
              // oxlint-disable-next-line react/no-array-index-key -- 新行的 id 还在输入，没有稳定身份可用。
              key={`custom-${index}`}
              className='space-y-2.5 rounded-lg border p-3'
            >
              <div className='flex flex-wrap items-center gap-2'>
                <Input
                  value={row.id}
                  onChange={(event) =>
                    patchRow(index, { id: event.target.value })
                  }
                  placeholder={t('Scene id')}
                  className='h-8 w-[140px] font-mono text-sm'
                  aria-label={t('Scene id')}
                />
                <Input
                  value={row.label}
                  onChange={(event) =>
                    patchRow(index, { label: event.target.value })
                  }
                  placeholder={t('Display name')}
                  className='h-8 min-w-[160px] flex-1 text-sm'
                  aria-label={t('Display name')}
                />
                <IconPicker
                  value={row.icon}
                  onChange={(icon) => patchRow(index, { icon })}
                />
                <label className='text-muted-foreground flex items-center gap-1.5 text-xs'>
                  <Switch
                    checked={row.enabled}
                    onCheckedChange={(checked) =>
                      patchRow(index, { enabled: checked })
                    }
                  />
                  {t('Enabled')}
                </label>
                <div className='ml-auto flex items-center gap-1'>
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    className='size-7'
                    onClick={() => moveScene(index, -1)}
                    aria-label={t('Move up')}
                  >
                    <ArrowUp className='size-3.5' />
                  </Button>
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    className='size-7'
                    onClick={() => moveScene(index, 1)}
                    aria-label={t('Move down')}
                  >
                    <ArrowDown className='size-3.5' />
                  </Button>
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    className='text-destructive size-7'
                    onClick={() => removeScene(index)}
                    aria-label={t('Delete')}
                  >
                    <Trash2 className='size-3.5' />
                  </Button>
                </div>
              </div>

              <ConditionRows
                conditions={row.conditions}
                onPatch={(conditionIndex, patch) =>
                  patchCondition(index, conditionIndex, patch)
                }
                onAdd={() => addCondition(index)}
                onRemove={(conditionIndex) =>
                  removeCondition(index, conditionIndex)
                }
              />
            </div>
          ))
        )}
      </div>
    </>
  )
}

type ConditionRowsProps = {
  conditions: PlazaSceneCondition[]
  onPatch: (index: number, patch: Partial<PlazaSceneCondition>) => void
  onAdd: () => void
  onRemove: (index: number) => void
}

/** 一条条件就是「字段 + 算子 + 值」。内置场景和自定义场景共用这一份。 */
function ConditionRows(props: ConditionRowsProps) {
  const { t } = useTranslation()

  const optionLabel = (
    field: PlazaSceneCondition['field'],
    value: string
  ): string => {
    if (field === 'capabilities') {
      const label = (CAPABILITY_LABEL as Record<string, string>)[value]
      return t(label ?? value)
    }
    if (field === 'input_modalities' || field === 'output_modalities') {
      const label = (MODALITY_LABEL as Record<string, string>)[value]
      return t(label ?? value)
    }
    return value
  }

  return (
    <div className='space-y-1.5'>
      {props.conditions.map((condition, conditionIndex) => {
        const spec = specFor(condition.field)
        return (
          <div
            // oxlint-disable-next-line react/no-array-index-key -- 条件没有独立 id，顺序即身份（不支持条件排序）。
            key={`condition-${conditionIndex}`}
            className='flex flex-wrap items-center gap-1.5'
          >
            <NativeSelect
              value={condition.field}
              onChange={(event) => {
                const field = event.target.value as PlazaSceneCondition['field']
                props.onPatch(conditionIndex, {
                  field,
                  op: opsFor(field)[0],
                  value: defaultValueFor(field),
                })
              }}
              className='h-8 w-[150px] text-xs'
              aria-label={t('Field')}
            >
              {SCENE_FIELDS.map((field) => (
                <NativeSelectOption key={field.value} value={field.value}>
                  {t(field.label)}
                </NativeSelectOption>
              ))}
            </NativeSelect>

            <NativeSelect
              value={condition.op}
              onChange={(event) =>
                props.onPatch(conditionIndex, {
                  op: event.target.value as PlazaSceneCondition['op'],
                })
              }
              className='h-8 w-[110px] text-xs'
              aria-label={t('Condition operator')}
            >
              {spec.ops.map((op) => (
                <NativeSelectOption key={op} value={op}>
                  {t(SCENE_OPS[op])}
                </NativeSelectOption>
              ))}
            </NativeSelect>

            {spec.kind === 'select' ? (
              <NativeSelect
                value={String(condition.value ?? '')}
                onChange={(event) =>
                  props.onPatch(conditionIndex, { value: event.target.value })
                }
                className='h-8 w-[150px] text-xs'
                aria-label={t('Value')}
              >
                {(spec.options ?? []).map((option) => (
                  <NativeSelectOption key={option} value={option}>
                    {optionLabel(condition.field, option)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            ) : (
              <Input
                type={spec.kind === 'number' ? 'number' : 'text'}
                min={spec.kind === 'number' ? 0 : undefined}
                value={String(condition.value ?? '')}
                onChange={(event) =>
                  props.onPatch(conditionIndex, {
                    value:
                      spec.kind === 'number'
                        ? Number(event.target.value)
                        : event.target.value,
                  })
                }
                className={cn(
                  'h-8 text-xs',
                  spec.kind === 'number' ? 'w-[130px]' : 'w-[180px]'
                )}
                aria-label={t('Value')}
              />
            )}

            <Button
              type='button'
              variant='ghost'
              size='icon'
              className='text-muted-foreground size-7'
              onClick={() => props.onRemove(conditionIndex)}
              // 0 条条件等于「匹配不到任何模型」，最后一条不给删。
              disabled={props.conditions.length <= 1}
              aria-label={t('Remove condition')}
            >
              <X className='size-3.5' />
            </Button>
          </div>
        )
      })}

      <Button
        type='button'
        variant='ghost'
        size='sm'
        className='text-muted-foreground h-7 px-1.5 text-xs'
        onClick={props.onAdd}
      >
        <Plus className='mr-1 size-3' />
        {t('Add condition')}
      </Button>
    </div>
  )
}

function IconPicker(props: {
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const Icon = resolveSceneIcon(props.value)

  return (
    <div className='flex items-center gap-1'>
      <span className='flex size-4 items-center justify-center'>
        {Icon
          ? createElement(Icon, {
              className: 'text-muted-foreground size-4',
              'aria-hidden': true,
            })
          : null}
      </span>
      <NativeSelect
        value={props.value}
        onChange={(event) => props.onChange(event.target.value)}
        className='h-8 w-[120px] text-xs'
        aria-label={t('Icon')}
      >
        <NativeSelectOption value=''>{t('None')}</NativeSelectOption>
        {SCENE_ICON_NAMES.map((name) => (
          <NativeSelectOption key={name} value={name}>
            {name}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </div>
  )
}
