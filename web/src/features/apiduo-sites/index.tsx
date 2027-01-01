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
import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, CheckCircle2, Plus, RefreshCw, Rocket, ShieldCheck, XCircle } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SiteNotifyTab } from './site-notify-tab'

import { SectionPageLayout } from '@/components/layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'

import {
  createSiteProfile,
  getSiteProfile,
  listSiteProfiles,
  preflightSite,
  publishSite,
  rollbackSite,
  saveSiteDraft,
  SITE_MATRIX_QUERY_KEY,
  upsertSitePlan,
  type PreflightItem,
  type SiteModelRateInput,
  type SiteProfileDoc,
} from './api'

const ECOSYSTEM_OPTIONS = [
  { value: 'workbuddy', label: 'WorkBuddy 生态（深链 + credits 倍率）' },
  { value: 'doubao_work', label: '豆包工作生态（4 字段复制 + 工具费提示）' },
  { value: 'qwenwork', label: '千问办公生态（企业 BYOK 引导）' },
  { value: 'generic_openai', label: '通用 OpenAI 生态' },
]

function statusBadgeFor(s: { notify_only?: boolean; live_version: number }, liveDoc: unknown, t: (k: string) => string) {
  if (s.notify_only) return <Badge variant='secondary'>{t('Notifications')}</Badge>
  if (liveDoc) return <Badge>{t('Published')} v{s.live_version}</Badge>
  return <Badge variant='outline'>{t('Draft only')}</Badge>
}

const TABS = [
  ['basic', '基础与域名'],
  ['brand', '品牌与主题'],
  ['unit', '量纲与收款'],
  ['plans', '套餐配置'],
  ['notify', '到期与提醒通知'],
  ['models', '模型目录与积分价'],
  ['hero', '落地页文案'],
  ['history', '发布记录'],
] as const

function GatewaySurfaceNotifyView({
  siteKey,
  onBack,
}: {
  siteKey: string
  onBack: () => void
}) {
  const { t } = useTranslation()
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Expiry & balance reminders')} · Token Plan</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <div className='mb-4 flex flex-wrap items-center gap-3'>
          <Button variant='ghost' size='sm' onClick={onBack}>
            <ArrowLeft className='mr-1 h-4 w-4' /> {t('Back')}
          </Button>
          <div>
            <h2 className='text-lg font-bold'>{t('Expiry & balance reminders')}</h2>
            <p className='text-muted-foreground font-mono text-xs'>
              {siteKey} · APIDUO_CODING_HOSTS
            </p>
          </div>
          <Badge variant='secondary'>{t('Notifications')}</Badge>
        </div>
        <Card className='mb-4 border-blue-200 bg-blue-50/50 dark:border-blue-900 dark:bg-blue-950/20'>
          <CardContent className='py-3 text-sm text-muted-foreground'>
            Token Plan 静态门面（site_key=&apos;&apos; 的窗口订阅套餐，含 5h/7d 窗口限制）。
            此处仅管理到期/额度不足提醒的阈值、渠道与短信模板；不修改套餐归属、积分池模式或计费规则。
            站点级定时提醒默认关闭，开启本页「启用提醒」并保存后生效；用户在控制台可随时自行开关个人提醒。
          </CardContent>
        </Card>
        <SiteNotifyTab siteKey={siteKey} />
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function newSiteKeySafe(key: string): string {
  return key.trim().toLowerCase().replaceAll(/[^a-z0-9-]/g, '-').replaceAll(/-+/g, '-')
}

export function SiteMatrixAdminPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [editingKey, setEditingKey] = useState<string | null>(null)
  const [cloneOpen, setCloneOpen] = useState(false)
  const [query, setQuery] = useState('')

  // New site modal state
  const [newKey, setNewKey] = useState('wb-new')
  const [newEco, setNewEco] = useState('workbuddy')
  const [newHost, setNewHost] = useState('')
  const [cloneFrom, setCloneFrom] = useState('')

  const listQuery = useQuery({
    queryKey: SITE_MATRIX_QUERY_KEY,
    queryFn: listSiteProfiles,
  })

  const createMutation = useMutation({
    mutationFn: () =>
      createSiteProfile({
        site_key: newSiteKeySafe(newKey),
        ecosystem: newEco,
        host: newHost.trim() || `wb-${newSiteKeySafe(newKey)}.tokenduo.cn`,
        clone_from: cloneFrom || undefined,
      }),
    onSuccess: async (data) => {
      await queryClient.invalidateQueries({ queryKey: SITE_MATRIX_QUERY_KEY })
      setCloneOpen(false)
      const k = String(data.site_key || newSiteKeySafe(newKey))
      setEditingKey(k)
      toast.success(t('Site draft created'))
    },
    onError: (err: Error) => toast.error(err.message),
  })

  const sites = useMemo(() => listQuery.data ?? [], [listQuery.data])
  const filtered = useMemo(
    () =>
      sites.filter(
        (s) =>
          !query ||
          s.site_key.includes(query.toLowerCase()) ||
          (s.draft?.brand?.site_name || '').toLowerCase().includes(query.toLowerCase()) ||
          (s.draft?.hosts || []).join(',').includes(query.toLowerCase())
      ),
    [sites, query]
  )

  if (editingKey) {
    if (editingKey === 'tokenplan') {
      return (
        <GatewaySurfaceNotifyView
          siteKey={editingKey}
          onBack={() => {
            setEditingKey(null)
            void queryClient.invalidateQueries({ queryKey: SITE_MATRIX_QUERY_KEY })
          }}
        />
      )
    }
    return (
      <SiteEditor
        siteKey={editingKey}
        onBack={() => {
          setEditingKey(null)
          void queryClient.invalidateQueries({ queryKey: SITE_MATRIX_QUERY_KEY })
        }}
      />
    )
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Site Matrix')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <p className='text-muted-foreground mb-4 text-sm'>
          {t('Manage 10-20 independent brand sites with versioned configuration, credit units and model catalogs.')}
        </p>
        <div className='mb-4 flex flex-wrap items-center justify-between gap-3'>
          <div className='flex items-center gap-2'>
            <Input
              placeholder={t('Search site name, domain or site_key...')}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className='w-72'
            />
            <Button variant='outline' size='sm' onClick={() => void listQuery.refetch()}>
              <RefreshCw className='mr-1 h-4 w-4' /> {t('Refresh')}
            </Button>
          </div>
          <Button size='sm' onClick={() => setCloneOpen(true)}>
            <Plus className='mr-1 h-4 w-4' /> {t('Create Site')}
          </Button>
        </div>

        <div className='overflow-x-auto rounded-xl border'>
          <table className='w-full text-sm'>
            <thead className='bg-muted/50 text-muted-foreground text-xs'>
              <tr>
                <th className='px-4 py-3 text-left'>{t('Site & Domain')}</th>
                <th className='px-4 py-3 text-left'>{t('Ecosystem')}</th>
                <th className='px-4 py-3 text-left'>{t('Unit')}</th>
                <th className='px-4 py-3 text-left'>{t('Status')}</th>
                <th className='px-4 py-3 text-left'>{t('Models / Plans')}</th>
                <th className='px-4 py-3 text-left'>{t('Actions')}</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((s) => {
                const liveDoc = s.published_doc
                const doc = s.draft
                return (
                  <tr key={s.site_key} className='border-t hover:bg-muted/30'>
                    <td className='px-4 py-3'>
                      <div className='flex items-center gap-2.5'>
                        <span
                          className='flex h-8 w-8 items-center justify-center rounded-lg text-xs font-bold text-white'
                          style={{ backgroundColor: doc?.brand?.primary_color || '#00B578' }}
                        >
                          {doc?.brand?.brand_short || 'WB'}
                        </span>
                        <div>
                          <div className='font-medium'>{doc?.brand?.site_name || s.site_key}</div>
                          <div className='text-muted-foreground font-mono text-xs'>
                            {doc?.hosts?.join(', ') || '—'}
                          </div>
                        </div>
                      </div>
                    </td>
                    <td className='px-4 py-3'>
                      <Badge variant='outline'>{doc?.ecosystem || 'workbuddy'}</Badge>
                      <div className='text-muted-foreground mt-1 font-mono text-[11px]'>{doc?.template_key}</div>
                    </td>
                    <td className='px-4 py-3'>
                      <Badge variant={doc?.unit?.kind === 'credits' ? 'default' : 'secondary'}>
                        {doc?.unit?.unit_label || '积分'}
                      </Badge>
                      <div className='text-muted-foreground mt-1 font-mono text-[11px]'>
                        Q={doc?.unit?.quota_per_unit || 500000}
                      </div>
                    </td>
                    <td className='px-4 py-3'>
                      {statusBadgeFor(s, liveDoc, t)}
                      {s.enabled === false ? <Badge variant='destructive' className='ml-1'>{t('Disabled')}</Badge> : null}
                    </td>
                    <td className='text-muted-foreground px-4 py-3 text-xs'>
                      {doc?.models?.length || 0} {t('models')} · {doc?.plan_ids?.length || 0} {t('plans')}
                    </td>
                    <td className='px-4 py-3'>
                      <Button size='sm' variant='outline' onClick={() => setEditingKey(s.site_key)}>
                        {t('Configure')}
                      </Button>
                    </td>
                  </tr>
                )
              })}
              {!listQuery.isLoading && filtered.length === 0 ? (
                <tr>
                  <td colSpan={6} className='text-muted-foreground py-12 text-center'>
                    {t('No sites yet. Click "Create Site" to clone a template.')}
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      </SectionPageLayout.Content>

      <Dialog open={cloneOpen} onOpenChange={setCloneOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('Create Site from Template')}</DialogTitle>
          </DialogHeader>
          <div className='space-y-4 py-2'>
            <div className='space-y-1.5'>
              <Label>{t('Ecosystem template')}</Label>
              <select
                className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                value={newEco}
                onChange={(e) => setNewEco(e.target.value)}
              >
                {ECOSYSTEM_OPTIONS.map((o) => (
                  <option key={o.value} value={o.value}>{o.label}</option>
                ))}
              </select>
            </div>
            <div className='space-y-1.5'>
              <Label>site_key</Label>
              <Input value={newKey} onChange={(e) => setNewKey(e.target.value)} placeholder='wb-enterprise' />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Primary domain (host)')}</Label>
              <Input
                value={newHost}
                onChange={(e) => setNewHost(e.target.value)}
                placeholder={`${newSiteKeySafe(newKey) || 'site'}.tokenduo.cn`}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Clone brand & models from existing site (optional)')}</Label>
              <select
                className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                value={cloneFrom}
                onChange={(e) => setCloneFrom(e.target.value)}
              >
                <option value=''>{t('Use ecosystem defaults')}</option>
                {sites.filter((s) => !s.notify_only).map((s) => (
                  <option key={s.site_key} value={s.site_key}>{s.draft?.brand?.site_name || s.site_key} ({s.site_key})</option>
                ))}
              </select>
            </div>
            <p className='text-muted-foreground text-xs'>
              {t('Note: DNS, core-4 nginx server_name vhost and TLS certificate must still be configured by ops before public traffic reaches this domain.')}
            </p>
          </div>
          <DialogFooter>
            <Button variant='ghost' onClick={() => setCloneOpen(false)}>{t('Cancel')}</Button>
            <Button onClick={() => createMutation.mutate()} disabled={createMutation.isPending}>
              {t('Create draft')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SectionPageLayout>
  )
}

function SiteEditor({ siteKey, onBack }: { siteKey: string; onBack: () => void }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [tab, setTab] = useState<(typeof TABS)[number][0]>('basic')
  const [draft, setDraft] = useState<SiteProfileDoc | null>(null)
  const [lockRev, setLockRev] = useState(0)
  const [dirty, setDirty] = useState(false)
  const [preflightResult, setPreflightResult] = useState<{ ok: boolean; items: PreflightItem[] } | null>(null)

  const detailQuery = useQuery({
    queryKey: [...SITE_MATRIX_QUERY_KEY, siteKey],
    queryFn: () => getSiteProfile(siteKey),
  })

  const [loadedRev, setLoadedRev] = useState(0)
  if (detailQuery.data && detailQuery.data.lock_revision !== loadedRev && !dirty) {
    setLoadedRev(detailQuery.data.lock_revision)
    setDraft(detailQuery.data.draft)
    setLockRev(detailQuery.data.lock_revision)
  }

  const update = (fn: (prev: SiteProfileDoc) => SiteProfileDoc) => {
    setDraft((prev) => (prev ? fn(structuredClone(prev)) : prev))
    setDirty(true)
  }

  const saveMutation = useMutation({
    mutationFn: () => {
      if (!draft) return Promise.reject(new Error('Draft not loaded'))
      return saveSiteDraft(siteKey, draft, lockRev)
    },
    onSuccess: (res) => {
      setLockRev(res.lock_revision)
      setDraft(res.draft)
      setDirty(false)
      void queryClient.invalidateQueries({ queryKey: [...SITE_MATRIX_QUERY_KEY, siteKey] })
      toast.success(t('Draft saved'))
    },
    onError: (err: Error) => toast.error(err.message),
  })

  const preflightMutation = useMutation({
    mutationFn: () => {
      if (!draft) return Promise.reject(new Error('Draft not loaded'))
      return preflightSite(siteKey, draft, true)
    },
    onSuccess: (res) => setPreflightResult({ ok: res.ok, items: res.items }),
    onError: (err: Error) => toast.error(err.message),
  })

  const publishMutation = useMutation({
    mutationFn: async () => {
      if (!draft) throw new Error('Draft not loaded')
      let base = draft
      let curLock = lockRev
      if (dirty) {
        const saved = await saveSiteDraft(siteKey, base, curLock)
        base = saved.draft
        curLock = saved.lock_revision
        setLockRev(curLock)
        setDraft(base)
        setDirty(false)
      }
      return publishSite(siteKey, base, curLock, `publish from admin (${new Date().toLocaleString()})`)
    },
    onSuccess: async () => {
      setPreflightResult(null)
      await detailQuery.refetch()
      setDraft(null)
      toast.success(t('Published successfully. Propagating to all nodes within 3s.'))
      void queryClient.invalidateQueries({ queryKey: SITE_MATRIX_QUERY_KEY })
    },
    onError: (err: Error) => toast.error(err.message),
  })

  const rollbackMutation = useMutation({
    mutationFn: (version: number) => rollbackSite(siteKey, version, lockRev),
    onSuccess: async () => {
      await detailQuery.refetch()
      setDraft(null)
      toast.success(t('Rollback completed as a new revision'))
    },
    onError: (err: Error) => toast.error(err.message),
  })

  if (detailQuery.isLoading || !draft) {
    return (
      <SectionPageLayout>
        <SectionPageLayout.Title>{siteKey}</SectionPageLayout.Title>
        <SectionPageLayout.Content>{t('Loading...')}</SectionPageLayout.Content>
      </SectionPageLayout>
    )
  }


  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{draft.brand.site_name || siteKey}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <div className='flex flex-wrap gap-2'>
          <Button variant='outline' size='sm' onClick={() => saveMutation.mutate()} disabled={saveMutation.isPending || !dirty}>
            {t('Save draft')}
          </Button>
          <Button variant='outline' size='sm' onClick={() => preflightMutation.mutate()} disabled={preflightMutation.isPending}>
            <ShieldCheck className='mr-1 h-4 w-4' /> {t('Preflight')}
          </Button>
          <Button size='sm' onClick={() => publishMutation.mutate()} disabled={publishMutation.isPending}>
            <Rocket className='mr-1 h-4 w-4' /> {t('Publish')}
          </Button>
        </div>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
      <div className='mb-4 flex flex-wrap items-center justify-between gap-3'>
        <div className='flex items-center gap-3'>
          <Button variant='ghost' size='sm' onClick={onBack}>
            <ArrowLeft className='mr-1 h-4 w-4' /> {t('Back')}
          </Button>
          <div>
            <h2 className='text-lg font-bold'>{draft.brand.site_name || siteKey}</h2>
            <p className='text-muted-foreground font-mono text-xs'>
              {siteKey} · {draft.hosts.join(', ')} · {t('Published version')}: v{detailQuery.data?.live_version || 0} · {t('Lock')}: {lockRev}
            </p>
          </div>
          {dirty ? <Badge variant='outline'>{t('Unsaved changes')}</Badge> : <Badge variant='secondary'>{t('Synced with draft')}</Badge>}
        </div>
      </div>

      <div className='mb-4 flex flex-wrap gap-1 border-b pb-2'>
        {TABS.map(([k, label]) => (
          <Button key={k} size='sm' variant={tab === k ? 'default' : 'ghost'} onClick={() => setTab(k)}>
            {label}
          </Button>
        ))}
      </div>

      {preflightResult ? (
        <Card className='mb-4'>
          <CardHeader className='pb-2'>
            <div className='flex items-center justify-between'>
              <CardTitle className='text-sm'>Preflight 预检结果（{preflightResult.ok ? '通过' : '存在阻断项'}）</CardTitle>
              <Button size='sm' variant='ghost' onClick={() => setPreflightResult(null)}>关闭</Button>
            </div>
          </CardHeader>
          <CardContent className='space-y-2'>
            {preflightResult.items.map((it) => (
              <div
                key={`${it.code}-${it.text}`}
                className={`flex items-start gap-2 rounded-lg border px-3 py-2 text-xs ${preflightClass(it.level)}`}
              >
                {it.level === 'pass' ? <CheckCircle2 className='mt-0.5 h-3.5 w-3.5 shrink-0' /> : <XCircle className='mt-0.5 h-3.5 w-3.5 shrink-0' />}
                <span>{it.text}</span>
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}

      {tab === 'basic' ? (
        <Card>
          <CardHeader><CardTitle className='text-base'>基础与域名</CardTitle></CardHeader>
          <CardContent className='grid gap-4 md:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label>site_key（不可修改）</Label>
              <Input value={draft.site_key} disabled />
            </div>
            <div className='space-y-1.5'>
              <Label>生态适配器</Label>
              <select
                className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                value={draft.ecosystem}
                onChange={(e) => update((d) => ({ ...d, ecosystem: e.target.value }))}
              >
                {ECOSYSTEM_OPTIONS.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}
              </select>
            </div>
            <div className='space-y-1.5'>
              <Label>公开 Hosts（逗号分隔，纯域名不带 https）</Label>
              <Input
                value={draft.hosts.join(', ')}
                onChange={(e) => {
                  const hosts = e.target.value.split(',').map((h) => h.trim().toLowerCase()).filter(Boolean)
                  update((d) => ({ ...d, hosts, public_origin: hosts[0] ? `https://${hosts[0]}` : d.public_origin }))
                }}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>模板 template_key</Label>
              <select
                className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                value={draft.template_key}
                onChange={(e) => update((d) => ({ ...d, template_key: e.target.value }))}
              >
                <option value='credits-v1'>credits-v1（薄荷绿积分皮肤）</option>
                <option value='coding-classic'>coding-classic（经典深色皮肤）</option>
              </select>
            </div>
            <div className='space-y-1.5 md:col-span-2'>
              <Label>ICP 备案号</Label>
              <Input value={draft.brand.icp_number || ''} onChange={(e) => update((d) => ({ ...d, brand: { ...d.brand, icp_number: e.target.value } }))} />
            </div>
            <div className='space-y-2 md:col-span-2'>
              <Label>登录方式</Label>
              <div className='flex flex-wrap gap-5 text-sm'>
                {[
                  ['password', '密码登录'],
                  ['mobile', '手机验证码登录'],
                  ['wechat', '微信扫码登录'],
                ].map(([key, label]) => {
                  const active = draft.auth.auth_methods.includes(key)
                  return (
                    <label key={key} className='flex items-center gap-2'>
                      <input
                        type='checkbox'
                        checked={active}
                        onChange={(ev) =>
                          update((d) => {
                            const next = d.auth.auth_methods.filter((x) => x !== key)
                            if (ev.target.checked) next.push(key)
                            return { ...d, auth: { ...d.auth, auth_methods: next } }
                          })
                        }
                      />
                      {label}
                    </label>
                  )
                })}
              </div>
            </div>
          </CardContent>
        </Card>
      ) : null}

      {tab === 'brand' ? (
        <Card>
          <CardHeader><CardTitle className='text-base'>品牌与视觉</CardTitle></CardHeader>
          <CardContent className='grid gap-4 md:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label>站点名称</Label>
              <Input value={draft.brand.site_name} onChange={(e) => update((d) => ({ ...d, brand: { ...d.brand, site_name: e.target.value } }))} />
            </div>
            <div className='space-y-1.5'>
              <Label>品牌缩写</Label>
              <Input value={draft.brand.brand_short} maxLength={3} onChange={(e) => update((d) => ({ ...d, brand: { ...d.brand, brand_short: e.target.value } }))} />
            </div>
            <div className='space-y-1.5'>
              <Label>主题色 primary_color</Label>
              <div className='flex items-center gap-3'>
                <input type='color' value={draft.brand.primary_color || '#00B578'} onChange={(e) => update((d) => ({ ...d, brand: { ...d.brand, primary_color: e.target.value.toUpperCase() } }))} />
                <Input value={draft.brand.primary_color} onChange={(e) => update((d) => ({ ...d, brand: { ...d.brand, primary_color: e.target.value } }))} className='w-32 font-mono' />
              </div>
            </div>
            <div className='space-y-1.5'>
              <Label>Logo URL（可选）</Label>
              <Input value={draft.brand.logo || ''} onChange={(e) => update((d) => ({ ...d, brand: { ...d.brand, logo: e.target.value } }))} />
            </div>
          </CardContent>
        </Card>
      ) : null}

      {tab === 'unit' ? (
        <Card>
          <CardHeader><CardTitle className='text-base'>量纲与收款解耦</CardTitle></CardHeader>
          <CardContent className='space-y-4'>
            <div className='grid gap-4 md:grid-cols-3'>
              <div className='space-y-1.5'>
                <Label>展示量纲类型</Label>
                <select
                  className='border-input bg-background h-9 w-full rounded-md border px-3 text-sm'
                  value={draft.unit.kind}
                  onChange={(e) => update((d) => ({ ...d, unit: { ...d.unit, kind: e.target.value as 'credits' | 'currency' } }))}
                >
                  <option value='credits'>积分 / 点数（credits）</option>
                  <option value='currency'>人民币额度（currency）</option>
                </select>
              </div>
              <div className='space-y-1.5'>
                <Label>单位标签 unit_label</Label>
                <Input value={draft.unit.unit_label} onChange={(e) => update((d) => ({ ...d, unit: { ...d.unit, unit_label: e.target.value } }))} />
              </div>
              <div className='space-y-1.5'>
                <Label>每积分对应 quota（Q） {detailQuery.data?.live_version ? '（已有发布后锁定）' : ''}</Label>
                <Input
                  type='number'
                  disabled={Boolean(detailQuery.data?.live_version)}
                  value={draft.unit.quota_per_unit}
                  onChange={(e) => update((d) => ({ ...d, unit: { ...d.unit, quota_per_unit: Math.max(1, Number(e.target.value) || 500000) } }))}
                />
              </div>
            </div>
            <div className='space-y-2'>
              <Label>允许的收款渠道（人民币渠道按套餐售价实收）</Label>
              <div className='flex flex-wrap gap-5 text-sm'>
                {[
                  ['alipay', '支付宝'],
                  ['wechat', '微信支付'],
                  ['epay', '易支付'],
                ].map(([k, label]) => {
                  const active = draft.settlement.methods.includes(k)
                  return (
                    <label key={k} className='flex items-center gap-2'>
                      <input
                        type='checkbox'
                        checked={active}
                        onChange={(ev) =>
                          update((d) => {
                            const next = d.settlement.methods.filter((x) => x !== k)
                            if (ev.target.checked) next.push(k)
                            return { ...d, settlement: { ...d.settlement, methods: next } }
                          })
                        }
                      />
                      {label}
                    </label>
                  )
                })}
              </div>
            </div>
          </CardContent>
        </Card>
      ) : null}

      {tab === 'notify' ? <SiteNotifyTab siteKey={siteKey} /> : null}

      {tab === 'plans' ? (
        <SitePlansTab siteKey={siteKey} q={draft.unit.quota_per_unit} draft={draft} onSyncPlanIds={(ids) => update((d) => ({ ...d, plan_ids: ids }))} onChanged={async () => { await detailQuery.refetch(); }} />
      ) : null}

      {tab === 'models' ? (
        <ModelsTab models={draft.models} onChange={(next) => update((d) => ({ ...d, models: next }))} unit={draft.unit.unit_label} />
      ) : null}

      {tab === 'hero' ? (
        <Card>
          <CardHeader><CardTitle className='text-base'>落地页 Hero 文案（纯文本）</CardTitle></CardHeader>
          <CardContent className='space-y-3'>
            <div className='space-y-1.5'><Label>胶囊标语</Label><Input value={draft.hero.badge || ''} onChange={(e) => update((d) => ({ ...d, hero: { ...d.hero, badge: e.target.value } }))} /></div>
            <div className='grid gap-3 md:grid-cols-3'>
              <div className='space-y-1.5'><Label>标题前段</Label><Input value={draft.hero.title_a || ''} onChange={(e) => update((d) => ({ ...d, hero: { ...d.hero, title_a: e.target.value } }))} /></div>
              <div className='space-y-1.5'><Label>高亮词</Label><Input value={draft.hero.title_hl || ''} onChange={(e) => update((d) => ({ ...d, hero: { ...d.hero, title_hl: e.target.value } }))} /></div>
              <div className='space-y-1.5'><Label>标题后段</Label><Input value={draft.hero.title_b || ''} onChange={(e) => update((d) => ({ ...d, hero: { ...d.hero, title_b: e.target.value } }))} /></div>
            </div>
            <div className='space-y-1.5'><Label>副标题</Label><Input value={draft.hero.lead || ''} onChange={(e) => update((d) => ({ ...d, hero: { ...d.hero, lead: e.target.value } }))} /></div>
          </CardContent>
        </Card>
      ) : null}

      {tab === 'history' ? (
        <Card>
          <CardHeader><CardTitle className='text-base'>不可变发布版本</CardTitle></CardHeader>
          <CardContent className='space-y-2'>
            {(detailQuery.data?.revisions ?? []).map((r) => (
              <div key={r.id} className='flex flex-wrap items-center justify-between gap-3 rounded-lg border px-3 py-2 text-sm'>
                <div>
                  <b className='font-mono'>v{r.version}</b>
                  {r.version === detailQuery.data?.live_version ? <Badge className='ml-2'>当前生效</Badge> : null}
                  <span className='ml-3'>{r.publish_note || '—'}</span>
                  <span className='text-muted-foreground ml-3 text-xs'>{r.published_by} · {new Date(r.created_at * 1000).toLocaleString()}</span>
                </div>
                {r.version !== detailQuery.data?.live_version ? (
                  <Button size='sm' variant='outline' onClick={() => rollbackMutation.mutate(r.version)}>回滚到此版本（生成新版本号）</Button>
                ) : null}
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function ModelsTab(props: { models: SiteModelRateInput[]; onChange: (m: SiteModelRateInput[]) => void; unit: string }) {
  const updateRow = (i: number, patch: Partial<SiteModelRateInput>) => {
    props.onChange(props.models.map((m, idx) => (idx === i ? { ...m, ...patch } : m)))
  }
  const addRow = () => {
    props.onChange([
      ...props.models,
      {
        public_id: `new-model-${Date.now()}`,
        target_id: props.models[0]?.target_id || 'deepseek-v4.1-flash',
        enabled: true,
        pin_credits: 2.2,
        pout_credits: 8.8,
        pcr_credits: 0.04,
        pcc_credits: 2.2,
      },
    ])
  }
  return (
    <Card>
      <CardHeader>
        <div className='flex items-center justify-between'>
          <CardTitle className='text-base'>模型目录与积分单价（实扣单价，标签派生）</CardTitle>
          <Button size='sm' variant='outline' onClick={addRow}><Plus className='mr-1 h-3.5 w-3.5' /> 添加模型</Button>
        </div>
      </CardHeader>
      <CardContent className='overflow-x-auto'>
        <p className='text-muted-foreground mb-3 text-xs'>
          1x 锚点固定为输入 20 {props.unit}/百万 token。客户端展示倍率 = pin_credits ÷ 20，同时网关计费表达式按 pin/pout/pcr 精确扣积分。
        </p>
        <table className='w-full text-xs'>
          <thead className='text-muted-foreground'>
            <tr>
              <th className='p-1.5 text-left'>上架</th>
              <th className='p-1.5 text-left'>对外模型名 public_id</th>
              <th className='p-1.5 text-left'>网关目标 target_id</th>
              <th className='p-1.5 text-left'>输入积分/M</th>
              <th className='p-1.5 text-left'>输出积分/M</th>
              <th className='p-1.5 text-left'>缓存积分/M</th>
              <th className='p-1.5 text-left'>倍率标签</th>
              <th className='p-1.5' />
            </tr>
          </thead>
          <tbody>
            {props.models.map((m, i) => (
              <ModelRateRow
                key={m.public_id}
                m={m}
                mult={Math.max(0.01, Math.round((m.pin_credits / 20) * 100) / 100)}
                onPatch={(patch) => updateRow(i, patch)}
                onRemove={() => props.onChange(props.models.filter((_, idx) => idx !== i))}
              />
            ))}
          </tbody>
        </table>
      </CardContent>
    </Card>
  )
}

function ModelRateRow(props: { m: SiteModelRateInput; mult: number; onPatch: (p: Partial<SiteModelRateInput>) => void; onRemove: () => void }) {
  const { m, mult, onPatch, onRemove } = props
  return (
    <tr className='border-t'>
      <td className='p-1.5'><Switch checked={m.enabled} onCheckedChange={(v) => onPatch({ enabled: v })} /></td>
      <td className='p-1.5'><Input value={m.public_id} onChange={(e) => onPatch({ public_id: e.target.value })} className='w-44 font-mono text-xs' /></td>
      <td className='p-1.5'><Input value={m.target_id} onChange={(e) => onPatch({ target_id: e.target.value })} className='w-40 font-mono text-xs' /></td>
      <td className='p-1.5'><Input type='number' step='0.1' value={m.pin_credits} onChange={(e) => onPatch({ pin_credits: Number(e.target.value) })} className='w-20 text-xs' /></td>
      <td className='p-1.5'><Input type='number' step='0.1' value={m.pout_credits} onChange={(e) => onPatch({ pout_credits: Number(e.target.value) })} className='w-20 text-xs' /></td>
      <td className='p-1.5'><Input type='number' step='0.01' value={m.pcr_credits} onChange={(e) => onPatch({ pcr_credits: Number(e.target.value) })} className='w-20 text-xs' /></td>
      <td className='p-1.5'><Badge variant='secondary' className='font-mono'>{mult.toFixed(2)}x</Badge></td>
      <td className='p-1.5'><Button size='sm' variant='ghost' onClick={onRemove}>移除</Button></td>
    </tr>
  )
}

function SitePlansTab(props: { siteKey: string; q: number; draft: SiteProfileDoc; onChanged: () => Promise<void>; onSyncPlanIds: (ids: number[]) => void }) {
  const [title, setTitle] = useState('标准版')
  const [price, setPrice] = useState('59')
  const [credits, setCredits] = useState('7000')
  const [winShort, setWinShort] = useState('1400')
  const [winLong, setWinLong] = useState('4200')
  const [concurrency, setConcurrency] = useState('6')
  const [enabled, setEnabled] = useState(true)
  const [poolKind, setPoolKind] = useState<'subscription' | 'yearly' | 'topup'>('subscription')
  const [saving, setSaving] = useState(false)

  const handleCreate = async () => {
    setSaving(true)
    try {
      await upsertSitePlan(props.siteKey, {
        title: title.trim(),
        sale_price_cny: Number(price),
        credits: Number(credits),
        window_short_credits: Number(winShort),
        window_long_credits: Number(winLong),
        concurrency: Number(concurrency),
        token_limit: 5,
        enabled,
        pool_kind: poolKind,
        sort_order: (props.draft.plan_ids.length + 1) * 10,
      })
      // Sync draft.plan_ids from server by reloading detail and notifying parent
      toast.success('套餐已创建并自动绑定到本站点 draft，点击右上角「保存草稿」或「发布」生效')
      // Reload site detail into localStorage-free refresh by fetching site detail
      const detail = await getSiteProfile(props.siteKey)
      props.onSyncPlanIds(detail.draft.plan_ids)
      await props.onChanged()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : '创建套餐失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Card>
      <CardHeader><CardTitle className='text-base'>站点专属套餐（人民币售价与积分分离）</CardTitle></CardHeader>
      <CardContent className='space-y-4'>
        <div className='text-muted-foreground text-xs'>
          当前已绑定套餐 ID：{props.draft.plan_ids.length ? props.draft.plan_ids.join(', ') : '（尚未绑定）'}。下方可直接创建新套餐并自动绑定到本站。
        </div>
        <div className='grid gap-3 md:grid-cols-3'>
          <div className='space-y-1'><Label>档位名称</Label><Input value={title} onChange={(e) => setTitle(e.target.value)} /></div>
          <div className='space-y-1'><Label>人民币售价（¥）</Label><Input type='number' value={price} onChange={(e) => setPrice(e.target.value)} /></div>
          <div className='space-y-1'><Label>每月含积分</Label><Input type='number' value={credits} onChange={(e) => setCredits(e.target.value)} /></div>
          <div className='space-y-1'><Label>5 小时短窗积分（当前积分池免滚动窗，仅存档）</Label><Input type='number' value={winShort} onChange={(e) => setWinShort(e.target.value)} /></div>
          <div className='space-y-1'><Label>7 天长窗积分（当前积分池免滚动窗，仅存档）</Label><Input type='number' value={winLong} onChange={(e) => setWinLong(e.target.value)} /></div>
          <div className='space-y-1'><Label>并发数</Label><Input type='number' value={concurrency} onChange={(e) => setConcurrency(e.target.value)} /></div>
          <div className='space-y-1 md:col-span-3'>
            <Label>所属积分池类型（pool_kind）</Label>
            <select
              className='border-input bg-background flex h-9 w-full rounded-md border px-3 text-sm'
              value={poolKind}
              onChange={(e) => setPoolKind(e.target.value as 'subscription' | 'yearly' | 'topup')}
            >
              <option value='subscription'>月付订阅池（subscription · 1 个月，优先扣费）</option>
              <option value='yearly'>年付订阅池（yearly · 1 年买10送2，月付之后扣）</option>
              <option value='topup'>积分加量包池（topup · 独立类型，1 年有效，最后兜底扣）</option>
            </select>
          </div>
        </div>
        <div className='flex items-center justify-between'>
          <label className='flex items-center gap-2 text-sm'>
            <input type='checkbox' checked={enabled} onChange={(e) => setEnabled(e.target.checked)} /> 立即上架（enabled）
          </label>
          <Button onClick={() => void handleCreate()} disabled={saving}>创建并绑定套餐</Button>
        </div>
        <p className='text-muted-foreground text-xs'>
          提示：积分站强制关闭钱包余额支付与外产品 ID（Stripe/Creem）。月付池、年付池、加量包池三类相互独立并存、各自合并续期，扣费顺序：月付池 → 年付池 → 加量包池；已有订阅会锁定换算常数 Q。
        </p>
      </CardContent>
    </Card>
  )
}

function preflightClass(level: PreflightItem['level']): string {
  if (level === 'pass') return 'border-emerald-200 bg-emerald-50 text-emerald-900 dark:border-emerald-900 dark:bg-emerald-950/30 dark:text-emerald-200'
  if (level === 'warn') return 'border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-900 dark:bg-amber-950/30 dark:text-amber-200'
  return 'border-red-200 bg-red-50 text-red-900 dark:border-red-900 dark:bg-red-950/30 dark:text-red-200'
}
