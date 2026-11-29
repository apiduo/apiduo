import {
  ArrowDown,
  ArrowUp,
  ChevronDown,
  EyeOff,
  Plus,
  Save,
  Trash2,
  X,
} from 'lucide-react'
import { Fragment, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import {
  CAPABILITY_LABEL,
  MODALITY_LABEL,
} from '@/features/pricing/lib/catalog'
import { BUILTIN_SCENE_CONDITIONS } from '@/features/pricing/lib/plaza'
import {
  SCENE_ICON_NAMES,
  resolveSceneIcon,
} from '@/features/pricing/lib/scene-icons'
import type { PlazaSceneCondition } from '@/features/pricing/types'
import { cn } from '@/lib/utils'

import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import {
  SCENE_FIELDS,
  SCENE_OPS,
  defaultValueFor,
  loadSceneRows,
  opsFor,
  serializeSceneRows,
  specFor,
  validateSceneRows,
  type BuiltinSceneRow,
  type CustomSceneRow,
  type SceneRow,
} from './scene-config'

type PlazaScenesSectionProps = {
  data: string
}

/**
 * Editor for the plaza's scene chips.
 *
 * Built-ins are shown as rows too: hiding one is an ordinary decision and
 * should not require knowing its id. Only the differences are stored, so the
 * setting stays readable and a future built-in rename is not pinned by an old
 * save.
 */
export function PlazaScenesSection(props: PlazaScenesSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()

  const [rows, setRows] = useState<SceneRow[]>(() => loadSceneRows(props.data))
  // 内置场景默认收起条件：11 个全展开会把页面拉得很长。
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const [savedSnapshot, setSavedSnapshot] = useState(() =>
    serializeSceneRows(loadSceneRows(props.data))
  )

  const current = useMemo(() => serializeSceneRows(rows), [rows])
  const dirty = current !== savedSnapshot
  const errors = useMemo(() => validateSceneRows(rows), [rows])

  // 别处保存过（或首次加载完成）时同步一次；有未保存改动就不覆盖。
  useEffect(() => {
    if (dirty) return
    const next = loadSceneRows(props.data)
    setRows(next)
    setSavedSnapshot(serializeSceneRows(next))
  }, [props.data, dirty])

  const patchRow = (index: number, patch: Partial<CustomSceneRow>) => {
    setRows((prev) =>
      prev.map((row, i) =>
        i === index ? ({ ...row, ...patch } as SceneRow) : row
      )
    )
  }

  const patchCondition = (
    rowIndex: number,
    conditionIndex: number,
    patch: Partial<PlazaSceneCondition>
  ) => {
    setRows((prev) =>
      prev.map((row, i) =>
        i === rowIndex
          ? {
              ...row,
              conditions: row.conditions.map((condition, j) =>
                j === conditionIndex ? { ...condition, ...patch } : condition
              ),
            }
          : row
      )
    )
  }

  const addCondition = (rowIndex: number) => {
    setRows((prev) =>
      prev.map((row, i) =>
        i === rowIndex
          ? {
              ...row,
              conditions: [
                ...row.conditions,
                {
                  field: 'output_modalities',
                  op: 'has' as const,
                  value: defaultValueFor('output_modalities'),
                },
              ],
            }
          : row
      )
    )
  }

  const removeCondition = (rowIndex: number, conditionIndex: number) => {
    setRows((prev) =>
      prev.map((row, i) =>
        i === rowIndex
          ? {
              ...row,
              conditions: row.conditions.filter((_, j) => j !== conditionIndex),
            }
          : row
      )
    )
  }

  const resetConditions = (rowIndex: number) => {
    setRows((prev) =>
      prev.map((row, i) =>
        i === rowIndex && row.kind === 'builtin'
          ? {
              ...row,
              conditions: BUILTIN_SCENE_CONDITIONS[row.id] ?? [],
            }
          : row
      )
    )
  }

  const toggleExpanded = (id: string) => {
    setExpanded((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const addScene = () => {
    setRows((prev) => [
      ...prev,
      {
        kind: 'custom',
        id: '',
        label: '',
        enabled: true,
        conditions: [
          {
            field: 'output_modalities',
            op: 'has',
            value: defaultValueFor('output_modalities'),
          },
        ],
        icon: 'sparkles',
      },
    ])
  }

  const removeScene = (index: number) => {
    setRows((prev) => prev.filter((_, i) => i !== index))
  }

  const moveScene = (index: number, direction: -1 | 1) => {
    setRows((prev) => {
      const target = index + direction
      if (target < 0 || target >= prev.length) return prev
      // 内置和自定义一起排：顺序是整行的属性，不是自定义场景的内部属性。
      const next = [...prev]
      ;[next[index], next[target]] = [next[target], next[index]]
      return next
    })
  }

  const handleSave = async () => {
    // 内置场景：名字还是翻译后的默认值、而且没隐藏，就等于没改过，
    // 存空 label 让序列化把它整条丢掉 —— 否则配置里留一行「enabled:true」
    // 会把默认名钉死，以后改默认文案时它不跟着变。
    const normalized = rows.map((row) =>
      row.kind === 'builtin' &&
      row.enabled &&
      row.label.trim() === t(row.builtinLabel)
        ? { ...row, label: '' }
        : row
    )
    const value = serializeSceneRows(normalized)
    await updateOption.mutateAsync({
      key: 'console_setting.plaza_scenes',
      value,
    })
    setRows(normalized)
    setSavedSnapshot(value)
  }

  const builtInRows = rows
    .map((row, index) => ({ row, index }))
    .filter(
      (entry): entry is { row: BuiltinSceneRow; index: number } =>
        entry.row.kind === 'builtin'
    )
  const customRows = rows
    .map((row, index) => ({ row, index }))
    .filter(
      (entry): entry is { row: CustomSceneRow; index: number } =>
        entry.row.kind === 'custom'
    )

  return (
    <SettingsSection title={t('Model plaza scenes')}>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Scenes are the shortcut filters above the price list. Built-in scenes can be renamed or hidden; a custom scene matches every condition below.'
        )}
      </p>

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

      {errors.length > 0 && (
        <ul className='text-destructive space-y-0.5 text-xs'>
          {errors.map((error, index) => (
            <li
              // oxlint-disable-next-line react/no-array-index-key -- 提示是一次性渲染的，没有稳定标识。
              key={index}
            >
              · {t(error.key, error.params)}
            </li>
          ))}
        </ul>
      )}

      <div className='flex items-center gap-2'>
        <Button
          type='button'
          size='sm'
          onClick={handleSave}
          disabled={!dirty || errors.length > 0 || updateOption.isPending}
        >
          <Save className='mr-1.5 size-3.5' />
          {updateOption.isPending ? t('Saving...') : t('Save Settings')}
        </Button>
        {dirty && (
          <span className='text-muted-foreground text-xs'>
            {t('Unsaved changes')}
          </span>
        )}
      </div>
    </SettingsSection>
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
        {Icon ? (
          <Icon className='text-muted-foreground size-4' aria-hidden />
        ) : null}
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
