import { createFileRoute } from '@tanstack/react-router'

import { CodingPlanLanding } from '@/features/apiduo-coding-plan/landing/coding-plan-landing'

export const Route = createFileRoute('/coding-plan/')({
  component: CodingPlanLanding,
})
