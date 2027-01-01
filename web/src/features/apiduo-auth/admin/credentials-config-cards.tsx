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

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { TitledCard } from '@/components/ui/titled-card'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'

import {
  adminPrepareTestSMS,
  adminSendTestSMS,
  getAuthCredentials,
  updateAuthCredentials,
  type AuthCredentialsSnapshot,
} from '../api'

export function CredentialsConfigCards({
  onCredentialsChanged,
}: {
  onCredentialsChanged?: () => void
}) {
  const { t } = useTranslation()
  const verification = useSecureVerification()

  const [snap, setSnap] = useState<AuthCredentialsSnapshot | null>(null)
  const [busy, setBusy] = useState(false)

  // Form fields (DB-stored non-secret values)
  const [pnvsAKID, setPnvsAKID] = useState('')
  const [pnvsAKSecret, setPnvsAKSecret] = useState('')
  const [clearPnvsSecret, setClearPnvsSecret] = useState(false)
  const [pnvsSign, setPnvsSign] = useState('')
  const [pnvsTpl, setPnvsTpl] = useState('')
  const [pnvsScheme, setPnvsScheme] = useState('')

  const [captchaReuse, setCaptchaReuse] = useState(true)
  const [capAKID, setCapAKID] = useState('')
  const [capAKSecret, setCapAKSecret] = useState('')
  const [clearCapSecret, setClearCapSecret] = useState(false)
  const [capSceneID, setCapSceneID] = useState('')
  const [capPrefix, setCapPrefix] = useState('')
  const [capRegion, setCapRegion] = useState('')

  const [smsProvider, setSmsProvider] = useState<'aliyun_pnvs' | 'volc'>(
    'aliyun_pnvs'
  )
  const [volcAKID, setVolcAKID] = useState('')
  const [volcAKSecret, setVolcAKSecret] = useState('')
  const [clearVolcSecret, setClearVolcSecret] = useState(false)
  const [volcAccount, setVolcAccount] = useState('')
  const [volcSign, setVolcSign] = useState('')
  const [volcTpl, setVolcTpl] = useState('')
  const [volcScene, setVolcScene] = useState('')
  const [testProvider, setTestProvider] = useState<'aliyun_pnvs' | 'volc'>(
    'aliyun_pnvs'
  )

  const [wxAppID, setWxAppID] = useState('')
  const [wxSecret, setWxSecret] = useState('')
  const [clearWxSecret, setClearWxSecret] = useState(false)

  // Test SMS
  const [testPhone, setTestPhone] = useState('')
  const [testBusy, setTestBusy] = useState(false)
  const [testResult, setTestResult] = useState<string | null>(null)

  const applySnapshot = useCallback((s: AuthCredentialsSnapshot) => {
    setSnap(s)
    setPnvsSign(s.db_pnvs_sign_name)
    setPnvsTpl(s.db_pnvs_template_code)
    setPnvsScheme(s.db_pnvs_scheme_name)
    setPnvsAKID('')
    setPnvsAKSecret('')
    setClearPnvsSecret(false)

    setSmsProvider(s.db_sms_provider || 'aliyun_pnvs')
    setTestProvider(s.db_sms_provider || 'aliyun_pnvs')
    setVolcAKID('')
    setVolcAKSecret('')
    setClearVolcSecret(false)
    setVolcAccount(s.db_volc_sms_account || '')
    setVolcSign(s.db_volc_sign_name || '')
    setVolcTpl(s.db_volc_template_id || '')
    setVolcScene(s.db_volc_scene || '')

    setCaptchaReuse(s.captcha_db_reuse_sms_key)
    setCapAKID('')
    setCapAKSecret('')
    setClearCapSecret(false)
    setCapSceneID(s.captcha_db_scene_id)
    setCapPrefix(s.captcha_db_prefix)
    setCapRegion(s.captcha_db_region)

    setWxAppID(s.db_wechat_app_id)
    setWxSecret('')
    setClearWxSecret(false)
  }, [])

  const load = useCallback(async () => {
    try {
      const s = await getAuthCredentials()
      applySnapshot(s)
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    }
  }, [applySnapshot, t])

  useEffect(() => {
    void (async () => {
      await load()
    })()
  }, [load])

  const savePNVS = async () => {
    setBusy(true)
    try {
      const payload: Parameters<typeof updateAuthCredentials>[0] = {
        pnvs_sign_name: pnvsSign,
        pnvs_template_code: pnvsTpl,
        pnvs_scheme_name: pnvsScheme,
      }
      if (pnvsAKID.trim()) payload.pnvs_access_key_id = pnvsAKID.trim()
      if (clearPnvsSecret) payload.pnvs_access_key_secret = ''
      else if (pnvsAKSecret.trim()) payload.pnvs_access_key_secret = pnvsAKSecret.trim()

      const saved = await updateAuthCredentials(payload)
      applySnapshot(saved)
      onCredentialsChanged?.()
      toast.success(t('SMS credentials saved'))
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const saveCaptcha = async () => {
    setBusy(true)
    try {
      const payload: Parameters<typeof updateAuthCredentials>[0] = {
        captcha_reuse_sms_key: captchaReuse,
        captcha_scene_id: capSceneID,
        captcha_prefix: capPrefix,
        captcha_region: capRegion,
      }
      if (!captchaReuse) {
        if (capAKID.trim()) payload.captcha_access_key_id = capAKID.trim()
        if (clearCapSecret) payload.captcha_access_key_secret = ''
        else if (capAKSecret.trim()) payload.captcha_access_key_secret = capAKSecret.trim()
      }
      const saved = await updateAuthCredentials(payload)
      applySnapshot(saved)
      onCredentialsChanged?.()
      toast.success(t('Captcha settings saved'))
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const saveWeChat = async () => {
    setBusy(true)
    try {
      const payload: Parameters<typeof updateAuthCredentials>[0] = {
        wechat_app_id: wxAppID,
      }
      if (clearWxSecret) payload.wechat_app_secret = ''
      else if (wxSecret.trim()) payload.wechat_app_secret = wxSecret.trim()
      const saved = await updateAuthCredentials(payload)
      applySnapshot(saved)
      onCredentialsChanged?.()
      toast.success(t('WeChat credentials saved'))
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const saveSMSProvider = async (next?: 'aliyun_pnvs' | 'volc') => {
    setBusy(true)
    try {
      const saved = await updateAuthCredentials({
        sms_provider: next ?? smsProvider,
      })
      applySnapshot(saved)
      onCredentialsChanged?.()
      toast.success(t('SMS provider saved'))
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const saveVolc = async () => {
    setBusy(true)
    try {
      const payload: Parameters<typeof updateAuthCredentials>[0] = {
        volc_sms_account: volcAccount,
        volc_sign_name: volcSign,
        volc_template_id: volcTpl,
        volc_scene: volcScene,
      }
      if (volcAKID.trim()) payload.volc_access_key_id = volcAKID.trim()
      if (clearVolcSecret) payload.volc_access_key_secret = ''
      else if (volcAKSecret.trim()) payload.volc_access_key_secret = volcAKSecret.trim()
      const saved = await updateAuthCredentials(payload)
      applySnapshot(saved)
      onCredentialsChanged?.()
      toast.success(t('Volcengine SMS credentials saved'))
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  const runTestSMS = async () => {
    const phone = testPhone.trim()
    if (!phone) return
    setTestBusy(true)
    setTestResult(null)
    try {
      // First save any unsaved SMS form edits? Keep explicit: test uses currently saved credentials.
      const prep = await adminPrepareTestSMS(phone)
      const proof = await verification.requestVerification({
        title: t('Super admin verification: send test SMS'),
        description: t(
          'Confirm your own identity to send a real test verification SMS to {{phone}}.',
          { phone: prep.phone_masked }
        ),
        scope: 'admin.user.binding.clear',
        context: {
          user_id: prep.user_id,
          binding_type: prep.binding_type,
        },
      })
      if (!proof) return
      const res = await adminSendTestSMS(
        prep.phone_e164,
        proof.proof_token,
        testProvider
      )
      setTestResult(
        t('Test SMS sent to {{phone}} via {{provider}}. Please check your phone.', {
          phone: res.phone_masked,
          provider:
            (res.provider || testProvider) === 'volc'
              ? 'Volcengine SMS'
              : 'Aliyun PNVS',
        })
      )
      toast.success(t('Test SMS sent'))
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : t('Operation failed')
      setTestResult(msg)
      toast.error(msg)
    } finally {
      setTestBusy(false)
    }
  }

  const sourceLabel = (s: string) => {
    switch (s) {
      case 'db':
        return t('Configured in admin page')
      case 'env':
        return t('Using server .env fallback')
      case 'db+env':
        return t('Page + .env combined')
      default:
        return t('Not configured')
    }
  }

  return (
    <div className='space-y-6'>
      {snap && !snap.pepper_configured && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t(
              'APIDUO_PHONE_PEPPER is missing on the server: secrets cannot be encrypted for saving. Non-secret fields can still be saved.'
            )}
          </AlertDescription>
        </Alert>
      )}


      <TitledCard title={t('Default SMS channel (SMS provider)')}>
        <div className='space-y-3'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant={snap?.sms_ready ? 'default' : 'secondary'}>
              {snap?.sms_ready
                ? t('Selected SMS channel ready')
                : t('Selected SMS credentials not configured')}
            </Badge>
            <span className='text-muted-foreground text-xs'>
              {t('Current provider')}:{' '}
              {(snap?.sms_provider || smsProvider) === 'volc'
                ? t('Volcengine SMS verification')
                : t('Aliyun PNVS SMS verification')}
            </span>
          </div>
          <div className='flex flex-wrap items-end gap-3'>
            <div className='space-y-1.5'>
              <Label>{t('Default SMS provider')}</Label>
              <Select
                items={[
                  { value: 'aliyun_pnvs', label: t('Aliyun PNVS SMS verification') },
                  { value: 'volc', label: t('Volcengine SMS verification') },
                ]}
                value={smsProvider}
                onValueChange={(v) =>
                  setSmsProvider(v === 'volc' ? 'volc' : 'aliyun_pnvs')
                }
              >
                <SelectTrigger className='w-72'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='aliyun_pnvs'>
                    {t('Aliyun PNVS SMS verification')}
                  </SelectItem>
                  <SelectItem value='volc'>
                    {t('Volcengine SMS verification')}
                  </SelectItem>
                </SelectContent>
              </Select>
            </div>
            <Button
              type='button'
              disabled={busy}
              onClick={() => void saveSMSProvider()}
            >
              {t('Save default SMS provider')}
            </Button>
          </div>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {t(
              'Switching the default provider applies to new SMS sends only. Verification codes already sent continue to be checked against the original provider, so users in the middle of logging in are not affected. Cooldowns, per-phone daily limits and global budget are shared across all providers.'
            )}
          </p>
          <div className='flex flex-wrap items-center gap-2 border-t pt-4'>
            <Input
              className='w-48'
              placeholder={t('Test phone (11 digits)')}
              value={testPhone}
              onChange={(e) => setTestPhone(e.target.value)}
            />
            <Select
              items={[
                { value: 'aliyun_pnvs', label: t('Aliyun PNVS') },
                { value: 'volc', label: t('Volcengine SMS') },
              ]}
              value={testProvider}
              onValueChange={(v) =>
                setTestProvider(v === 'volc' ? 'volc' : 'aliyun_pnvs')
              }
            >
              <SelectTrigger className='w-44'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='aliyun_pnvs'>{t('Aliyun PNVS')}</SelectItem>
                <SelectItem value='volc'>{t('Volcengine SMS')}</SelectItem>
              </SelectContent>
            </Select>
            <Button
              type='button'
              variant='outline'
              disabled={testBusy || !testPhone.trim()}
              onClick={() => void runTestSMS()}
            >
              {testBusy ? t('Sending...') : t('Send test SMS')}
            </Button>
          </div>
          {testResult && (
            <p className='text-muted-foreground text-xs'>{testResult}</p>
          )}
        </div>
      </TitledCard>

      <TitledCard title={t('Volcengine SMS (credentials)')}>
        <div className='space-y-4'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant={snap?.volc_ready ? 'default' : 'secondary'}>
              {snap?.volc_ready ? t('Ready') : t('Not configured')}
            </Badge>
            <span className='text-muted-foreground text-xs'>
              {t('Effective source')}: {sourceLabel(snap?.volc_source || 'none')}
              {snap?.volc_effective_ak_id_masked
                ? ` (AK: ${snap.volc_effective_ak_id_masked})`
                : ''}
            </span>
          </div>
          <div className='grid gap-4 md:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label>{t('Volc AccessKey ID')}</Label>
              <Input
                value={volcAKID}
                onChange={(e) => setVolcAKID(e.target.value)}
                placeholder={
                  snap?.db_volc_ak_id_masked
                    ? t('Current saved: {{v}} (leave blank to keep)', {
                        v: snap.db_volc_ak_id_masked,
                      })
                    : 'AKLT...'
                }
                autoComplete='off'
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Volc Secret AccessKey')}</Label>
              <Input
                type='password'
                value={volcAKSecret}
                onChange={(e) => setVolcAKSecret(e.target.value)}
                disabled={clearVolcSecret}
                placeholder={
                  snap?.db_volc_secret_set
                    ? t('Saved (encrypted). Leave blank to keep unchanged')
                    : t('Enter Volc Secret AccessKey')
                }
                autoComplete='new-password'
              />
              {snap?.db_volc_secret_set && (
                <label className='text-muted-foreground flex items-center gap-1.5 text-xs'>
                  <input
                    type='checkbox'
                    checked={clearVolcSecret}
                    onChange={(e) => setClearVolcSecret(e.target.checked)}
                  />
                  {t('Clear saved secret')}
                </label>
              )}
            </div>
            <div className='space-y-1.5'>
              <Label>{t('SMS account (message group ID / SmsAccount)')}</Label>
              <Input
                value={volcAccount}
                onChange={(e) => setVolcAccount(e.target.value)}
                placeholder={t('Volc SMS console sub-account / message group ID')}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Volc SMS Sign Name')}</Label>
              <Input
                value={volcSign}
                onChange={(e) => setVolcSign(e.target.value)}
                placeholder={t('Approved sign name in Volc SMS console')}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Volc Template ID (ST_... or S1T_...)')}</Label>
              <Input
                value={volcTpl}
                onChange={(e) => setVolcTpl(e.target.value)}
                placeholder='ST_xxxxxxxx 或 S1T_xxxxxxxx'
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Verification scene (Scene, optional)')}</Label>
              <Input
                value={volcScene}
                onChange={(e) => setVolcScene(e.target.value)}
                placeholder='APIDUO'
              />
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Used as the Volc verification key on both SendSmsVerifyCode and CheckSmsVerifyCode. Leave blank for APIDUO. Max 64 chars.'
                )}
              </p>
            </div>
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'ST_ (CN_OTP): Volc generates and verifies the code for free. S1T_ (level-1 template ID for ordinary SendSms, variable ${code}): apiduo sends and verifies locally; do not use S3T_ sub-copy IDs. Secrets are stored AES-256-GCM encrypted.'
            )}
          </p>
          <div className='flex justify-end'>
            <Button type='button' disabled={busy} onClick={() => void saveVolc()}>
              {t('Save Volc SMS credentials')}
            </Button>
          </div>
        </div>
      </TitledCard>

      <TitledCard title={t('Aliyun SMS (PNVS) credentials')}>
        <div className='space-y-4'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant={snap?.pnvs_ready ? 'default' : 'secondary'}>
              {snap?.pnvs_ready ? t('Ready') : t('Not configured')}
            </Badge>
            <span className='text-muted-foreground text-xs'>
              {t('Effective source')}: {sourceLabel(snap?.pnvs_source || 'none')}
              {snap?.pnvs_effective_ak_id_masked
                ? ` (AK: ${snap.pnvs_effective_ak_id_masked})`
                : ''}
            </span>
          </div>

          <div className='grid gap-4 md:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label>{t('AccessKey ID')}</Label>
              <Input
                value={pnvsAKID}
                onChange={(e) => setPnvsAKID(e.target.value)}
                placeholder={
                  snap?.db_pnvs_access_key_id_masked
                    ? t('Current saved: {{v}} (leave blank to keep)', {
                        v: snap.db_pnvs_access_key_id_masked,
                      })
                    : 'LTAI...'
                }
                autoComplete='off'
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('AccessKey Secret')}</Label>
              <Input
                type='password'
                value={pnvsAKSecret}
                onChange={(e) => setPnvsAKSecret(e.target.value)}
                disabled={clearPnvsSecret}
                placeholder={
                  snap?.db_pnvs_secret_set
                    ? t('Saved (encrypted). Leave blank to keep unchanged')
                    : t('Enter AccessKey Secret')
                }
                autoComplete='new-password'
              />
              {snap?.db_pnvs_secret_set && (
                <label className='text-muted-foreground flex items-center gap-1.5 text-xs'>
                  <input
                    type='checkbox'
                    checked={clearPnvsSecret}
                    onChange={(e) => setClearPnvsSecret(e.target.checked)}
                  />
                  {t('Clear saved secret')}
                </label>
              )}
            </div>
            <div className='space-y-1.5'>
              <Label>{t('SMS Sign Name')}</Label>
              <Input
                value={pnvsSign}
                onChange={(e) => setPnvsSign(e.target.value)}
                placeholder={t('Aliyun PNVS system-gifted sign name')}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('SMS Template Code')}</Label>
              <Input
                value={pnvsTpl}
                onChange={(e) => setPnvsTpl(e.target.value)}
                placeholder={t('e.g. 100001 (must pair with gifted sign)')}
              />
            </div>
            <div className='space-y-1.5 md:col-span-2'>
              <Label>{t('PNVS Scheme Name (optional)')}</Label>
              <Input
                value={pnvsScheme}
                onChange={(e) => setPnvsScheme(e.target.value)}
                placeholder={t('Leave empty to use Aliyun PNVS default scheme')}
              />
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Leave empty if you have not created custom schemes in the PNVS console — Aliyun uses its "default scheme". Internal rate-limit buckets stay separate per login scenario.'
                )}
              </p>
            </div>
          </div>

          <p className='text-muted-foreground text-xs'>
            {t(
              'Saved secrets are encrypted with AES-256-GCM before being written to the database (key derived from APIDUO_PHONE_PEPPER). Blank secret fields keep the saved value.'
            )}
          </p>

          <div className='flex flex-wrap justify-end'>
            <Button type='button' disabled={busy} onClick={() => void savePNVS()}>
              {t('Save SMS credentials')}
            </Button>
          </div>
        </div>
      </TitledCard>

      <TitledCard title={t('Human verification (Aliyun Captcha 2.0)')}>
        <div className='space-y-4'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant={snap?.captcha_ready ? 'default' : 'secondary'}>
              {captchaStatusLabel(snap, t)}
            </Badge>
          </div>
          <div className='grid gap-4 md:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label>{t('Captcha Scene ID')}</Label>
              <Input
                value={capSceneID}
                onChange={(e) => setCapSceneID(e.target.value)}
                placeholder=''
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Captcha Prefix')}</Label>
              <Input
                value={capPrefix}
                onChange={(e) => setCapPrefix(e.target.value)}
                placeholder={t('Required by browser Captcha SDK')}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Region (optional, default cn)')}</Label>
              <Input
                value={capRegion}
                onChange={(e) => setCapRegion(e.target.value)}
                placeholder='cn'
              />
            </div>
          </div>

          <div className='flex items-center justify-between rounded-md border p-3'>
            <div>
              <Label>{t('Reuse SMS AccessKey for Captcha API')}</Label>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Recommended when PNVS and Captcha belong to the same Alibaba Cloud account.'
                )}
              </p>
            </div>
            <Switch
              checked={captchaReuse}
              onCheckedChange={setCaptchaReuse}
            />
          </div>

          {!captchaReuse && (
            <div className='grid gap-4 md:grid-cols-2'>
              <div className='space-y-1.5'>
                <Label>{t('Captcha AccessKey ID')}</Label>
                <Input
                  value={capAKID}
                  onChange={(e) => setCapAKID(e.target.value)}
                  placeholder={
                    snap?.captcha_db_access_key_id_masked
                      ? t('Current saved: {{v}} (leave blank to keep)', {
                          v: snap.captcha_db_access_key_id_masked,
                        })
                      : ''
                  }
                  autoComplete='off'
                />
              </div>
              <div className='space-y-1.5'>
                <Label>{t('Captcha AccessKey Secret')}</Label>
                <Input
                  type='password'
                  value={capAKSecret}
                  onChange={(e) => setCapAKSecret(e.target.value)}
                  disabled={clearCapSecret}
                  placeholder={
                    snap?.captcha_db_secret_set
                      ? t('Saved (encrypted). Leave blank to keep unchanged')
                      : t('Enter AccessKey Secret')
                  }
                  autoComplete='new-password'
                />
                {snap?.captcha_db_secret_set && (
                  <label className='text-muted-foreground flex items-center gap-1.5 text-xs'>
                    <input
                      type='checkbox'
                      checked={clearCapSecret}
                      onChange={(e) => setClearCapSecret(e.target.checked)}
                    />
                    {t('Clear saved secret')}
                  </label>
                )}
              </div>
            </div>
          )}

          <div className='flex justify-end'>
            <Button type='button' disabled={busy} onClick={() => void saveCaptcha()}>
              {t('Save Captcha settings')}
            </Button>
          </div>
        </div>
      </TitledCard>

      <TitledCard title={t('WeChat Open Platform (Website App) credentials')}>
        <div className='space-y-4'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant={snap?.wechat_ready ? 'default' : 'secondary'}>
              {snap?.wechat_ready ? t('Ready') : t('Not configured')}
            </Badge>
            <span className='text-muted-foreground text-xs'>
              {t('Effective source')}: {sourceLabel(snap?.wechat_source || 'none')}
            </span>
          </div>
          <div className='grid gap-4 md:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label>{t('WeChat AppID')}</Label>
              <Input
                value={wxAppID}
                onChange={(e) => setWxAppID(e.target.value)}
                placeholder='wx...'
                autoComplete='off'
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('WeChat AppSecret')}</Label>
              <Input
                type='password'
                value={wxSecret}
                onChange={(e) => setWxSecret(e.target.value)}
                disabled={clearWxSecret}
                placeholder={
                  snap?.db_wechat_secret_set
                    ? t('Saved (encrypted). Leave blank to keep unchanged')
                    : t('Enter WeChat AppSecret')
                }
                autoComplete='new-password'
              />
              {snap?.db_wechat_secret_set && (
                <label className='text-muted-foreground flex items-center gap-1.5 text-xs'>
                  <input
                    type='checkbox'
                    checked={clearWxSecret}
                    onChange={(e) => setClearWxSecret(e.target.checked)}
                  />
                  {t('Clear saved secret')}
                </label>
              )}
            </div>
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Callback domain must be configured as passport.tokenduo.cn in WeChat Open Platform. Saving here takes effect immediately without container restart.'
            )}
          </p>
          <div className='flex justify-end'>
            <Button type='button' disabled={busy} onClick={() => void saveWeChat()}>
              {t('Save WeChat credentials')}
            </Button>
          </div>
        </div>
      </TitledCard>

      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}

function captchaStatusLabel(
  snap: AuthCredentialsSnapshot | null,
  t: (key: string) => string
): string {
  if (snap?.captcha_ready) return t('Scene + Prefix ready')
  if (snap?.captcha_scene_only) {
    return t('SceneId set, server AK missing (PoW fallback active)')
  }
  return t('PoW fallback')
}
