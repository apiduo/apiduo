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
