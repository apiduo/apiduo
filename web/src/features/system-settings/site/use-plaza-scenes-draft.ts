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
import { useEffect, useMemo, useRef, useState } from 'react'

import { BUILTIN_SCENE_CONDITIONS } from '@/features/pricing/lib/plaza'
import type { PlazaSceneCondition } from '@/features/pricing/types'

import {
  defaultValueFor,
  loadSceneRows,
  serializeSceneRows,
  validateSceneRows,
  type BuiltinSceneRow,
  type CustomSceneRow,
  type SceneRow,
} from './scene-config'

/** Scene edits and their last successfully saved snapshot. */
export function usePlazaScenesDraft(data: string) {
  const [rows, setRows] = useState<SceneRow[]>(() => loadSceneRows(data))
  // 内置场景默认收起条件：11 个全展开会把页面拉得很长。
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const [savedSnapshot, setSavedSnapshot] = useState(() =>
    serializeSceneRows(loadSceneRows(data))
  )

  const current = useMemo(() => serializeSceneRows(rows), [rows])
  const dirty = current !== savedSnapshot
  const errors = useMemo(() => validateSceneRows(rows), [rows])

  // 别处保存过时同步一次；有未保存改动就不覆盖。只跟 data 走：
  // 自己保存后组件会立刻把 dirty 归零，如果这时还没重新取回 options，
  // 用 dirty 当依赖会把旧 props 又写回表单，保存结果看起来像被撤销了。
  const rowsRef = useRef(rows)
  const snapshotRef = useRef(savedSnapshot)
  useEffect(() => {
    rowsRef.current = rows
    snapshotRef.current = savedSnapshot
  })
  useEffect(() => {
    if (serializeSceneRows(rowsRef.current) !== snapshotRef.current) return
    const next = loadSceneRows(data)
    setRows(next)
    setSavedSnapshot(serializeSceneRows(next))
  }, [data])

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

  const prepareSave = (translate: (key: string) => string) => {
    // 内置场景：名字还是翻译后的默认值、而且没隐藏，就等于没改过，
    // 存空 label 让序列化把它整条丢掉 —— 否则配置里留一行「enabled:true」
    // 会把默认名钉死，以后改默认文案时它不跟着变。
    const normalized = rows.map((row) =>
      row.kind === 'builtin' &&
      row.enabled &&
      row.label.trim() === translate(row.builtinLabel)
        ? { ...row, label: '' }
        : row
    )
    return {
      submitted: rows,
      rows: normalized,
      value: serializeSceneRows(normalized),
    }
  }

  const commitSaved = (prepared: ReturnType<typeof prepareSave>) => {
    setRows((current) =>
      current === prepared.submitted ? prepared.rows : current
    )
    setSavedSnapshot(prepared.value)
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

  return {
    rows,
    expanded,
    dirty,
    errors,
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
    prepareSave,
    commitSaved,
  }
}

export type PlazaScenesDraft = ReturnType<typeof usePlazaScenesDraft>
