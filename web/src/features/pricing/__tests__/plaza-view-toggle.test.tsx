import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { PlazaViewToggle } from '../components/plaza-view-toggle'

describe('plaza view toggle', () => {
  it('hides the capability matrix when no model declares a capability', () => {
    // 能力集为空时矩阵每格都是空白，第三个按钮只会把人带到一张空表。
    render(
      <PlazaViewToggle value='card' onChange={vi.fn()} showMatrix={false} />
    )
    expect(screen.getAllByRole('button')).toHaveLength(2)
    expect(
      screen.queryByRole('button', { name: 'Capability matrix' })
    ).not.toBeInTheDocument()
  })

  it('keeps three views when there are capabilities to compare', () => {
    render(<PlazaViewToggle value='card' onChange={vi.fn()} showMatrix />)
    expect(
      screen.getByRole('button', { name: 'Capability matrix' })
    ).toBeVisible()
  })
})
