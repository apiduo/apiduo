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
import { render } from '@testing-library/react'

import * as apiMod from '../api'
import { ContactPage } from '../index'
import {
  newSection,
  resolveSections,
  writeSectionToLayer,
} from '../tree-utils'
import type { ContactTree } from '../types'

vi.mock('react-i18next', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-i18next')>()
  return {
    ...actual,
    useTranslation: () => ({ t: (s: string) => s }),
  }
})

vi.mock('@/components/layout', () => ({
  PublicLayout: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}))

vi.mock('../components/inquiry-dialog', () => ({
  InquiryDialog: () => null,
}))

function baseTree(): ContactTree {
  return {
    global: {
      fields: { enabled: true, title: 'Base title' },
      order: ['sec_global'],
      sections: {
        sec_global: {
          id: 'sec_global',
          title: 'Global group',
          layout: 'cards',
          cols: 2,
          accent: 'brand',
          enabled: true,
          items: [
            {
              id: 'it_g1',
              type: 'info_card',
              enabled: true,
              fields: { title: 'Notice', desc: 'Safe' },
            },
          ],
        },
      },
    },
    profiles: { 'dev-api': { fields: {}, sections: {}, order: [] } },
    sites: { main: { fields: {}, sections: {}, order: [] } },
  }
}

describe('E2E regression fixes (phase-1 extended testing)', () => {
  test('BUG-R1 regression: a brand-new group ID is written into sites.main via seedWhenMissing and prepended to order', () => {
    const seed = newSection('sec_new_brand', 'Brand new group')
    let next = writeSectionToLayer(
      baseTree(),
      seed.id,
      'dev-api',
      { kind: 'site', siteKey: 'main' },
      (cur) => ({ ...cur, title: seed.title }),
      seed
    )
    // Mirror handleSaveSectionMeta prepend behavior
    next = {
      ...next,
      sites: {
        ...next.sites,
        main: {
          ...next.sites.main,
          order: ['sec_new_brand', ...(next.sites.main?.order || []).filter((x) => x !== 'sec_new_brand')],
        },
      },
    }
    expect(next.sites?.main?.sections?.sec_new_brand?.title).toBe('Brand new group')
    // Three-layer merge order: Profile -> inherited Global -> site-added (ordered by site order).
    const secondSeed = newSection('sec_second_brand', 'Second new group')
    next = writeSectionToLayer(
      next,
      secondSeed.id,
      'dev-api',
      { kind: 'site', siteKey: 'main' },
      (cur) => ({ ...cur, title: secondSeed.title }),
      secondSeed
    )
    next = {
      ...next,
      sites: {
        ...next.sites,
        main: {
          ...next.sites.main,
          order: ['sec_second_brand', ...(next.sites.main?.order || []).filter((x) => x !== 'sec_second_brand')],
        },
      },
    }
    const resolved = resolveSections(next, 'main', 'dev-api')
    // Newly created site sections are prepended to site-added sections (after inherited profile/global sections).
    expect(resolved.map((s) => s.id)).toEqual(['sec_global', 'sec_second_brand', 'sec_new_brand'])
  })

  test('writeSectionToLayer without seed still refuses unknown IDs and does not corrupt tree', () => {
    const base = baseTree()
    const next = writeSectionToLayer(base, 'sec_nonexistent', 'dev-api', { kind: 'site', siteKey: 'main' }, (s) => s)
    expect(next.sites?.main?.sections?.sec_nonexistent).toBeUndefined()
  })

  test('contact_page=false placement switch hides /contact content (same gate as not-published)', () => {
    const pubData = {
      enabled: true,
      site_key: 'main',
      rolled_out: true,
      title: 'Visible Title',
      subtitle: '',
      fallback_email: '',
      reply_hours: '',
      biz_sla: '',
      placements: { home: true, contact_page: false, header_link: true, footer_icons: true, console_help: true },
      has_form: false,
      sections: [
        {
          id: 'sec_global',
          title: 'Global group',
          layout: 'cards',
          cols: 2,
          accent: 'brand',
          enabled: true,
          items: [{ id: 'it_g1', type: 'info_card', enabled: true, fields: { title: 'NoticeCard', desc: 'Safe' } }],
        },
      ],
    }
    const spy = vi.spyOn(apiMod, 'usePublicContact').mockReturnValue({
      data: pubData,
      isLoading: false,
    } as unknown as ReturnType<typeof apiMod.usePublicContact>)

    expect(render(<ContactPage />).container.innerHTML).not.toContain('Visible Title')

    spy.mockReturnValue({
      data: { ...pubData, placements: { ...pubData.placements, contact_page: true } },
      isLoading: false,
    } as unknown as ReturnType<typeof apiMod.usePublicContact>)
    expect(render(<ContactPage />).container.innerHTML).toContain('Visible Title')
  })
})
