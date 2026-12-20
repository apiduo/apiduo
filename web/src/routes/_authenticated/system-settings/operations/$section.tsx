import { createFileRoute, redirect } from '@tanstack/react-router'

import { OperationsSettings } from '@/features/system-settings/operations'
/* APIDUO:perf-sections:BEGIN */
import {
  OPERATIONS_DEFAULT_SECTION,
  OPERATIONS_SECTION_IDS,
} from '@/features/system-settings/section-meta'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/operations/$section'
)({
  beforeLoad: ({ params }) => {
    if (params.section === 'monitoring') {
      throw redirect({
        to: '/system-settings/request-policies/$section',
        params: { section: 'health' },
        replace: true,
      })
    }

    const validSections = OPERATIONS_SECTION_IDS as unknown as string[]
    if (!validSections.includes(params.section)) {
      throw redirect({
        to: '/system-settings/operations/$section',
        params: { section: OPERATIONS_DEFAULT_SECTION },
      })
    }
  },
  component: OperationsSettings,
})
