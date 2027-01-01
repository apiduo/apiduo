import axios, { type AxiosRequestConfig } from 'axios'

import { api } from '@/lib/api'

export const TRUST_STEPUP_REQUIRED_CODE = 'TRUST_STEPUP_REQUIRED'
export const TRUST_STEPUP_PAT_FORBIDDEN_CODE = 'TRUST_STEPUP_PAT_FORBIDDEN'

export interface TrustStepUpContext {
  kind: string
  payload_hash: string
  summary?: string[]
  methods?: string[]
}

export interface TrustStepUpPromptPayload {
  context: TrustStepUpContext
  resolve: (token: string | null) => void
}

type PromptListener = (payload: TrustStepUpPromptPayload | null) => void

let activeListener: PromptListener | null = null
let pendingPrompt: TrustStepUpPromptPayload | null = null
let promptChain: Promise<string | null> = Promise.resolve(null)

export function setTrustStepUpPromptListener(listener: PromptListener | null): () => void {
  activeListener = listener
  if (listener && pendingPrompt) {
    listener(pendingPrompt)
  }
  return () => {
    if (activeListener === listener) {
      activeListener = null
    }
  }
}

export function isTrustStepUpRequiredError(error: unknown): TrustStepUpContext | null {
  if (!axios.isAxiosError(error)) return null
  const status = error.response?.status
  const data = error.response?.data as
    | { code?: string; context?: TrustStepUpContext }
    | undefined
  if (status !== 403 || data?.code !== TRUST_STEPUP_REQUIRED_CODE || !data.context) {
    return null
  }
  return data.context
}

export function requestTrustStepUpToken(context: TrustStepUpContext): Promise<string | null> {
  // Serialize concurrent prompts so two failing requests never stack two dialogs.
  const next = promptChain.then(
    () =>
      new Promise<string | null>((resolve) => {
        const payload: TrustStepUpPromptPayload = { context, resolve }
        pendingPrompt = payload
        activeListener?.(payload)
        if (!activeListener) {
          // No mounted UI bridge (e.g. API-only environment): resolve null so the caller
          // surfaces the original structured TRUST_STEPUP_REQUIRED error.
          pendingPrompt = null
          resolve(null)
        }
      }),
    () => Promise.resolve<string | null>(null)
  )
  promptChain = next.then(
    () => null,
    () => null
  )
  return next
}

export function settleTrustStepUpPrompt(token: string | null): void {
  const current = pendingPrompt
  pendingPrompt = null
  current?.resolve(token)
}

export interface TrustStepUpVerifyBody {
  method: '2fa' | 'password'
  code?: string
  password?: string
}

/**
 * Pure helper that turns a rejected axios error into an authenticated retry promise
 * with X-Trust-StepUp-Token attached. Exported separately for unit testing.
 */
export async function retryWithTrustStepUp(
  originalConfig: AxiosRequestConfig,
  context: TrustStepUpContext,
  retryFn: (config: AxiosRequestConfig) => Promise<unknown>
): Promise<unknown> {
  const token = await requestTrustStepUpToken(context)
  if (!token) {
    // Keep original error untouched; do not mark as handled so user sees explicit denial.
    throw Object.assign(new Error('Trust step-up verification was cancelled'), {
      code: TRUST_STEPUP_REQUIRED_CODE,
      isTrustStepUpCancelled: true,
    })
  }
  const nextConfig: AxiosRequestConfig = {
    ...originalConfig,
    headers: {
      ...(originalConfig.headers ?? {}),
      'X-Trust-StepUp-Token': token,
    },
  }
  return retryFn(nextConfig)
}

/**
 * Installs a response interceptor on the shared axios `api` instance to catch
 * TRUST_STEPUP_REQUIRED and transparently prompt + retry once.
 * Returns an eject function; registered by a mounted React component so
 * http-client.ts requires zero upstream edits.
 */
export function installTrustStepUpAxiosInterceptor(): () => void {
  const id = api.interceptors.response.use(
    (response) => response,
    async (error) => {
      const context = isTrustStepUpRequiredError(error)
      const config = error?.config as
        | (AxiosRequestConfig & { trustStepUpRetry?: boolean })
        | undefined
      if (!context || !config || config.trustStepUpRetry) {
        return Promise.reject(error)
      }
      try {
        const result = await retryWithTrustStepUp(config, context, (cfg) =>
          api.request(cfg)
        )
        return result
      } catch (retryErr) {
        return Promise.reject(retryErr)
      }
    }
  )
  return () => {
    api.interceptors.response.eject(id)
  }
}

export async function submitTrustStepUpVerification(
  context: TrustStepUpContext,
  input: { method: '2fa'; code: string } | { method: 'password'; password: string }
): Promise<string> {
  let body: Record<string, unknown> = {
    context: {
      kind: context.kind,
      payload_hash: context.payload_hash,
      summary: context.summary ?? [],
    },
    method: input.method,
  }
  if (input.method === '2fa') {
    body.code = input.code.trim()
  } else {
    const { encryptPassword } = await import('@/features/auth/lib/password-encryption')
    const enc = await encryptPassword(input.password)
    body = {
      ...body,
      password: input.password,
      password_encrypted: enc.password_encrypted,
      encryption_key_id: enc.encryption_key_id,
    }
  }
  const res = await api.post('/api/apiduo/security/trust-stepup', body, {
    skipAuthRefresh: true,
    skipErrorHandler: true,
    trustStepUpRetry: true,
  } as AxiosRequestConfig)
  const token = res.data?.data?.token
  if (!token || typeof token !== 'string') {
    throw new Error('Step-up token was not returned')
  }
  return token
}
