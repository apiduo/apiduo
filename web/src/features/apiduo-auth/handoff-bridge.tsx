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
import { useCallback, useEffect, useState, useSyncExternalStore } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { useAuthRedirect } from '@/features/auth/hooks/use-auth-redirect'
import { isAuthBundle } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  cancelWechatPendingBind,
  completeWechatBindPhone,
  confirmWechatBind,
  consumeWechatHandoff,
  fetchPendingWechatBind,
  sendDeviceSMS,
  sendWechatPendingSMS,
  startWechatLogin,
  verifyDevice,
  type ApiEnvelope,
} from './api'
import { runWithHumanVerify } from './human-verify'

interface ActiveState {
  kind:
    | 'verify_phone_for_wechat'
    | 'dormant_verify'
    | 'device_sms_required'
    | 'switch_account_confirm'
    | 'confirm_wechat_bind'
  handoffId?: string
  pendingId?: string
  deviceId?: string
  phoneMasked?: string
  methods?: string[]
}

const FLOW_ID_RE = /^[A-Za-z0-9]{8}$/

// Module-level singleton modal state & in-flight deduplication shared by every
// <AuthHandoffBridge /> mount on the page. Prevents double modal rendering and
// double consumption when both login layout and authenticated layout mount a bridge.
let sharedModalState: ActiveState | null = null
const modalSubscribers = new Set<(next: ActiveState | null) => void>()
const inflightHandoffs = new Map<string, Promise<void>>()

function getSharedModalState(): ActiveState | null {
  return sharedModalState
}

function setSharedModalState(next: ActiveState | null): void {
  sharedModalState = next
  for (const fn of modalSubscribers) fn(next)
}

function subscribeModal(fn: (next: ActiveState | null) => void): () => void {
  modalSubscribers.add(fn)
  return () => {
    modalSubscribers.delete(fn)
  }
}

function readQueryParam(name: string): string {
  if (typeof window === 'undefined') return ''
  const params = new URLSearchParams(window.location.search)
  const direct = params.get(name)
  if (direct) return direct
  // Unauthenticated users hitting /console?wx_handoff=... are redirected to
  // /sign-in?redirect=<encoded /console?wx_handoff=...> by the route guard.
  const redirectTo = params.get('redirect')
  if (redirectTo) {
    try {
      const inner = redirectTo.startsWith('http')
        ? new URL(redirectTo).searchParams
        : new URL(redirectTo, window.location.origin).searchParams
      return inner.get(name) || ''
    } catch {
      return ''
    }
  }
  return ''
}

function stripQueryParams(names: string[]): void {
  if (typeof window === 'undefined') return
  const url = new URL(window.location.href)
  let changed = false
  for (const n of names) {
    if (url.searchParams.has(n)) {
      url.searchParams.delete(n)
      changed = true
    }
  }
  // Also strip wx_handoff nested inside ?redirect=/console?wx_handoff=...
  const redir = url.searchParams.get('redirect')
  if (redir && redir.includes('wx_handoff=')) {
    try {
      const base = window.location.origin
      const ru = new URL(redir, base)
      ru.searchParams.delete('wx_handoff')
      if (ru.searchParams.has('wx_handoff')) ru.searchParams.delete('wx_handoff')
      url.searchParams.set('redirect', ru.pathname + ru.search + ru.hash)
      changed = true
    } catch {
      url.searchParams.delete('redirect')
      changed = true
    }
  }
  if (changed) {
    window.history.replaceState(null, '', url.pathname + url.search + url.hash)
  }
}

/**
 * Handles cross-domain WeChat login handoff and pending-bind confirmations.
 * Mounted at ApiduoSignIn root AND AuthenticatedSurfaceLayout root so it runs
 * regardless of whether the user finished MFA at /otp or is already signed in.
 */
export function AuthHandoffBridge() {
  const { t } = useTranslation()
  const { handleLoginResult } = useAuthRedirect()
  const isAuthenticated = useAuthStore((s) => s.auth.session !== null)
  const currentSid = useAuthStore((s) => s.auth.session?.sid || '')
  const state = useSyncExternalStore(
    subscribeModal,
    getSharedModalState,
    getSharedModalState
  )
  const [busy, setBusy] = useState(false)
  const [input1, setInput1] = useState('')
  const [input2, setInput2] = useState('')
  const [flowId, setFlowId] = useState('')
  const [countdown, setCountdown] = useState(0)
  const [usePasswordForDevice, setUsePasswordForDevice] = useState(false)

  useEffect(() => {
    if (countdown <= 0) return
    const id = setTimeout(() => setCountdown((c) => c - 1), 1000)
    return () => clearTimeout(id)
  }, [countdown])

  const routeEnvelope = useCallback(
    async (
      res: ApiEnvelope | undefined,
      fallbackHandoffId?: string
    ): Promise<boolean> => {
      if (!res || !res.success) {
        toast.error(res?.message || t('Operation failed, please try again'))
        return false
      }
      const d = res.data as Record<string, unknown> | undefined
      if (d && typeof d.next_step === 'string') {
        const ns = d.next_step as ActiveState['kind']
        setSharedModalState({
          kind: ns,
          handoffId: (d.handoff_id as string) || fallbackHandoffId,
          pendingId: (d.pending_id as string) || undefined,
          deviceId: (d.device_id as string) || undefined,
          phoneMasked: (d.phone_masked as string) || undefined,
          methods: (d.methods as string[]) || undefined,
        })
        setInput2('')
        return true
      }
      // Standard AuthBundle or LoginChallenge from setupLogin:
      if (d && (isAuthBundle(d) || d.require_verification === true)) {
        // Branch A (new phone account): WeChat is already bound and pending flow consumed.
        if (d.wechat_bound === true) {
          sessionStorage.removeItem('resume_pending_id')
          sessionStorage.removeItem('active_wx_pending_id')
          sessionStorage.removeItem('active_wx_bind_pending_id')
        } else if (typeof d.pending_bind_id === 'string' && FLOW_ID_RE.test(d.pending_bind_id)) {
          // Branch B (existing account A): pending flow is still valid for post-login confirm.
          sessionStorage.setItem('resume_pending_id', d.pending_bind_id)
        } else {
          sessionStorage.removeItem('resume_pending_id')
        }
        setSharedModalState(null)
        await handleLoginResult(d)
        return true
      }
      return false
    },
    [handleLoginResult, t]
  )

  const runHandoff = useCallback(
    async (handoffId: string, confirmSwitch: boolean) => {
      const key = `${handoffId}:${confirmSwitch}`
      const existing = inflightHandoffs.get(key)
      if (existing) return existing
      setBusy(true)
      // Remove handoff trigger from URL/storage IMMEDIATELY so re-renders while the request
      // is in flight (or right after it finishes) never re-consume a one-time handoff token.
      stripQueryParams(['wx_handoff'])
      sessionStorage.removeItem('wx_cid')
      const task = (async () => {
        try {
          const res = await consumeWechatHandoff(handoffId, confirmSwitch)
          if (
            !res.success &&
            (res.code === 'auth_flow_invalid' || res.code === 'bad_request')
          ) {
            sessionStorage.removeItem('wx_cid')
            stripQueryParams(['wx_handoff'])
            setSharedModalState(null)
            return
          }
          const done = await routeEnvelope(res, handoffId)
          if (done) {
            sessionStorage.removeItem('wx_cid')
            stripQueryParams(['wx_handoff'])
          }
        } catch (e: unknown) {
          toast.error(
            e instanceof Error ? e.message : t('Network error, please retry')
          )
        }
      })()
      inflightHandoffs.set(key, task)
      try {
        await task
      } finally {
        inflightHandoffs.delete(key)
        setBusy(false)
      }
      return task
    },
    [routeEnvelope, t]
  )

  // Consume handoff from URL ?wx_handoff= (survives full reload / cross-tab) or sessionStorage wx_cid.
  useEffect(() => {
    const urlHandoff = readQueryParam('wx_handoff')
    const storedCid = sessionStorage.getItem('wx_cid') || ''
    let candidate = ''
    if (FLOW_ID_RE.test(urlHandoff)) {
      candidate = urlHandoff
    } else if (FLOW_ID_RE.test(storedCid)) {
      candidate = storedCid
    }
    if (candidate) {
      queueMicrotask(() => {
        void runHandoff(candidate, false)
      })
    }
  }, [runHandoff])

  // Handle ?wx_bind_done=<pendingId> from self-bind callback redirect.
  useEffect(() => {
    const bindDone = readQueryParam('wx_bind_done')
    if (bindDone && FLOW_ID_RE.test(bindDone)) {
      sessionStorage.setItem('active_wx_bind_pending_id', bindDone)
      stripQueryParams(['wx_bind_done'])
      if (isAuthenticated) {
        queueMicrotask(() => {
          setSharedModalState({ kind: 'confirm_wechat_bind', pendingId: bindDone })
        })
      }
    }
  }, [isAuthenticated])

  // Listen for next_step envelopes emitted by login panel (e.g. dormant gate from sms/verify).
  useEffect(() => {
    const handler = (ev: Event) => {
      const detail = (ev as CustomEvent<Record<string, unknown>>).detail
      if (!detail || typeof detail.next_step !== 'string') return
      setSharedModalState({
        kind: detail.next_step as ActiveState['kind'],
        handoffId: (detail.handoff_id as string) || undefined,
        pendingId: (detail.pending_id as string) || undefined,
        deviceId: (detail.device_id as string) || undefined,
        phoneMasked: (detail.phone_masked as string) || undefined,
        methods: (detail.methods as string[]) || undefined,
      })
    }
    window.addEventListener('apiduo:auth-next-step', handler)
    return () => window.removeEventListener('apiduo:auth-next-step', handler)
  }, [])

  // Once user is authenticated (password/SMS/WeChat/MFA at /otp all converge here),
  // check pending bind intent to complete branch B / self-bind confirmation.
  useEffect(() => {
    if (!isAuthenticated) return
    sessionStorage.removeItem('wx_cid')
    const resume = sessionStorage.getItem('resume_pending_id') || ''
    const selfBind = sessionStorage.getItem('active_wx_bind_pending_id') || ''
    const target = resume || selfBind
    if (!target || !FLOW_ID_RE.test(target)) return
    if (inflightHandoffs.has(`pending:${target}`)) return
    inflightHandoffs.set(`pending:${target}`, Promise.resolve())
    void (async () => {
      try {
        const r = await fetchPendingWechatBind(target)
        if (r.ready) {
          setSharedModalState({ kind: 'confirm_wechat_bind', pendingId: target })
        }
      } catch {
        // Not ready (e.g. still awaiting WeChat scan callback); polled below.
      } finally {
        inflightHandoffs.delete(`pending:${target}`)
      }
    })()
  }, [isAuthenticated, currentSid])

  // Poll briefly while a pending-bind id exists (either user just scanned QR or returning from redirect).
  useEffect(() => {
    if (!isAuthenticated || state) return
    const timer = setInterval(() => {
      const target =
        sessionStorage.getItem('resume_pending_id') ||
        sessionStorage.getItem('active_wx_bind_pending_id') ||
        ''
      if (!target || !FLOW_ID_RE.test(target)) return
      void fetchPendingWechatBind(target)
        .then((r) => {
          if (r.ready) {
            setSharedModalState({ kind: 'confirm_wechat_bind', pendingId: target })
          }
        })
        .catch(() => {})
    }, 3000)
    return () => clearInterval(timer)
  }, [isAuthenticated, state])

  const closeAndCleanup = async (cancelBind: boolean) => {
    if (cancelBind && state?.pendingId) {
      if (state.kind === 'confirm_wechat_bind') {
        try {
          await cancelWechatPendingBind(state.pendingId)
        } catch {}
        sessionStorage.removeItem('active_wx_bind_pending_id')
        sessionStorage.removeItem('resume_pending_id')
      }
    }
    setSharedModalState(null)
    setInput1('')
    setInput2('')
    setFlowId('')
    stripQueryParams(['wx_handoff', 'wx_bind_done'])
  }

  const handleSendCode = async () => {
    if (!state) return
    setBusy(true)
    try {
      let debugCode: string | undefined
      if (state.kind === 'verify_phone_for_wechat' && state.pendingId) {
        if (!input1.trim()) {
          toast.error(t('Please enter your phone number'))
          setBusy(false)
          return
        }
        const pendingId = state.pendingId
        const r = await runWithHumanVerify((fields) =>
          sendWechatPendingSMS(pendingId, input1.trim(), fields)
        )
        setFlowId(r.flow_id)
        debugCode = r.debug_code
      } else if (state.deviceId) {
        const r = await runWithHumanVerify((fields) =>
          sendDeviceSMS(state.deviceId || '', fields)
        )
        debugCode = r.debug_code
      }
      setCountdown(60)
      if (debugCode) {
        setInput2(debugCode)
        toast.success(`${t('Sandbox code')}: ${debugCode}`)
      } else {
        toast.success(t('Verification code sent'))
      }
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Failed to send code'))
    } finally {
      setBusy(false)
    }
  }

  const handleSubmit = async () => {
    if (!state) return
    setBusy(true)
    try {
      if (state.kind === 'verify_phone_for_wechat' && state.pendingId && flowId) {
        const res = await completeWechatBindPhone(
          state.pendingId,
          flowId,
          input2
        )
        if (!res.success) {
          if (res.code === 'invalid_sms_code') {
            toast.error(
              `${t('Verification failed, please try again')}${
                typeof res.remaining_tries === 'number'
                  ? ` (${t('Remaining attempts')}: ${res.remaining_tries})`
                  : ''
              }`
            )
            return
          }
          toast.error(res.message || t('Operation failed, please try again'))
          if (res.code === 'auth_flow_invalid' || res.code === 'retry_send_code') {
            setFlowId('')
            setCountdown(0)
          }
          return
        }
        const d = res.data as Record<string, unknown> | undefined
        if (d && (d.access_token || d.require_verification || typeof d.next_step === 'string')) {
          // Only keep resume_pending_id when server explicitly indicates an unconsumed
          // branch-B pending flow (or dormant_verify where server keeps pending alive).
          if (typeof d.pending_bind_id === 'string' && FLOW_ID_RE.test(d.pending_bind_id)) {
            sessionStorage.setItem('resume_pending_id', d.pending_bind_id)
          } else if (d.next_step === 'dormant_verify') {
            sessionStorage.setItem('resume_pending_id', state.pendingId)
          } else {
            sessionStorage.removeItem('resume_pending_id')
          }
          sessionStorage.removeItem('active_wx_pending_id')
        }
        await routeEnvelope(res)
        setInput2('')
      } else if (
        state.kind === 'dormant_verify' ||
        state.kind === 'device_sms_required'
      ) {
        const defaultMethod: 'sms' | 'password' =
          state.methods?.includes('password') ||
          (state.kind === 'dormant_verify' &&
            !state.methods?.includes('sms'))
            ? 'password'
            : 'sms'
        const method: 'sms' | 'password' =
          usePasswordForDevice && state.methods?.includes('password')
            ? 'password'
            : defaultMethod
        const val = method === 'password' ? input1 : input2
        const encOn =
          typeof window !== 'undefined' &&
          Boolean(
            (window as unknown as { __passwordEncEnabled?: boolean })
              .__passwordEncEnabled
          )
        const res = await verifyDevice(state.deviceId || '', method, val, {
          password_encryption_enabled: encOn,
        })
        await routeEnvelope(res)
      } else if (state.kind === 'confirm_wechat_bind' && state.pendingId) {
        await confirmWechatBind(state.pendingId)
        toast.success(t('WeChat account linked successfully'))
        sessionStorage.removeItem('active_wx_bind_pending_id')
        sessionStorage.removeItem('resume_pending_id')
        sessionStorage.removeItem('active_wx_pending_id')
        setSharedModalState(null)
      }
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed, please try again'))
    } finally {
      setBusy(false)
    }
  }

  const stateKind = state?.kind
  const titleForKind = (): string => {
    switch (stateKind) {
      case 'verify_phone_for_wechat':
        return t('Verify phone number to continue')
      case 'device_sms_required':
        return t('Confirm this new device')
      case 'dormant_verify':
        return t('Additional verification required')
      case 'switch_account_confirm':
        return t('Switch account?')
      default:
        return t('Confirm WeChat account binding')
    }
  }

  const footerButtonLabel = (): string => {
    switch (stateKind) {
      case 'switch_account_confirm':
        return t('Switch account')
      case 'confirm_wechat_bind':
        return t('Confirm binding')
      default:
        return t('Confirm')
    }
  }

  return (
    <Dialog
      open={state !== null}
      onOpenChange={(open) => {
        if (!open && !busy) {
          void closeAndCleanup(true)
        }
      }}
    >
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>{titleForKind()}</DialogTitle>
          <DialogDescription>
            {state?.kind === 'verify_phone_for_wechat' &&
              t(
                'For account security, first-time WeChat sign-in requires verifying a phone number. An unregistered number will create an account automatically.'
              )}
            {state?.kind === 'device_sms_required' &&
              t(
                'This WeChat account holds balance. To protect against QR-code phishing, verify your bound phone on a new device {{phone}}.',
                { phone: state.phoneMasked || '' }
              )}
            {state?.kind === 'dormant_verify' &&
              t(
                'This account has been inactive for a long time and holds assets. Please verify with an independent factor before signing in.'
              )}
            {state?.kind === 'switch_account_confirm' &&
              t(
                'Another account is trying to sign in on this browser. Do you want to switch to it?'
              )}
            {state?.kind === 'confirm_wechat_bind' &&
              t(
                'Link the scanned WeChat identity to your current signed-in account so you can sign in with WeChat next time.'
              )}
          </DialogDescription>
        </DialogHeader>

        {state?.kind === 'verify_phone_for_wechat' && (
          <div className='space-y-3'>
            <Input
              placeholder={t('Phone number (mainland China)')}
              value={input1}
              onChange={(e) => setInput1(e.target.value)}
              inputMode='tel'
            />
            <div className='flex gap-2'>
              <Input
                placeholder={t('SMS verification code')}
                value={input2}
                onChange={(e) => setInput2(e.target.value)}
                inputMode='numeric'
                maxLength={6}
              />
              <Button
                type='button'
                variant='outline'
                disabled={busy || countdown > 0}
                onClick={() => void handleSendCode()}
              >
                {countdown > 0 ? `${countdown}s` : t('Send code')}
              </Button>
            </div>
          </div>
        )}

        {state?.kind === 'device_sms_required' && (
          <div className='space-y-3'>
            <div className='flex gap-2'>
              {usePasswordForDevice ? (
                <Input
                  type='password'
                  placeholder={t('Account password')}
                  value={input1}
                  onChange={(e) => setInput1(e.target.value)}
                />
              ) : (
                <>
                  <Input
                    placeholder={t('SMS verification code')}
                    value={input2}
                    onChange={(e) => setInput2(e.target.value)}
                    inputMode='numeric'
                    maxLength={6}
                  />
                  <Button
                    type='button'
                    variant='outline'
                    disabled={busy || countdown > 0}
                    onClick={() => void handleSendCode()}
                  >
                    {countdown > 0 ? `${countdown}s` : t('Send code')}
                  </Button>
                </>
              )}
            </div>
            <button
              type='button'
              className='text-muted-foreground text-xs underline'
              onClick={() => setUsePasswordForDevice((v) => !v)}
            >
              {usePasswordForDevice
                ? t('Use SMS verification code')
                : t('Use password login')}
            </button>
          </div>
        )}

        {state?.kind === 'dormant_verify' &&
          !state.methods?.length && (
            <p className='text-muted-foreground text-sm leading-relaxed'>
              {t(
                'No independent verification method is available for this dormant account. Please contact an administrator to verify your identity and rebind your phone.'
              )}
            </p>
          )}

        {state?.kind === 'dormant_verify' &&
          Boolean(state.methods?.length) && (
          <div className='space-y-3'>
            {(() => {
              const showPassword =
                state.methods?.includes('password') &&
                (usePasswordForDevice || !state.methods?.includes('sms'))
              if (showPassword) {
                return (
                  <Input
                    type='password'
                    placeholder={t('Account password')}
                    value={input1}
                    onChange={(e) => setInput1(e.target.value)}
                  />
                )
              }
              return (
                <div className='flex gap-2'>
                  <Input
                    placeholder={t('SMS verification code')}
                    value={input2}
                    onChange={(e) => setInput2(e.target.value)}
                    inputMode='numeric'
                    maxLength={6}
                  />
                  <Button
                    type='button'
                    variant='outline'
                    disabled={busy || countdown > 0}
                    onClick={() => void handleSendCode()}
                  >
                    {countdown > 0 ? `${countdown}s` : t('Send code')}
                  </Button>
                </div>
              )
            })()}
            <div className='flex flex-wrap gap-3'>
              {state.methods?.includes('password') &&
                state.methods?.includes('sms') && (
                  <button
                    type='button'
                    className='text-muted-foreground text-xs underline'
                    onClick={() => setUsePasswordForDevice((v) => !v)}
                  >
                    {usePasswordForDevice
                      ? t('Use SMS verification code')
                      : t('Use password login')}
                  </button>
                )}
              {state.methods?.includes('wechat') && (
                <button
                  type='button'
                  className='text-xs text-green-600 underline'
                  disabled={busy}
                  onClick={async () => {
                    setBusy(true)
                    try {
                      const r = await startWechatLogin(
                        'dormant_wechat',
                        state.deviceId
                      )
                      sessionStorage.setItem('wx_cid', r.wx_cid)
                      window.location.href = r.auth_url
                    } catch (e: unknown) {
                      toast.error(
                        e instanceof Error
                          ? e.message
                          : t('WeChat login unavailable')
                      )
                      setBusy(false)
                    }
                  }}
                >
                  {t('Verify with linked WeChat')}
                </button>
              )}
            </div>
          </div>
        )}

        <DialogFooter>
          <Button
            type='button'
            variant='outline'
            disabled={busy}
            onClick={() => void closeAndCleanup(true)}
          >
            {state?.kind === 'switch_account_confirm'
              ? t('Stay on current account')
              : t('Cancel')}
          </Button>
          <Button
            type='button'
            disabled={
              busy ||
              (state?.kind === 'dormant_verify' && !state.methods?.length)
            }
            onClick={() => {
              if (state?.kind === 'switch_account_confirm') {
                void runHandoff(state.handoffId || '', true)
              } else {
                void handleSubmit()
              }
            }}
          >
            {footerButtonLabel()}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
