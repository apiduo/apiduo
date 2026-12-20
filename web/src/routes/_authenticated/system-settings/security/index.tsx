import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:perf-sections:BEGIN */
import { SECURITY_DEFAULT_SECTION } from '@/features/system-settings/section-meta'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/security/'
)({
  beforeLoad: () => {
    throw redirect({
      to: '/system-settings/security/$section',
      params: { section: SECURITY_DEFAULT_SECTION },
    })
  },
})
