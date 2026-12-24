import { api } from '@/lib/http-client'
import { authRequestOptions, authResult } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'

export {
  applyAuthBundle,
  applyAuthRotation,
  bootstrapAuthentication,
  clearAuthenticatedClientState,
  clearAuthentication,
  getCommonHeaders,
  getFreshAuthHeaders,
  isAuthBundle,
  refreshAuthentication,
  resolveAuthentication,
  AuthRotationError,
} from '@/lib/auth-session'
export type { AuthTokenRotation, RefreshOutcome } from '@/lib/auth-session'
export { api }
export type { ApiRequestConfig } from '@/lib/http-client'

// ============================================================================
// User APIs
// ============================================================================

export async function getSelf() {
  const res = await api.get('/api/user/self', {
    skipErrorHandler: true,
  })
  return res.data
}

export async function getUserModels(group?: string): Promise<{
  success: boolean
  message?: string
  data?: string[]
}> {
  const res = group
    ? await api.get('/api/user/models', { params: { group } })
    : await api.get('/api/user/models')
  return res.data
}

export async function getUserGroups(): Promise<{
  success: boolean
  message?: string
  data?: Record<string, { desc: string; ratio: number | string }>
}> {
  const res = await api.get('/api/user/self/groups')
  return res.data
}

// ============================================================================
// System APIs
// ============================================================================

export async function getStatus() {
  const res = await api.get('/api/status')
  return requireServerSuccess(res.data)?.data as Record<string, unknown>
}

export async function getNotice(): Promise<{
  success: boolean
  message?: string
  data?: string
}> {
  // Drop the client's global `Cache-Control: no-store` for this public,
  // non-user-specific payload. `no-store` forbids the browser from keeping a
  // copy at all, so it would never hold an ETag to revalidate with and the
  // server could never answer 304. The server sends `no-cache`, so the browser
  // still revalidates on every request and an admin edit shows up immediately.
  const res = await api.get('/api/notice', {
    headers: { 'Cache-Control': null },
  })
  return res.data
}

/* APIDUO:announcement:BEGIN */
/**
 * 控制台公告，需要登录。
 *
 * 从 /api/status 摘出来的：那个接口是匿名的，把带计费与内部信息的公告
 * 发给了未登录访客。这里是「已登录读者」的那一档，和站点元信息分开。
 */
export async function getConsoleAnnouncements(): Promise<{
  success: boolean
  message?: string
  data?: Record<string, unknown>[]
}> {
  const res = await api.get('/api/announcements/feed', {
    headers: { 'Cache-Control': null },
  })
  return res.data
}

/**
 * 历史公告（含已过期的），需要登录。
 *
 * 归档和面板是两个口径：面板只回当前有效，过期即丢；归档要回答
 * 「这个平台发过什么」。游标用 `before`，值是上一条的 `publishDate` 原样。
 */
export async function getAnnouncementArchive(params?: {
  before?: string
  limit?: number
}): Promise<{
  success: boolean
  message?: string
  data?: Record<string, unknown>[]
  has_more?: boolean
}> {
  const res = await api.get('/api/announcements/archive', {
    params: { before: params?.before, limit: params?.limit },
    headers: { 'Cache-Control': null },
  })
  return res.data
}
/* APIDUO:announcement:END */

// ============================================================================
// 2FA Management APIs
// ============================================================================

export function disable2FA(
  proofToken: string,
  signal?: AbortSignal
): Promise<{ notification_warning?: boolean }> {
  return authResult(
    api.post(
      '/api/user/2fa/disable',
      {},
      {
        ...authRequestOptions,
        headers: { 'X-Security-Proof': proofToken },
        acceptAuthRotation: true,
        singleUseAuthorization: true,
        signal,
      }
    )
  )
}

export function regenerate2FABackupCodes(
  proofToken: string,
  signal?: AbortSignal
): Promise<{ backup_codes: string[]; notification_warning?: boolean }> {
  return authResult(
    api.post(
      '/api/user/2fa/backup_codes',
      {},
      {
        ...authRequestOptions,
        headers: { 'X-Security-Proof': proofToken },
        acceptAuthRotation: true,
        singleUseAuthorization: true,
        signal,
      }
    )
  )
}
