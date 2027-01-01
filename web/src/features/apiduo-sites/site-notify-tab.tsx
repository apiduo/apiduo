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
import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { BellRing, FlaskConical, Save } from 'lucide-react'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'

import {
  getSiteNotifyConfig,
  saveSiteNotifyConfig,
  testSiteNotifySms,
  type SiteNotifyConfig,
} from './api'

const SEMANTIC_VARS = ['days', 'credits', 'expire_date', 'pool_name', 'site_name']

export function SiteNotifyTab(props: { siteKey: string }) {
  const { siteKey } = props
  const query = useQuery({
    queryKey: ['site-notify-config', siteKey],
    queryFn: () => getSiteNotifyConfig(siteKey),
  })
  const [form, setForm] = useState<SiteNotifyConfig | null>(null)
  const [expDaysText, setExpDaysText] = useState('7, 1')
  const [volcSk, setVolcSk] = useState('')
  const [aliyunSk, setAliyunSk] = useState('')
  const [testPhone, setTestPhone] = useState('')
  const [testScene, setTestScene] = useState<'expiry' | 'low_balance'>('expiry')
  const [previewResult, setPreviewResult] = useState<string>('')
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)

  useEffect(() => {
    if (query.data?.config) {
      setForm(query.data.config)
      setExpDaysText((query.data.config.expiry_days ?? [7, 1]).join(', '))
    }
  }, [query.data])

  if (!form) {
    return (
      <Card>
        <CardContent className='p-6 text-sm text-muted-foreground'>
          {query.isError ? '加载提醒配置失败' : '加载提醒配置中…'}
        </CardContent>
      </Card>
    )
  }

  const patchLocal = (p: Partial<SiteNotifyConfig>) =>
    setForm((cur) => (cur ? { ...cur, ...p } : cur))

  const handleSave = async () => {
    const days = expDaysText
      .split(/[,\s，]+/)
      .map((s) => Number.parseInt(s.trim(), 10))
      .filter((n) => Number.isInteger(n) && n >= 1 && n <= 365)
    if (days.length === 0) {
      toast.error('到期提醒天数至少填写一个 1~365 的整数（例如 7, 3, 1）')
      return
    }
    setSaving(true)
    try {
      const body: Record<string, unknown> = {
        enabled: form.enabled,
        expiry_days: days,
        low_balance_percent: Number(form.low_balance_percent),
        daily_sms_limit_per_phone: Number(form.daily_sms_limit_per_phone),
        allow_sms: form.allow_sms,
        allow_email: form.allow_email,
        allow_webhook: form.allow_webhook,
        sms_provider: form.sms_provider,
        volc_sms_account: form.volc_sms_account ?? '',
        volc_sign_name: form.volc_sign_name ?? '',
        volc_access_key_id: form.volc_access_key_id ?? '',
        aliyun_sign_name: form.aliyun_sign_name ?? '',
        aliyun_access_key_id: form.aliyun_access_key_id ?? '',
        expiry_template_id: form.expiry_template_id ?? '',
        expiry_template_param_map: form.expiry_template_param_map ?? {},
        low_balance_template_id: form.low_balance_template_id ?? '',
        low_balance_template_param_map: form.low_balance_template_param_map ?? {},
        custom_expiry_title: form.custom_expiry_title ?? '',
        custom_expiry_body: form.custom_expiry_body ?? '',
        custom_low_title: form.custom_low_title ?? '',
        custom_low_body: form.custom_low_body ?? '',
        expected_revision: form.revision,
      }
      if (volcSk.trim()) body.volc_access_key_secret = volcSk.trim()
      if (aliyunSk.trim()) body.aliyun_access_key_secret = aliyunSk.trim()
      const saved = await saveSiteNotifyConfig(siteKey, body)
      setForm(saved.config)
      setExpDaysText(saved.config.expiry_days.join(', '))
      setVolcSk('')
      setAliyunSk('')
      void query.refetch()
      toast.success('本站提醒配置已保存并立即生效')
    } catch (e) {
      toast.error(e instanceof Error ? e.message : '保存失败（如提示版本冲突请刷新重试）')
    } finally {
      setSaving(false)
    }
  }

  const handleTest = async (dryRun: boolean) => {
    if (!testPhone.trim()) {
      toast.error('请填写测试手机号（11 位大陆号码或 +86 格式）')
      return
    }
    setTesting(true)
    try {
      const res = await testSiteNotifySms(siteKey, {
        phone: testPhone.trim(),
        scene: testScene,
        dry_run: dryRun,
      })
      if (dryRun) {
        setPreviewResult(JSON.stringify(res, null, 2))
        toast.success('已生成参数预览（未发送）')
      } else {
        toast.success('测试短信已提交发送')
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : '测试失败')
    } finally {
      setTesting(false)
    }
  }

  const renderParamMapEditor = (
    label: string,
    value: Record<string, string>,
    onChange: (v: Record<string, string>) => void
  ) => (
    <div className='space-y-1.5 rounded-md border p-3'>
      <div className='text-xs font-medium'>{label}（站内变量 → 你的模板变量名）</div>
      <div className='text-muted-foreground text-[11px]'>
        留空则直接发送默认变量名 days / credits / expire_date / pool_name / site_name。填写后只发送你映射的变量，适配任意模板变量命名。
      </div>
      <div className='grid grid-cols-1 gap-2 sm:grid-cols-5'>
        {SEMANTIC_VARS.map((key) => (
          <div key={key} className='space-y-1'>
            <Label className='font-mono text-[11px]'>{key}</Label>
            <Input
              value={value[key] ?? ''}
              placeholder={`映射名(如 ${key})`}
              onChange={(e) => {
                const next = { ...value }
                if (!e.target.value.trim()) delete next[key]
                else next[key] = e.target.value.trim()
                onChange(next)
              }}
            />
          </div>
        ))}
      </div>
    </div>
  )

  const caps = query.data?.sms_capabilities

  return (
    <div className='space-y-4' data-testid='site-notify-tab'>
      <Card>
        <CardHeader className='flex flex-row items-center justify-between space-y-0'>
          <CardTitle className='flex items-center gap-2 text-base'>
            <BellRing className='size-4' />
            本站积分池到期与余额提醒（独立配置，保存即生效，不影响其他站点）
          </CardTitle>
          <div className='flex items-center gap-2'>
            <Label className='text-xs'>启用本站提醒</Label>
            <Switch
              checked={form.enabled}
              onCheckedChange={(v) => patchLocal({ enabled: v })}
            />
          </div>
        </CardHeader>
        <CardContent className='space-y-5 text-sm'>
          <div className='grid gap-4 md:grid-cols-4'>
            <div className='space-y-1.5'>
              <Label>到期提醒档位（提前天数，逗号分隔）</Label>
              <Input
                value={expDaysText}
                onChange={(e) => setExpDaysText(e.target.value)}
                placeholder='7, 3, 1'
              />
              <p className='text-muted-foreground text-[11px]'>例如 7, 3, 1 表示到期前 7 天、3 天、1 天各提醒一次</p>
            </div>
            <div className='space-y-1.5'>
              <Label>低余额阈值（剩余 &lt; 池总额 %）</Label>
              <Input
                type='number'
                value={form.low_balance_percent}
                onChange={(e) => patchLocal({ low_balance_percent: Number(e.target.value) })}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>每手机号每日短信上限</Label>
              <Input
                type='number'
                value={form.daily_sms_limit_per_phone}
                onChange={(e) => patchLocal({ daily_sms_limit_per_phone: Number(e.target.value) })}
              />
              <p className='text-muted-foreground text-[11px]'>防止提醒打扰，超出后自动回退邮件/渠道</p>
            </div>
            <div className='space-y-2 pt-1'>
              <label className='flex items-center gap-2'>
                <Switch checked={form.allow_sms} onCheckedChange={(v) => patchLocal({ allow_sms: v })} />
                允许短信通知
              </label>
              <label className='flex items-center gap-2'>
                <Switch checked={form.allow_email} onCheckedChange={(v) => patchLocal({ allow_email: v })} />
                回退邮件通知
              </label>
              <label className='flex items-center gap-2'>
                <Switch checked={form.allow_webhook} onCheckedChange={(v) => patchLocal({ allow_webhook: v })} />
                回退 Webhook 通知
              </label>
            </div>
          </div>

          <div className='space-y-3 rounded-lg border p-4'>
            <div className='font-medium'>短信通道与模板（普通通知短信 SendSms，非验证码模板）</div>
            <div className='text-muted-foreground text-xs'>
              {caps?.inheritable_ready
                ? `平台短信凭据已就绪（当前继承源：${caps.inheritable_provider}，签名：${caps.inheritable_sign || '默认'}）。站点填了独立凭据则用站点自己的，留空则复用平台凭据。`
                : '平台级短信未配置凭据——可在此直接为本站配置独立火山/阿里云短信 AK、签名。'}
            </div>

            <div className='grid gap-3 md:grid-cols-3'>
              <div className='space-y-1'>
                <Label>短信服务商</Label>
                <select
                  className='border-input bg-background flex h-9 w-full rounded-md border px-3 text-sm'
                  value={form.sms_provider}
                  onChange={(e) => patchLocal({ sms_provider: e.target.value })}
                >
                  <option value='inherit'>继承平台短信凭据（推荐）</option>
                  <option value='volc'>本站独立火山引擎 SMS</option>
                  <option value='aliyun'>本站独立阿里云 SMS</option>
                </select>
              </div>
              <div className='space-y-1'>
                <Label>到期提醒模板 ID（SendSms 模板）</Label>
                <Input
                  placeholder='火山 ST_xxxx 或 阿里云 SMS_xxxx'
                  value={form.expiry_template_id}
                  onChange={(e) => patchLocal({ expiry_template_id: e.target.value })}
                />
              </div>
              <div className='space-y-1'>
                <Label>低余额提醒模板 ID（可留空只用到期的）</Label>
                <Input
                  placeholder='ST_xxxx / SMS_xxxx'
                  value={form.low_balance_template_id}
                  onChange={(e) => patchLocal({ low_balance_template_id: e.target.value })}
                />
              </div>
            </div>

            {form.sms_provider !== 'aliyun' ? (
              <div className='grid gap-3 md:grid-cols-4'>
                <div className='space-y-1'>
                  <Label>火山消息组 ID（SmsAccount）</Label>
                  <Input value={form.volc_sms_account ?? ''} onChange={(e) => patchLocal({ volc_sms_account: e.target.value })} placeholder='继承则留空' />
                </div>
                <div className='space-y-1'>
                  <Label>短信签名（Sign）</Label>
                  <Input value={form.volc_sign_name ?? ''} onChange={(e) => patchLocal({ volc_sign_name: e.target.value })} placeholder='继承平台签名' />
                </div>
                <div className='space-y-1'>
                  <Label>火山 AccessKey ID</Label>
                  <Input value={form.volc_access_key_id ?? ''} onChange={(e) => patchLocal({ volc_access_key_id: e.target.value })} />
                </div>
                <div className='space-y-1'>
                  <Label>火山 AccessKey Secret {form.volc_sk_configured ? '(已配置，留空不改)' : ''}</Label>
                  <Input type='password' value={volcSk} onChange={(e) => setVolcSk(e.target.value)} placeholder='加密存储，不回显' />
                </div>
              </div>
            ) : (
              <div className='grid gap-3 md:grid-cols-3'>
                <div className='space-y-1'>
                  <Label>阿里云短信签名</Label>
                  <Input value={form.aliyun_sign_name ?? ''} onChange={(e) => patchLocal({ aliyun_sign_name: e.target.value })} />
                </div>
                <div className='space-y-1'>
                  <Label>阿里云 AccessKey ID</Label>
                  <Input value={form.aliyun_access_key_id ?? ''} onChange={(e) => patchLocal({ aliyun_access_key_id: e.target.value })} />
                </div>
                <div className='space-y-1'>
                  <Label>阿里云 AccessKey Secret {form.aliyun_sk_configured ? '(已配置，留空不改)' : ''}</Label>
                  <Input type='password' value={aliyunSk} onChange={(e) => setAliyunSk(e.target.value)} />
                </div>
              </div>
            )}

            {renderParamMapEditor(
              '到期模板变量映射',
              form.expiry_template_param_map ?? {},
              (v) => patchLocal({ expiry_template_param_map: v })
            )}
            {renderParamMapEditor(
              '低余额模板变量映射',
              form.low_balance_template_param_map ?? {},
              (v) => patchLocal({ low_balance_template_param_map: v })
            )}

            <div className='text-muted-foreground text-[11px]'>
              {'建议在火山/阿里云报备普通通知模板，例如：「【签名】您的 ${pool_name} 将于 ${days} 天后到期（剩余 ${credits} 积分），登录控制台续期避免失效。」然后在上面把 days 映射到 days、credits 映射到 credits、pool_name 映射到 pool_name 即可。'}
            </div>
          </div>

          <div className='flex flex-wrap items-end justify-between gap-3 rounded-lg border border-dashed p-4'>
            <div className='flex flex-wrap items-end gap-2'>
              <div className='space-y-1'>
                <Label>测试手机号</Label>
                <Input value={testPhone} onChange={(e) => setTestPhone(e.target.value)} placeholder='13800138000' className='w-44' />
              </div>
              <div className='space-y-1'>
                <Label>场景</Label>
                <select
                  className='border-input bg-background flex h-9 rounded-md border px-2 text-sm'
                  value={testScene}
                  onChange={(e) => setTestScene(e.target.value as 'expiry' | 'low_balance')}
                >
                  <option value='expiry'>到期提醒</option>
                  <option value='low_balance'>低余额提醒</option>
                </select>
              </div>
              <Button variant='outline' size='sm' disabled={testing} onClick={() => void handleTest(true)}>
                <FlaskConical className='mr-1 size-3.5' /> 预览参数(不发)
              </Button>
              <Button variant='outline' size='sm' disabled={testing} onClick={() => void handleTest(false)}>
                发送测试短信
              </Button>
            </div>
            <Button onClick={() => void handleSave()} disabled={saving}>
              <Save className='mr-1 size-3.5' /> {saving ? '保存中…' : '保存本站提醒设置'}
            </Button>
          </div>

          {previewResult ? (
            <pre className='bg-muted overflow-x-auto rounded p-3 text-xs'>{previewResult}</pre>
          ) : null}
        </CardContent>
      </Card>
    </div>
  )
}
