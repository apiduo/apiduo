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
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { requestPasskeyAssertion } from '@/features/auth/passkey/assertion'
import {
  beginPasskeyVerification,
  finishPasskeyVerification,
} from '@/features/auth/passkey/api'
import { api } from '@/lib/http-client'

import {
  bindPhone,
  exchangeStepUpPasskeyProof,
  fetchPhoneAuthMe,
  prepareStepUpPasskey,
  rebindPhone,
  sendSessionPhoneSMS,
  setInitialPassword,
  startSelfWechatBind,
  stepUpSendSMS,
  stepUpVerifyCredential,
  stepUpVerifyPhoneSMS,
  unbindWechat,
} from './api'
import {
  humanVerifyContextFromSiteConfig,
  runWithHumanVerify,
  setHumanVerifyContext,
} from './human-verify'

interface MeInfo {
  has_phone: boolean
  phone_masked: string
  phone_newly_bound?: boolean
  wechat_bound: boolean
  wechat_enabled?: boolean
  sms_enabled?: boolean
  passkey_enabled?: boolean
  has_password: boolean
  has_2fa?: boolean
  has_passkey?: boolean
  step_up_methods?: string[]
  password_encryption?: boolean
}

type StepMethod = 'password' | '2fa' | 'sms' | 'passkey'

const NO_REFRESH = { skipAuthRefresh: true, skipErrorHandler: true } as const

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
}

function toFriendlyError(e: unknown, fallback: string): string {
  if (e instanceof Error && e.message) return e.message
  return fallback
}

export function AccountSecurityDialog({ open, onOpenChange }: Props) {
  const { t } = useTranslation()
  const [me, setMe] = useState<MeInfo | null>(null)
  const [busy, setBusy] = useState(false)
  const [stepMethod, setStepMethod] = useState<StepMethod>('password')
  const [stepCredential, setStepCredential] = useState('')
  const [stepFlowId, setStepFlowId] = useState('')
  const [stepCountdown, setStepCountdown] = useState(0)
  const [debugHint, setDebugHint] = useState('')

  const [newPhone, setNewPhone] = useState('')
  const [smsCode, setSmsCode] = useState('')
  const [flowId, setFlowId] = useState('')
  const [countdown, setCountdown] = useState(0)
  const [newPassword, setNewPassword] = useState('')

  const loadMe = useCallback(async () => {
    try {
      const [{ data }, siteCfg] = await Promise.all([
        api.get('/api/apiduo/auth/me', NO_REFRESH),
        import('./api').then((m) => m.fetchPhoneAuthSiteConfig()),
      ])
      if (siteCfg) {
        setHumanVerifyContext(humanVerifyContextFromSiteConfig(siteCfg))
      }
      if (data?.success && data.data) {
        const info = data.data as MeInfo
        setMe(info)
        const allowed = (info.step_up_methods || []) as StepMethod[]
        if (allowed.length > 0) {
          setStepMethod((prev) => (allowed.includes(prev) ? prev : allowed[0]))
        }
      }
    } catch {}
  }, [])

  useEffect(() => {
    if (!open) return
    const timer = setTimeout(() => {
      setDebugHint('')
      void loadMe()
    }, 0)
    return () => clearTimeout(timer)
  }, [open, loadMe])

  useEffect(() => {
    if (countdown <= 0) return
    const id = setTimeout(() => setCountdown((c) => c - 1), 1000)
    return () => clearTimeout(id)
  }, [countdown])

  useEffect(() => {
    if (stepCountdown <= 0) return
    const id = setTimeout(() => setStepCountdown((c) => c - 1), 1000)
    return () => clearTimeout(id)
  }, [stepCountdown])

  const acquireGrant = async (
    action: string,
    targetPhone?: string
  ): Promise<string> => {
    if (stepMethod === 'passkey') {
      const prep = await prepareStepUpPasskey(action, targetPhone)
      const passkey = await requestPasskeyAssertion((rpID) =>
        beginPasskeyVerification(
          { scope: prep.scope, context: prep.context } as never,
          undefined,
          rpID
        )
      )
      const proof = await finishPasskeyVerification(
        passkey.flowToken,
        passkey.assertion
      )
      return exchangeStepUpPasskeyProof(proof.proof_token, prep.nonce)
    }
    if (stepMethod === 'sms') {
      if (!stepFlowId) {
        throw new Error(t('Please request the step-up SMS code first'))
      }
      const r = await stepUpVerifyPhoneSMS(
        stepCredential,
        action,
        stepFlowId,
        targetPhone
      )
      if (!r.success || !r.data) {
        throw new Error(r.message || t('Verification failed'))
      }
      setStepFlowId('')
      setStepCredential('')
      return r.data.grant_token
    }
    const r = await stepUpVerifyCredential({
      action,
      method: stepMethod,
      credential: stepCredential,
      targetPhone,
      passwordEncryptionEnabled: me?.password_encryption,
    })
    if (!r.success || !r.data) {
      throw new Error(r.message || t('Verification failed'))
    }
    return r.data.grant_token
  }

  const handleSendSessionSMS = async () => {
    if (!newPhone.trim()) {
      toast.error(t('Please enter your phone number'))
      return
    }
    setBusy(true)
    try {
      const r = await runWithHumanVerify((fields) =>
        sendSessionPhoneSMS(
          newPhone.trim(),
          me?.has_phone ? 'phone_rebind' : 'bind',
          fields
        )
      )
      setFlowId(r.flow_id)
      setCountdown(60)
      if (r.debug_code) {
        setSmsCode(r.debug_code)
        setDebugHint(`${t('Sandbox code')}: ${r.debug_code}`)
      } else {
        setDebugHint('')
      }
      toast.success(t('Verification code sent'))
    } catch (e: unknown) {
      toast.error(toFriendlyError(e, t('Failed to send code')))
    } finally {
      setBusy(false)
    }
  }

  const handleBindOrRebind = async () => {
    if (!flowId || !smsCode) {
      toast.error(t('Please enter the SMS verification code'))
      return
    }
    setBusy(true)
    try {
      const isRebind = Boolean(me?.has_phone)
      const action = isRebind ? 'phone.rebind' : 'phone.bind'
      const grant = await acquireGrant(
        action,
        isRebind ? newPhone.trim() : undefined
      )
      if (isRebind) {
        await rebindPhone(grant, flowId, smsCode, newPhone.trim())
        toast.success(t('Security settings updated. Please sign in again.'))
        setTimeout(() => {
          window.location.href = '/sign-in'
        }, 800)
        return
      }
      const bound = await bindPhone(grant, flowId, smsCode)
      // First-time phone binding keeps current session alive (server rotated tokens via acceptAuthRotation).
      setNewPhone('')
      setFlowId('')
      setSmsCode('')
      await loadMe()
      toast.success(t('Phone number bound. Please continue linking your WeChat.'))
      if (bound.data?.session_advanced === false || bound.data?.next_step === 'relogin_required') {
        toast.warning(t('Security settings updated. Please sign in again.'))
        setTimeout(() => {
          window.location.href = '/sign-in'
        }, 1000)
      }
    } catch (e: unknown) {
      toast.error(toFriendlyError(e, t('Operation failed')))
    } finally {
      setBusy(false)
    }
  }

  const handleSetInitialPassword = async () => {
    if (newPassword.length < 8) {
      toast.error(t('Password must be at least 8 characters'))
      return
    }
    setBusy(true)
    try {
      const grant = await acquireGrant('password.set_initial')
      const res = await setInitialPassword(
        grant,
        newPassword,
        Boolean(me?.password_encryption)
      )
      const d = res.data as { next_step?: string } | undefined
      setNewPassword('')
      setStepCredential('')
      if (d?.next_step === 'relogin_required') {
        toast.success(t('Security settings updated. Please sign in again.'))
        window.location.href = '/sign-in'
        return
      }
      await loadMe()
      toast.success(
        t(
          'Password set successfully. You can now enable 2FA and Passkey in security settings.'
        )
      )
    } catch (e: unknown) {
      toast.error(toFriendlyError(e, t('Failed to set password')))
    } finally {
      setBusy(false)
    }
  }

  const handleUnbind = async () => {
    setBusy(true)
    try {
      const action = 'wechat.unbind'
      const grant = await acquireGrant(action)
      await unbindWechat(grant)
      toast.success(t('Security settings updated. Please sign in again.'))
      setTimeout(() => {
        window.location.href = '/sign-in'
      }, 800)
    } catch (e: unknown) {
      toast.error(toFriendlyError(e, t('Operation failed')))
    } finally {
      setBusy(false)
    }
  }

  const handleWechatBind = async () => {
    setBusy(true)
    try {
      // Step-up required before linking a new WeChat so a hijacked session cannot attach
      // an attacker's WeChat identity.
      const grant = await acquireGrant('wechat.bind')
      const r = await startSelfWechatBind(grant)
      sessionStorage.setItem('active_wx_bind_pending_id', r.pending_id)
      window.location.href = r.auth_url
    } catch (e: unknown) {
      toast.error(toFriendlyError(e, t('WeChat binding unavailable')))
      setBusy(false)
    }
  }

  // Read-only status refresh while modal is open: if user finishes WeChat binding in the
  // global AuthHandoffBridge confirmation modal or another tab, update local state.
  // Never consume pending bind tokens here (single owner is AuthHandoffBridge / explicit user action).
  useEffect(() => {
    if (!open) return
    let cancelled = false
    const id = setInterval(async () => {
      try {
        const fresh = await fetchPhoneAuthMe()
        if (!cancelled && fresh) {
          setMe((prev) => {
            if (prev && prev.wechat_bound !== fresh.wechat_bound && fresh.wechat_bound) {
              toast.success(t('WeChat account linked successfully'))
            }
            return (fresh as unknown as MeInfo) || prev
          })
        }
      } catch {}
    }, 4000)
    return () => {
      cancelled = true
      clearInterval(id)
    }
  }, [open, t])

  const allowedMethods = (me?.step_up_methods || ['sms']) as StepMethod[]
  const methodLabel = (m: StepMethod) => {
    switch (m) {
      case 'password':
        return t('Password')
      case '2fa':
        return t('2FA code')
      case 'sms':
        return t('SMS')
      case 'passkey':
        return t('Passkey')
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className='max-h-[85vh] overflow-y-auto sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>{t('Phone, WeChat & Password')}</DialogTitle>
          <DialogDescription>
            {t(
              'Manage your primary phone number, linked WeChat identity and login password. Sensitive changes require step-up verification.'
            )}
          </DialogDescription>
        </DialogHeader>

        {me && (
          <div className='space-y-5 text-sm'>
            <div className='space-y-1 rounded-md border p-3'>
              <div className='font-medium'>
                {t('Phone number')}:{' '}
                {me.has_phone ? me.phone_masked : t('Not bound')}
              </div>
              <div className='text-muted-foreground text-xs'>
                {t('WeChat')}: {me.wechat_bound ? t('Linked') : t('Not linked')}
              </div>
              <div className='text-muted-foreground text-xs'>
                {t('Password')}:{' '}
                {me.has_password
                  ? t('Set')
                  : t('Not set (required to enable 2FA / Passkey)')}
              </div>
            </div>

            <div className='space-y-2 rounded-md border p-3'>
              <div className='text-xs font-medium'>
                {t(
                  'Step-up verification (for phone changes / initial password)'
                )}
              </div>
              <div className='flex flex-wrap gap-2'>
                {allowedMethods.map((m) => (
                  <Button
                    key={m}
                    type='button'
                    size='sm'
                    variant={stepMethod === m ? 'default' : 'outline'}
                    onClick={() => {
                      setStepMethod(m)
                      setStepCredential('')
                    }}
                  >
                    {methodLabel(m)}
                  </Button>
                ))}
              </div>
              {stepMethod === 'sms' && (
                <div className='space-y-2'>
                  <div className='flex items-center gap-2'>
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      disabled={
                        busy || stepCountdown > 0 || !me.sms_enabled
                      }
                      onClick={async () => {
                        setBusy(true)
                        try {
                          const r = await stepUpSendSMS(
                            me.has_password ? 'wechat.bind' : 'password.set_initial'
                          )
                          if (!r.success || !r.data) {
                            toast.error(r.message || t('Failed to send code'))
                            return
                          }
                          setStepFlowId(r.data.flow_id)
                          setStepCountdown(r.data.resend_after || 60)
                          if (r.data.debug_code) {
                            setStepCredential(r.data.debug_code)
                            setDebugHint(
                              `${t('Sandbox code')}: ${r.data.debug_code}`
                            )
                          }
                          toast.success(t('Verification code sent'))
                        } catch (e: unknown) {
                          toast.error(
                            toFriendlyError(e, t('Failed to send code'))
                          )
                        } finally {
                          setBusy(false)
                        }
                      }}
                    >
                      {stepCountdown > 0
                        ? `${stepCountdown}s`
                        : t('Send step-up SMS code to my bound phone')}
                    </Button>
                  </div>
                  {!me.sms_enabled && (
                    <p className='text-muted-foreground text-xs'>
                      {t('SMS is not currently available on this site.')}
                    </p>
                  )}
                </div>
              )}
              {stepMethod !== 'passkey' && (
                <Input
                  type={stepMethod === 'password' ? 'password' : 'text'}
                  placeholder={
                    stepMethod === 'password'
                      ? t('Current password')
                      : t('Verification code')
                  }
                  value={stepCredential}
                  onChange={(e) => setStepCredential(e.target.value)}
                />
              )}
              {stepMethod === 'passkey' && (
                <p className='text-muted-foreground text-xs'>
                  {t('Click the action button below to verify with your Passkey when prompted.')}
                </p>
              )}
              {debugHint && (
                <p className='text-xs text-amber-500'>{debugHint}</p>
              )}
              {stepMethod === 'sms' && me.phone_newly_bound && (
                <p className='text-muted-foreground text-xs'>
                  {t('A newly bound phone must be bound for 24 hours before it can be used for security step-up, except when setting your first password.')}
                </p>
              )}
            </div>

            {me.sms_enabled && (
              <div className='space-y-2 rounded-md border p-3'>
                <div className='text-xs font-medium'>
                  {me.has_phone
                    ? t('Change phone number (signs out all sessions)')
                    : t('Bind phone number')}
                </div>
                <Input
                  placeholder={t('New phone number (mainland China)')}
                  value={newPhone}
                  onChange={(e) => setNewPhone(e.target.value)}
                  inputMode='tel'
                />
                <div className='flex gap-2'>
                  <Input
                    placeholder={t('SMS verification code')}
                    value={smsCode}
                    onChange={(e) => setSmsCode(e.target.value)}
                    inputMode='numeric'
                  />
                  <Button
                    type='button'
                    variant='outline'
                    disabled={busy || countdown > 0}
                    onClick={() => void handleSendSessionSMS()}
                  >
                    {countdown > 0 ? `${countdown}s` : t('Send code')}
                  </Button>
                </div>
                <div className='flex flex-wrap gap-2'>
                  <Button
                    type='button'
                    disabled={busy}
                    onClick={() => void handleBindOrRebind()}
                  >
                    {me.has_phone
                      ? t('Confirm phone change')
                      : t('Confirm phone binding')}
                  </Button>
                  {me.has_phone && (
                    <span className='text-muted-foreground self-center text-xs'>
                      {t('Phone number cannot be unbound, only changed.')}
                    </span>
                  )}
                </div>
              </div>
            )}

            {!me.has_password && (
              <div className='space-y-2 rounded-md border p-3'>
                <div className='text-xs font-medium'>
                  {t(
                    'Set initial password (unlocks 2FA / Passkey / PAT security pages)'
                  )}
                </div>
                <Input
                  type='password'
                  placeholder={t('New password (8-128 chars)')}
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                />
                <Button
                  type='button'
                  disabled={busy}
                  onClick={() => void handleSetInitialPassword()}
                >
                  {t('Set password')}
                </Button>
              </div>
            )}

            {me.wechat_enabled && (
              <div className='space-y-2 rounded-md border p-3'>
                <div className='text-xs font-medium'>{t('WeChat sign-in')}</div>
                {!me.wechat_bound ? (
                  <Button
                    type='button'
                    variant='outline'
                    disabled={busy}
                    onClick={() => void handleWechatBind()}
                  >
                    {t('Link WeChat via QR scan')}
                  </Button>
                ) : (
                  <div className='flex flex-wrap items-center gap-2'>
                    <Badge variant='secondary'>{t('Linked')}</Badge>
                    <Button
                      type='button'
                      variant='destructive'
                      size='sm'
                      disabled={busy}
                      onClick={() => void handleUnbind()}
                    >
                      {t('Unlink WeChat')}
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}
