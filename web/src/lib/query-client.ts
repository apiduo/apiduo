import { MutationCache, QueryCache, QueryClient } from '@tanstack/react-query'

import { handleServerError } from './handle-server-error'
import { getServerErrorStatus } from './server-error-message'

interface ErrorNotificationMeta extends Record<string, unknown> {
  /** Disable automatic notifications when a caller presents the failure itself. */
  errorToast?: boolean
  // APIDUO:plaza:BEGIN
  /**
   * Whether a 500 takes over the whole page. Enhancement queries (模型目录) set
   * this to false: losing metadata must not hide prices that loaded fine.
   */
  errorPage?: boolean
  // APIDUO:plaza:END
}

declare module '@tanstack/react-query' {
  interface Register {
    queryMeta: ErrorNotificationMeta
    mutationMeta: ErrorNotificationMeta
  }
}

export function createAppQueryClient(
  onInternalServerError?: () => void
): QueryClient {
  const client: QueryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: (failureCount, error) => {
          // APIDUO:query-retry:BEGIN
          // One retry in production. The former limit (failureCount > 3) ran
          // 5 attempts over ~15s of backoff for every failing query, which
          // multiplied load during a 5xx outage and delayed the error page;
          // a single quick retry still covers transient blips.
          if (import.meta.env.DEV || failureCount > 0) return false
          // APIDUO:query-retry:END
          return ![401, 403].includes(getServerErrorStatus(error) ?? 0)
        },
        refetchOnWindowFocus: false,
        staleTime: 10 * 1000,
      },
    },
    mutationCache: new MutationCache({
      // A saved change goes out to every node; show its progress at once.
      onSuccess: () => {
        void client.invalidateQueries({ queryKey: ['node-sync'] })
      },
      onError: (error, _variables, _context, mutation) => {
        // A mutation-specific callback owns its fallback or inline error state.
        if (mutation.meta?.errorToast !== false && !mutation.options.onError) {
          handleServerError(error)
        }
      },
    }),
    queryCache: new QueryCache({
      onError: (error, query) => {
        if (query.meta?.errorToast !== false) handleServerError(error)
        // APIDUO:plaza:BEGIN
        if (
          query.meta?.errorPage !== false &&
          getServerErrorStatus(error) === 500
        ) {
          onInternalServerError?.()
        }
        // APIDUO:plaza:END
      },
    }),
  })
  return client
}
