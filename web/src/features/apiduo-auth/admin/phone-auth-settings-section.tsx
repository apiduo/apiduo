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
import { PhoneIdentityAdminCard } from './phone-identity-admin-card'

export function PhoneAuthSettingsSection() {
  const { t } = useTranslation()
  const [data, setData] = useState<PhoneAuthAdminConfigResponse | null>(null)
  const [draft, setDraft] = useState<PhoneAuthAdminSettings | null>(null)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const cfg = await getPhoneAuthAdminConfig()
      setData(cfg)
      setDraft(cfg.settings)
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : t('Operation failed'))
    }
  }, [t])

  useEffect(() => {
    void (async () => {
      await load()
    })()
  }, [load])

  const handleSave = async () => {
    if (!draft) return
    setBusy(true)
    try {
      const saved = await updatePhoneAuthAdminConfig(draft)
      setDraft(saved)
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
            <Badge variant={data.pnvs_configured ? 'default' : 'secondary'}>
              PNVS: {data.pnvs_configured ? t('Configured') : t('Not configured')}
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

      <TitledCard title={t('Feature switches')}>
        <div className='space-y-4'>
          <div className='flex items-center justify-between gap-4'>
            <div>
              <Label>{t('Enable SMS phone login')}</Label>
              <p className='text-muted-foreground text-xs'>
                {t('Requires Redis, APIDUO_PHONE_PEPPER and PNVS credentials configured below or in server .env.')}
              </p>
            </div>
            <Switch
              checked={draft.sms_enabled}
              onCheckedChange={(v) => setBool('sms_enabled', v)}
            />
          </div>
          <div className='flex items-center justify-between gap-4'>
            <div>
              <Label>{t('Enable WeChat QR login')}</Label>
              <p className='text-muted-foreground text-xs'>
                {t('Requires WECHAT_OPEN_APP_ID and WECHAT_OPEN_APP_SECRET, or sandbox mode.')}
              </p>
            </div>
            <Switch
              checked={draft.wechat_enabled}
              onCheckedChange={(v) => setBool('wechat_enabled', v)}
            />
          </div>
          <div className='flex items-center justify-between gap-4'>
            <div>
              <Label>{t('Allow automatic registration for new phone numbers')}</Label>
            </div>
            <Switch
              checked={draft.mobile_register_enabled}
              onCheckedChange={(v) => setBool('mobile_register_enabled', v)}
            />
          </div>
          <div className='flex items-center justify-between gap-4'>
            <div>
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
