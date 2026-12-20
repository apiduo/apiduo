import { createFileRoute, redirect } from '@tanstack/react-router'

import { ModelSettings } from '@/features/system-settings/models'
/* APIDUO:perf-sections:BEGIN */
import {
  MODELS_DEFAULT_SECTION,
  MODELS_SECTION_IDS,
} from '@/features/system-settings/section-meta'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/models/$section'
)({
  beforeLoad: ({ params }) => {
    if (params.section === 'channel-affinity') {
      throw redirect({
        to: '/system-settings/request-policies/$section',
        params: { section: 'routing' },
        replace: true,
      })
    }
    if (params.section === 'routing-reliability') {
      throw redirect({
        to: '/system-settings/request-policies/$section',
        params: { section: 'routing' },
        replace: true,
      })
    }
    const validSections = MODELS_SECTION_IDS as unknown as string[]
    if (!validSections.includes(params.section)) {
      throw redirect({
        to: '/system-settings/models/$section',
        params: { section: MODELS_DEFAULT_SECTION },
      })
    }
  },
  component: ModelSettings,
})
