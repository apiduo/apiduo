import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:perf-sections:BEGIN */
import { BILLING_DEFAULT_SECTION } from '@/features/system-settings/section-meta'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/billing/'
)({
  beforeLoad: () => {
    throw redirect({
      to: '/system-settings/billing/$section',
      params: { section: BILLING_DEFAULT_SECTION },
    })
  },
})
