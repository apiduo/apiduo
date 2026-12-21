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
import type { ColumnDef } from '@tanstack/react-table'
import { act, renderHook } from '@testing-library/react'
import i18next from 'i18next'
import { describe, expect, it } from 'vitest'

import type { ModelPriceCellOptions } from '../components/model-price-cell'
import { usePricingColumns } from '../components/pricing-columns'
import type { PricingModel } from '../types'

const baseOptions: ModelPriceCellOptions = {
  tokenUnit: 'M',
  priceRate: 1,
  usdExchangeRate: 7.2,
  showRechargePrice: false,
  selectedGroup: 'default',
}

function priceColumn(
  columns: ColumnDef<PricingModel>[]
): ColumnDef<PricingModel> | undefined {
  return columns.find(
    (column) => 'accessorKey' in column && column.accessorKey === 'price'
  )
}

function priceColumnCell(options: ModelPriceCellOptions) {
  const { result } = renderHook(() => usePricingColumns(options))
  return priceColumn(result.current)?.cell
}

describe('usePricingColumns memoization', () => {
  it('keeps model identity visible and leaves sorting to the toolbar', () => {
    const { result } = renderHook(() => usePricingColumns(baseOptions))
    expect(
      result.current.find(
        (column) =>
          'accessorKey' in column && column.accessorKey === 'model_name'
      )
    ).toMatchObject({ enableSorting: false, enableHiding: false })
    expect(
      result.current.every((column) => column.enableSorting === false)
    ).toBe(true)
  })

  it('returns the same column array while translator and options are unchanged', () => {
    const { result, rerender } = renderHook(
      ({ options }: { options: ModelPriceCellOptions }) =>
        usePricingColumns(options),
      { initialProps: { options: baseOptions } }
    )
    const first = result.current

    rerender({ options: baseOptions })
    expect(result.current).toBe(first)
    // Cell closures capture the options object; the memoized array must reuse
    // the very same closures as well.
    expect(priceColumn(result.current)?.cell).toBe(priceColumn(first)?.cell)
  })

  it.each<{
    field: keyof ModelPriceCellOptions
    value: number | boolean | string
  }>([
    { field: 'tokenUnit', value: 'K' },
    { field: 'priceRate', value: 0.5 },
    { field: 'usdExchangeRate', value: 7.5 },
    { field: 'showRechargePrice', value: true },
    { field: 'selectedGroup', value: 'vip' },
  ])('rebuilds the columns when $field changes', ({ field, value }) => {
    const { result, rerender } = renderHook(
      ({ options }: { options: ModelPriceCellOptions }) =>
        usePricingColumns(options),
      { initialProps: { options: baseOptions } }
    )
    const first = result.current
    const firstCell = priceColumn(first)?.cell

    rerender({ options: { ...baseOptions, [field]: value } })
    expect(result.current).not.toBe(first)
    expect(priceColumn(result.current)?.cell).not.toBe(firstCell)
  })

  it('rebuilds the columns when the language changes', async () => {
    const { result } = renderHook(() => usePricingColumns(baseOptions))
    const first = result.current

    await act(async () => {
      await i18next.changeLanguage('zh')
    })
    expect(result.current).not.toBe(first)
    expect(result.current.length).toBe(first.length)

    await act(async () => {
      await i18next.changeLanguage('en')
    })
  })

  it('keeps price cell closures bound to the options they were built with', () => {
    const firstCell = priceColumnCell(baseOptions)
    const secondCell = priceColumnCell({
      ...baseOptions,
      selectedGroup: 'vip',
    })
    expect(firstCell).toBeTypeOf('function')
    expect(secondCell).toBeTypeOf('function')
    expect(secondCell).not.toBe(firstCell)
  })
})
