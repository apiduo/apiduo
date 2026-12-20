import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:perf-sections:BEGIN */
import {
  SECURITY_DEFAULT_SECTION,
  SECURITY_SECTION_IDS,
} from '@/features/system-settings/section-meta'
import { SecuritySettings } from '@/features/system-settings/security'
/* APIDUO:perf-sections:END */

export const Route = createFileRoute(
  '/_authenticated/system-settings/security/$section'
)({
  beforeLoad: ({ params }) => {
    // Sensitive words are a request processing instance now.
    if (params.section === 'sensitive-words') {
      throw redirect({ to: '/request-processing', replace: true })
    }
    const validSections = SECURITY_SECTION_IDS as unknown as string[]
    if (!validSections.includes(params.section)) {
      throw redirect({
        to: '/system-settings/security/$section',
        params: { section: SECURITY_DEFAULT_SECTION },
      })
    }
  },
  component: SecuritySettings,
})
