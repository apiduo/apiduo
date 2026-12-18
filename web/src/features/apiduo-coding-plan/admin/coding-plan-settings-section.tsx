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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, Plus, RotateCcw, Save, X } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { useSystemConfig } from '@/hooks/use-system-config'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, parseQuotaFromDollars } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorSources } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  CODING_PLAN_ADMIN_QUERY_KEY,
  CODING_PLAN_READINESS_QUERY_KEY,
  getCodingPlanReadiness,
  createCodingPlanDraft,
  getCodingPlanAdminConfig,
  updateCodingPlanAdmin,
  updateCodingPlanSettings,
} from '../api'
import {
  CODING_PLAN_CURRENCY_MAX_RATE,
  CODING_PLAN_CURRENCY_MAX_SYMBOL_LENGTH,
  DEFAULT_CODING_PLAN_CURRENCY,
  type CodingPlanCurrencyMode,
  type CodingPlanCurrencySetting,
} from '../lib/currency'
import {
  DURATION_UNITS,
  FALLBACK_PROTOCOL_OPTIONS,
  MAX_MODEL_PREFIX_LENGTH,
  MAX_MODEL_PREFIXES,
  MAX_RESET_LIMIT,
  MAX_RPM_LIMIT,
  WINDOW_UNITS,
  buildUpdatePayload,
  draftFromPlan,
  draftLongWindowSeconds,
  draftShortWindowSeconds,
  modelCoveredByPrefixes,
  parseModelPrefixes,
  serializeDraft,
  validateCodingPlanDraft,
  type CodingPlanDraft,
} from '../lib/draft'
import { formatCodingWindowDuration, formatPlanPrice } from '../lib/format'
import type {
  CodingPlanAdminPayload,
  CodingPlanSiteBranding,
  CodingPlanView,
} from '../types'

/** Stable empty list so memo dependencies do not change on every render. */
const NO_PLANS: CodingPlanView[] = []
const NO_MODEL_OPTIONS: string[] = []

/** 单次最多渲染的可选模型数：目录很大时避免一次铺满 DOM，仍可通过搜索缩小范围。 */
const MAX_VISIBLE_MODEL_OPTIONS = 60

/** 展示币种提交体：只带当前模式有效的字段，便于脏检查与后端规范化对齐。 */
function currencyPayload(
  value: CodingPlanCurrencySetting
): CodingPlanCurrencySetting {
  if (value.mode === 'USD') return { mode: 'USD' }
  if (value.mode === 'CNY') {
    const rate = Number(value.rate)
    return Number.isFinite(rate) && rate > 0
      ? { mode: 'CNY', rate }
      : { mode: 'CNY' }
  }
  if (value.mode === 'CUSTOM') {
    return {
      mode: 'CUSTOM',
      symbol: (value.symbol ?? '').trim(),
      rate: Number.isFinite(Number(value.rate)) ? Number(value.rate) : 0,
    }
  }
  return { mode: 'inherit' }
}

function currencySignature(value: CodingPlanCurrencySetting): string {
  return JSON.stringify(currencyPayload(value))
}

function NumberField(props: {
  id: string
  label: string
  value: number
  min: number
  max?: number
  quotaField?: string
  onChange: (value: number) => void
}) {
  return (
    <div className='space-y-1.5'>
      <Label htmlFor={props.id}>{props.label}</Label>
      <Input
        id={props.id}
        type='number'
        min={props.min}
        max={props.max}
        step='any'
        value={props.value}
        onChange={(event) => props.onChange(Number(event.target.value))}
      />
      {props.quotaField && (
        <QuotaPreview field={props.quotaField} value={props.value} />
      )}
    </div>
  )
}

function WindowDurationField(props: {
  idPrefix: string
  label: string
  value: number
  unit: string
  onChange: (value: number, unit: string) => void
}) {
  const { t } = useTranslation()
  const valueId = `${props.idPrefix}-value`
  return (
    <div className='space-y-1.5'>
      <Label htmlFor={valueId}>{props.label}</Label>
      <div className='flex gap-2'>
        <Input
          id={valueId}
          type='number'
          min={1}
          step='any'
          value={props.value}
          onChange={(event) =>
            props.onChange(Number(event.target.value), props.unit)
          }
        />
        <NativeSelect
          aria-label={`${props.label} unit`}
          value={props.unit}
          onChange={(event) => props.onChange(props.value, event.target.value)}
        >
          {WINDOW_UNITS.map((unit) => (
            <NativeSelectOption key={unit} value={unit}>
              {t(`${unit}s`)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>
    </div>
  )
}

type PlanDraftEntry = {
  baseline: CodingPlanView
  value: CodingPlanDraft
  conflict?: boolean
}

export function CodingPlanSettingsSection() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { copyToClipboard } = useCopyToClipboard()
  const { currency: siteCurrency } = useSystemConfig()
  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
    queryFn: getCodingPlanAdminConfig,
  })

  const plans = data?.plans ?? NO_PLANS
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [createOpen, setCreateOpen] = useState(false)
  const [newPlanTitle, setNewPlanTitle] = useState('')
  const [displayNameDraft, setDisplayNameDraft] = useState<string | null>(null)
  const [currencyDraft, setCurrencyDraft] =
    useState<CodingPlanCurrencySetting | null>(null)
  const [brandingDraft, setBrandingDraft] =
    useState<CodingPlanSiteBranding | null>(null)
  const [modelSearch, setModelSearch] = useState('')
  const [commonText, setCommonText] = useState<string | null>(null)
  const [commonModelSearch, setCommonModelSearch] = useState('')
  const activePlan = useMemo(
    () => plans.find((plan) => plan.id === selectedId) ?? plans[0] ?? null,
    [plans, selectedId]
  )

  const savedDraft = useMemo(
    () => (activePlan ? draftFromPlan(activePlan) : null),
    [activePlan]
  )
  const [drafts, setDrafts] = useState<
    Record<number, PlanDraftEntry | undefined>
  >({})
  const [confirmation, setConfirmation] = useState<{
    title: string
    impacts: string[]
    submit: () => void
  } | null>(null)
  const [reloading, setReloading] = useState(false)
  const saveMutation = useMutation({
    mutationFn: (submitted: PlanDraftEntry) =>
      updateCodingPlanAdmin(submitted.baseline.id, {
        ...buildUpdatePayload(submitted.value),
        coding_version: submitted.baseline.coding_version,
      }),
    onSuccess: (saved: CodingPlanView, submitted) => {
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current
            ? {
                ...current,
                plans: current.plans.map((plan) =>
                  plan.id === saved.id ? saved : plan
                ),
              }
            : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setDrafts((current) => {
        const latest = current[saved.id]
        if (!latest || latest === submitted) {
          return { ...current, [saved.id]: undefined }
        }
        const edits = Object.fromEntries(
          Object.entries(latest.value).filter(
            ([field, value]) =>
              value !== submitted.value[field as keyof CodingPlanDraft]
          )
        )
        return {
          ...current,
          [saved.id]: {
            baseline: saved,
            value: { ...draftFromPlan(saved), ...edits },
          },
        }
      })
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_READINESS_QUERY_KEY,
      })
      toast.success(t('Coding Plan settings saved'))
    },
    onError: (error, submitted) => {
      if (
        getServerErrorSources(error).some(
          (source) => source.code === 'coding_plan_version_conflict'
        )
      ) {
        const id = submitted.baseline.id
        setDrafts((current) => ({
          ...current,
          [id]: { ...(current[id] ?? submitted), conflict: true },
        }))
        return
      }
      handleServerError(error, t('Failed to update setting'))
    },
  })

  const savingActivePlan =
    saveMutation.isPending &&
    saveMutation.variables?.baseline.id === activePlan?.id
  const entry = activePlan ? drafts[activePlan.id] : undefined
  const dirty =
    !!entry &&
    serializeDraft(entry.value) !==
      serializeDraft(draftFromPlan(entry.baseline))
  const versionChanged =
    !!entry &&
    !!activePlan &&
    (entry.baseline.updated_at !== activePlan.updated_at ||
      entry.baseline.coding_version !== activePlan.coding_version)
  const draft =
    entry && (savingActivePlan || dirty || entry.conflict || !versionChanged)
      ? entry.value
      : savedDraft
  const stale =
    (dirty || entry?.conflict) &&
    !!entry &&
    !!activePlan &&
    (entry.conflict ||
      entry.baseline.updated_at !== activePlan.updated_at ||
      entry.baseline.coding_version !== activePlan.coding_version)
  const unsavedPlanIds = Object.entries(drafts).flatMap(([id, item]) =>
    item &&
    (item.conflict ||
      serializeDraft(item.value) !==
        serializeDraft(draftFromPlan(item.baseline)))
      ? [Number(id)]
      : []
  )
  const savedCommonPrefixes = data?.common_model_prefixes ?? NO_MODEL_OPTIONS
  const commonValue = commonText ?? savedCommonPrefixes.join('\n')
  const commonPrefixes = parseModelPrefixes(commonValue)
  const commonDirty =
    JSON.stringify(commonPrefixes) !== JSON.stringify(savedCommonPrefixes)
  let commonError = ''
  if (commonPrefixes.includes('*')) {
    commonError = t('Model prefix "*" would allow every model')
  } else if (commonPrefixes.length > MAX_MODEL_PREFIXES) {
    commonError = t('At most 200 model prefixes are allowed')
  } else if (
    commonPrefixes.some(
      (prefix) => [...prefix].length > MAX_MODEL_PREFIX_LENGTH
    )
  ) {
    commonError = t('Model prefix must be 128 characters or fewer')
  }
  const hasCommonModels = savedCommonPrefixes.length > 0
  const errors = draft
    ? validateCodingPlanDraft(draft, { hasCommonModels })
    : []
  const blocked = errors.length > 0

  const protocolOptions = useMemo(() => {
    const base =
      data?.protocol_options && data.protocol_options.length > 0
        ? data.protocol_options
        : FALLBACK_PROTOCOL_OPTIONS
    const extras = (draft?.protocols ?? []).filter(
      (protocol) => !base.includes(protocol)
    )
    return [...base, ...extras]
  }, [data?.protocol_options, draft?.protocols])

  const modelOptions = data?.model_options ?? NO_MODEL_OPTIONS
  const activePrefixes = draft ? parseModelPrefixes(draft.prefixesText) : []
  // 本套餐实际生效的白名单 = 通用模型 ∪ 本套餐额外前缀；额外前缀仍存在
  // coding_model_prefixes 列里（购买时与通用模型合并后快照进订阅）。
  const effectivePrefixes = [
    ...new Set([...savedCommonPrefixes, ...activePrefixes]),
  ]
  const matchedModels = modelOptions.filter((name) =>
    modelCoveredByPrefixes(effectivePrefixes, name)
  )
  const commonMatchedModels = modelOptions.filter((name) =>
    modelCoveredByPrefixes(savedCommonPrefixes, name)
  )
  const normalizedCommonModelSearch = commonModelSearch.trim().toLowerCase()
  const addableCommonModels = modelOptions
    .filter((name) => !modelCoveredByPrefixes(commonPrefixes, name))
    .filter(
      (name) =>
        !normalizedCommonModelSearch ||
        name.toLowerCase().includes(normalizedCommonModelSearch)
    )
    .slice(0, MAX_VISIBLE_MODEL_OPTIONS)
  const normalizedModelSearch = modelSearch.trim().toLowerCase()
  const addableModels = modelOptions
    .filter((name) => !modelCoveredByPrefixes(effectivePrefixes, name))
    .filter(
      (name) =>
        !normalizedModelSearch ||
        name.toLowerCase().includes(normalizedModelSearch)
    )
    .slice(0, MAX_VISIBLE_MODEL_OPTIONS)

  const savedDisplayName = data?.display_name ?? 'Token Plan'
  const displayNameValue = displayNameDraft ?? savedDisplayName
  const displayNameDirty =
    displayNameDraft !== null &&
    displayNameValue.trim() !== savedDisplayName.trim()
  let displayNameError = ''
  if (!displayNameValue.trim()) {
    displayNameError = t('Display name cannot be empty')
  } else if ([...displayNameValue.trim()].length > 40) {
    displayNameError = t('Display name must be 40 characters or fewer')
  }

  const savedBranding = data?.site_branding ?? { site_name: '', logo: '' }
  const brandingValue = brandingDraft ?? savedBranding
  const brandingDirty =
    JSON.stringify({
      site_name: brandingValue.site_name.trim(),
      logo: brandingValue.logo.trim(),
    }) !==
    JSON.stringify({
      site_name: savedBranding.site_name.trim(),
      logo: savedBranding.logo.trim(),
    })
  let brandingError = ''
  if ([...brandingValue.site_name.trim()].length > 40) {
    brandingError = t('Site name must be 40 characters or fewer')
  } else {
    const logo = brandingValue.logo.trim()
    const logoValid =
      logo === '' ||
      (logo.length <= 1024 &&
        (/^https?:\/\//.test(logo) ||
          (logo.startsWith('/') && !logo.startsWith('//'))))
    if (!logoValid) {
      brandingError = t('Logo URL must be an http(s) URL or start with /')
    }
  }

  const savedCurrency = data?.display_currency ?? DEFAULT_CODING_PLAN_CURRENCY
  const currencyValue = currencyDraft ?? savedCurrency
  const currencyDirty =
    currencySignature(currencyValue) !== currencySignature(savedCurrency)
  let currencyError = ''
  if (currencyValue.mode === 'CNY') {
    const rate = Number(currencyValue.rate ?? 0)
    if (
      !Number.isFinite(rate) ||
      rate < 0 ||
      rate > CODING_PLAN_CURRENCY_MAX_RATE
    ) {
      currencyError = t(
        'Display currency exchange rate must be between 0 and 1000000'
      )
    }
  } else if (currencyValue.mode === 'CUSTOM') {
    const symbol = (currencyValue.symbol ?? '').trim()
    const rate = Number(currencyValue.rate ?? 0)
    if (!symbol) {
      currencyError = t('Custom currency symbol cannot be empty')
    } else if ([...symbol].length > CODING_PLAN_CURRENCY_MAX_SYMBOL_LENGTH) {
      currencyError = t('Custom currency symbol must be 8 characters or fewer')
    } else if (!Number.isFinite(rate) || rate <= 0) {
      currencyError = t('Custom currency exchange rate must be greater than 0')
    } else if (rate > CODING_PLAN_CURRENCY_MAX_RATE) {
      currencyError = t(
        'Display currency exchange rate must be between 0 and 1000000'
      )
    }
  }

  const hasUnsavedChanges =
    unsavedPlanIds.length > 0 ||
    displayNameDirty ||
    brandingDirty ||
    currencyDirty
  useEffect(() => {
    if (!hasUnsavedChanges) return
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault()
      event.returnValue = true
    }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [hasUnsavedChanges])

  const patchCurrency = (patch: Partial<CodingPlanCurrencySetting>) => {
    setCurrencyDraft({ ...currencyValue, ...patch })
  }

  const switchMutation = useMutation({
    mutationFn: (enabled: boolean) => updateCodingPlanSettings({ enabled }),
    onSuccess: (result) => {
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current
            ? {
                ...current,
                enabled: result.enabled,
                display_name: result.display_name,
              }
            : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_READINESS_QUERY_KEY,
      })
      toast.success(t('Coding Plan switch updated'))
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })

  const displayNameMutation = useMutation({
    mutationFn: (name: string) =>
      updateCodingPlanSettings({ display_name: name }),
    onSuccess: (result) => {
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current
            ? {
                ...current,
                enabled: result.enabled,
                display_name: result.display_name,
              }
            : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setDisplayNameDraft(null)
      toast.success(t('Display name saved'))
    },
    onError: (error) =>
      handleServerError(error, t('Failed to save display name')),
  })

  const commonModelsMutation = useMutation({
    mutationFn: (values: string[]) =>
      updateCodingPlanSettings({ common_model_prefixes: values }),
    onSuccess: (result, values) => {
      const saved = result.common_model_prefixes ?? values
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current
            ? {
                ...current,
                common_model_prefixes: saved,
                common_models: (current.model_options ?? []).filter((name) =>
                  modelCoveredByPrefixes(saved, name)
                ),
              }
            : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setCommonText(null)
      setCommonModelSearch('')
      toast.success(t('Common models saved'))
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })

  const currencyMutation = useMutation({
    mutationFn: (value: CodingPlanCurrencySetting) =>
      updateCodingPlanSettings({ display_currency: currencyPayload(value) }),
    onSuccess: (result, value) => {
      const saved = result.display_currency ?? currencyPayload(value)
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current ? { ...current, display_currency: saved } : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setCurrencyDraft(null)
      toast.success(t('Display currency saved'))
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })

  const brandingMutation = useMutation({
    mutationFn: (value: CodingPlanSiteBranding) =>
      updateCodingPlanSettings({ site_branding: value }),
    onSuccess: (result, value) => {
      const saved = result.site_branding ?? value
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) => (current ? { ...current, site_branding: saved } : current)
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setBrandingDraft(null)
      toast.success(t('Branding saved'))
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })

  const createMutation = useMutation({
    mutationFn: (title: string) => createCodingPlanDraft({ title }),
    onSuccess: (created: CodingPlanView) => {
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current ? { ...current, plans: [created, ...current.plans] } : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setSelectedId(created.id)
      setCreateOpen(false)
      setNewPlanTitle('')
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_READINESS_QUERY_KEY,
      })
      toast.success(t('Coding Plan draft created'))
    },
    onError: (error) => handleServerError(error, t('Failed to create plan')),
  })

  const patchDraft = (patch: Partial<CodingPlanDraft>) => {
    if (!activePlan || !draft) return
    const id = activePlan.id
    setDrafts((current) => {
      const previous = current[id]
      const baseline =
        !savingActivePlan && versionChanged && !dirty && !entry?.conflict
          ? activePlan
          : (previous?.baseline ?? activePlan)
      const value = { ...draft, ...patch }
      return {
        ...current,
        [id]: { baseline, value, conflict: previous?.conflict },
      }
    })
  }

  const addModelPrefix = (prefix: string) => {
    if (!draft) return
    const next = parseModelPrefixes(`${draft.prefixesText}\n${prefix}`)
    patchDraft({ prefixesText: next.join('\n') })
  }

  const removeModelPrefix = (prefix: string) => {
    if (!draft) return
    patchDraft({
      prefixesText: parseModelPrefixes(draft.prefixesText)
        .filter((item) => item !== prefix)
        .join('\n'),
    })
  }

  const handleSave = () => {
    if (!entry || !dirty || blocked || stale || saveMutation.isPending) return
    const { baseline, value } = entry
    const impacts = []
    if (baseline.enabled && !value.enabled) {
      impacts.push(t('This plan will go off sale.'))
    }
    if (baseline.coding_enabled && !value.codingEnabled) {
      impacts.push(
        t(
          'Disabling Coding takes this plan off sale and restores wallet fallback.'
        )
      )
    }
    if (impacts.length === 0) {
      saveMutation.mutate(entry)
      return
    }
    impacts.push(t('Existing subscriptions keep their purchase-time snapshot.'))
    setConfirmation({
      title: `#${baseline.id} ${baseline.title}`,
      impacts,
      submit: () => saveMutation.mutate(entry),
    })
  }

  if (isLoading) {
    return (
      <div className='text-muted-foreground flex min-h-40 items-center justify-center text-sm'>
        {t('Loading...')}
      </div>
    )
  }

  if (isError && !data) {
    return (
      <div className='flex min-h-40 flex-col items-center justify-center gap-3 text-sm'>
        <span className='text-muted-foreground'>
          {t('Failed to load settings')}
        </span>
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={() => void refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }

  return (
    <div className='flex flex-col gap-6'>
      <CodingPlanReadinessCard />
      <ConfirmDialog
        open={confirmation !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmation(null)
        }}
        title={confirmation?.title}
        desc={
          <ul className='list-disc space-y-1 ps-5'>
            {confirmation?.impacts.map((impact) => (
              <li key={impact}>{impact}</li>
            ))}
          </ul>
        }
        destructive
        handleConfirm={() => {
          confirmation?.submit()
          setConfirmation(null)
        }}
      />
      <section className='flex flex-col gap-3'>
        <div className='flex items-start justify-between gap-4 rounded-xl border p-4'>
          <div className='space-y-1'>
            <Label
              htmlFor='coding-plan-switch'
              className='text-sm font-semibold'
            >
              {t('Enable Coding Plan')}
            </Label>
            <p className='text-muted-foreground text-xs'>
              {t(
                'When off, Coding Plan entry points stay closed and subscription pre-consume behaves exactly as before.'
              )}
            </p>
          </div>
          <Switch
            id='coding-plan-switch'
            checked={data?.enabled ?? false}
            onCheckedChange={(checked) => {
              if (checked) {
                switchMutation.mutate(true)
                return
              }
              setConfirmation({
                title: t('Disable Coding Plan globally'),
                impacts: [
                  t(
                    'Coding Plan entry points will close and ordinary subscription pre-consume will resume.'
                  ),
                  t(
                    'Existing subscriptions keep their purchase-time snapshot.'
                  ),
                ],
                submit: () => switchMutation.mutate(false),
              })
            }}
            disabled={switchMutation.isPending}
          />
        </div>
        <div className='flex flex-col gap-3 rounded-xl border p-4'>
          <div className='space-y-1'>
            <Label
              htmlFor='coding-plan-display-name'
              className='text-sm font-semibold'
            >
              {t('Display name')}
            </Label>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Shown in the sidebar, wallet card and console instead of Coding Plan.'
              )}
            </p>
          </div>
          <div className='flex flex-wrap items-start gap-2'>
            <div className='min-w-56 flex-1 space-y-1'>
              <Input
                id='coding-plan-display-name'
                value={displayNameValue}
                aria-invalid={Boolean(displayNameError)}
                onChange={(event) => setDisplayNameDraft(event.target.value)}
              />
              {displayNameDirty && displayNameError ? (
                <p className='text-destructive text-xs'>{displayNameError}</p>
              ) : null}
            </div>
            <Button
              type='button'
              size='sm'
              onClick={() => displayNameMutation.mutate(displayNameValue)}
              disabled={
                !displayNameDirty ||
                Boolean(displayNameError) ||
                displayNameMutation.isPending
              }
            >
              {displayNameMutation.isPending ? t('Saving...') : t('Save')}
            </Button>
          </div>
        </div>
        <div className='flex flex-col gap-3 rounded-xl border p-4'>
          <div className='space-y-1'>
            <Label
              htmlFor='coding-plan-common-prefixes'
              className='text-sm font-semibold'
            >
              {t('Common models')}
            </Label>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Included in every plan. Higher-tier plans only need to configure extra models.'
              )}
            </p>
          </div>
          {commonPrefixes.length > 0 ? (
            <div className='flex flex-wrap gap-1.5'>
              {commonPrefixes.map((prefix) => (
                <span
                  key={prefix}
                  className='bg-muted inline-flex max-w-full items-center gap-1 rounded-md px-2 py-0.5 font-mono text-xs'
                >
                  <Button
                    type='button'
                    variant='ghost'
                    title={t('Click to copy')}
                    aria-label={t('Copy {{name}}', { name: prefix })}
                    onClick={() => copyToClipboard(prefix)}
                    className='h-auto min-w-0 p-0 font-mono text-xs hover:underline'
                  >
                    <span className='truncate'>{prefix}</span>
                  </Button>
                  <button
                    type='button'
                    aria-label={t('Remove {{name}}', { name: prefix })}
                    className='text-muted-foreground hover:text-foreground shrink-0'
                    onClick={() =>
                      setCommonText(
                        commonPrefixes
                          .filter((item) => item !== prefix)
                          .join('\n')
                      )
                    }
                  >
                    <X className='size-3' />
                  </button>
                </span>
              ))}
            </div>
          ) : null}
          <Textarea
            id='coding-plan-common-prefixes'
            rows={3}
            spellCheck={false}
            className='font-mono text-xs'
            value={commonValue}
            onChange={(event) => setCommonText(event.target.value)}
          />
          <p className='text-muted-foreground text-xs'>
            {t(
              'One prefix per line. A trailing * means prefix match; without * the name must match exactly. Matching is case-insensitive. Up to {{count}} entries, {{length}} characters each.',
              {
                count: MAX_MODEL_PREFIXES,
                length: MAX_MODEL_PREFIX_LENGTH,
              }
            )}
          </p>
          {commonError ? (
            <p className='text-destructive text-xs'>{commonError}</p>
          ) : null}
          {modelOptions.length > 0 ? (
            <div className='space-y-2 rounded-lg border p-3'>
              <div className='space-y-0.5'>
                <Label
                  htmlFor='coding-plan-common-model-search'
                  className='text-sm'
                >
                  {t('Add common models')}
                </Label>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Search the site model catalog to add exact model names to the common allowlist.'
                  )}
                </p>
              </div>
              <Input
                id='coding-plan-common-model-search'
                type='search'
                placeholder={t('Search models')}
                value={commonModelSearch}
                onChange={(event) => setCommonModelSearch(event.target.value)}
              />
              {normalizedCommonModelSearch ? (
                <div className='flex max-h-32 flex-wrap gap-1.5 overflow-y-auto'>
                  {addableCommonModels.length > 0 ? (
                    addableCommonModels.map((name) => (
                      <Button
                        key={name}
                        type='button'
                        variant='outline'
                        size='sm'
                        aria-label={t('Add {{name}} to common models', {
                          name,
                        })}
                        className='h-auto px-2 py-0.5 font-mono text-xs'
                        onClick={() => {
                          setCommonText([...commonPrefixes, name].join('\n'))
                          setCommonModelSearch('')
                        }}
                      >
                        <span className='truncate'>{name}</span>
                      </Button>
                    ))
                  ) : (
                    <span className='text-muted-foreground text-xs'>
                      {t('No models left to add.')}
                    </span>
                  )}
                </div>
              ) : null}
              {commonMatchedModels.length > 0 ? (
                <div className='flex flex-wrap items-center gap-1.5'>
                  <span className='text-muted-foreground w-full text-xs'>
                    {t('Common models')} ({commonMatchedModels.length})
                  </span>
                  {commonMatchedModels.map((name) => (
                    <span
                      key={name}
                      className='bg-primary/10 text-primary rounded-md px-2 py-0.5 font-mono text-xs'
                    >
                      {name}
                    </span>
                  ))}
                </div>
              ) : null}
            </div>
          ) : null}
          <Button
            type='button'
            size='sm'
            className='self-start'
            disabled={
              !commonDirty ||
              Boolean(commonError) ||
              commonModelsMutation.isPending
            }
            onClick={() => commonModelsMutation.mutate(commonPrefixes)}
          >
            {commonModelsMutation.isPending
              ? t('Saving...')
              : t('Save common models')}
          </Button>
        </div>
        <div className='flex flex-col gap-3 rounded-xl border p-4'>
          <div className='space-y-1'>
            <Label
              htmlFor='coding-plan-currency-mode'
              className='text-sm font-semibold'
            >
              {t('Standalone page display currency')}
            </Label>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Only changes prices and quotas displayed on the Token Plan landing page and console. Actual charges stay unchanged.'
              )}
            </p>
          </div>
          <div className='flex flex-wrap items-start gap-3'>
            <div className='w-56 space-y-1.5'>
              <NativeSelect
                id='coding-plan-currency-mode'
                value={currencyValue.mode}
                onChange={(event) =>
                  patchCurrency({
                    mode: event.target.value as CodingPlanCurrencyMode,
                  })
                }
              >
                <NativeSelectOption value='inherit'>
                  {t('Follow site setting')}
                </NativeSelectOption>
                <NativeSelectOption value='USD'>USD ($)</NativeSelectOption>
                <NativeSelectOption value='CNY'>CNY (¥)</NativeSelectOption>
                <NativeSelectOption value='CUSTOM'>
                  {t('Custom Currency')}
                </NativeSelectOption>
              </NativeSelect>
            </div>
            {currencyValue.mode === 'CUSTOM' ? (
              <>
                <div className='w-40 space-y-1.5'>
                  <Label htmlFor='coding-plan-currency-symbol'>
                    {t('Currency symbol')}
                  </Label>
                  <Input
                    id='coding-plan-currency-symbol'
                    maxLength={CODING_PLAN_CURRENCY_MAX_SYMBOL_LENGTH}
                    placeholder='HK$'
                    value={currencyValue.symbol ?? ''}
                    onChange={(event) =>
                      patchCurrency({ symbol: event.target.value })
                    }
                  />
                </div>
                <div className='w-44 space-y-1.5'>
                  <Label htmlFor='coding-plan-currency-rate'>
                    {t('Exchange rate (1 USD = ?)')}
                  </Label>
                  <Input
                    id='coding-plan-currency-rate'
                    type='number'
                    min={0}
                    step='0.01'
                    value={currencyValue.rate ?? ''}
                    onChange={(event) =>
                      patchCurrency({ rate: Number(event.target.value) })
                    }
                  />
                </div>
              </>
            ) : null}
            {currencyValue.mode === 'CNY' ? (
              <div className='w-56 space-y-1.5'>
                <Label htmlFor='coding-plan-currency-rate'>
                  {t('Exchange rate (1 USD = ?)')}
                </Label>
                <Input
                  id='coding-plan-currency-rate'
                  type='number'
                  min={0}
                  step='0.01'
                  placeholder={String(siteCurrency?.usdExchangeRate ?? 7.3)}
                  value={currencyValue.rate ?? ''}
                  onChange={(event) =>
                    patchCurrency({ rate: Number(event.target.value) })
                  }
                />
                <p className='text-muted-foreground text-xs'>
                  {t('Leave 0 to use the site USD exchange rate.')}
                </p>
              </div>
            ) : null}
            <div className='flex items-center gap-2 self-end'>
              <Button
                type='button'
                size='sm'
                onClick={() => currencyMutation.mutate(currencyValue)}
                disabled={
                  !currencyDirty ||
                  Boolean(currencyError) ||
                  currencyMutation.isPending
                }
              >
                {currencyMutation.isPending
                  ? t('Saving...')
                  : t('Save currency')}
              </Button>
            </div>
          </div>
          {currencyError ? (
            <p className='text-destructive text-xs'>{currencyError}</p>
          ) : null}
        </div>
        <div className='flex flex-col gap-3 rounded-xl border p-4'>
          <div className='space-y-1'>
            <Label className='text-sm font-semibold'>
              {t('Standalone site branding')}
            </Label>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Shown only on the standalone Token Plan surface. Leave empty to inherit the main site branding.'
              )}
            </p>
          </div>
          <div className='grid gap-3 sm:grid-cols-2'>
            <div>
              <Label htmlFor='coding-plan-site-name'>{t('Site name')}</Label>
              <Input
                id='coding-plan-site-name'
                maxLength={40}
                value={brandingValue.site_name}
                onChange={(e) =>
                  setBrandingDraft({
                    ...brandingValue,
                    site_name: e.target.value,
                  })
                }
              />
            </div>
            <div>
              <Label htmlFor='coding-plan-logo'>{t('Logo URL')}</Label>
              <Input
                id='coding-plan-logo'
                placeholder='https://cdn.example.com/logo.png'
                value={brandingValue.logo}
                onChange={(e) =>
                  setBrandingDraft({ ...brandingValue, logo: e.target.value })
                }
              />
            </div>
          </div>
          {brandingError ? (
            <p className='text-destructive text-xs'>{brandingError}</p>
          ) : null}
          <Button
            type='button'
            size='sm'
            className='self-start'
            disabled={
              !brandingDirty ||
              Boolean(brandingError) ||
              brandingMutation.isPending
            }
            onClick={() =>
              brandingMutation.mutate({
                site_name: brandingValue.site_name.trim(),
                logo: brandingValue.logo.trim(),
              })
            }
          >
            {brandingMutation.isPending ? t('Saving...') : t('Save branding')}
          </Button>
        </div>
        <div className='flex flex-wrap items-start justify-between gap-3'>
          <p className='text-muted-foreground max-w-prose text-sm'>
            {t(
              'Configure subscription plans as Coding Plans: protocol allowlist, model allowlist, short and long quota windows, concurrency slots, request rate limit and token limit. Saving only affects new purchases; existing subscriptions keep the snapshot taken at purchase time.'
            )}
          </p>
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={() => setCreateOpen(true)}
          >
            <Plus className='mr-1.5 size-3.5' />
            {t('New plan')}
          </Button>
        </div>
      </section>

      {plans.length === 0 ? (
        <p className='text-muted-foreground text-sm'>
          {t(
            'No subscription plans yet. Create one here to start configuring a Coding Plan.'
          )}
        </p>
      ) : (
        <div className='grid items-start gap-4 lg:grid-cols-[220px_minmax(0,1fr)]'>
          <nav
            className='flex flex-col gap-1 rounded-xl border p-2'
            aria-label={t('Plans')}
          >
            {plans.map((plan) => {
              const active = activePlan?.id === plan.id
              return (
                <button
                  key={plan.id}
                  type='button'
                  onClick={() => setSelectedId(plan.id)}
                  aria-current={active ? 'true' : undefined}
                  className={cn(
                    'flex flex-col gap-1 rounded-lg px-3 py-2 text-left text-sm transition-colors',
                    active
                      ? 'bg-primary/10 text-primary font-medium'
                      : 'hover:bg-muted/60'
                  )}
                >
                  <span className='font-medium'>
                    #{plan.id} {plan.title}
                  </span>
                  <PlanStatus plan={plan} />
                  {unsavedPlanIds.includes(plan.id) && (
                    <Badge variant='outline'>{t('Unsaved draft')}</Badge>
                  )}
                  <span className='text-muted-foreground text-xs font-normal'>
                    {formatPlanPrice(plan.price_amount)}
                  </span>
                </button>
              )
            })}
          </nav>

          {activePlan && draft ? (
            <article className='flex flex-col gap-5 rounded-xl border p-4'>
              <header className='flex flex-wrap items-center justify-between gap-2'>
                <div>
                  <h3 className='text-base font-semibold'>
                    #{activePlan.id} {activePlan.title}
                  </h3>
                  <p className='text-muted-foreground text-xs'>
                    <PlanStatus plan={activePlan} />
                    {t('Version')}: {activePlan.coding_version || '—'}
                  </p>
                </div>
                <span className='text-muted-foreground text-xs'>
                  {t(
                    'Existing subscriptions keep their purchase-time snapshot.'
                  )}
                </span>
              </header>
              {stale && (
                <div className='bg-muted flex flex-wrap items-center gap-2 rounded-lg p-3 text-sm'>
                  <p role='alert'>
                    {t(
                      'Coding Plan was modified by another request. Reload and review before saving.'
                    )}
                  </p>
                  <Button
                    variant='outline'
                    size='sm'
                    disabled={reloading || saveMutation.isPending}
                    onClick={async () => {
                      setReloading(true)
                      try {
                        await refetch({ throwOnError: true })
                        setDrafts((current) =>
                          current[activePlan.id] === entry
                            ? { ...current, [activePlan.id]: undefined }
                            : current
                        )
                        void queryClient.invalidateQueries({
                          queryKey: CODING_PLAN_READINESS_QUERY_KEY,
                        })
                      } catch (error) {
                        handleServerError(error, t('Failed to load settings'))
                      } finally {
                        setReloading(false)
                      }
                    }}
                  >
                    {t('Reload plan')}
                  </Button>
                </div>
              )}

              <div className='grid gap-4 sm:grid-cols-3'>
                <div className='space-y-1.5'>
                  <Label htmlFor='coding-plan-duration-unit'>
                    {t('Subscription duration')}
                  </Label>
                  <NativeSelect
                    id='coding-plan-duration-unit'
                    value={draft.durationUnit}
                    onChange={(event) =>
                      patchDraft({ durationUnit: event.target.value })
                    }
                  >
                    {DURATION_UNITS.map((unit) => (
                      <NativeSelectOption key={unit} value={unit}>
                        {unit === 'custom' ? t('Custom') : t(`${unit}s`)}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </div>
                {draft.durationUnit === 'custom' ? (
                  <NumberField
                    id='coding-plan-custom-seconds'
                    label={t('Custom (seconds)')}
                    value={draft.customSeconds}
                    min={0}
                    onChange={(value) => patchDraft({ customSeconds: value })}
                  />
                ) : (
                  <NumberField
                    id='coding-plan-duration-value'
                    label={t('Duration')}
                    value={draft.durationValue}
                    min={0}
                    onChange={(value) => patchDraft({ durationValue: value })}
                  />
                )}
              </div>

              <div className='grid gap-4 sm:grid-cols-3'>
                <div className='space-y-1.5'>
                  <Label htmlFor='coding-plan-title'>{t('Title')}</Label>
                  <Input
                    id='coding-plan-title'
                    value={draft.title}
                    onChange={(event) =>
                      patchDraft({ title: event.target.value })
                    }
                  />
                </div>
                <div className='space-y-1.5'>
                  <Label htmlFor='coding-plan-price'>
                    {t('Purchase price')} ({activePlan.currency})
                  </Label>
                  <Input
                    id='coding-plan-price'
                    type='number'
                    min={0}
                    max={9999}
                    step='0.01'
                    value={draft.priceAmount}
                    onChange={(event) =>
                      patchDraft({ priceAmount: Number(event.target.value) })
                    }
                  />
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'price_amount is stored as USD. Balance payment deducts price_amount × QuotaPerUnit. Epay uses price_amount directly. Stripe, Creem and Waffo use their product IDs and prices do not sync automatically.'
                    )}
                    {(draft.stripePriceId.trim() ||
                      draft.creemProductId.trim() ||
                      draft.waffoPancakeProductId.trim()) && (
                      <>
                        {' '}
                        {t(
                          'Verify the price in the payment provider dashboard.'
                        )}
                      </>
                    )}
                  </p>
                </div>
                <div className='space-y-1.5'>
                  <Label htmlFor='coding-plan-total'>
                    {t('Monthly quota')}
                  </Label>
                  <Input
                    id='coding-plan-total'
                    type='number'
                    min={0}
                    step='any'
                    value={draft.totalAmount}
                    onChange={(event) =>
                      patchDraft({ totalAmount: Number(event.target.value) })
                    }
                  />
                  <QuotaPreview
                    field='total_amount'
                    value={draft.totalAmount}
                  />
                </div>
              </div>

              <p className='text-muted-foreground -mt-1 text-xs'>
                {t(
                  'Quota fields use the display currency and are converted to internal quota units on save.'
                )}
              </p>

              <div className='bg-muted/40 flex items-center justify-between gap-4 rounded-lg px-3 py-2'>
                <div className='space-y-0.5'>
                  <Label htmlFor='coding-plan-enabled' className='text-sm'>
                    {t('Enable Coding Plan for this plan')}
                  </Label>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Wallet overflow is always disabled for Coding Plan: requests stop when quota is exhausted instead of falling back to wallet balance.'
                    )}
                  </p>
                </div>
                <Switch
                  id='coding-plan-enabled'
                  checked={draft.codingEnabled}
                  onCheckedChange={(checked) =>
                    patchDraft(
                      checked
                        ? { codingEnabled: true }
                        : { codingEnabled: false, enabled: false }
                    )
                  }
                />
              </div>

              <div className='space-y-4 rounded-lg border p-3'>
                <div className='grid gap-4 sm:grid-cols-3'>
                  <div className='space-y-1.5'>
                    <Label htmlFor='coding-plan-subtitle'>
                      {t('Subtitle')}
                    </Label>
                    <Input
                      id='coding-plan-subtitle'
                      value={draft.subtitle}
                      onChange={(event) =>
                        patchDraft({ subtitle: event.target.value })
                      }
                    />
                  </div>
                  <NumberField
                    id='coding-plan-sort-order'
                    label={t('Sort order')}
                    value={draft.sortOrder}
                    min={0}
                    onChange={(value) => patchDraft({ sortOrder: value })}
                  />
                  <NumberField
                    id='coding-plan-max-purchase'
                    label={t('Max purchases per user')}
                    value={draft.maxPurchasePerUser}
                    min={0}
                    onChange={(value) =>
                      patchDraft({ maxPurchasePerUser: value })
                    }
                  />
                </div>
                <p className='text-muted-foreground text-xs'>
                  {t('0 means unlimited')}
                </p>
                <div className='grid gap-3 sm:grid-cols-2'>
                  <div className='flex items-center justify-between gap-4'>
                    <div className='space-y-0.5'>
                      <Label
                        htmlFor='coding-plan-allow-balance-pay'
                        className='text-sm'
                      >
                        {t('Allow balance payment')}
                      </Label>
                    </div>
                    <Switch
                      id='coding-plan-allow-balance-pay'
                      checked={draft.allowBalancePay}
                      onCheckedChange={(checked) =>
                        patchDraft({ allowBalancePay: Boolean(checked) })
                      }
                    />
                  </div>
                  <div className='flex items-center justify-between gap-4'>
                    <div className='space-y-0.5'>
                      <Label htmlFor='coding-plan-on-sale' className='text-sm'>
                        {t('On sale')}
                      </Label>
                    </div>
                    <Switch
                      id='coding-plan-on-sale'
                      checked={draft.enabled}
                      onCheckedChange={(checked) =>
                        patchDraft({ enabled: Boolean(checked) })
                      }
                    />
                  </div>
                </div>
                <div className='grid gap-4 sm:grid-cols-3'>
                  <div className='space-y-1.5'>
                    <Label htmlFor='coding-plan-stripe-price-id'>
                      {t('Stripe price ID')}
                    </Label>
                    <Input
                      id='coding-plan-stripe-price-id'
                      value={draft.stripePriceId}
                      onChange={(event) =>
                        patchDraft({ stripePriceId: event.target.value })
                      }
                    />
                  </div>
                  <div className='space-y-1.5'>
                    <Label htmlFor='coding-plan-creem-product-id'>
                      {t('Creem product ID')}
                    </Label>
                    <Input
                      id='coding-plan-creem-product-id'
                      value={draft.creemProductId}
                      onChange={(event) =>
                        patchDraft({ creemProductId: event.target.value })
                      }
                    />
                  </div>
                  <div className='space-y-1.5'>
                    <Label htmlFor='coding-plan-waffo-product-id'>
                      {t('Waffo Pancake product ID')}
                    </Label>
                    <Input
                      id='coding-plan-waffo-product-id'
                      value={draft.waffoPancakeProductId}
                      onChange={(event) =>
                        patchDraft({
                          waffoPancakeProductId: event.target.value,
                        })
                      }
                    />
                  </div>
                </div>
              </div>

              <div className='space-y-2'>
                <Label>{t('Protocol allowlist')}</Label>
                <div className='flex flex-wrap gap-4'>
                  {protocolOptions.map((protocol) => {
                    const checked = draft.protocols.includes(protocol)
                    return (
                      <label
                        key={protocol}
                        className='flex items-center gap-2 text-sm'
                      >
                        <Checkbox
                          checked={checked}
                          onCheckedChange={(nextChecked) => {
                            const next = nextChecked
                              ? [...draft.protocols, protocol]
                              : draft.protocols.filter(
                                  (item) => item !== protocol
                                )
                            patchDraft({
                              protocols: protocolOptions.filter((item) =>
                                next.includes(item)
                              ),
                            })
                          }}
                        />
                        <span className='font-mono text-xs'>{protocol}</span>
                      </label>
                    )
                  })}
                </div>
              </div>

              <div className='space-y-2'>
                <Label htmlFor='coding-plan-prefixes'>
                  {t('Model prefix allowlist')}
                </Label>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Common models apply to every plan. Add extra prefixes here to extend this plan.'
                  )}
                </p>
                <div className='flex flex-wrap gap-2'>
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={!matchedModels.length}
                    onClick={() => copyToClipboard(matchedModels.join('\n'))}
                  >
                    {t('Copy all models')}
                  </Button>
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={!activePrefixes.length}
                    onClick={() => copyToClipboard(activePrefixes.join('\n'))}
                  >
                    {t('Copy all prefixes')}
                  </Button>
                  <Button
                    type='button'
                    variant='ghost'
                    className='text-destructive'
                    size='sm'
                    disabled={!activePrefixes.length}
                    onClick={() => patchDraft({ prefixesText: '' })}
                  >
                    {t('Clear all prefixes')}
                  </Button>
                </div>
                {activePrefixes.length > 0 ? (
                  <div className='flex flex-wrap gap-1.5'>
                    {activePrefixes.map((prefix) => (
                      <span
                        key={prefix}
                        className='bg-muted inline-flex max-w-full items-center gap-1 rounded-md px-2 py-0.5 font-mono text-xs'
                      >
                        <Button
                          type='button'
                          variant='ghost'
                          title={t('Click to copy')}
                          aria-label={t('Copy {{name}}', { name: prefix })}
                          onClick={() => copyToClipboard(prefix)}
                          className='h-auto min-w-0 p-0 font-mono text-xs hover:underline'
                        >
                          <span className='truncate'>{prefix}</span>
                        </Button>
                        <button
                          type='button'
                          aria-label={t('Remove {{name}}', { name: prefix })}
                          className='text-muted-foreground hover:text-foreground shrink-0'
                          onClick={() => removeModelPrefix(prefix)}
                        >
                          <X className='size-3' />
                        </button>
                      </span>
                    ))}
                  </div>
                ) : null}
                <Textarea
                  id='coding-plan-prefixes'
                  rows={7}
                  spellCheck={false}
                  className='font-mono text-xs'
                  value={draft.prefixesText}
                  onChange={(event) =>
                    patchDraft({ prefixesText: event.target.value })
                  }
                />
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'One prefix per line. A trailing * means prefix match; without * the name must match exactly. Matching is case-insensitive. Up to {{count}} entries, {{length}} characters each.',
                    {
                      count: MAX_MODEL_PREFIXES,
                      length: MAX_MODEL_PREFIX_LENGTH,
                    }
                  )}
                </p>
                {modelOptions.length > 0 ? (
                  <div className='space-y-2 rounded-lg border p-3'>
                    <div className='space-y-0.5'>
                      <Label className='text-sm'>
                        {t('Models included in this plan')} (
                        {matchedModels.length})
                      </Label>
                      <p className='text-muted-foreground text-xs'>
                        {t(
                          'Matched from the site model catalog. Requests can only use models that match this allowlist.'
                        )}
                      </p>
                    </div>
                    {matchedModels.length > 0 ? (
                      <div className='flex flex-wrap gap-1.5'>
                        {matchedModels.map((name) => (
                          <Button
                            key={name}
                            type='button'
                            variant='ghost'
                            title={t('Click to copy')}
                            aria-label={t('Copy {{name}}', { name })}
                            onClick={() => copyToClipboard(name)}
                            className={cn(
                              'h-auto max-w-full rounded-md px-2 py-0.5 font-mono text-xs',
                              modelCoveredByPrefixes(savedCommonPrefixes, name)
                                ? 'bg-muted text-muted-foreground hover:bg-muted/80'
                                : 'bg-primary/10 text-primary hover:bg-primary/20'
                            )}
                          >
                            <span className='truncate'>{name}</span>
                          </Button>
                        ))}
                      </div>
                    ) : (
                      <p className='text-muted-foreground text-xs'>
                        {t('No catalog model matches the current allowlist.')}
                      </p>
                    )}
                  </div>
                ) : null}
                {modelOptions.length > 0 ? (
                  <div className='space-y-2 rounded-lg border p-3'>
                    <div className='space-y-0.5'>
                      <Label
                        htmlFor='coding-plan-model-search'
                        className='text-sm'
                      >
                        {t('Available models')}
                      </Label>
                      <p className='text-muted-foreground text-xs'>
                        {t(
                          'Pick from the site model catalog to add exact model names to the allowlist.'
                        )}
                      </p>
                    </div>
                    <Input
                      id='coding-plan-model-search'
                      type='search'
                      placeholder={t('Search models')}
                      value={modelSearch}
                      onChange={(event) => setModelSearch(event.target.value)}
                    />
                    <div className='flex max-h-40 flex-wrap gap-1.5 overflow-y-auto'>
                      {addableModels.map((name) => (
                        <span
                          key={name}
                          className='bg-background inline-flex max-w-full rounded-md border'
                        >
                          <Button
                            variant='ghost'
                            type='button'
                            className='h-auto min-w-0 px-2 py-0.5 font-mono text-xs'
                            onClick={() => addModelPrefix(name)}
                          >
                            <span className='truncate'>{name}</span>
                          </Button>
                          <Button
                            type='button'
                            variant='ghost'
                            title={t('Click to copy')}
                            aria-label={t('Copy {{name}}', { name })}
                            onClick={() => copyToClipboard(name)}
                            className='size-6 shrink-0'
                          >
                            <Copy className='size-3' />
                          </Button>
                        </span>
                      ))}
                      {addableModels.length === 0 ? (
                        <span className='text-muted-foreground text-xs'>
                          {t('No models left to add.')}
                        </span>
                      ) : null}
                    </div>
                  </div>
                ) : null}
              </div>

              <div className='grid gap-4 sm:grid-cols-2 xl:grid-cols-4'>
                <WindowDurationField
                  idPrefix='coding-plan-short-window'
                  label={t('Short window duration')}
                  value={draft.shortWindowValue}
                  unit={draft.shortWindowUnit}
                  onChange={(value, unit) =>
                    patchDraft({
                      shortWindowValue: value,
                      shortWindowUnit: unit,
                    })
                  }
                />
                <WindowDurationField
                  idPrefix='coding-plan-long-window'
                  label={t('Long window duration')}
                  value={draft.longWindowValue}
                  unit={draft.longWindowUnit}
                  onChange={(value, unit) =>
                    patchDraft({ longWindowValue: value, longWindowUnit: unit })
                  }
                />
                <NumberField
                  id='coding-plan-window-5h'
                  quotaField='coding_window_5h_quota'
                  label={`${t('Short window quota')} (${formatCodingWindowDuration(draftShortWindowSeconds(draft), t)})`}
                  value={draft.window5hQuota}
                  min={0}
                  onChange={(value) => patchDraft({ window5hQuota: value })}
                />
                <NumberField
                  id='coding-plan-window-week'
                  quotaField='coding_window_week_quota'
                  label={`${t('Long window quota')} (${formatCodingWindowDuration(draftLongWindowSeconds(draft), t)})`}
                  value={draft.windowWeekQuota}
                  min={0}
                  onChange={(value) => patchDraft({ windowWeekQuota: value })}
                />
              </div>
              {parseQuotaFromDollars(draft.window5hQuota) > 0 &&
                parseQuotaFromDollars(draft.window5hQuota) ===
                  parseQuotaFromDollars(draft.windowWeekQuota) && (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'No separate short window limit. The long window, total quota and other limits still apply.'
                    )}
                  </p>
                )}

              <div className='grid gap-4 sm:grid-cols-2 xl:grid-cols-4'>
                <NumberField
                  id='coding-plan-concurrency'
                  label={t('Concurrency limit')}
                  value={draft.concurrencyLimit}
                  min={0}
                  onChange={(value) => patchDraft({ concurrencyLimit: value })}
                />
                <NumberField
                  id='coding-plan-token-limit'
                  label={t('Token limit')}
                  value={draft.tokenLimit}
                  min={0}
                  onChange={(value) => patchDraft({ tokenLimit: value })}
                />
                <NumberField
                  id='coding-plan-rpm-limit'
                  label={t('Rate limit (per minute)')}
                  value={draft.rpmLimit}
                  min={0}
                  max={MAX_RPM_LIMIT}
                  onChange={(value) => patchDraft({ rpmLimit: value })}
                />
                <NumberField
                  id='coding-plan-reset-limit'
                  label={t('Included resets')}
                  value={draft.resetLimit}
                  min={0}
                  max={MAX_RESET_LIMIT}
                  onChange={(value) => patchDraft({ resetLimit: value })}
                />
              </div>
              <p className='text-muted-foreground -mt-2 text-xs'>
                {t(
                  'Window resets included with each purchase. Admins can also grant extra reset credits to a subscription. Rate limit is a sliding 60-second request cap per subscription; 0 means unlimited.'
                )}
              </p>

              {errors.length > 0 && (
                <ul className='text-destructive space-y-0.5 text-xs'>
                  {errors.map((key) => (
                    <li key={key}>· {t(key)}</li>
                  ))}
                </ul>
              )}

              <div className='flex flex-wrap items-center gap-2 border-t pt-4'>
                <Button
                  type='button'
                  size='sm'
                  onClick={handleSave}
                  disabled={
                    !dirty || blocked || stale || saveMutation.isPending
                  }
                >
                  <Save className='mr-1.5 size-3.5' />
                  {saveMutation.isPending ? t('Saving...') : t('Save Changes')}
                </Button>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  onClick={() =>
                    setDrafts((current) => ({
                      ...current,
                      [activePlan.id]: undefined,
                    }))
                  }
                  disabled={!dirty || saveMutation.isPending}
                >
                  <RotateCcw className='mr-1.5 size-3.5' />
                  {t('Reset')}
                </Button>
                {dirty && (
                  <span className='text-muted-foreground text-xs'>
                    {t('Unsaved changes')}
                  </span>
                )}
              </div>
            </article>
          ) : null}
        </div>
      )}

      <Dialog
        open={createOpen}
        onOpenChange={(open) => {
          setCreateOpen(open)
          if (!open) setNewPlanTitle('')
        }}
        title={t('New plan')}
        description={t(
          'Create a draft plan first, then configure Coding settings and put it on sale.'
        )}
        contentClassName='sm:max-w-md'
        footer={
          <>
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => setCreateOpen(false)}
              disabled={createMutation.isPending}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              size='sm'
              onClick={() => createMutation.mutate(newPlanTitle)}
              disabled={
                createMutation.isPending || newPlanTitle.trim().length === 0
              }
            >
              {createMutation.isPending ? t('Saving...') : t('Create draft')}
            </Button>
          </>
        }
      >
        <div className='space-y-1.5'>
          <Label htmlFor='coding-plan-new-title'>{t('Plan title')}</Label>
          <Input
            id='coding-plan-new-title'
            value={newPlanTitle}
            placeholder={t('e.g. Pro')}
            onChange={(event) => setNewPlanTitle(event.target.value)}
          />
        </div>
      </Dialog>
    </div>
  )
}

function PlanStatus(props: { plan: CodingPlanView }) {
  const { t } = useTranslation()
  return (
    <span className='block text-xs'>
      {props.plan.enabled ? t('On sale') : t('Off sale')}
      {' · '}
      {props.plan.coding_enabled ? t('Coding enabled') : t('Coding disabled')}
    </span>
  )
}

function QuotaPreview(props: { field: string; value: number }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <p className='text-muted-foreground text-xs'>
      {t('Raw quota')}{' '}
      <code>
        {props.field} ={' '}
        {formatNumber(parseQuotaFromDollars(props.value), locale)}
      </code>
    </p>
  )
}

function CodingPlanReadinessCard() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const query = useQuery({
    queryKey: CODING_PLAN_READINESS_QUERY_KEY,
    queryFn: getCodingPlanReadiness,
    meta: { errorToast: false },
  })
  const issueLabels = new Map([
    ['payment_compliance_unconfirmed', t('Payment compliance is unconfirmed.')],
    ['coding_plan_disabled', t('Coding Plan is disabled globally.')],
    ['redis_disabled', t('Redis is disabled.')],
    ['group_ratio_missing', t('The coding group ratio is missing.')],
    ['no_on_sale_plans', t('No Coding Plans are on sale.')],
    ['no_coding_channels', t('No Coding channels are configured.')],
  ])
  const readiness = query.data
  return (
    <section className='space-y-2 rounded-xl border p-4 text-sm'>
      <div className='flex flex-wrap items-center gap-2'>
        <h3 className='font-semibold'>{t('Configuration readiness')}</h3>
        {readiness && !query.isError && (
          <Badge variant={readiness.ready ? 'default' : 'secondary'}>
            {readiness.ready ? t('Ready for sale') : t('Not ready')}
          </Badge>
        )}
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Checks configuration only and skips live payment, Redis connectivity and model probes.'
        )}
      </p>
      {query.isError && (
        <div className='flex items-center gap-2'>
          <span>{t('Failed to load readiness')}</span>
          <Button
            size='sm'
            variant='outline'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            {t('Retry')}
          </Button>
        </div>
      )}
      {query.isPending && <p>{t('Loading...')}</p>}
      {readiness && !query.isError && (
        <>
          <div className='flex flex-wrap gap-x-4'>
            <span>
              {t('On-sale plans')}{' '}
              {formatNumber(readiness.checks.on_sale_plans, locale)}
            </span>
            <span>
              {t('Coding channels')}{' '}
              {formatNumber(readiness.checks.coding_channels, locale)}
            </span>
          </div>
          {readiness.issues.length > 0 && (
            <ul className='list-disc space-y-1 ps-5'>
              {readiness.issues.map((issue) => (
                <li key={issue}>{issueLabels.get(issue) ?? issue}</li>
              ))}
            </ul>
          )}
          {readiness.issues.includes('payment_compliance_unconfirmed') && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'An administrator must confirm payment compliance in a browser session. PATs cannot confirm it.'
              )}
            </p>
          )}
        </>
      )}
    </section>
  )
}
