import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:perf-sections:BEGIN */
import { OPERATIONS_DEFAULT_SECTION } from '@/features/system-settings/section-meta'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/operations/'
)({
  beforeLoad: () => {
    throw redirect({
      to: '/system-settings/operations/$section',
      params: { section: OPERATIONS_DEFAULT_SECTION },
    })
  },
})
