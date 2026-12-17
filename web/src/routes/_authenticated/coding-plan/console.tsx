import { createFileRoute } from '@tanstack/react-router'

import { CodingPlanConsole } from '@/features/apiduo-coding-plan/console/coding-plan-console'

export const Route = createFileRoute('/_authenticated/coding-plan/console')({
  component: CodingPlanConsole,
})
