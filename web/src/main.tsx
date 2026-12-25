import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createRouter } from '@tanstack/react-router'
import { StrictMode } from 'react'
import ReactDOM from 'react-dom/client'

// APIDUO:plaza-prefetch:BEGIN
import {
  modelCatalogQueryOptions,
  pricingQueryOptions,
} from '@/features/pricing/hooks/use-pricing-data'
import { enforceHttpsOrigin } from '@/lib/apiduo-https-guard'
// APIDUO:plaza-prefetch:END
import { installBuildMetadata } from '@/lib/build-metadata'
import { applyFaviconToDom } from '@/lib/dom-utils'
import '@/lib/dayjs'
import { initializeFrontendCache } from '@/lib/frontend-cache'
import { createAppQueryClient } from '@/lib/query-client'
/* APIDUO:log-ip-filter:BEGIN */
import { parseAppSearch } from '@/lib/route-search-parser'
/* APIDUO:log-ip-filter:END */
import { readCachedStatus, statusQueryOptions } from '@/lib/status-query'

import { DirectionProvider } from './context/direction-provider'
import { FontProvider } from './context/font-provider'
import { ThemeProvider } from './context/theme-provider'
/* APIDUO:i18n:BEGIN */
import { i18nReady } from './i18n/config'
/* APIDUO:i18n:END */
// Generated Routes
import { routeTree } from './routeTree.gen'

// Styles
import './styles/index.css'

// Ensure VChart theme is initialized before any chart mounts (prevents white default theme flash)
// VChart theme is driven by our ThemeProvider (html.light/html.dark) via per-chart `theme` prop.
initializeFrontendCache()
installBuildMetadata()

const queryClient = createAppQueryClient(() => {
  void router.navigate({ to: '/500' })
})

// APIDUO:plaza-prefetch:BEGIN
// http 源上的页面读不到 Secure 提示 Cookie，也存不下 Secure Refresh Cookie；
// 在挂载路由前整页换到 https，避免「登录后刷新即掉线」。本地与内网地址不跳。
enforceHttpsOrigin()
// Reuse the early quote only while the session identity stays the same.
if (window.location.pathname.startsWith('/pricing')) {
  void queryClient.prefetchQuery(pricingQueryOptions())
  void queryClient.prefetchQuery(modelCatalogQueryOptions())
}
// APIDUO:plaza-prefetch:END

// Create a new router instance
const router = createRouter({
  routeTree,
  /* APIDUO:log-ip-filter:BEGIN */
  parseSearch: parseAppSearch,
  /* APIDUO:log-ip-filter:END */
  context: { queryClient },
  defaultPreload: 'intent',
  defaultPreloadStaleTime: 0,
})

// APIDUO:plaza-prefetch:BEGIN
// Load code alongside translations without running loaders or guards twice.
if (/^\/pricing\/[^/]+\/?$/.test(window.location.pathname)) {
  const details = router.routesById['/pricing/$modelId/']
  void router.loadRouteChunk(details)?.catch(() => undefined)
  if (parseAppSearch(window.location.search).tab === 'performance') {
    void import('@/features/pricing/components/model-details-performance').catch(
      () => undefined
    )
  }
}
// APIDUO:plaza-prefetch:END

// Register the router instance for type safety
declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

// Render the app
const rootElement = document.querySelector<HTMLElement>('#root')
if (!rootElement) {
  throw new Error('Root element not found')
}
// Set document.title and favicon from cached status, then refresh from network
;(function initSystemBranding() {
  try {
    if (typeof window === 'undefined' || typeof document === 'undefined') return
    const apply = (name: string) => {
      document.title = name
      const metaTitle = document.querySelector(
        'meta[name="title"]'
      ) as HTMLMetaElement | null
      if (metaTitle) metaTitle.setAttribute('content', name)
    }
    // Cache-first
    const cached = readCachedStatus()
    if (cached?.system_name) apply(cached.system_name as string)
    if (cached?.logo) applyFaviconToDom(cached.logo as string)

    // Background refresh through the shared cache. This primes ['status']
    // before React mounts, so the root guard and every status consumer reuse
    // this one request instead of firing their own. `fetchStatus` owns the
    // localStorage write and the system-config store sync.
    queryClient
      .ensureQueryData(statusQueryOptions)
      .then((s) => {
        if (s?.system_name) apply(s.system_name as string)
        if (s?.logo) applyFaviconToDom(s.logo as string)
      })
      .catch(() => {
        /* empty */
      })
  } catch {
    /* empty */
  }
})()
/* APIDUO:i18n:BEGIN */
void i18nReady.then(() => {
  if (rootElement.innerHTML) return
  const root = ReactDOM.createRoot(rootElement)
  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <FontProvider>
            <DirectionProvider>
              <RouterProvider router={router} />
            </DirectionProvider>
          </FontProvider>
        </ThemeProvider>
      </QueryClientProvider>
    </StrictMode>
  )
})
/* APIDUO:i18n:END */
