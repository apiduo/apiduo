import { CheckCircle2, MessageSquare, QrCode } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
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
import { useAuthStore } from '@/stores/auth-store'

import {
  bindPhone,
  confirmWechatBind,
  fetchPendingWechatBind,
  fetchPhoneAuthMe,
  sendSessionPhoneSMS,
  startSelfWechatBind,
  stepUpVerifyCredential,
  type PhoneAuthMe,
} from './api'
import { runWithHumanVerify } from './human-verify'

function isGenericOrMaskedName(name: string, phoneMasked: string): boolean {
  if (!name) return true
  if (/^User [A-Z0-9]{4}$/.test(name)) return true
  if (phoneMasked && name === phoneMasked.replace(/^\+86/, '')) return true
  return false
}

/**
 * Legacy password-account migration guide:
 * Step 1 (when user has not bound a phone): bind phone via SMS + current password confirmation,
 * keeping the current session alive.
 * Step 2: offer WeChat QR binding (opens WeChat OAuth in a new tab, polls until scanned and
 * confirms binding inline). User can dismiss for the current session ("Remind me later").
 */
export function PassportMigrationDialog() {
  const { t } = useTranslation()
  const isAuthenticated = useAuthStore((s) => s.auth.session !== null)
  const currentSid = useAuthStore((s) => s.auth.session?.sid || '')
  const storeUser = useAuthStore((s) => s.auth.user)

  const [open, setOpen] = useState(false)
  const [me, setMe] = useState<PhoneAuthMe | null>(null)
  const [phone, setPhone] = useState('')
  const [smsCode, setSmsCode] = useState('')
  const [flowId, setFlowId] = useState('')
  const [countdown, setCountdown] = useState(0)
  const [password, setPassword] = useState('')
  const [stepMethod, setStepMethod] = useState<'password' | '2fa'>('password')
  const [busy, setBusy] = useState(false)
  const [wxWaiting, setWxWaiting] = useState(false)
  const [wxBoundDone, setWxBoundDone] = useState(false)
  const [pendingBindId, setPendingBindId] = useState('')
  const [pendingReady, setPendingReady] = useState(false)
  const wxTimerRef = useRef<ReturnType<typeof setInterval> | null>(null)

  const dismissKey = `passport_migration_dismissed_sid:${currentSid}`
  const completedKey = `passport_migration_done_sid:${currentSid}`

  const clearWxPoll = useCallback(() => {
    if (wxTimerRef.current) {
      clearInterval(wxTimerRef.current)
      wxTimerRef.current = null
    }
  }, [])

  useEffect(() => () => clearWxPoll(), [clearWxPoll])

  useEffect(() => {
    if (countdown <= 0) return
    const id = setTimeout(() => setCountdown((c) => c - 1), 1000)
    return () => clearTimeout(id)
  }, [countdown])

  useEffect(() => {
    if (!isAuthenticated || !currentSid) return
    if (sessionStorage.getItem(dismissKey) === '1') return
    if (sessionStorage.getItem(completedKey) === '1') return
    let cancelled = false
    let pendingInfo: PhoneAuthMe | null = null
    let retryTimer: ReturnType<typeof setTimeout> | null = null

    // Never stack on top of another modal (e.g. critical announcement modal which opens after
    // 900ms or AuthHandoffBridge confirm modal): Base UI marks background dialogs inert, which
    // would make both dialogs unclickable. Wait until no other dialog is open before showing ours.
    const tryOpenWhenClear = () => {
      if (cancelled) return
      const openDialogs = document.querySelectorAll(
        '[data-slot="dialog-popup"][data-open], [role="dialog"][data-open], [role="dialog"][data-state="open"]'
      )
      if (openDialogs.length > 0) {
        retryTimer = setTimeout(tryOpenWhenClear, 1200)
        return
      }
      setOpen(true)
    }

    void (async () => {
      try {
        // Small initial delay so the 900ms critical-announcement timer wins if there is an
        // unread critical notice, avoiding both opening simultaneously.
        await new Promise((resolve) => setTimeout(resolve, 1600))
        if (cancelled) return
        const info = await fetchPhoneAuthMe()
        if (cancelled || !info) return
        const wantsPhone = Boolean(info.needs_phone_binding_migration)
        const wantsWechat = Boolean(
          info.has_phone && !info.wechat_bound && info.wechat_enabled
        )
        if (!wantsPhone && !wantsWechat) return

        pendingInfo = info
        setMe(info)
        const allowed = (info.step_up_methods || []) as string[]
        if (info.has_password && allowed.includes('password')) {
          setStepMethod('password')
        } else if (allowed.includes('2fa')) {
          setStepMethod('2fa')
        }
        if (pendingInfo) tryOpenWhenClear()
      } catch {
        // Silent when PAT / non-browser session.
      }
    })()
    return () => {
      cancelled = true
      if (retryTimer) clearTimeout(retryTimer)
    }
  }, [isAuthenticated, currentSid, dismissKey, completedKey])

  const closeForSession = () => {
    clearWxPoll()
    sessionStorage.setItem(dismissKey, '1')
    setOpen(false)
    setWxWaiting(false)
  }

  const handleSendSMS = async () => {
    if (!phone.trim()) {
      toast.error(t('Please enter your phone number'))
      return
    }
    setBusy(true)
    try {
      const r = await runWithHumanVerify((fields) =>
        sendSessionPhoneSMS(phone.trim(), 'bind', fields)
      )
      setFlowId(r.flow_id)
      setCountdown(60)
      if (r.debug_code) setSmsCode(r.debug_code)
      toast.success(t('Verification code sent'))
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Failed to send code'))
    } finally {
      setBusy(false)
    }
  }

  const acquirePasswordOr2faGrant = async (
    action: string,
    targetPhone?: string
  ): Promise<string> => {
    const r = await stepUpVerifyCredential({
      action,
      method: stepMethod,
      credential: password,
      targetPhone,
      passwordEncryptionEnabled: Boolean(me?.password_encryption),
    })
    if (!r.success || !r.data) {
      throw new Error(
        (r as { message?: string }).message || t('Verification failed')
      )
    }
    setPassword('')
    return r.data.grant_token
  }

  const handleBindPhoneStep = async () => {
    if (!flowId || !smsCode.trim()) {
      toast.error(t('Please enter the SMS verification code'))
      return
    }
    if (!password) {
      toast.error(
        stepMethod === 'password'
          ? t('Please enter your current password')
          : t('Please enter your 2FA code')
      )
      return
    }
    setBusy(true)
    try {
      const grant = await acquirePasswordOr2faGrant('phone.bind')
      const res = await bindPhone(grant, flowId, smsCode.trim())
      setFlowId('')
      setSmsCode('')
      const info = await fetchPhoneAuthMe()
      if (info) setMe(info)
      toast.success(t('Phone number bound. Please continue linking your WeChat.'))
      if (res.data?.session_advanced === false) {
        closeForSession()
      }
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const handleStartWechatStep = async () => {
    if (!password) {
      toast.error(
        stepMethod === 'password'
          ? t('Please enter your current password')
          : t('Please enter your 2FA code')
      )
      return
    }
    setBusy(true)
    try {
      const grant = await acquirePasswordOr2faGrant('wechat.bind')
      const r = await startSelfWechatBind(grant)
      sessionStorage.setItem('active_wx_bind_pending_id', r.pending_id)
      window.open(r.auth_url, '_blank', 'noopener,noreferrer')
      setWxWaiting(true)
      setPendingBindId(r.pending_id)
      clearWxPoll()
      // Read-only polling for binding completion: the user confirms via the global
      // AuthHandoffBridge modal or our explicit confirm button below (never both silently).
      wxTimerRef.current = setInterval(async () => {
        try {
          const info = await fetchPhoneAuthMe()
          if (info?.wechat_bound) {
            clearWxPoll()
            sessionStorage.removeItem('active_wx_bind_pending_id')
            sessionStorage.removeItem('resume_pending_id')
            setMe(info)
            setWxBoundDone(true)
            setWxWaiting(false)
            setPendingBindId('')
            setPendingReady(false)
            toast.success(t('WeChat account linked successfully'))
            return
          }
          const pr = await fetchPendingWechatBind(r.pending_id).catch(() => null)
          if (pr?.ready) setPendingReady(true)
        } catch {
          // Keep polling.
        }
      }, 2500)
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('WeChat binding unavailable'))
    } finally {
      setBusy(false)
    }
  }

  const handleExplicitConfirmWechat = async () => {
    if (!pendingBindId) return
    setBusy(true)
    try {
      await confirmWechatBind(pendingBindId)
      clearWxPoll()
      sessionStorage.removeItem('active_wx_bind_pending_id')
      sessionStorage.removeItem('resume_pending_id')
      const info = await fetchPhoneAuthMe()
      if (info) setMe(info)
      setWxBoundDone(true)
      setWxWaiting(false)
      setPendingBindId('')
      setPendingReady(false)
      toast.success(t('WeChat account linked successfully'))
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const renderFooterPrimary = () => {
    if (showPhoneStep) {
      return (
        <Button
          type='button'
          disabled={busy}
          onClick={() => void handleBindPhoneStep()}
        >
          <MessageSquare className='mr-1.5 size-4' />
          {t('Bind phone & continue')}
        </Button>
      )
    }
    if (!me || wxBoundDone || me.wechat_bound) {
      return (
        <Button type='button' onClick={closeForSession}>
          {t('Done')}
        </Button>
      )
    }
    if (wxWaiting && pendingReady && pendingBindId) {
      return (
        <Button
          type='button'
          disabled={busy}
          onClick={() => void handleExplicitConfirmWechat()}
        >
          {t('Confirm WeChat link')}
        </Button>
      )
    }
    if (!me?.wechat_enabled) return null
    return (
      <Button
        type='button'
        disabled={busy}
        onClick={() => void handleStartWechatStep()}
      >
        <QrCode className='mr-1.5 size-4' />
        {wxWaiting ? t('Waiting for scan...') : t('Bind via WeChat QR')}
      </Button>
    )
  }


  if (!me) return null

  const showPhoneStep = !me.has_phone
  const displayLabel =
    me.display_name &&
    !isGenericOrMaskedName(me.display_name, me.phone_masked || '')
      ? me.display_name
      : me.phone_masked || me.display_name || ''
  const nicknameChanged =
    Boolean(storeUser) &&
    me.has_phone &&
    !isGenericOrMaskedName(me.display_name || '', me.phone_masked || '')

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o) closeForSession()
        else setOpen(o)
      }}
    >
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>
            {showPhoneStep
              ? t('Secure your account with phone binding')
              : t('Link WeChat for one-click sign-in')}
          </DialogTitle>
          <DialogDescription>
            {showPhoneStep
              ? t(
                  'Sign-in is upgrading to phone number and WeChat. Bind your phone number now — you stay signed in during binding.'
                )
              : t(
                  'Your phone number is already linked. Link your WeChat so you can scan QR codes to sign in without SMS fees.'
                )}
          </DialogDescription>
        </DialogHeader>

        <div className='space-y-4 text-sm'>
          {showPhoneStep ? (
              <div className='space-y-2'>
                <Input
                  inputMode='tel'
                  placeholder={t('Phone number (mainland China)')}
                  value={phone}
                  onChange={(e) => setPhone(e.target.value)}
                />
                <div className='flex gap-2'>
                  <Input
                    inputMode='numeric'
                    placeholder={t('SMS verification code')}
                    value={smsCode}
                    onChange={(e) => setSmsCode(e.target.value)}
                  />
                  <Button
                    type='button'
                    variant='outline'
                    disabled={busy || countdown > 0}
                    onClick={() => void handleSendSMS()}
                  >
                    {countdown > 0
                      ? `${countdown}s`
                      : t('Send verification code')}
                  </Button>
                </div>
              </div>
          ) : (
            <div className='flex items-center gap-2 rounded-md border p-3'>
              <CheckCircle2 className='size-4 text-green-600' />
              <div>
                <div className='font-medium'>
                  {t('Phone number')}: {me.phone_masked}
                </div>
                {displayLabel && nicknameChanged && (
                  <div className='text-muted-foreground text-xs'>
                    {t('Display name')}: {displayLabel}
                  </div>
                )}
              </div>
            </div>
          )}

          {(showPhoneStep || me.wechat_enabled) && (
            <div className='space-y-2 rounded-md border bg-muted/30 p-3'>
              <div className='flex items-center justify-between text-xs font-medium'>
                <span>
                  {stepMethod === 'password'
                    ? t('Confirm your current password')
                    : t('Confirm with your 2FA code')}
                </span>
                <button
                  type='button'
                  className='text-primary text-xs hover:underline'
                  onClick={() =>
                    setStepMethod((m) =>
                      m === 'password' ? '2fa' : 'password'
                    )
                  }
                >
                  {stepMethod === 'password'
                    ? t('Use 2FA code instead')
                    : t('Use password instead')}
                </button>
              </div>
              <Input
                type={stepMethod === 'password' ? 'password' : 'text'}
                inputMode={
                  stepMethod === 'password' ? undefined : 'numeric'
                }
                placeholder={
                  stepMethod === 'password'
                    ? t('Current password')
                    : t('2FA authenticator code')
                }
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                autoComplete='current-password'
              />
            </div>
          )}

          {wxWaiting && !showPhoneStep && (
            <p className='text-xs text-amber-600 dark:text-amber-400'>
              {t(
                'WeChat authorization page opened in a new tab. Scan the QR code with WeChat on your phone; binding completes automatically here.'
              )}
            </p>
          )}

          {wxBoundDone && !showPhoneStep && (
            <p className='flex items-center gap-1.5 text-xs font-medium text-green-600'>
              <CheckCircle2 className='size-4' />
              {t('WeChat linked. You can now sign in by scanning a QR code.')}
            </p>
          )}
        </div>

        <DialogFooter className='gap-2 sm:gap-2'>
          <Button
            type='button'
            variant='ghost'
            disabled={busy}
            onClick={closeForSession}
          >
            {showPhoneStep ? t('Remind me later') : t('Close')}
          </Button>
          {renderFooterPrimary()}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
