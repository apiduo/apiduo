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

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { TitledCard } from '@/components/ui/titled-card'

import {
  getPhoneAuthAdminConfig,
  updatePhoneAuthAdminConfig,
  type PhoneAuthAdminConfigResponse,
  type PhoneAuthAdminSettings,
} from '../api'
import { CredentialsConfigCards } from './credentials-config-cards'
import { HostAuthPolicyCard } from './host-auth-policy-card'
import { PhoneIdentityAdminCard } from './phone-identity-admin-card'

export function PhoneAuthSettingsSection() {
  const { t } = useTranslation()
  const [data, setData] = useState<PhoneAuthAdminConfigResponse | null>(null)
  const [draft, setDraft] = useState<PhoneAuthAdminSettings | null>(null)
  const [prefixText, setPrefixText] = useState('')
  const [busy, setBusy] = useState(false)

  const applyConfig = useCallback((cfg: PhoneAuthAdminConfigResponse) => {
    setData(cfg)
    setDraft({
      ...cfg.settings,
      wechat_bind_phone_enabled: cfg.settings.wechat_bind_phone_enabled ?? true,
      anonymous_phone_login_enabled:
        cfg.settings.anonymous_phone_login_enabled ?? false,
      block_virtual_prefixes: cfg.settings.block_virtual_prefixes ?? [],
    })
    setPrefixText((cfg.settings.block_virtual_prefixes ?? []).join(', '))
  }, [])

  const load = useCallback(async () => {
    try {
      const cfg = await getPhoneAuthAdminConfig()
      applyConfig(cfg)
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    }
  }, [applyConfig, t])

  useEffect(() => {
    void (async () => {
      await load()
    })()
  }, [load])

  const handleSave = async () => {
    if (!draft) return
    setBusy(true)
    try {
      const prefixes = prefixText
        .split(/[\s,，;；、]+/)
        .map((s) => s.trim())
        .filter(Boolean)
      const saved = await updatePhoneAuthAdminConfig({
        ...draft,
        block_virtual_prefixes: prefixes,
        host_auth_policies: data?.host_auth_policies ?? {},
      })
      setDraft(saved)
      setPrefixText((saved.block_virtual_prefixes ?? []).join(', '))
      toast.success(t('Phone and WeChat login settings saved'))
      await load()
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    } finally {
      setBusy(false)
    }
  }

  if (!draft || !data) {
    return <div className='text-muted-foreground text-sm'>{t('Loading...')}</div>
  }

  const setBool = (key: keyof PhoneAuthAdminSettings, val: boolean) => {
    setDraft({ ...draft, [key]: val })
  }
  const setNum = (key: keyof PhoneAuthAdminSettings, val: string) => {
    const n = Number.parseInt(val, 10)
    if (Number.isFinite(n)) setDraft({ ...draft, [key]: n })
  }

  return (
    <div className='space-y-6'>
      <Alert>
        <AlertTitle>{t('Runtime credential status')}</AlertTitle>
        <AlertDescription>
          <div className='flex flex-wrap gap-2 pt-2'>
            <Badge
              variant={
                data.credentials?.sms_ready || data.pnvs_configured
                  ? 'default'
                  : 'secondary'
              }
            >
              {data.credentials?.sms_provider === 'volc'
                ? t('Volcengine SMS')
                : 'PNVS'}
              :{' '}
              {data.credentials?.sms_ready || data.pnvs_configured
                ? t('Configured')
                : t('Not configured')}
            </Badge>
            <Badge variant={data.wechat_app_id && data.wechat_secret_set ? 'default' : 'secondary'}>
              WeChat: {data.wechat_app_id && data.wechat_secret_set ? t('Configured') : t('Not configured')}
            </Badge>
            <Badge variant={data.captcha_configured && data.captcha_prefix_set ? 'default' : 'secondary'}>
              Captcha 2.0: {captchaBadgeLabel(data, t)}
            </Badge>
            <Badge variant={data.pepper_configured ? 'default' : 'secondary'}>
              Pepper: {data.pepper_configured ? 'OK' : t('Missing APIDUO_PHONE_PEPPER')}
            </Badge>
            {data.sandbox_enabled && (
              <Badge variant='outline' className='border-amber-500 text-amber-600'>
                SANDBOX ENV ON
              </Badge>
            )}
          </div>
          <p className='text-muted-foreground mt-3 text-xs leading-relaxed'>
            {t('Provider credentials configured on this page take priority over server .env and apply immediately without container restart. Feature toggles turn on once effective credentials are available from either source.')}
          </p>
        </AlertDescription>
      </Alert>

      <TitledCard title={t('WeChat-first login switches')}>
        <div className='space-y-5'>
          <div className='flex items-start justify-between gap-4'>
            <div className='space-y-1'>
              <div className='flex items-center gap-2'>
                <Label>{t('Enable WeChat QR login')}</Label>
                <Badge variant='default'>{t('Recommended primary')}</Badge>
              </div>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t('WeChat QR login has zero SMS cost. Requires WeChat AppID and AppSecret configured below or in .env. Placed first on the sign-in page.')}
              </p>
            </div>
            <Switch
              checked={draft.wechat_enabled}
              onCheckedChange={(v) => setBool('wechat_enabled', v)}
            />
          </div>

          <div className='flex items-start justify-between gap-4 border-t pt-4'>
            <div className='space-y-1'>
              <Label>{t('Bind or verify phone number after WeChat sign-in')}</Label>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t('Only users who completed real WeChat OAuth can send binding SMS. Each WeChat QR session can send at most 3 SMS messages total. New phone numbers link to the WeChat identity and create an account.')}
              </p>
            </div>
            <Switch
              checked={draft.wechat_bind_phone_enabled}
              onCheckedChange={(v) => {
                setDraft({
                  ...draft,
                  wechat_bind_phone_enabled: v,
                  // Keep SMS channel enabled when turning on phone binding.
                  sms_enabled: v ? true : draft.sms_enabled,
                })
              }}
            />
          </div>

          <div className='flex items-start justify-between gap-4 border-t pt-4'>
            <div className='space-y-1'>
              <div className='flex items-center gap-2'>
                <Label>{t('Allow anonymous phone SMS login')}</Label>
                <Badge variant='secondary'>{t('High SMS abuse risk · Off by default')}</Badge>
              </div>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t('When off, POST /sms/send and /sms/verify reject anonymous phone login and outstanding login flows stop working immediately. Signed-in bind/rebind and WeChat phone binding still work.')}
              </p>
            </div>
            <Switch
              checked={draft.anonymous_phone_login_enabled}
              onCheckedChange={(v) => {
                setDraft({
                  ...draft,
                  anonymous_phone_login_enabled: v,
                  sms_enabled: v ? true : draft.sms_enabled,
                })
              }}
            />
          </div>
        </div>
      </TitledCard>

      <TitledCard title={t('Legacy password accounts migration (gradual)')}>
        <div className='space-y-5'>
          <div className='flex items-start justify-between gap-4'>
            <div className='space-y-1'>
              <Label>{t('Prompt legacy password accounts to bind phone and WeChat')}</Label>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t('When enabled, users who sign in with a username/password and have not bound a phone number see a step-by-step guide after login: Step 1 binds phone via SMS without signing them out; Step 2 links WeChat by scanning a QR code. Phone binding is not blocked by anonymous SMS login switch.')}
              </p>
            </div>
            <Switch
              checked={Boolean(draft.legacy_password_migration_enabled)}
              onCheckedChange={(v) => {
                setDraft({
                  ...draft,
                  legacy_password_migration_enabled: v,
                  sms_enabled: v ? true : draft.sms_enabled,
                })
              }}
            />
          </div>
          <div className='flex items-start justify-between gap-4 border-t pt-4'>
            <div className='space-y-1'>
              <Label>{t('Retire password login for accounts with phone or WeChat bound')}</Label>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t('Once enabled, accounts that have linked a phone number or WeChat can no longer sign in with a password — they must use SMS or WeChat QR. Unbound legacy accounts can still use password to enter and complete binding. Global Password Login must stay enabled while migrating.')}
              </p>
            </div>
            <Switch
              checked={Boolean(draft.password_login_legacy_unbound_only)}
              onCheckedChange={(v) =>
                setBool('password_login_legacy_unbound_only', v)
              }
            />
          </div>
        </div>
      </TitledCard>

      <TitledCard title={t('SMS channel & account security')}>
        <div className='space-y-4'>
          <div className='flex items-start justify-between gap-4'>
            <div>
              <Label>{t('SMS channel master switch (service messages)')}</Label>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t('Controls SMS infrastructure (requires PNVS credentials). Turn off to cut ALL SMS costs in an emergency — even WeChat phone binding and signed-in phone changes will stop sending SMS.')}
              </p>
            </div>
            <Switch
              checked={draft.sms_enabled}
              onCheckedChange={(v) => setBool('sms_enabled', v)}
            />
          </div>
          <div className='flex items-center justify-between gap-4 border-t pt-4'>
            <div className='space-y-1'>
              <Label>{t('Allow automatic registration for new phone numbers')}</Label>
              <p className='text-muted-foreground text-xs'>
                {t('Applies to new phone numbers completing WeChat phone binding (and anonymous SMS login when enabled). Does not affect global password registration.')}
              </p>
            </div>
            <Switch
              checked={draft.mobile_register_enabled}
              onCheckedChange={(v) => setBool('mobile_register_enabled', v)}
            />
          </div>
          <div className='flex items-center justify-between gap-4'>
            <div className='space-y-1'>
              <Label>{t('Require phone verification on new devices for WeChat accounts holding assets')}</Label>
            </div>
            <Switch
              checked={draft.new_device_sms_required}
              onCheckedChange={(v) => setBool('new_device_sms_required', v)}
            />
          </div>
        </div>
      </TitledCard>

      <TitledCard title={t('Anti-abuse & Dormant protection')}>
        <div className='mb-5 space-y-1.5'>
          <Label>{t('Blocked mobile number prefixes (optional)')}</Label>
          <Input
            placeholder='170, 171, 165, 162'
            value={prefixText}
            onChange={(e) => setPrefixText(e.target.value)}
          />
          <p className='text-muted-foreground text-xs'>
            {t('Comma-separated 3-7 digit prefixes after country code +86 (e.g. 170 blocks 170xxxx). Leave empty to allow all mobile numbers. Blocks anonymous login, WeChat binding and rebind SMS.')}
          </p>
        </div>
        <div className='grid gap-4 sm:grid-cols-2'>
          <div className='space-y-1.5'>
            <Label>{t('Resend cooldown (seconds)')}</Label>
            <Input
              type='number'
              min={10}
              max={600}
              value={draft.resend_cooldown_seconds}
              onChange={(e) => setNum('resend_cooldown_seconds', e.target.value)}
            />
          </div>
          <div className='space-y-1.5'>
            <Label>{t('Daily SMS limit per phone')}</Label>
            <Input
              type='number'
              min={1}
              max={200}
              value={draft.daily_per_phone_limit}
              onChange={(e) => setNum('daily_per_phone_limit', e.target.value)}
            />
          </div>
          <div className='space-y-1.5'>
            <Label>{t('Daily global SMS budget (circuit breaker)')}</Label>
            <Input
              type='number'
              min={10}
              value={draft.daily_global_budget_count}
              onChange={(e) => setNum('daily_global_budget_count', e.target.value)}
            />
          </div>
          <div className='space-y-1.5'>
            <Label>{t('Dormant asset account threshold (days)')}</Label>
            <Input
              type='number'
              min={1}
              max={3650}
              value={draft.dormant_days_threshold}
              onChange={(e) => setNum('dormant_days_threshold', e.target.value)}
            />
          </div>
        </div>
      </TitledCard>

      <div className='flex justify-end'>
        <Button type='button' disabled={busy} onClick={() => void handleSave()}>
          {busy ? t('Saving...') : t('Save phone & WeChat settings')}
        </Button>
      </div>

      <HostAuthPolicyCard
          key={JSON.stringify(data.host_auth_policies ?? {})}
          initialPolicies={data.host_auth_policies}
          onSaved={() => void load()}
        />
        <CredentialsConfigCards onCredentialsChanged={() => void load()} />

      <PhoneIdentityAdminCard />
    </div>
  )
}

function captchaBadgeLabel(
  data: PhoneAuthAdminConfigResponse,
  t: (key: string) => string
): string {
  if (!data.captcha_configured) return t('PoW fallback')
  if (!data.captcha_prefix_set) {
    return t('SceneId set, Prefix missing (ALIYUN_CAPTCHA_PREFIX)')
  }
  return t('Scene + Prefix ready')
}
