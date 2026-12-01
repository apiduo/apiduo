import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { PlazaViewToggle } from '../components/plaza-view-toggle'

describe('plaza view toggle', () => {
  it('offers exactly the two ways to browse the catalog', () => {
    render(<PlazaViewToggle value='card' onChange={vi.fn()} />)
    expect(screen.getAllByRole('button')).toHaveLength(2)
    expect(screen.getByRole('button', { name: 'Card view' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Table view' })).toBeVisible()
  })

  it('no longer exposes the capability matrix', () => {
    // 矩阵与表格回答同一个问题，且没有能力数据时是一张空表，已移除。
    render(<PlazaViewToggle value='table' onChange={vi.fn()} />)
    expect(
      screen.queryByRole('button', { name: /matrix/i })
    ).not.toBeInTheDocument()
  })
})
