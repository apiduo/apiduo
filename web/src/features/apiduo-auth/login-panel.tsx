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
import { useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useAuthRedirect } from '@/features/auth/hooks/use-auth-redirect'
import { UserAuthForm } from '@/features/auth/sign-in/components/user-auth-form'

import {
  fetchPhoneAuthSiteConfig,
  sendLoginSMS,
  startWechatLogin,
  verifyLoginSMS,
  type ApiEnvelope,
} from './api'
import {
  humanVerifyContextFromSiteConfig,
  runWithHumanVerify,
  setHumanVerifyContext,
} from './human-verify'

interface Props {
  redirectTo?: string
  /** login: default sign-in flow; signup: phone-first registration (fallback to passwordForm when allowed). */
  variant?: 'login' | 'signup'
  /** Custom password form (e.g. SignUpForm on /sign-up); defaults to UserAuthForm. */
  passwordForm?: ReactNode
  /** Whether password registration is enabled (used to filter the password tab on signup). */
  passwordRegisterEnabled?: boolean
}

export function ApiduoAuthPanel({
  redirectTo,
  variant = 'login',
  passwordForm,
  passwordRegisterEnabled = true,
}: Props) {
  const { t } = useTranslation()
  const { handleLoginResult } = useAuthRedirect()

  const [methods, setMethods] = useState<string[] | null>(null)
  const [activeTab, setActiveTab] = useState<'mobile' | 'wechat' | 'password'>(
    'mobile'
  )
  const [wechatBindPhoneEnabled, setWechatBindPhoneEnabled] = useState(true)
  const [icpNumber, setIcpNumber] = useState('')
  const [sandboxMode, setSandboxMode] = useState(false)
  const [mobileRegisterEnabled, setMobileRegisterEnabled] = useState(true)
  const [cfgPasswordRegEnabled, setCfgPasswordRegEnabled] = useState<boolean | null>(null)
  const [phone, setPhone] = useState('')
  const [code, setCode] = useState('')
  const [flowId, setFlowId] = useState('')
  const [busy, setBusy] = useState(false)
  const [sending, setSending] = useState(false)
  const [countdown, setCountdown] = useState(0)
  const [resendAfter, setResendAfter] = useState(60)

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const cfg = await fetchPhoneAuthSiteConfig()
        if (cancelled || !cfg) return
        setHumanVerifyContext(humanVerifyContextFromSiteConfig(cfg))
        setMethods(cfg.auth_methods)
        setMobileRegisterEnabled(Boolean(cfg.mobile_register_enabled))
        if (typeof cfg.password_register_enabled === 'boolean') {
          setCfgPasswordRegEnabled(cfg.password_register_enabled)
        }
        setIcpNumber(cfg.icp_number)
        setSandboxMode(Boolean(cfg.sandbox_mode))
        if (cfg.resend_cooldown && cfg.resend_cooldown > 0) {
          setResendAfter(cfg.resend_cooldown)
        }
        setWechatBindPhoneEnabled(cfg.wechat_bind_phone_enabled !== false)
        if (variant === 'signup') {
          if (
            cfg.auth_methods.includes('mobile') &&
            cfg.mobile_register_enabled
          ) {
            setActiveTab('mobile')
          } else if (cfg.auth_methods.includes('wechat')) {
            setActiveTab('wechat')
          } else {
            setActiveTab('password')
          }
          return
        }
        // Backward-compatible for legacy password accounts: on sign-in, default to
        // username+password whenever password login is enabled. Phone SMS and WeChat
        // remain one click away in sibling tabs. If password login is disabled for
        // the site, fall back to SMS then WeChat.
        if (cfg.password_login_enabled !== false && cfg.auth_methods.includes('password')) {
          setActiveTab('password')
        } else if (cfg.auth_methods.includes('mobile')) {
          setActiveTab('mobile')
        } else if (cfg.auth_methods.includes('wechat')) {
          setActiveTab('wechat')
        } else {
          setActiveTab('password')
        }
      } catch {
        // Config fetch failed: fall back to password form so login never dead-ends.
        if (!cancelled) {
          setMethods(['password'])
          setActiveTab('password')
        }
      }
    })()
    return () => {
      cancelled = true
    }
  }, [variant])

  useEffect(() => {
    if (countdown <= 0) return
    const id = setTimeout(() => setCountdown((c) => c - 1), 1000)
    return () => clearTimeout(id)
  }, [countdown])

  const handleSend = async () => {
    if (!phone.trim()) {
      toast.error(t('Please enter your phone number'))
      return
    }
    setSending(true)
    try {
      const result = await runWithHumanVerify((fields) =>
        sendLoginSMS(phone.trim(), fields)
      )
      setFlowId(result.flow_id)
      setCountdown(result.resend_after || resendAfter)
      setCode('')
      if (result.debug_code) {
        setCode(result.debug_code)
        toast.success(
          `${t('Sandbox code')}: ${result.debug_code} (${t('Verification code sent')})`
        )
      } else {
        toast.success(t('Verification code sent'))
      }
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Failed to send code'))
    } finally {
      setSending(false)
    }
  }

  const handleVerify = async () => {
    if (!flowId || code.trim().length < 4) {
      toast.error(t('Please enter the SMS verification code'))
      return
    }
    setBusy(true)
    try {
      const res: ApiEnvelope = await verifyLoginSMS(flowId, code.trim())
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
        toast.error(res.message || t('Verification failed, please try again'))
        if (
          res.code === 'retry_send_code' ||
          res.code === 'auth_flow_invalid'
        ) {
          setCountdown(0)
          setFlowId('')
        }
        return
      }
      const d = res.data as Record<string, unknown> | undefined
      if (d && typeof d.next_step === 'string') {
        window.dispatchEvent(
          new CustomEvent('apiduo:auth-next-step', { detail: d })
        )
        return
      }
      if (d) {
        await handleLoginResult(d, redirectTo)
      }
    } catch (e: unknown) {
      toast.error(
        e instanceof Error ? e.message : t('Login failed, please try again')
      )
    } finally {
      setBusy(false)
    }
  }

  const handleWechatStart = async () => {
    setBusy(true)
    try {
      const r = await startWechatLogin()
      sessionStorage.setItem('wx_cid', r.wx_cid)
      window.location.href = r.auth_url
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('WeChat login unavailable'))
      setBusy(false)
    }
  }

  // Until site-config resolves (methods === null), render a neutral skeleton so the
  // password form never flashes first and misleads users into thinking SMS is absent.
  if (methods === null) {
    return (
      <div className='space-y-3' aria-busy='true' data-testid='apiduo-auth-loading'>
        <div className='bg-muted h-10 w-full animate-pulse rounded-lg' />
        <div className='bg-muted h-10 w-full animate-pulse rounded-md' />
        <div className='bg-muted h-10 w-full animate-pulse rounded-md' />
        <div className='bg-muted h-10 w-full animate-pulse rounded-md' />
      </div>
    )
  }

  const effectiveMethods = methods
  const mobileAllowed =
    effectiveMethods.includes('mobile') &&
    (variant === 'signup' ? mobileRegisterEnabled : true)
  const showMobile = mobileAllowed
  const showWechat = effectiveMethods.includes('wechat')
  const effectivePasswordRegEnabled =
    cfgPasswordRegEnabled !== null ? cfgPasswordRegEnabled : passwordRegisterEnabled
  const showPassword =
    (effectiveMethods.includes('password') || !showMobile) &&
    (variant === 'signup' ? effectivePasswordRegEnabled : true)

  const tabs: Array<{ key: 'mobile' | 'wechat' | 'password'; label: string }> = []
  if (variant === 'login') {
    // Legacy-friendly order on sign-in: Password first, then SMS / WeChat.
    if (showPassword) tabs.push({ key: 'password', label: t('Password') })
    if (showMobile) tabs.push({ key: 'mobile', label: t('SMS verification') })
    if (showWechat) tabs.push({ key: 'wechat', label: t('WeChat login') })
  } else {
    if (showMobile) tabs.push({ key: 'mobile', label: t('SMS verification') })
    if (showWechat) tabs.push({ key: 'wechat', label: t('WeChat login') })
    if (showPassword) tabs.push({ key: 'password', label: t('Password') })
  }

  const effectiveTab = tabs.some((tb) => tb.key === activeTab)
    ? activeTab
    : (tabs[0]?.key ?? 'password')

  const renderTabContent = () => {
    if (effectiveTab === 'mobile') {
      return (
        <div className='space-y-3'>
          {sandboxMode && (
            <div className='rounded-md border border-amber-400/40 bg-amber-500/10 p-2.5 text-xs text-amber-200'>
              <Badge variant='outline' className='mr-2 border-amber-400/50 text-amber-300'>
                SANDBOX
              </Badge>
              {t('Sandbox mode is active. SMS codes are displayed directly and do not cost real SMS fees.')}
            </div>
          )}
          <Input
            placeholder={t('Phone number (mainland China)')}
            value={phone}
            onChange={(e) => setPhone(e.target.value)}
            inputMode='tel'
            autoComplete='tel'
          />
          <div className='flex gap-2'>
            <Input
              placeholder={t('SMS verification code')}
              value={code}
              onChange={(e) => setCode(e.target.value)}
              inputMode='numeric'
              maxLength={6}
              autoComplete='one-time-code'
              onKeyDown={(e) => {
                if (e.key === 'Enter') void handleVerify()
              }}
            />
            <Button
              type='button'
              variant='outline'
              disabled={sending || countdown > 0}
              onClick={() => void handleSend()}
            >
              {sendButtonLabel(sending, countdown, t)}
            </Button>
          </div>
          <Button
            type='button'
            className='w-full'
            disabled={busy}
            onClick={() => void handleVerify()}
          >
            {verifyButtonLabel(busy, variant, t)}
          </Button>
          <p className='text-muted-foreground text-center text-xs'>
            {t(
              'An unregistered phone number will create an account automatically. Never scan unknown QR codes.'
            )}
          </p>
        </div>
      )
    }
    if (effectiveTab === 'wechat') {
      return (
        <div className='space-y-3 py-2 text-center'>
          {sandboxMode && (
            <div className='rounded-md border border-amber-400/40 bg-amber-500/10 p-2.5 text-left text-xs text-amber-200'>
              {t('Sandbox mode: clicking below opens a simulated WeChat QR confirmation page, then completes the full real callback and handoff flow.')}
            </div>
          )}
          <Button
            type='button'
            className='w-full bg-green-600 hover:bg-green-700'
            disabled={busy}
            onClick={() => void handleWechatStart()}
          >
            {busy ? t('Preparing...') : wechatButtonLabel(wechatBindPhoneEnabled, t)}
          </Button>
          <p className='text-muted-foreground text-xs'>
            {wechatBindPhoneEnabled
              ? t(
                  'WeChat sign-in is free and secure. First-time WeChat users will be guided to bind a phone number to protect account recovery.'
                )
              : t(
                  'Phone binding after WeChat sign-in is currently disabled. Only WeChat accounts already linked to an account can sign in.'
                )}
          </p>
        </div>
      )
    }
    if (effectiveTab === 'password') {
      return passwordForm ?? <UserAuthForm redirectTo={redirectTo} />
    }
    return null
  }

  return (
    <div className='space-y-4'>
      {tabs.length > 1 && (
        <div
          className='bg-muted/70 border-border flex rounded-lg border p-1'
          role='tablist'
        >
          {tabs.map((tab) => (
            <button
              key={tab.key}
              type='button'
              role='tab'
              aria-selected={effectiveTab === tab.key}
              onClick={() => setActiveTab(tab.key)}
              className={`flex-1 rounded-md px-3 py-1.5 text-sm transition ${
                effectiveTab === tab.key
                  ? 'bg-background text-foreground font-medium shadow-sm'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {tab.label}
            </button>
          ))}
        </div>
      )}

      {renderTabContent()}
      {icpNumber && (
        <div className='text-muted-foreground text-center text-xs'>
          <a
            href='https://beian.miit.gov.cn'
            target='_blank'
            rel='noopener noreferrer'
          >
            {icpNumber}
          </a>
        </div>
      )}
    </div>
  )
}

function verifyButtonLabel(
  busy: boolean,
  variant: 'login' | 'signup',
  t: (key: string) => string
): string {
  if (busy) return t('Signing in...')
  return variant === 'signup' ? t('Sign up / Sign in') : t('Sign in / Register')
}

function sendButtonLabel(
  sending: boolean,
  countdown: number,
  t: (key: string) => string
): string {
  if (sending) return t('Preparing...')
  if (countdown > 0) return `${countdown}s`
  return t('Send code')
}

function wechatButtonLabel(
  bindPhoneEnabled: boolean,
  t: (key: string) => string
): string {
  return bindPhoneEnabled
    ? t('Sign in / Register with WeChat')
    : t('Sign in with WeChat')
}
