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
import { Link } from '@tanstack/react-router'

import { usePublicContact } from './api'
import { BrandBadge } from './components/brand-icons'

// ContactFooterIcons 挂载在 Footer 底部区域：展示前 5 个已启用的社媒/扫码品牌小图标 + /contact 链接。
export function ContactFooterIcons() {
  const { data } = usePublicContact()
  if (!data || !data.enabled || !data.rolled_out || data.site_key !== 'main') return null
  if (!data.placements?.footer_icons) return null

  const socials: { id: string; label: string; brand: string; url?: string }[] = []
  for (const sec of data.sections) {
    for (const it of sec.items) {
      if (!it.enabled) continue
      if (it.type === 'social_link' || it.type === 'community_card') {
        socials.push({
          id: it.id,
          label: String(it.fields?.name || it.type),
          brand: String(it.fields?.brand || it.fields?.platform || 'globe'),
          url: String(it.fields?.url || ''),
        })
      } else if (it.type === 'qr_card') {
        socials.push({
          id: it.id,
          label: String(it.fields?.name || it.type),
          brand: 'wechat',
        })
      }
    }
  }
  if (!socials.length) return null

  return (
    <div className='mt-4 flex flex-wrap items-center justify-center gap-2.5 md:justify-start'>
      {socials.slice(0, 5).map((s) =>
        s.url ? (
          <a
            key={s.id}
            href={s.url}
            target='_blank'
            rel='noopener noreferrer'
            title={s.label}
            aria-label={s.label}
            className='opacity-85 transition-opacity hover:opacity-100'
          >
            <BrandBadge kind={s.brand} size='sm' />
          </a>
        ) : (
          <Link
            key={s.id}
            to='/contact'
            title={s.label}
            aria-label={s.label}
            className='opacity-85 transition-opacity hover:opacity-100'
          >
            <BrandBadge kind={s.brand} size='sm' />
          </Link>
        )
      )}
    </div>
  )
}
