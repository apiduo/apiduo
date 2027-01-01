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
import { describe, expect, test, vi } from 'vitest'
import { render, screen } from '@testing-library/react'

import * as apiMod from '../api'
import { ContactPublicBlock } from '../components/contact-section'

vi.mock('react-i18next', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-i18next')>()
  return {
    ...actual,
    useTranslation: () => ({ t: (s: string) => s }),
  }
})

vi.mock('../components/inquiry-dialog', () => ({
  InquiryDialog: () => null,
}))

describe('phase 1 main-only public gate', () => {
  test('renders nothing for non-main site_key even if enabled=true', () => {
    vi.spyOn(apiMod, 'usePublicContact').mockReturnValue({
      data: {
        enabled: true,
        site_key: 'tokenduo.cn',
        rolled_out: false,
        title: 'Secret Title',
        subtitle: '',
        fallback_email: '',
        reply_hours: '',
        biz_sla: '',
        placements: { home: true, contact_page: true, header_link: true, footer_icons: true, console_help: true },
        has_form: false,
        sections: [],
      },
      isLoading: false,
    } as unknown as ReturnType<typeof apiMod.usePublicContact>)

    const { container } = render(<ContactPublicBlock placement='home' />)
    expect(container.innerHTML).toBe('')
    expect(screen.queryByText('Secret Title')).toBeNull()
  })

  test('renders nothing for main site_key when enabled=false or rolled_out=false', () => {
    const spy = vi.spyOn(apiMod, 'usePublicContact').mockReturnValue({
      data: {
        enabled: false,
        site_key: 'main',
        rolled_out: true,
        title: 'Hidden Main',
        subtitle: '',
        fallback_email: '',
        reply_hours: '',
        biz_sla: '',
        placements: { home: true, contact_page: true, header_link: true, footer_icons: true, console_help: true },
        has_form: false,
        sections: [],
      },
      isLoading: false,
    } as unknown as ReturnType<typeof apiMod.usePublicContact>)

    expect(render(<ContactPublicBlock placement='home' />).container.innerHTML).toBe('')
    spy.mockReturnValue({
      data: {
        enabled: true,
        site_key: 'main',
        rolled_out: false,
        title: 'Hidden Main',
        subtitle: '',
        fallback_email: '',
        reply_hours: '',
        biz_sla: '',
        placements: { home: true, contact_page: true, header_link: true, footer_icons: true, console_help: true },
        has_form: false,
        sections: [],
      },
      isLoading: false,
    } as unknown as ReturnType<typeof apiMod.usePublicContact>)
    expect(render(<ContactPublicBlock placement='home' />).container.innerHTML).toBe('')
  })
})
