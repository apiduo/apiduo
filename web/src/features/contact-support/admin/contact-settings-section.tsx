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
import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ArrowDown,
  ArrowUp,
  Check,
  Eye,
  Layers,
  Loader2,
  Plus,
  RotateCcw,
  Save,
  Settings2,
  ShieldCheck,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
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
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'

import {
  fetchAdminContactSetting,
  fetchContactHealth,
  previewContactDraft,
  saveContactDraft,
} from '../api'
import { ContactSectionsView } from '../components/contact-section'
import { BrandBadge } from '../components/brand-icons'
import type {
  ChannelTypeSpec,
  ContactItem,
  ContactSection,
  ContactTree,
} from '../types'
import {
  buildLocalPublicPreview,
  clone,
  createItemFromType,
  isSectionOverridden,
  newSection,
  randomId,
  resolveSections,
  restoreSectionToInheritance,
  writeSectionToLayer,
} from '../tree-utils'
import { InquiriesPanel } from './inquiries-panel'
import { ReleasesPanel, PublishDialog } from './releases-panel'
import { SchemaItemDialog } from './schema-form-dialog'
import { validateItemLocally } from '../lib'

type SectionActionTarget = { kind: 'site'; siteKey: string } | { kind: 'profile' } | { kind: 'global' }

export function ContactSettingsSection() {
  const { t } = useTranslation()
  const qc = useQueryClient()

  const { data, isLoading, refetch } = useQuery({
    queryKey: ['contact-support', 'admin', 'setting'],
    queryFn: fetchAdminContactSetting,
    meta: { errorPage: false },
  })

  const [draftState, setDraftState] = useState<{
    tree: ContactTree | null
    baseJSON: string
    basePubRev: number
    dirty: boolean
    sourceKey: string
  }>({ tree: null, baseJSON: '', basePubRev: 0, dirty: false, sourceKey: '' })
  const [filter, setFilter] = useState<'all' | 'mine'>('all')
  const [itemModal, setItemModal] = useState<{
    sectionId: string
    item: ContactItem
    isNew: boolean
  } | null>(null)
  const [groupModal, setGroupModal] = useState<{ sec: ContactSection; isNew: boolean } | null>(null)
  const [typePickerFor, setTypePickerFor] = useState<string | null>(null)
  const [publishOpen, setPublishOpen] = useState(false)
  const [previewOpen, setPreviewOpen] = useState(false)
  const [previewPub, setPreviewPub] = useState<ReturnType<typeof buildLocalPublicPreview> | null>(null)
  const [previewScope, setPreviewScope] = useState<{ siteKey: string; profileKey: string }>({
    siteKey: 'main',
    profileKey: 'dev-api',
  })
  const [previewOtherSite, setPreviewOtherSite] = useState('tokenduo.cn')

  // 派生状态（React 官方推荐写法，避免 effect 内同步 setState 造成级联渲染）：
  // 只要服务端返回未加载或本地无未保存修改且数据源变化，就在本次渲染同步一次草稿镜像。
  const serverKey = data ? `${data.published_revision}|${data.draft_json.length}|${hashString(data.draft_json)}` : ''
  if (data && !draftState.dirty && draftState.sourceKey !== serverKey) {
    setDraftState({
      tree: clone(data.draft),
      baseJSON: data.draft_json,
      basePubRev: data.published_revision,
      dirty: false,
      sourceKey: serverKey,
    })
  }

  const draft = draftState.tree
  const baseDraftJSON = draftState.baseJSON
  const basePubRev = draftState.basePubRev
  const dirty = draftState.dirty
  const setDraftTree = (tree: ContactTree | null, dirtyFlag: boolean) =>
    setDraftState((prev) => ({ ...prev, tree, dirty: dirtyFlag }))

  const saveDraftMut = useMutation({
    mutationFn: (nextTree: ContactTree) =>
      saveContactDraft({
        draft: nextTree,
        expected_published_revision: basePubRev,
        base_draft_json: baseDraftJSON,
      }),
    onSuccess: (res) => {
      setDraftState((prev) => ({
        ...prev,
        tree: clone(res.draft),
        baseJSON: JSON.stringify(res.draft),
        dirty: false,
        sourceKey: `${prev.basePubRev}|${JSON.stringify(res.draft).length}|${hashString(JSON.stringify(res.draft))}`,
      }))
      void qc.invalidateQueries({ queryKey: ['contact-support'] })
      toast.success(t('Draft saved (not yet published to visitors)'))
    },
    onError: (errObj: unknown) => {
      const status = (errObj as { response?: { status?: number } })?.response?.status
      if (status === 409) {
        toast.error(t('Draft or online config changed by another session. Reloading latest...'))
        setDraftState((prev) => ({ ...prev, dirty: false }))
        void refetch()
      } else {
        const msg = (errObj as { response?: { data?: { message?: string } } })?.response?.data?.message
        toast.error(msg || t('Failed to save draft'))
      }
    },
  })

  const { data: healthData } = useQuery({
    queryKey: ['contact-support', 'health'],
    queryFn: fetchContactHealth,
    enabled: Boolean(data),
    meta: { errorPage: false },
  })

  const profileKeyForView = (siteKey: string): string => {
    const fromSite = draft?.sites?.[siteKey]?.fields?.profile
    if (typeof fromSite === 'string' && fromSite) return fromSite
    return 'dev-api'
  }

  if (isLoading || !draft || !data) {
    return (
      <div className='text-muted-foreground flex items-center gap-2 py-16 text-sm'>
        <Loader2 className='size-4 animate-spin' /> {t('Loading contact settings...')}
      </div>
    )
  }

  const profileKey = profileKeyForView('main')
  const sections = resolveSections(draft, 'main', profileKey)

  const applyTree = (next: ContactTree) => {
    setDraftTree(next, true)
  }

  const readTopField = (key: string): unknown => {
    const chain = [
      draft.global?.fields?.[key],
      draft.profiles?.[profileKey]?.fields?.[key],
      draft.sites?.main?.fields?.[key],
    ]
    let val: unknown = undefined
    for (const v of chain) if (v !== undefined) val = v
    return val
  }

  const setSiteTopField = (key: string, value: unknown) => {
    const next = clone(draft)
    if (!next.sites) next.sites = {}
    if (!next.sites.main) next.sites.main = { fields: {}, sections: {} }
    if (!next.sites.main.fields) next.sites.main.fields = {}
    next.sites.main.fields[key] = value
    applyTree(next)
  }

  const handleSaveSectionMeta = (sec: ContactSection, scope: SectionActionTarget, isNew: boolean) => {
    if (!sec.id || !/^sec_[a-z0-9_]{1,56}$/.test(sec.id)) {
      toast.error(t('Section ID must match sec_[a-z0-9_]'))
      return
    }
    if (!sec.title.trim()) {
      toast.error(t('Section title is required'))
      return
    }
    let next = writeSectionToLayer(
      draft,
      sec.id,
      profileKey,
      scope,
      (cur) => ({
        ...cur,
        title: sec.title,
        desc: sec.desc,
        icon: sec.icon,
        layout: sec.layout,
        cols: sec.cols,
        accent: sec.accent,
        enabled: sec.enabled,
      }),
      isNew ? sec : undefined
    )
    if (isNew && scope.kind === 'site' && next.sites?.main) {
      const restOrder = (next.sites.main.order || []).filter((x) => x !== sec.id)
      next = {
        ...next,
        sites: {
          ...next.sites,
          main: { ...next.sites.main, order: [sec.id, ...restOrder] },
        },
      }
    }
    applyTree(next)
  }

  const handleToggleItem = (sectionId: string, itemId: string) => {
    applyTree(
      writeSectionToLayer(draft, sectionId, profileKey, { kind: 'site', siteKey: 'main' }, (s) => ({
        ...s,
        items: s.items.map((it) => (it.id === itemId ? { ...it, enabled: !it.enabled } : it)),
      }))
    )
  }

  const handleMoveItem = (sectionId: string, idx: number, dir: -1 | 1) => {
    applyTree(
      writeSectionToLayer(draft, sectionId, profileKey, { kind: 'site', siteKey: 'main' }, (s) => {
        const items = [...s.items]
        const j = idx + dir
        if (j < 0 || j >= items.length) return s
        const [picked] = items.splice(idx, 1)
        items.splice(j, 0, picked)
        return { ...s, items }
      })
    )
  }

  const handleSaveItem = (sectionId: string, item: ContactItem, isNew: boolean) => {
    const spec = data.channel_types.find((s) => s.type === item.type)
    if (spec) {
      const err = validateItemLocally(item, spec.fields, t)
      if (err) return err
    }
    applyTree(
      writeSectionToLayer(draft, sectionId, profileKey, { kind: 'site', siteKey: 'main' }, (s) => {
        const items = [...s.items]
        const idx = items.findIndex((i) => i.id === item.id)
        if (isNew) items.push(item)
        else if (idx >= 0) items[idx] = item
        return { ...s, items }
      })
    )
    return null
  }

  const handleDeleteItem = (sectionId: string, itemId: string) => {
    applyTree(
      writeSectionToLayer(draft, sectionId, profileKey, { kind: 'site', siteKey: 'main' }, (s) => ({
        ...s,
        items: s.items.filter((i) => i.id !== itemId),
      }))
    )
  }

  const openPreview = async (siteKey = 'main', profKey = profileKey) => {
    const local = buildLocalPublicPreview(draft, siteKey, profKey, true)
    setPreviewPub(local)
    setPreviewScope({ siteKey, profileKey: profKey })
    setPreviewOpen(true)
    try {
      const remote = await previewContactDraft({
        draft,
        site_key: siteKey,
        profile_key: profKey,
        force_enable: true,
      })
      if (remote?.public_preview) setPreviewPub(remote.public_preview as unknown as ReturnType<typeof buildLocalPublicPreview>)
    } catch {
      // 本地预览兜底
    }
  }

  const originBadgeText = (origin: string | undefined, pk: string) => {
    if (origin === 'site') return t('Site override (main)')
    if (origin === 'global') return t('Inherited from global')
    return t('Inherited from profile ({{p}})', { p: pk })
  }

  const inheritRowButtons = (s: ContactSection) => {
    if (isSectionOverridden(draft, 'main', s.id)) {
      return (
        <Button size='sm' variant='ghost' onClick={() => applyTree(restoreSectionToInheritance(draft, 'main', s.id))}>
          {t('Restore inheritance')}
        </Button>
      )
    }
    return (
      <Button
        size='sm'
        variant='ghost'
        onClick={() => applyTree(writeSectionToLayer(draft, s.id, profileKey, { kind: 'site', siteKey: 'main' }, (x) => x))}
      >
        {t('Customize for main site')}
      </Button>
    )
  }

  return (
    <div className='space-y-5'>
      {/* 顶部状态与操作栏 */}
      <div className='bg-card flex flex-wrap items-center justify-between gap-4 rounded-xl border p-4'>
        <div>
          <div className='flex flex-wrap items-center gap-2'>
            <h2 className='text-lg font-semibold tracking-tight'>{t('Contact & customer support')}</h2>
            <Badge variant='secondary'>{t('Main site only (phase 1)')}</Badge>
            <Badge variant={data.published_revision > 0 ? 'default' : 'outline'}>
              {liveBadgeText(data.published_revision, t)}
            </Badge>
            {dirty && <Badge variant='destructive'>{t('Unsaved local changes')}</Badge>}
          </div>
          <p className='text-muted-foreground mt-1 text-xs'>
            {t('Three-layer inheritance by site_key is built in. Only site_key = main is served publicly in this release.')}
          </p>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <Button variant='outline' size='sm' onClick={() => void openPreview('main', profileKey)}>
            <Eye className='size-4' />
            {t('Preview draft')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            disabled={saveDraftMut.isPending}
            onClick={() => saveDraftMut.mutate(draft)}
          >
            {saveDraftMut.isPending ? <Loader2 className='size-4 animate-spin' /> : <Save className='size-4' />}
            {t('Save draft')}
          </Button>
          <Button
            size='sm'
            onClick={async () => {
              if (!dirty) {
                setPublishOpen(true)
                return
              }
              try {
                const res = await saveContactDraft({ draft, expected_published_revision: basePubRev, base_draft_json: baseDraftJSON })
                const nextJSON = JSON.stringify(res.draft)
                setDraftState((prev) => ({ ...prev, tree: clone(res.draft), baseJSON: nextJSON, dirty: false, sourceKey: '' }))
                void qc.invalidateQueries({ queryKey: ['contact-support'] })
                setPublishOpen(true)
              } catch {
                toast.error(t('Draft changed elsewhere. Save draft first and resolve conflict before publishing.'))
              }
            }}
                    >
            <Check className='size-4' />
            {t('Publish')}
          </Button>
        </div>
      </div>

      {dirty && (
        <Alert>
          <ShieldCheck className='size-4' />
          <AlertTitle>{t('You have unsaved local changes')}</AlertTitle>
          <AlertDescription>
            {t('Click "Save draft" first, then "Publish". Publishing without saving local edits publishes the last saved draft.')}
          </AlertDescription>
        </Alert>
      )}

      <Tabs defaultValue='channels'>
        <TabsList className='flex-wrap'>
          <TabsTrigger value='channels'>{t('Channels & groups')}</TabsTrigger>
          <TabsTrigger value='general'>{t('Basics & placements')}</TabsTrigger>
          <TabsTrigger value='inheritance'>{t('Inheritance matrix')}</TabsTrigger>
          <TabsTrigger value='inquiries'>{t('Inquiry inbox')}</TabsTrigger>
          <TabsTrigger value='releases'>{t('Releases & health')}</TabsTrigger>
        </TabsList>

        {/* 1. 渠道与分组编排 */}
        <TabsContent value='channels' className='mt-4 space-y-4'>
          <div className='flex flex-wrap items-center justify-between gap-3'>
            <div className='flex items-center gap-2'>
              <Button size='sm' variant={filter === 'all' ? 'secondary' : 'ghost'} onClick={() => setFilter('all')}>
                {t('All groups (with inheritance)')}
              </Button>
              <Button size='sm' variant={filter === 'mine' ? 'secondary' : 'ghost'} onClick={() => setFilter('mine')}>
                {t('Main site overrides only')}
              </Button>
            </div>
            <Button
              size='sm'
              variant='outline'
              onClick={() =>
                setGroupModal({
                  sec: newSection(`sec_${randomId('g').replaceAll(/[^a-z0-9]/g, '').slice(0, 10)}`, t('New group')),
                  isNew: true,
                })
              }
            >
              <Plus className='size-4' /> {t('New group')}
            </Button>
          </div>

          {sections
            .filter((s) => (filter === 'mine' ? isSectionOverridden(draft, 'main', s.id) : true))
            .map((sec) => {
              const overridden = isSectionOverridden(draft, 'main', sec.id)
              return (
                <div key={sec.id} className='bg-card overflow-hidden rounded-xl border'>
                  <div className='bg-muted/30 flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3'>
                    <div className='flex flex-wrap items-center gap-2'>
                      <Layers className='text-muted-foreground size-4' />
                      <span className='text-sm font-semibold'>{sec.title}</span>
                      <Badge variant={sec.origin === 'site' ? 'default' : 'secondary'}>
{originBadgeText(sec.origin, profileKey)}
                      </Badge>
                      <span className='text-muted-foreground font-mono text-[11px]'>{sec.id}</span>
                    </div>
                    <div className='flex items-center gap-1.5'>
                      <Button
                        size='sm'
                        variant='ghost'
                        className='h-7 text-xs'
                        onClick={() => setGroupModal({ sec: clone(sec), isNew: false })}
                      >
                        <Settings2 className='size-3.5' /> {t('Group settings')}
                      </Button>
                      {overridden ? (
                        <Button
                          size='sm'
                          variant='ghost'
                          className='h-7 text-xs'
                          onClick={() => applyTree(restoreSectionToInheritance(draft, 'main', sec.id))}
                        >
                          <RotateCcw className='size-3.5' /> {t('Restore inheritance')}
                        </Button>
                      ) : null}
                    </div>
                  </div>
                  <div className='divide-y'>
                    {sec.items.length === 0 && (
                      <p className='text-muted-foreground px-4 py-3 text-xs'>{t('No channels in this group.')}</p>
                    )}
                    {sec.items.map((it, idx) => {
                      const spec = data.channel_types.find((s) => s.type === it.type)
                      const title = String(it.fields?.name || it.fields?.title || it.type)
                      return (
                        <div key={it.id} className={`flex items-center gap-3 px-4 py-2.5 ${it.enabled ? '' : 'opacity-55'}`}>
                          <span className='text-muted-foreground w-6 font-mono text-xs'>{idx + 1}</span>
                          <BrandBadge kind={spec?.brand_key || String(it.fields?.brand || it.fields?.platform || 'globe')} size='sm' />
                          <div className='min-w-0 flex-1'>
                            <div className='truncate text-sm font-medium'>{title}</div>
                            <div className='text-muted-foreground text-xs'>{spec ? t(spec.label) : it.type}</div>
                          </div>
                          <div className='flex items-center gap-1'>
                            <Button size='icon' variant='ghost' className='size-7' disabled={idx === 0} onClick={() => handleMoveItem(sec.id, idx, -1)}>
                              <ArrowUp className='size-3.5' />
                            </Button>
                            <Button size='icon' variant='ghost' className='size-7' disabled={idx === sec.items.length - 1} onClick={() => handleMoveItem(sec.id, idx, 1)}>
                              <ArrowDown className='size-3.5' />
                            </Button>
                            <Button size='sm' variant='ghost' className='text-xs' onClick={() => setItemModal({ sectionId: sec.id, item: clone(it), isNew: false })}>
                              {t('Edit')}
                            </Button>
                            <Switch checked={it.enabled} onCheckedChange={() => handleToggleItem(sec.id, it.id)} />
                          </div>
                        </div>
                      )
                    })}
                    <div className='px-4 py-2.5'>
                      <Button size='sm' variant='outline' onClick={() => setTypePickerFor(sec.id)}>
                        <Plus className='size-3.5' /> {t('Add channel')}
                      </Button>
                    </div>
                  </div>
                </div>
              )
            })}
        </TabsContent>

        {/* 2. 基础文案与展示位 */}
        <TabsContent value='general' className='mt-4 space-y-4'>
          <div className='bg-card space-y-4 rounded-xl border p-5'>
            <div className='flex items-center justify-between rounded-lg border p-3'>
              <div>
                <Label className='text-sm font-semibold'>{t('Enable public contact section on main site')}</Label>
                <p className='text-muted-foreground text-xs'>{t('Turn on only after filling real emails and QR codes, then publish.')}</p>
              </div>
              <Switch checked={Boolean(readTopField('enabled'))} onCheckedChange={(v) => setSiteTopField('enabled', v)} />
            </div>
            <div className='grid gap-4 sm:grid-cols-2'>
              <div className='space-y-1.5'>
                <Label>{t('Section title')}</Label>
                <Input value={String(readTopField('title') || '')} onChange={(e) => setSiteTopField('title', e.target.value)} />
              </div>
              <div className='space-y-1.5'>
                <Label>{t('Fallback support email')}</Label>
                <Input value={String(readTopField('fallback_email') || '')} onChange={(e) => setSiteTopField('fallback_email', e.target.value)} />
              </div>
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Subtitle')}</Label>
              <Textarea rows={2} value={String(readTopField('subtitle') || '')} onChange={(e) => setSiteTopField('subtitle', e.target.value)} />
            </div>
            <div className='grid gap-4 sm:grid-cols-2'>
              <div className='space-y-1.5'>
                <Label>{t('Human support hours')}</Label>
                <Input value={String(readTopField('reply_hours') || '')} onChange={(e) => setSiteTopField('reply_hours', e.target.value)} />
              </div>
              <div className='space-y-1.5'>
                <Label>{t('Business inquiry SLA')}</Label>
                <Input value={String(readTopField('biz_sla') || '')} onChange={(e) => setSiteTopField('biz_sla', e.target.value)} />
              </div>
            </div>

            <div className='pt-2'>
              <h4 className='mb-3 text-sm font-semibold'>{t('Placements')}</h4>
              <div className='grid gap-3 sm:grid-cols-2'>
                {(
                  [
                    ['home', 'Default landing page (between CTA and footer)'],
                    ['contact_page', 'Standalone /contact page & About section'],
                    ['header_link', 'Public header "Contact" link'],
                    ['footer_icons', 'Footer official media icons'],
                    ['console_help', 'Console header Help button'],
                  ] as const
                ).map(([key, label]) => {
                  const curPl = (readTopField('placements') as Record<string, boolean>) || {}
                  return (
                    <div key={key} className='flex items-center justify-between gap-3 rounded-lg border p-3 text-xs'>
                      <span className='font-medium'>{t(label)}</span>
                      <Switch
                        checked={curPl[key] !== false}
                        onCheckedChange={(v) => setSiteTopField('placements', { ...curPl, [key]: v })}
                      />
                    </div>
                  )
                })}
              </div>
            </div>
          </div>

          <div className='bg-card space-y-3 rounded-xl border p-5'>
            <h4 className='text-sm font-semibold'>{t('Business inquiry form & internal notifications')}</h4>
            {(() => {
              const inq = (readTopField('inquiries') as Record<string, unknown>) || { form_enabled: true, wecom_webhook: '', ip_rate_limit_per_hr: 3 }
              return (
                <>
                  <div className='flex items-center justify-between rounded-lg border p-3 text-xs'>
                    <span className='font-medium'>{t('Enable online inquiry form (also used for inbox submissions)')}</span>
                    <Switch checked={inq.form_enabled !== false} onCheckedChange={(v) => setSiteTopField('inquiries', { ...inq, form_enabled: v })} />
                  </div>
                  <div className='space-y-1.5'>
                    <Label className='text-xs'>{t('Internal WeCom group robot webhook (optional, never exposed publicly)')}</Label>
                    <Input
                      value={String(inq.wecom_webhook || '')}
                      onChange={(e) => setSiteTopField('inquiries', { ...inq, wecom_webhook: e.target.value })}
                      placeholder='https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...'
                    />
                    <p className='text-muted-foreground text-[11px]'>{t('Leave empty to only store inquiries in the database without pushing notifications. Do not reuse ops alert bots.')}</p>
                  </div>
                </>
              )
            })()}
          </div>
        </TabsContent>

        {/* 3. 三层继承矩阵 */}
        <TabsContent value='inheritance' className='mt-4 space-y-4'>
          <Alert>
            <Layers className='size-4' />
            <AlertTitle>{t('Three layers: Global base -> Profile template -> Site (site_key) override')}</AlertTitle>
            <AlertDescription>
              {t('Fields override individually; a section override replaces the whole section. Other site_keys (such as client-plan / studio workbenches) are pre-modeled but NOT served publicly in phase 1.')}
            </AlertDescription>
          </Alert>
          <div className='bg-card space-y-3 rounded-xl border p-4'>
            <h4 className='text-sm font-semibold'>{t('Preview how a future non-main site will look once rollout is expanded')}</h4>
            <div className='flex flex-wrap items-center gap-3'>
              <Select value={previewOtherSite} onValueChange={(v) => setPreviewOtherSite(v ?? 'tokenduo.cn')}>
                <SelectTrigger className='w-56'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='tokenduo.cn'>tokenduo.cn</SelectItem>
                  <SelectItem value='workbuddy-credits'>workbuddy-credits</SelectItem>
                  <SelectItem value='studio-huiyu'>studio-huiyu</SelectItem>
                </SelectContent>
              </Select>
              <Button size='sm' variant='outline' onClick={() => void openPreview(previewOtherSite, 'dev-api')}>
                <Eye className='size-4' /> {t('Preview non-main site (preview only, never public)')}
              </Button>
              <span className='text-muted-foreground text-xs'>{t('Live public endpoint returns rolled_out=false for this site_key.')}</span>
            </div>
          </div>
          <div className='bg-card overflow-x-auto rounded-xl border'>
            <table className='w-full text-left text-xs'>
              <thead className='bg-muted/40 text-muted-foreground'>
                <tr>
                  <th className='p-3'>{t('Group')}</th>
                  <th className='p-3'>{t('Effective source')}</th>
                  <th className='p-3'>{t('Enabled channels')}</th>
                  <th className='p-3 text-right'>{t('Action')}</th>
                </tr>
              </thead>
              <tbody className='divide-y'>
                {sections.map((s) => (
                  <tr key={s.id}>
                    <td className='p-3'>
                      <div className='font-semibold'>{s.title}</div>
                      <div className='text-muted-foreground font-mono text-[11px]'>{s.id}</div>
                    </td>
                    <td className='p-3'>
                      <Badge variant={s.origin === 'site' ? 'default' : 'secondary'}>
                        {originMatrixText(s.origin, profileKey, t)}
                      </Badge>
                    </td>
                    <td className='p-3'>{s.items.filter((i) => i.enabled).length} / {s.items.length}</td>
                    <td className='p-3 text-right'>
                      {inheritRowButtons(s)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </TabsContent>

        <TabsContent value='inquiries' className='mt-4'>
          <InquiriesPanel />
        </TabsContent>

        <TabsContent value='releases' className='mt-4 space-y-6'>
          <div className='bg-card space-y-3 rounded-xl border p-4'>
            <h4 className='text-sm font-semibold'>{t('Configuration health check')}</h4>
            {(healthData?.checks || []).map((c) => (
              <div key={c.name} className='flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs'>
                <span className='font-medium'>{c.name}</span>
                <span className={c.status === 'ok' ? 'text-emerald-600' : 'text-amber-600'}>{c.detail}</span>
              </div>
            ))}
          </div>
          <ReleasesPanel currentRevision={data.published_revision} />
        </TabsContent>
      </Tabs>

      {/* 类型选择弹窗 */}
      <Dialog open={typePickerFor !== null} onOpenChange={(o) => !o && setTypePickerFor(null)}>
        <DialogContent className='max-h-[85vh] overflow-y-auto sm:max-w-3xl'>
          <DialogHeader>
            <DialogTitle>{t('Select channel type')}</DialogTitle>
            <DialogDescription>{t('Driven by the channel schema registry. Each type defines its own fields and validation.')}</DialogDescription>
          </DialogHeader>
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-3'>
            {data.channel_types.map((sp: ChannelTypeSpec) => (
              <button
                key={sp.type}
                type='button'
                className='hover:border-primary/50 hover:bg-primary/5 rounded-xl border p-3 text-left transition-colors'
                onClick={() => {
                  const sid = typePickerFor
                  if (!sid) return
                  setTypePickerFor(null)
                  setItemModal({ sectionId: sid, item: createItemFromType(sp), isNew: true })
                }}
              >
                <BrandBadge kind={sp.brand_key || 'globe'} size='sm' />
                <div className='mt-2 text-xs font-semibold'>{t(sp.label)}</div>
                <div className='text-muted-foreground mt-1 text-[11px]'>{t(sp.badge)}</div>
              </button>
            ))}
          </div>
        </DialogContent>
      </Dialog>

      {/* Schema 表单弹窗 */}
      {itemModal && (
        <SchemaItemDialog
          key={`${itemModal.sectionId}-${itemModal.item.id}`}
          open={!!itemModal}
          onOpenChange={(o) => !o && setItemModal(null)}
          item={itemModal.item}
          specLabel={data.channel_types.find((s) => s.type === itemModal.item.type)?.label || itemModal.item.type}
          fields={data.channel_types.find((s) => s.type === itemModal.item.type)?.fields || []}
          isNew={itemModal.isNew}
          onSave={(it) => handleSaveItem(itemModal.sectionId, it, itemModal.isNew)}
          onDelete={() => handleDeleteItem(itemModal.sectionId, itemModal.item.id)}
        />
      )}

      {/* 分组属性弹窗 */}
      {groupModal && (
        <GroupMetaDialog
          key={`${groupModal.sec.id}-${groupModal.isNew}`}
          initial={groupModal.sec}
          isNew={groupModal.isNew}
          onClose={() => setGroupModal(null)}
          onSave={(sec, scope, isNew) => {
            handleSaveSectionMeta(sec, scope, isNew)
            setGroupModal(null)
          }}
          t={t}
        />
      )}

      <PublishDialog
        open={publishOpen}
        onOpenChange={setPublishOpen}
        currentRevision={data.published_revision}
        diffSummary={data.diff_summary}
        onPublished={async () => {
          setDraftState((prev) => ({ ...prev, dirty: false, sourceKey: '' }))
          await refetch()
          await qc.invalidateQueries({ queryKey: ['contact-support', 'releases'] })
          await qc.invalidateQueries({ queryKey: ['contact-support', 'public'] })
        }}
      />

      {/* 预览抽屉 */}
      <Dialog open={previewOpen} onOpenChange={setPreviewOpen}>
        <DialogContent className='max-h-[90vh] overflow-y-auto sm:max-w-5xl'>
          <DialogHeader>
            <DialogTitle>
              {t('Preview (not affecting visitors)')} · site_key = <span className='font-mono'>{previewScope.siteKey}</span>
            </DialogTitle>
            <DialogDescription>
              {t('This preview only shows sanitized published-equivalent output. Webhooks and secrets are stripped.')}
            </DialogDescription>
          </DialogHeader>
          {previewPub && previewPub.sections.length > 0 && (
            <ContactSectionsView
              title={previewPub.title}
              subtitle={previewPub.subtitle}
              replyHours={previewPub.reply_hours}
              bizSla={previewPub.biz_sla}
              sections={previewPub.sections}
              compact
            />
          )}
          {previewPub && previewPub.sections.length === 0 && (
            <div className='text-muted-foreground py-12 text-center text-sm'>{t('No visible sections (check section and item enabled switches).')}</div>
          )}
        </DialogContent>
      </Dialog>
    </div>
  )
}

function GroupMetaDialog({
  initial,
  isNew,
  onClose,
  onSave,
  t,
}: {
  initial: ContactSection
  isNew: boolean
  onClose: () => void
  onSave: (sec: ContactSection, scope: SectionActionTarget, isNew: boolean) => void
  t: (s: string, opts?: Record<string, unknown>) => string
}) {
  const [sec, setSec] = useState<ContactSection>(clone(initial))
  const scopeKind = 'site' as const

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t('Group settings')}</DialogTitle>
          <DialogDescription>{t('Group ID cannot be changed after creation. Use sec_xxx format.')}</DialogDescription>
        </DialogHeader>
        <div className='space-y-4'>
          <div className='grid gap-3 sm:grid-cols-2'>
            <div className='space-y-1'>
              <Label className='text-xs'>{t('Group ID')}</Label>
              <Input value={sec.id} disabled={isNew} onChange={(e) => setSec({ ...sec, id: e.target.value })} className='font-mono text-xs' />
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>{t('Title')}</Label>
              <Input value={sec.title} onChange={(e) => setSec({ ...sec, title: e.target.value })} />
            </div>
          </div>
          <div className='space-y-1'>
            <Label className='text-xs'>{t('Description')}</Label>
            <Input value={sec.desc || ''} onChange={(e) => setSec({ ...sec, desc: e.target.value })} />
          </div>
          <div className='grid gap-3 sm:grid-cols-3'>
            <div className='space-y-1'>
              <Label className='text-xs'>{t('Layout')}</Label>
              <Select value={sec.layout} onValueChange={(v) => setSec({ ...sec, layout: (v || 'cards') as ContactSection['layout'] })}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value='cards'>cards</SelectItem>
                  <SelectItem value='hero-qr'>hero-qr</SelectItem>
                  <SelectItem value='social-grid'>social-grid</SelectItem>
                  <SelectItem value='stack'>stack</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>{t('Columns')}</Label>
              <Input type='number' min={1} max={4} value={sec.cols} onChange={(e) => setSec({ ...sec, cols: Number(e.target.value) })} />
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>{t('Accent')}</Label>
              <Select value={sec.accent} onValueChange={(v) => setSec({ ...sec, accent: v || 'brand' })}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value='brand'>brand</SelectItem>
                  <SelectItem value='wecom'>wecom</SelectItem>
                  <SelectItem value='ink'>ink</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
          <div className='flex items-center justify-between rounded-lg border p-3 text-xs'>
            <span className='font-medium'>{t('Group enabled')}</span>
            <Switch checked={sec.enabled} onCheckedChange={(v) => setSec({ ...sec, enabled: v })} />
          </div>
          <p className='text-muted-foreground text-xs'>{t('Saving a group property writes it to the main-site override layer (sections under it remain visible and editable individually).')}</p>
        </div>
        <DialogFooter>
          <Button variant='outline' onClick={onClose}>{t('Cancel')}</Button>
          <Button onClick={() => onSave(sec, { kind: scopeKind, siteKey: 'main' }, isNew)}>{t('Save to draft')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function liveBadgeText(rev: number, t: (s: string, opts?: Record<string, unknown>) => string): string {
  if (rev > 0) return t('Live v{{rev}}', { rev })
  return t('Not published yet')
}

function hashString(s: string): number {
  let h = 0
  for (let i = 0; i < s.length; i++) {
    h = (Math.imul(31, h) + s.charCodeAt(i)) | 0
  }
  return h
}

function originMatrixText(origin: string | undefined, pk: string, t: (s: string, opts?: Record<string, unknown>) => string): string {
  if (origin === 'site') return t('Main site override')
  if (origin === 'global') return t('Global base')
  return t('Profile {{p}}', { p: pk })
}
