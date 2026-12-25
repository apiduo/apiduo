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
import { useEffect, useRef, useState } from 'react'

import { touchInvite } from '../api'
import type { CodingPlanInviteTouch } from '../types'

/** 地址栏里的邀请码（大写）；没有或为空时返回空串。 */
function readInviteCode(): string {
  if (typeof window === 'undefined') return ''
  return (new URLSearchParams(window.location.search).get('invite') ?? '')
    .trim()
    .toUpperCase()
}

export function useInviteCapture() {
  const captured = useRef(false)
  const [candidate, setCandidate] = useState<CodingPlanInviteTouch | null>(null)
  // 只有带着可用邀请码进页面才处于「捕获中」；空参数/无参数直接就是 false。
  const [capturing, setCapturing] = useState(() => readInviteCode() !== '')

  useEffect(() => {
    if (captured.current) return
    captured.current = true
    const params = new URLSearchParams(window.location.search)
    const raw = params.get('invite')
    if (raw == null) return
    params.delete('invite')
    const query = params.toString()
    window.history.replaceState(
      window.history.state,
      '',
      `${window.location.pathname}${query ? `?${query}` : ''}${window.location.hash}`
    )

    const code = raw.trim().toUpperCase()
    if (!code) return
    void touchInvite(code)
      .then(setCandidate)
      .catch(() => setCandidate(null))
      .finally(() => setCapturing(false))
  }, [])

  return { candidate, capturing }
}
