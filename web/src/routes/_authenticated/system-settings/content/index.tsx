import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:perf-sections:BEGIN */
import { CONTENT_DEFAULT_SECTION } from '@/features/system-settings/section-meta'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/content/'
)({
  beforeLoad: () => {
    throw redirect({
      to: '/system-settings/content/$section',
      params: { section: CONTENT_DEFAULT_SECTION },
    })
  },
})
