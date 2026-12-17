import { createFileRoute } from '@tanstack/react-router'

/* APIDUO:coding-surface:BEGIN */
import { SurfaceHome } from '@/features/apiduo-coding-plan/landing/surface-home'
/* APIDUO:coding-surface:END */

export const Route = createFileRoute('/')({
  /* APIDUO:coding-surface:BEGIN */
  component: SurfaceHome,
  /* APIDUO:coding-surface:END */
})
