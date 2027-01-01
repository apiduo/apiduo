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
import type { ChannelFieldSpec, ContactItem } from './types'

export function copyTextWithToast(
  text: string,
  successMsg: string,
  notify: { success: (m: string) => void; info: (m: string) => void }
) {
  if (navigator.clipboard) {
    void navigator.clipboard.writeText(text).then(
      () => notify.success(successMsg),
      () => notify.info(text)
    )
    return
  }
  notify.info(text)
}

export function validateItemLocally(
  item: ContactItem,
  fields: ChannelFieldSpec[],
  t: (s: string) => string
): string | null {
  const val = (k: string) => String(item.fields[k] ?? '').trim()
  if (item.enabled) {
    for (const f of fields) {
      if (f.required && !val(f.key)) {
        return `${t(f.label)} is required when the channel is enabled.`
      }
    }
  }
  for (const f of fields) {
    if (f.type === 'url' && val(f.key) && !val(f.key).startsWith('https://')) {
      return `${t(f.label)} must start with https:// (http:// or base64 is not allowed).`
    }
    if (f.type === 'email' && val(f.key) && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(val(f.key))) {
      return `${t(f.label)} is not a valid email address.`
    }
  }
  if (
    ['link_card', 'status_banner', 'social_link', 'community_card'].includes(item.type) &&
    val('url')
  ) {
    const u = val('url')
    if (!u.startsWith('https://') && !(u.startsWith('/') && !u.startsWith('//'))) {
      return 'Target URL must start with https:// or a single / path (javascript: is forbidden).'
    }
  }
  return null
}
