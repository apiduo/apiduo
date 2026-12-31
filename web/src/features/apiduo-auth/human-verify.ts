/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { AuthOperationError } from '@/lib/secure-verification'

import type { PhoneAuthSiteConfig } from './api'
import { obtainCaptchaParam } from './captcha'
import { solvePowChallenge } from './pow'

export interface HumanVerifyFields {
  captcha_param?: string
  pow_token?: string
  pow_nonce?: string
}

export interface HumanVerifyContext {
  captchaSceneId: string
  captchaPrefix: string
  captchaRegion: string
  sandboxMode: boolean
}

export function humanVerifyContextFromSiteConfig(
  cfg: PhoneAuthSiteConfig | null | undefined
): HumanVerifyContext {
  return {
    captchaSceneId: cfg?.captcha_scene_id || '',
    captchaPrefix: cfg?.captcha_prefix || '',
    captchaRegion: cfg?.captcha_region || 'cn',
    sandboxMode: Boolean(cfg?.sandbox_mode),
  }
}

let cachedCtx: HumanVerifyContext = {
  captchaSceneId: '',
  captchaPrefix: '',
  captchaRegion: 'cn',
  sandboxMode: false,
}

export function setHumanVerifyContext(ctx: HumanVerifyContext): void {
  cachedCtx = ctx
  ctxLoadedAt = Date.now()
}

export function getHumanVerifyContext(): HumanVerifyContext {
  return cachedCtx
}

let ctxLoadPromise: Promise<HumanVerifyContext> | null = null
let ctxLoadedAt = 0

async function ensureHumanVerifyContext(): Promise<HumanVerifyContext> {
  if (ctxLoadedAt > 0 && Date.now() - ctxLoadedAt < 5 * 60 * 1000) {
    return cachedCtx
  }
  if (ctxLoadPromise) return ctxLoadPromise
  ctxLoadPromise = (async () => {
    const { fetchPhoneAuthSiteConfig } = await import('./api')
    const cfg = await fetchPhoneAuthSiteConfig().catch(() => null)
    const next = humanVerifyContextFromSiteConfig(cfg)
    cachedCtx = next
    ctxLoadedAt = Date.now()
    return next
  })().finally(() => {
    ctxLoadPromise = null
  })
  return ctxLoadPromise
}

/**
 * Human verification flow:
 * 1. Sandbox: backend allows sandbox context without captcha -> send bare `{}` first.
 * 2. SceneId + prefix configured: run Aliyun Captcha 2.0 V3 popup -> attach captcha_param.
 *    If server responds code === 'pow_required' (T002/T005/cloud API degraded only), solve PoW once.
 * 3. SceneId not configured: solve PoW directly (required by backend).
 */
export async function runWithHumanVerify<T>(
  sendFn: (fields: HumanVerifyFields) => Promise<ApiEnvelopeLike<T>>
): Promise<T> {
  const ctx = await ensureHumanVerifyContext()
  if (ctx.sandboxMode) {
    const r = await sendFn({})
    if (r.success && r.data !== undefined) return r.data
    if (r.code !== 'pow_required') {
      throw new AuthOperationError(r.message || 'Verification failed', r.code)
    }
  }

  let captchaParam = ''
  if (ctx.captchaSceneId && ctx.captchaPrefix) {
    captchaParam = await obtainCaptchaParam({
      sceneId: ctx.captchaSceneId,
      prefix: ctx.captchaPrefix,
      region: ctx.captchaRegion,
    })
    if (!captchaParam) {
      throw new AuthOperationError('Human verification did not complete.')
    }
  }

  if (captchaParam) {
    const res = await sendFn({ captcha_param: captchaParam })
    if (res.success && res.data !== undefined) return res.data
    if (res.code !== 'pow_required') {
      throw new AuthOperationError(res.message || 'Verification failed', res.code)
    }
    // Server explicitly entered degraded mode (T002/T005 or Aliyun API failure) -> solve PoW.
  }

  // Either SceneId not configured (PoW required directly) or explicit pow_required fallback.
  const pow = await solvePowChallenge()
  const finalRes = await sendFn({
    captcha_param: captchaParam || undefined,
    pow_token: pow.pow_token,
    pow_nonce: pow.pow_nonce,
  })
  if (finalRes.success && finalRes.data !== undefined) return finalRes.data
  throw new AuthOperationError(
    finalRes.message || 'Verification failed, please try again',
    finalRes.code
  )
}

interface ApiEnvelopeLike<T> {
  success: boolean
  code?: string
  message?: string
  data?: T
}
