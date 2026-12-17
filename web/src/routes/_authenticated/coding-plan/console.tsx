import { createFileRoute, redirect } from '@tanstack/react-router'

import { CodingPlanConsole } from '@/features/apiduo-coding-plan/console/coding-plan-console'
import { currentCodingSurface } from '@/features/apiduo-coding-plan/lib/surface'

export const Route = createFileRoute('/_authenticated/coding-plan/console')({
  beforeLoad: () => {
    if (currentCodingSurface() === 'coding') {
      const query = typeof window !== 'undefined' ? window.location.search : ''
      throw redirect({ href: `/console${query}`, replace: true })
    }
  },
  component: CodingPlanConsole,
})
