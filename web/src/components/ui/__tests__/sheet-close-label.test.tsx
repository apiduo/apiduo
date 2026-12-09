import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { Sheet, SheetContent } from '../sheet'

function OpenSheet(props: { closeLabel?: string }) {
  return (
    <Sheet open>
      <SheetContent {...props}>body</SheetContent>
    </Sheet>
  )
}

describe('sheet close button', () => {
  it('keeps the English name when the caller does not translate it', async () => {
    render(<OpenSheet />)
    expect(
      await screen.findByRole('button', { name: 'Close' })
    ).toBeInTheDocument()
  })

  it('uses the provided label as the accessible name', async () => {
    render(<OpenSheet closeLabel='关闭' />)
    expect(
      await screen.findByRole('button', { name: '关闭' })
    ).toBeInTheDocument()
  })
})
