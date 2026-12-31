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

declare global {
  interface Window {
    AliyunCaptchaConfig?: { region: string; prefix: string }
    initAliyunCaptcha?: (config: Record<string, unknown>) => void
  }
}

interface AliyunCaptchaInstance {
  show?: () => void
  hide?: () => void
  startTracelessVerification?: () => void
}

const CAPTCHA_SCRIPT_URL =
  'https://o.alicdn.com/captcha-frontend/aliyunCaptcha/AliyunCaptcha.js'

let scriptPromise: Promise<void> | null = null

function loadScript(): Promise<void> {
  if (typeof window === 'undefined') {
    return Promise.reject(new Error('Captcha requires a browser window'))
  }
  if (window.initAliyunCaptcha) return Promise.resolve()
  if (scriptPromise) return scriptPromise
  scriptPromise = new Promise<void>((resolve, reject) => {
    const existing = document.querySelector<HTMLScriptElement>(
      `script[src="${CAPTCHA_SCRIPT_URL}"]`
    )
    if (existing) {
      existing.addEventListener('load', () => resolve(), { once: true })
      existing.addEventListener(
        'error',
        () => {
          scriptPromise = null
          reject(new AuthOperationError('Failed to load captcha script'))
        },
        { once: true }
      )
      return
    }
    const s = document.createElement('script')
    s.src = CAPTCHA_SCRIPT_URL
    s.async = true
    s.addEventListener('load', () => resolve(), { once: true })
    s.addEventListener(
      'error',
      () => {
        scriptPromise = null
        reject(new AuthOperationError('Failed to load captcha script'))
      },
      { once: true }
    )
    document.head.appendChild(s)
  })
  return scriptPromise
}

function ensureContainer(id: string): HTMLElement {
  let el = document.querySelector<HTMLElement>(`#${id}`)
  if (!el) {
    el = document.createElement('div')
    el.id = id
    el.style.position = 'fixed'
    el.style.left = '-9999px'
    el.style.top = '0'
    el.style.width = '1px'
    el.style.height = '1px'
    el.setAttribute('aria-hidden', 'true')
    document.body.appendChild(el)
  }
  return el
}

let seq = 0
const initAt = Date.now()

/**
 * Obtain captchaVerifyParam via Aliyun Captcha 2.0 V3 architecture.
 * Each verification initializes a fresh instance bound to a clean container
 * (required by Aliyun docs after each verify cycle) and triggers instance.show().
 */
export async function obtainCaptchaParam(opts: {
  sceneId: string
  prefix: string
  region?: string
}): Promise<string> {
  if (!opts.sceneId || !opts.prefix) return ''
  // Pre-load script early so device fingerprint collection has time to warm up.
  await loadScript().catch(() => undefined)
  const mySeq = ++seq
  return new Promise<string>((resolve, reject) => {
    const containerId = `aliyun-captcha-confirm-${mySeq}`
    const el = ensureContainer(containerId)
    el.style.position = 'fixed'
    el.style.left = '50%'
    el.style.top = '20%'
    el.style.width = '340px'
    el.style.transform = 'translateX(-50%)'
    el.style.zIndex = '1000001'

    loadScript()
      .then(
        () =>
          new Promise<void>((resolveInit, rejectInit) => {
            if (!window.initAliyunCaptcha) {
              rejectInit(new Error('Captcha SDK missing'))
              return
            }
            window.AliyunCaptchaConfig = {
              region: opts.region || 'cn',
              prefix: opts.prefix,
            }
            let done = false
            const finish = (fn: () => void) => {
              if (done) return
              done = true
              el.innerHTML = ''
              fn()
            }
            const timer = setTimeout(() => {
              finish(() =>
                reject(
                  new AuthOperationError(
                    'Captcha verification timed out. Please try again.'
                  )
                )
              )
            }, 90000)
            try {
              window.initAliyunCaptcha({
                SceneId: opts.sceneId,
                mode: 'popup',
                element: `#${containerId}`,
                delayBeforeSuccess: false,
                language: document.documentElement.lang.startsWith('zh')
                  ? 'cn'
                  : 'en',
                slideStyle: { width: 320, height: 40 },
                success: (captchaVerifyParam: string) => {
                  clearTimeout(timer)
                  finish(() => {
                    if (
                      typeof captchaVerifyParam === 'string' &&
                      captchaVerifyParam
                    ) {
                      resolve(captchaVerifyParam)
                    } else {
                      reject(new AuthOperationError('Captcha failed'))
                    }
                  })
                },
                fail: () => {
                  // SDK auto-refreshes on normal failure; do not reject immediately.
                },
                onClose: (reason: string) => {
                  if (reason === 'userDismiss') {
                    clearTimeout(timer)
                    finish(() =>
                      reject(new AuthOperationError('Captcha cancelled'))
                    )
                  }
                },
                onError: (info: unknown) => {
                  clearTimeout(timer)
                  finish(() =>
                    reject(
                      new AuthOperationError(
                        typeof info === 'object' &&
                          info !== null &&
                          'msg' in info
                          ? String((info as { msg: unknown }).msg)
                          : 'Captcha load error'
                      )
                    )
                  )
                },
                getInstance: (instance: AliyunCaptchaInstance) => {
                  // Warm-up delay (>2s since page load or SDK script load) improves risk scoring.
                  const elapsed = Date.now() - initAt
                  const delay = elapsed < 2000 ? 2100 - elapsed : 50
                  setTimeout(() => {
                    if (done) return
                    if (typeof instance?.show === 'function') {
                      instance.show()
                    } else {
                      clearTimeout(timer)
                      finish(() =>
                        reject(new AuthOperationError('Captcha show failed'))
                      )
                    }
                  }, delay)
                },
              })
              resolveInit()
            } catch (e: unknown) {
              clearTimeout(timer)
              finish(() => reject(e))
            }
          })
      )
      .catch((err: unknown) => reject(err))
  }).finally(() => {
    document.querySelector(`#aliyun-captcha-confirm-${mySeq}`)?.remove()
  })
}
