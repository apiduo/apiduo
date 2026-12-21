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
import { describe, expect, test } from 'vitest'

import { AdminOnlyBadge } from '../admin-only-badge'

describe('AdminOnlyBadge', () => {
  test('renders the translated label when the section is admin-only', () => {
    render(<AdminOnlyBadge visible />)
    // The test i18n instance ships no resources, so a missing key comes back
    // verbatim. Asserting the key keeps this test independent of the locale
    // files while still proving the label goes through `t()`.
    expect(screen.getByText('Admin Only')).toBeInTheDocument()
  })

  test('carries the mark attribute the stylesheet keys on', () => {
    const { container } = render(<AdminOnlyBadge visible />)
    expect(
      container.querySelector('[data-apiduo="admin-badge"]')
    ).not.toBeNull()
  })

  test('renders nothing for a section every user can open', () => {
    const { container } = render(<AdminOnlyBadge visible={false} />)
    expect(container).toBeEmptyDOMElement()
  })

  test('renders nothing when the flag is omitted', () => {
    const { container } = render(<AdminOnlyBadge />)
    expect(container).toBeEmptyDOMElement()
  })
})
