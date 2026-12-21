/* APIDUO:legacy-unmarked:BEGIN */
import { zodResolver } from '@hookform/resolvers/zod'
/* APIDUO:announcement:BEGIN */
import { useQueryClient } from '@tanstack/react-query'
/* APIDUO:announcement:END */
import { Plus, Trash2, Save } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
/* APIDUO:announcement:BEGIN */
import {
  useFieldArray,
  useForm,
  useFormContext,
  useWatch,
} from 'react-hook-form'
/* APIDUO:announcement:END */
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { StaticRowActions } from '@/components/data-table/static/static-row-actions'
import { DateTimePicker } from '@/components/datetime-picker'
import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
/* APIDUO:announcement:BEGIN */
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { toIntlLocale } from '@/i18n/languages'
import dayjs from '@/lib/dayjs'
import { formatTimestampRelative } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { toLocalRFC3339 } from '@/lib/time'
import { cn } from '@/lib/utils'

import { SettingsSwitchField } from '../components/settings-form-layout'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import {
  type Announcement,
  editableAnnouncement,
  announcementRevised,
  DEFAULT_PLACEMENTS,
} from './announcement-revision'
import {
  normalizeStoredAnnouncements,
  parseStoredAnnouncements,
  planAnnouncementSave,
  toAnnouncementRow,
} from './announcement-save'
import {
  createAdminAnnouncement,
  deleteAdminAnnouncement,
  listAdminAnnouncements,
  patchAdminAnnouncement,
} from './announcements-admin-api'

type AnnouncementsSectionProps = {
  enabled: boolean
  data: string
  /* APIDUO:screen-display:BEGIN */
  // TV 大屏的访问密钥；为空表示未启用
  screenKey?: string
  /* APIDUO:screen-display:END */
}

const phaseSchema = z.object({
  at: z.string().min(1, 'Phase time is required'),
  title: z
    .string()
    .trim()
    .min(1, 'Phase title is required')
    .max(60, 'Phase title must be less than 60 characters'),
  desc: z
    .string()
    .max(200, 'Phase description must be less than 200 characters')
    .optional(),
})

const announcementSchema = z
  .object({
    category: z.enum(['announcement', 'changelog']).optional(),
    kind: z.enum(['feature', 'improvement', 'fix']).optional(),
    // 标题可选：留空时列表回落为正文摘要
    title: z
      .string()
      .max(60, 'Title must be less than 60 characters')
      .optional(),
    content: z
      .string()
      .refine((value) => value.trim().length > 0, 'Content is required')
      .max(500, 'Content must be less than 500 characters'),
    publishDate: z.string().min(1, 'Publish date is required'),
    // 失效时间可选，留空就一直显示
    expiresAt: z.string().optional(),
    type: z.enum(['default', 'ongoing', 'success', 'warning', 'error']),
    extra: z
      .string()
      .max(100, 'Extra must be less than 100 characters')
      .optional(),
    // 后端同样限制 8 个：288px 面板里再多就看不清顺序了
    phases: z
      .array(phaseSchema)
      .max(8, 'An announcement cannot have more than 8 phases')
      .optional(),
    placements: z
      .array(z.enum(['dashboard', 'popover', 'banner', 'login', 'screen']))
      .max(5)
      .optional(),
  })
  .refine(
    (data) =>
      data.category === 'changelog' ||
      data.placements?.some((place) => place !== 'login'),
    {
      message: 'Select at least one placement',
      path: ['placements'],
    }
  )
  // 一发布就过期是配置错误，不是「立刻隐藏」；与后端校验同一条规则
  .refine(
    (data) =>
      !data.expiresAt ||
      new Date(data.expiresAt).getTime() > new Date(data.publishDate).getTime(),
    {
      message: 'Expiry must be later than the publish date',
      path: ['expiresAt'],
    }
  )
/* APIDUO:announcement:END */

type AnnouncementFormValues = z.infer<typeof announcementSchema>

const ANNOUNCEMENT_FORM_ID = 'announcement-form'

const typeOptions = [
  {
    value: 'default',
    label: 'Default',
    color: 'bg-gray-500',
    badgeVariant: 'neutral' as const,
  },
  {
    value: 'ongoing',
    label: 'Ongoing',
    color: 'bg-blue-500',
    badgeVariant: 'info' as const,
  },
  {
    value: 'success',
    label: 'Success',
    color: 'bg-green-500',
    badgeVariant: 'success' as const,
  },
  {
    value: 'warning',
    label: 'Warning',
    color: 'bg-orange-500',
    badgeVariant: 'warning' as const,
  },
  {
    value: 'error',
    label: 'Error',
    color: 'bg-red-500',
    badgeVariant: 'danger' as const,
  },
]
/* APIDUO:announcement:BEGIN */
const kindOptions = [
  { value: 'none', label: 'No label', color: 'bg-transparent' },
  { value: 'feature', label: 'New feature', color: 'bg-blue-500' },
  { value: 'improvement', label: 'Improvement', color: 'bg-emerald-500' },
  { value: 'fix', label: 'Fix', color: 'bg-gray-500' },
]

// 顺序就是阅读顺序：从「管理台内」到「物理空间」，越往下受众越大。
// login 出口已停用（未登录不显示公告），选项不再提供；存量数据里的
// login 仍能通过校验，但没有任何消费端。
const placementOptions = [
  {
    value: 'dashboard' as const,
    label: 'Dashboard panel',
    hint: 'Sticky in the right column',
  },
  {
    value: 'popover' as const,
    label: 'Bell',
    hint: 'Unread count in the header',
  },
  {
    value: 'banner' as const,
    label: 'Top banner',
    hint: 'Critical only, one at a time',
  },
  {
    value: 'screen' as const,
    label: 'Big screen',
    hint: 'Bind a screen key after publishing',
  },
]

const resolveAnnouncement = zodResolver(announcementSchema)

/* APIDUO:announcement:END */

export function AnnouncementsSection({
  enabled,
  data,
  screenKey: initialScreenKey,
}: AnnouncementsSectionProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const updateOption = useUpdateOption()
  const [announcements, setAnnouncements] = useState<Announcement[]>([])
  const [isEnabled, setIsEnabled] = useState(enabled)
  const [hasChanges, setHasChanges] = useState(false)
  const [saving, setSaving] = useState(false)
  /* APIDUO:announcement:BEGIN */
  // 已保存基线 + 临时补 id 的旧行集合：保存时据此算出最小单条写操作。
  const [checkpoint] = useState(() => ({
    original: [] as Announcement[],
    synthesized: new Set<number>(),
    dirty: false,
    // 读取时的服务端原始串：整包回退写 /api/option 时作为 expected_value 基线。
    raw: '',
  }))
  /* APIDUO:announcement:END */
  const [selectedIds, setSelectedIds] = useState<number[]>([])
  const [showDialog, setShowDialog] = useState(false)
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [editingAnnouncement, setEditingAnnouncement] =
    useState<Announcement | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<'single' | 'batch'>('single')
  /* APIDUO:screen-display:BEGIN */
  const [screenKey, setScreenKey] = useState(initialScreenKey ?? '')
  /* APIDUO:screen-display:END */

  /* APIDUO:announcement:BEGIN */
  const queryClient = useQueryClient()
  const markDirty = (value: boolean) => {
    checkpoint.dirty = value
    setHasChanges(value)
  }
  /* APIDUO:announcement:END */
  const form = useForm<AnnouncementFormValues>({
    /* APIDUO:announcement:BEGIN */
    // 校验时忽略隐藏的公告草稿，切回公告时仍保留用户输入。
    resolver: (values, context, options) =>
      resolveAnnouncement(
        values.category === 'changelog'
          ? {
              ...values,
              phases: [],
              expiresAt: '',
              placements: [],
              type: 'default',
            }
          : values,
        context,
        options
      ),
    defaultValues: {
      category: 'announcement',
      title: '',
      content: '',
      publishDate: toLocalRFC3339(new Date()),
      expiresAt: '',
      type: 'default',
      extra: '',
      phases: [],
      placements: DEFAULT_PLACEMENTS,
    },
  })

  const {
    fields: phaseFields,
    append: appendPhase,
    remove: removePhase,
  } = useFieldArray({ control: form.control, name: 'phases' })

  // 功能更新只保留标题、正文、发布日期、附加信息四块。
  // 用 useWatch 而不是 form.watch：后者在渲染期订阅，每次输入都重复注册。
  const category = useWatch({ control: form.control, name: 'category' })
  const isChangelog = category === 'changelog'

  /* APIDUO:announcement:END */
  useEffect(() => {
    /* APIDUO:announcement:BEGIN */
    // 有未保存草稿时不让外部刷新覆盖：否则其它配置保存或后台重新拉取
    // 都会把正在编辑的内容换回服务器旧值。
    if (checkpoint.dirty) return
    const next = parseStoredAnnouncements(data)
    checkpoint.original = next.announcements
    checkpoint.synthesized = new Set(next.synthesizedIds)
    checkpoint.raw = data
    setAnnouncements(next.announcements)
    /* APIDUO:announcement:END */
  }, [data, checkpoint])

  useEffect(() => {
    setIsEnabled(enabled)
  }, [enabled])

  const handleToggleEnabled = async (checked: boolean) => {
    try {
      await updateOption.mutateAsync({
        key: 'console_setting.announcements_enabled',
        value: checked,
      })
      setIsEnabled(checked)
      /* APIDUO:announcement:BEGIN */
      void queryClient.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
      /* APIDUO:announcement:END */
      toast.success(t('Setting saved'))
    } catch (error) {
      handleServerError(error, t('Failed to update setting'))
    }
  }

  /* APIDUO:screen-display:BEGIN */
  // 32 位 hex：大屏免登录，密钥必须不可猜；用 crypto 而不是 Math.random。
  const handleGenerateScreenKey = async () => {
    const bytes = new Uint8Array(16)
    crypto.getRandomValues(bytes)
    const next = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join(
      ''
    )
    try {
      await updateOption.mutateAsync({
        key: 'console_setting.screen_key',
        value: next,
      })
      setScreenKey(next)
      toast.success(t('Screen key generated'))
    } catch (error) {
      handleServerError(error, t('Failed to update setting'))
    }
  }

  const handleRevokeScreenKey = async () => {
    try {
      await updateOption.mutateAsync({
        key: 'console_setting.screen_key',
        value: '',
      })
      setScreenKey('')
      toast.success(t('Screen key cleared'))
    } catch (error) {
      handleServerError(error, t('Failed to update setting'))
    }
  }

  const screenUrl =
    typeof window !== 'undefined' && screenKey
      ? `${window.location.origin}/display?k=${screenKey}`
      : ''
  /* APIDUO:screen-display:END */

  const handleAdd = () => {
    setEditingAnnouncement(null)
    form.reset({
      /* APIDUO:announcement:BEGIN */
      category: 'announcement',
      title: '',
      content: '',
      publishDate: toLocalRFC3339(new Date()),
      expiresAt: '',
      type: 'default',
      extra: '',
      phases: [],
      placements: DEFAULT_PLACEMENTS,
    })
    setShowDialog(true)
  }

  const handleEdit = (announcement: Announcement) => {
    setEditingAnnouncement(announcement)
    form.reset({
      category: announcement.category || 'announcement',
      title: announcement.title || '',
      content: announcement.content,
      publishDate: announcement.publishDate,
      expiresAt: announcement.expiresAt || '',
      type: announcement.type ?? 'default',
      kind: announcement.kind || undefined,
      extra: announcement.extra || '',
      phases: announcement.phases ?? [],
      placements: announcement.placements ?? DEFAULT_PLACEMENTS,
    })
    setShowDialog(true)
  }

  const handleDelete = (announcement: Announcement) => {
    setEditingAnnouncement(announcement)
    setDeleteTarget('single')
    setShowDeleteDialog(true)
  }

  const handleBatchDelete = () => {
    if (selectedIds.length === 0) {
      toast.error(t('Please select items to delete'))
      return
    }
    setDeleteTarget('batch')
    setShowDeleteDialog(true)
  }

  const confirmDelete = () => {
    if (deleteTarget === 'single' && editingAnnouncement) {
      setAnnouncements((prev) =>
        prev.filter((item) => item.id !== editingAnnouncement.id)
      )
      setSelectedIds((prev) =>
        prev.filter((id) => id !== editingAnnouncement.id)
      )
      markDirty(true)
      toast.success(t('Announcement deleted. Click "Save Settings" to apply.'))
    } else if (deleteTarget === 'batch') {
      setAnnouncements((prev) =>
        prev.filter((item) => !selectedIds.includes(item.id))
      )
      setSelectedIds([])
      markDirty(true)
      toast.success(
        t('{{count}} announcements deleted. Click "Save Settings" to apply.', {
          count: selectedIds.length,
        })
      )
    }
    setShowDeleteDialog(false)
    setEditingAnnouncement(null)
  }

  const handleSubmitForm = (values: AnnouncementFormValues) => {
    // 阶段按时间排序后存，用户不用关心输入顺序；
    // 全空的 desc 不落库，避免渲染时出现一个空的描述行
    const phases = (values.phases ?? [])
      .map((phase) => ({
        at: phase.at,
        title: phase.title.trim(),
        ...(phase.desc?.trim() ? { desc: phase.desc.trim() } : {}),
      }))
      .sort((a, b) => new Date(a.at).getTime() - new Date(b.at).getTime())

    // 功能更新没有级别、没有时效窗口、没有阶段 —— 这几个字段对它是噪音，
    // 留着只会让人填出「带警告级别的 changelog」这种语义错乱
    const changelog = values.category === 'changelog'

    const payload = {
      ...values,
      type: changelog ? undefined : values.type,
      kind: changelog ? values.kind : undefined,
      title: values.title?.trim() || undefined,
      extra: values.extra?.trim() || undefined,
      expiresAt: changelog ? undefined : values.expiresAt || undefined,
      phases: !changelog && phases.length ? phases : undefined,
      placements: changelog ? undefined : values.placements,
    }

    const revised =
      !editingAnnouncement || announcementRevised(editingAnnouncement, payload)
    const stored = {
      ...payload,
      updatedAt: revised
        ? new Date().toISOString()
        : editingAnnouncement.updatedAt,
    }

    if (editingAnnouncement) {
      setAnnouncements((prev) =>
        prev.map((item) =>
          item.id === editingAnnouncement.id ? { ...item, ...stored } : item
        )
      )
      toast.success(t('Announcement updated. Click "Save Settings" to apply.'))
    } else {
      const newId = Math.max(...announcements.map((item) => item.id), 0) + 1
      setAnnouncements((prev) => [...prev, { id: newId, ...stored }])
      toast.success(t('Announcement added. Click "Save Settings" to apply.'))
    }
    markDirty(true)
    setShowDialog(false)
  }

  const handleSaveAll = async () => {
    if (saving || updateOption.isPending) return
    setSaving(true)
    try {
      const refreshReaders = () => {
        for (const key of [
          'console-announcements',
          'announcement-archive',
          'legacy-notice',
        ]) {
          void queryClient.invalidateQueries({ queryKey: [key] })
        }
        void queryClient.invalidateQueries({ queryKey: ['system-options'] })
      }
      const syncFromServer = async () => {
        try {
          const next = normalizeStoredAnnouncements(
            await listAdminAnnouncements()
          )
          checkpoint.original = next.announcements
          checkpoint.synthesized = new Set(next.synthesizedIds)
          setAnnouncements(next.announcements)
        } catch {
          // 已经保存成功；父级 system-options 刷新会带回最新值。
        }
      }
      const plan = planAnnouncementSave(
        checkpoint.original,
        announcements,
        checkpoint.synthesized
      )
      if (plan.kind === 'replace-all') {
        // 旧记录没有 id，单条接口无从定位；整包写回是唯一兼容路径。
        // 必须带读取时的原始值：服务端锁内比对不一致返回 409，避免覆盖并发改动。
        await updateOption.mutateAsync({
          key: 'console_setting.announcements',
          value: JSON.stringify(announcements),
          expected_value: checkpoint.raw,
        })
        markDirty(false)
        refreshReaders()
        await syncFromServer()
        toast.success(t('Announcements saved successfully'))
        return
      }
      let nextOriginal = [...checkpoint.original]
      const nextSynthesized = new Set(checkpoint.synthesized)
      const commitOriginal = () => {
        checkpoint.original = nextOriginal
        checkpoint.synthesized = nextSynthesized
      }
      for (const id of plan.deletes) {
        await deleteAdminAnnouncement(id)
        nextOriginal = nextOriginal.filter((item) => item.id !== id)
        nextSynthesized.delete(id)
        commitOriginal()
      }
      for (const patch of plan.patches) {
        const saved = await patchAdminAnnouncement(patch.id, patch.payload)
        const row = toAnnouncementRow(saved, patch.id)
        nextOriginal = nextOriginal.map((item) =>
          item.id === patch.id ? row : item
        )
        commitOriginal()
      }
      for (const create of plan.creates) {
        const saved = await createAdminAnnouncement(create.payload)
        const row = toAnnouncementRow(saved, create.localId)
        nextOriginal = [...nextOriginal, row]
        commitOriginal()
        setAnnouncements((prev) =>
          prev.map((item) => (item.id === create.localId ? row : item))
        )
      }
      markDirty(false)
      refreshReaders()
      await syncFromServer()
      toast.success(t('Announcements saved successfully'))
    } catch (error) {
      handleServerError(error, t('Failed to save announcements'))
    } finally {
      setSaving(false)
    }
  }

  const toggleSelectAll = (checked: boolean | 'indeterminate') => {
    if (checked === 'indeterminate') return
    setSelectedIds(checked === true ? announcements.map((item) => item.id) : [])
  }

  const toggleSelectOne = (id: number, checked: boolean) => {
    setSelectedIds((prev) =>
      checked ? [...prev, id] : prev.filter((item) => item !== id)
    )
  }

  const sortedAnnouncements = useMemo(() => {
    return announcements.map(editableAnnouncement).sort((a, b) => {
      return (
        new Date(b.publishDate).getTime() - new Date(a.publishDate).getTime()
      )
    })
  }, [announcements])
  /* APIDUO:announcement:END */

  return (
    <SettingsSection title={t('Announcements')}>
      <div className='space-y-4'>
        {/* APIDUO:announcement:BEGIN */}
        {/* APIDUO:screen-display:BEGIN */}
        {/* 大屏是挂在物理空间的一块屏：没人操作、免登录，所以只能用链接里的
            key 授权。这里生成的链接直接投到那块屏的浏览器上即可。 */}
        <div className='bg-muted/40 flex flex-col gap-2 rounded-lg border p-3'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <div className='min-w-0'>
              <p className='text-sm font-medium'>{t('TV display')}</p>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'A full-screen page for a wall display. Only announcements placed on "Big screen" appear there.'
                )}
              </p>
            </div>
            <div className='flex shrink-0 items-center gap-2'>
              <Button
                size='sm'
                variant='outline'
                onClick={handleGenerateScreenKey}
              >
                {screenKey ? t('Regenerate link') : t('Generate link')}
              </Button>
              {screenKey && (
                <Button
                  size='sm'
                  variant='ghost'
                  onClick={handleRevokeScreenKey}
                >
                  {t('Disable')}
                </Button>
              )}
            </div>
          </div>
          {screenUrl ? (
            <code className='bg-background overflow-x-auto rounded border px-2 py-1.5 font-mono text-xs whitespace-nowrap'>
              {screenUrl}
            </code>
          ) : (
            <p className='text-muted-foreground text-xs'>
              {t(
                'No link yet. Generate one and open it on the display device.'
              )}
            </p>
          )}
        </div>
        {/* APIDUO:screen-display:END */}
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div className='flex flex-wrap items-center gap-2'>
            <Button onClick={handleAdd} size='sm'>
              <Plus className='mr-2 h-4 w-4' />
              {t('Add Announcement')}
            </Button>
            <Button
              onClick={handleBatchDelete}
              size='sm'
              variant='destructive'
              disabled={selectedIds.length === 0}
            >
              <Trash2 className='mr-2 h-4 w-4' />
              {t('Delete (')}
              {selectedIds.length})
            </Button>
            <Button
              onClick={handleSaveAll}
              size='sm'
              variant='secondary'
              disabled={!hasChanges || saving || updateOption.isPending}
            >
              <Save className='mr-2 h-4 w-4' />
              {saving || updateOption.isPending
                ? t('Saving...')
                : t('Save Settings')}
            </Button>
          </div>
          <SettingsSwitchField
            /* APIDUO:announcement:BEGIN */
            controlId='announcements-enabled'
            /* APIDUO:announcement:END */
            checked={isEnabled}
            onCheckedChange={handleToggleEnabled}
            label={t('Enabled')}
            className='py-0'
          />
        </div>

        <StaticDataTable
          data={sortedAnnouncements}
          getRowKey={(announcement) => announcement.id}
          emptyContent={t(
            'No announcements yet. Click "Add Announcement" to create one.'
          )}
          columns={[
            {
              id: 'select',
              header: (
                <Checkbox
                  aria-label={t('Select all')}
                  indeterminate={
                    selectedIds.length > 0 &&
                    selectedIds.length < announcements.length
                  }
                  checked={
                    selectedIds.length === announcements.length &&
                    announcements.length > 0
                  }
                  onCheckedChange={toggleSelectAll}
                />
              ),
              className: 'w-12',
              cell: (announcement) => (
                <Checkbox
                  aria-label={announcement.title || announcement.content}
                  checked={selectedIds.includes(announcement.id)}
                  onCheckedChange={(checked) =>
                    toggleSelectOne(announcement.id, checked === true)
                  }
                />
              ),
            },
            {
              id: 'content',
              header: t('Content'),
              cellClassName: 'max-w-xs',
              // 展示位放在正文下面一行：一条公告投到了哪几个出口，
              // 是保存后最需要复核的信息，不该只在编辑弹窗里可见
              cell: (announcement) => (
                <div className='flex flex-col gap-0.5'>
                  <span className='truncate'>{announcement.content}</span>
                  {announcement.category !== 'changelog' && (
                    <span className='text-muted-foreground truncate text-[11px]'>
                      {(announcement.placements ?? DEFAULT_PLACEMENTS)
                        .map(
                          (value) =>
                            placementOptions.find(
                              (option) => option.value === value
                            )?.label ?? value
                        )
                        .map((label) => t(label))
                        .join(' · ')}
                    </span>
                  )}
                </div>
              ),
            },
            {
              id: 'publish-date',
              header: t('Publish Date'),
              cell: (announcement) => (
                <div className='flex flex-col gap-1'>
                  <span className='text-sm font-medium'>
                    {formatTimestampRelative(
                      new Date(announcement.publishDate).getTime(),
                      'milliseconds',
                      locale
                    )}
                  </span>
                  <span className='text-muted-foreground text-xs'>
                    {dayjs(announcement.publishDate).format(
                      'YYYY-MM-DD HH:mm:ss'
                    )}
                  </span>
                </div>
              ),
            },
            {
              id: 'type',
              header: t('Type'),
              cell: (announcement) => {
                const change = announcement.category === 'changelog'
                const type =
                  typeOptions.find(
                    (option) => option.value === announcement.type
                  ) ?? typeOptions[0]
                const kind = kindOptions.find(
                  (option) => option.value === announcement.kind
                )
                return (
                  <StatusBadge
                    label={t(
                      change ? (kind?.label ?? 'Feature update') : type.label
                    )}
                    variant={change ? 'info' : type.badgeVariant}
                    copyable={false}
                  />
                )
              },
            },
            {
              id: 'extra',
              header: t('Extra'),
              cellClassName: 'text-muted-foreground max-w-xs truncate',
              cell: (announcement) => announcement.extra || '-',
            },
            {
              id: 'actions',
              header: t('Actions'),
              cell: (announcement) => (
                <StaticRowActions
                  editLabel={t('Edit')}
                  deleteLabel={t('Delete')}
                  menuLabel={t('Open menu')}
                  onEdit={() => handleEdit(announcement)}
                  onDelete={() => handleDelete(announcement)}
                />
              ),
            },
          ]}
        />
      </div>

      <Dialog
        open={showDialog}
        onOpenChange={setShowDialog}
        title={
          editingAnnouncement ? t('Edit Announcement') : t('Add Announcement')
        }
        description={t(
          'Create or update system announcements for the dashboard'
        )}
        contentClassName='max-w-2xl'
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              onClick={() => setShowDialog(false)}
            >
              {t('Cancel')}
            </Button>
            <Button type='submit' form={ANNOUNCEMENT_FORM_ID}>
              {editingAnnouncement ? t('Update') : t('Add')}
            </Button>
          </>
        }
      >
        <Form {...form}>
          <form
            id={ANNOUNCEMENT_FORM_ID}
            onSubmit={form.handleSubmit(handleSubmitForm)}
            className='space-y-4'
          >
            <FormField
              control={form.control}
              name='category'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Category')}</FormLabel>
                  <FormControl>
                    <ToggleGroup
                      value={[field.value ?? 'announcement']}
                      onValueChange={(values) => {
                        const next = values.find(
                          (value) => value !== (field.value ?? 'announcement')
                        )
                        if (next) field.onChange(next)
                      }}
                      variant='outline'
                      spacing={2}
                      className='grid w-full grid-cols-2 gap-2'
                    >
                      <ToggleGroupItem value='announcement' className='w-full'>
                        {t('Announcement')}
                      </ToggleGroupItem>
                      <ToggleGroupItem value='changelog' className='w-full'>
                        {t('Feature update')}
                      </ToggleGroupItem>
                    </ToggleGroup>
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Announcements stay on the dashboard. Feature updates appear once in a top banner.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            {!isChangelog && (
              <FormField
                control={form.control}
                name='placements'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Placements')}</FormLabel>
                    <div className='grid gap-2 sm:grid-cols-2'>
                      {placementOptions.map((option) => {
                        const checked = (field.value ?? []).includes(
                          option.value
                        )
                        return (
                          <label
                            key={option.value}
                            className='hover:bg-muted/40 flex cursor-pointer items-start gap-2.5 rounded-md border px-3 py-2 transition-colors'
                          >
                            <Checkbox
                              className='mt-0.5'
                              checked={checked}
                              onCheckedChange={(next) => {
                                const current = field.value ?? []
                                field.onChange(
                                  next === true
                                    ? [...current, option.value]
                                    : current.filter(
                                        (value) => value !== option.value
                                      )
                                )
                              }}
                            />
                            <span className='min-w-0'>
                              <span className='block text-sm'>
                                {t(option.label)}
                              </span>
                              <span className='text-muted-foreground block text-xs'>
                                {t(option.hint)}
                              </span>
                            </span>
                          </label>
                        )
                      })}
                    </div>
                    <FormDescription>
                      {t(
                        'One announcement can appear in more than one place. Placements decide which surfaces can see it.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {isChangelog && (
              <FormField
                control={form.control}
                name='kind'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Change type (optional)')}</FormLabel>
                    <Select
                      items={kindOptions.map((option) => ({
                        value: option.value,
                        label: (
                          <div className='flex items-center gap-2'>
                            <div
                              className={`h-3 w-3 rounded-full ${option.color}`}
                            />
                            {t(option.label)}
                          </div>
                        ),
                      }))}
                      onValueChange={(value) =>
                        field.onChange(value === 'none' ? undefined : value)
                      }
                      value={field.value ?? 'none'}
                    >
                      <FormControl>
                        <SelectTrigger>
                          <SelectValue placeholder={t('Select change type')} />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent alignItemWithTrigger={false}>
                        <SelectGroup>
                          {kindOptions.map((option) => (
                            <SelectItem key={option.value} value={option.value}>
                              <div className='flex items-center gap-2'>
                                <div
                                  className={`h-3 w-3 rounded-full ${option.color}`}
                                />
                                {t(option.label)}
                              </div>
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <FormDescription>
                      {t(
                        'Shown as a label on the banner. Leave empty to show no label.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            <FormField
              control={form.control}
              name='title'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Title')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t('Announcement title')}
                      maxLength={60}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Shown as the heading in the dashboard list. Falls back to the content preview when empty.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            {/* APIDUO:announcement:END */}
            <FormField
              control={form.control}
              name='content'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Content')}</FormLabel>
                  <FormControl>
                    <Textarea
                      placeholder={t(
                        'Enter announcement content (supports Markdown/HTML)'
                      )}
                      rows={4}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Maximum 500 characters. Supports Markdown and HTML.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='publishDate'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Publish Date')}</FormLabel>
                  <FormControl>
                    <DateTimePicker
                      value={field.value ? new Date(field.value) : undefined}
                      onChange={
                        (date) =>
                          /* APIDUO:announcement:BEGIN */
                          field.onChange(date ? toLocalRFC3339(date) : '')
                        /* APIDUO:announcement:END */
                      }
                      placeholder={t('Select publish date')}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Date and time when this announcement should be displayed'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            {/* APIDUO:announcement:BEGIN */}
            {!isChangelog && (
              <>
                <FormField
                  control={form.control}
                  name='expiresAt'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('End time (Optional)')}</FormLabel>
                      <FormControl>
                        <DateTimePicker
                          value={
                            field.value ? new Date(field.value) : undefined
                          }
                          onChange={(date) =>
                            field.onChange(date ? toLocalRFC3339(date) : '')
                          }
                          placeholder={t('Keep showing until cleared')}
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Announcement stops appearing after this time. Leave empty to keep it visible.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='type'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Type')}</FormLabel>
                      <Select
                        items={typeOptions.map((option) => ({
                          value: option.value,
                          label: (
                            <div className='flex items-center gap-2'>
                              <div
                                className={`h-3 w-3 rounded-full ${option.color}`}
                              />
                              {t(option.label)}
                            </div>
                          ),
                        }))}
                        onValueChange={field.onChange}
                        value={field.value}
                      >
                        <FormControl>
                          <SelectTrigger>
                            <SelectValue
                              placeholder={t('Select announcement type')}
                            />
                          </SelectTrigger>
                        </FormControl>
                        <SelectContent alignItemWithTrigger={false}>
                          <SelectGroup>
                            {typeOptions.map((option) => (
                              <SelectItem
                                key={option.value}
                                value={option.value}
                              >
                                <div className='flex items-center gap-2'>
                                  <div
                                    className={`h-3 w-3 rounded-full ${option.color}`}
                                  />
                                  {t(option.label)}
                                </div>
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </>
            )}
            {/* APIDUO:announcement:END */}
            <FormField
              control={form.control}
              name='extra'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Extra Notes (Optional)')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t('Additional information')}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Optional supplementary information (max 100 characters)'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            {/* APIDUO:announcement:BEGIN */}

            <div className={cn('space-y-2', isChangelog && 'hidden')}>
              <div className='flex items-center justify-between gap-2'>
                <FormLabel>
                  {t('Timeline')}
                  {phaseFields.length > 0 && (
                    <span className='text-muted-foreground ml-1.5 text-xs font-normal'>
                      {phaseFields.length}/8
                    </span>
                  )}
                </FormLabel>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={phaseFields.length >= 8}
                  onClick={() =>
                    appendPhase({
                      at: toLocalRFC3339(new Date()),
                      title: '',
                      desc: '',
                    })
                  }
                >
                  <Plus className='mr-1 h-3.5 w-3.5' />
                  {t('Add phase')}
                </Button>
              </div>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Optional. Shown as a vertical timeline on the dashboard, saved in time order.'
                )}
              </p>
              {phaseFields.length > 0 && (
                <div className='max-h-72 space-y-2 overflow-y-auto pr-1'>
                  {phaseFields.map((field, index) => (
                    <PhaseRow
                      key={field.id}
                      index={index}
                      onRemove={() => removePhase(index)}
                    />
                  ))}
                </div>
              )}
              {form.formState.errors.phases?.message && (
                <p className='text-destructive text-xs'>
                  {t(form.formState.errors.phases.message)}
                </p>
              )}
            </div>
            {/* APIDUO:announcement:END */}
          </form>
        </Form>
      </Dialog>

      <AlertDialog open={showDeleteDialog} onOpenChange={setShowDeleteDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('Are you sure?')}</AlertDialogTitle>
            <AlertDialogDescription>
              {deleteTarget === 'single'
                ? t('This announcement will be removed from the list.')
                : t('{{count}} announcements will be removed from the list.', {
                    count: selectedIds.length,
                  })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
            <AlertDialogAction variant='destructive' onClick={confirmDelete}>
              {t('Delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsSection>
  )
}
/* APIDUO:announcement:BEGIN */

/**
 * 一行阶段。单独抽出来是因为日期要用 useWatch 取值 ——
 * 在 map 回调里调 form.watch 既会拿到 undefined 类型，也会重复订阅。
 */
function PhaseRow({
  index,
  onRemove,
}: {
  index: number
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const { control, register, setValue, formState } =
    useFormContext<AnnouncementFormValues>()
  const at = useWatch({ control, name: `phases.${index}.at` })
  const error =
    formState.errors.phases?.[index]?.title?.message ??
    formState.errors.phases?.[index]?.at?.message ??
    formState.errors.phases?.[index]?.desc?.message

  return (
    <div className='bg-muted/30 space-y-2 rounded-lg border p-2.5'>
      <div className='flex items-center gap-2'>
        <DateTimePicker
          className='w-72 shrink-0'
          value={at ? new Date(at) : undefined}
          onChange={(date) =>
            setValue(`phases.${index}.at`, date ? toLocalRFC3339(date) : '', {
              shouldValidate: true,
            })
          }
          placeholder={t('Phase time')}
        />
        <Input
          placeholder={t('Phase title')}
          {...register(`phases.${index}.title`)}
        />
        <Button
          type='button'
          size='icon'
          variant='ghost'
          className='shrink-0'
          aria-label={t('Remove phase')}
          onClick={onRemove}
        >
          <Trash2 className='h-4 w-4' />
        </Button>
      </div>
      <Input
        placeholder={t('Phase description (optional)')}
        {...register(`phases.${index}.desc`)}
      />
      {error && <p className='text-destructive text-xs'>{t(error)}</p>}
    </div>
  )
}
/* APIDUO:announcement:END */
/* APIDUO:legacy-unmarked:END */
