import { createFileRoute, redirect } from '@tanstack/react-router'

/* APIDUO:coding-surface:BEGIN */
import { AuthenticatedSurfaceLayout } from '@/features/apiduo-coding-plan/standalone/authenticated-surface-layout'
/* APIDUO:coding-surface:END */
import { resolveAuthentication } from '@/lib/auth-session'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated')({
  beforeLoad: async ({ location }) => {
    // The root guard may have skipped its refresh because no session hint was
    // present. That skip is an optimization for public pages and must not
    // decide a protected route, so resolve against the server before
    // redirecting. An in-memory session returns without a request.
    await resolveAuthentication()

    const { auth } = useAuthStore.getState()

    if (!auth.user || !auth.accessToken) {
      throw redirect({
        to: '/sign-in',
        search: { redirect: location.href },
      })
    }
  },
  /* APIDUO:coding-surface:BEGIN */
  component: AuthenticatedSurfaceLayout,
  /* APIDUO:coding-surface:END */
})
