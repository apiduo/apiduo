import { useEffect, useRef, useState } from 'react'

import { touchInvite } from '../api'
import type { CodingPlanInviteTouch } from '../types'

export function useInviteCapture() {
  const captured = useRef(false)
  const [candidate, setCandidate] = useState<CodingPlanInviteTouch | null>(null)
  const [capturing, setCapturing] = useState(
    () =>
      typeof window !== 'undefined' &&
      new URLSearchParams(window.location.search).has('invite')
  )

  useEffect(() => {
    if (captured.current) return
    captured.current = true
    const params = new URLSearchParams(window.location.search)
    const raw = params.get('invite')
    if (raw == null) {
      setCapturing(false)
      return
    }
    params.delete('invite')
    const query = params.toString()
    window.history.replaceState(
      window.history.state,
      '',
      `${window.location.pathname}${query ? `?${query}` : ''}${window.location.hash}`
    )

    const code = raw.trim().toUpperCase()
    if (!code) {
      setCapturing(false)
      return
    }
    void touchInvite(code)
      .then(setCandidate)
      .catch(() => setCandidate(null))
      .finally(() => setCapturing(false))
  }, [])

  return { candidate, capturing }
}
