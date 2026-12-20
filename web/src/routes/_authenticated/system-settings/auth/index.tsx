import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:perf-sections:BEGIN */
import { AUTH_DEFAULT_SECTION } from '@/features/system-settings/section-meta'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute('/_authenticated/system-settings/auth/')({
  beforeLoad: () => {
    throw redirect({
      to: '/system-settings/auth/$section',
      params: { section: AUTH_DEFAULT_SECTION },
    })
  },
})
