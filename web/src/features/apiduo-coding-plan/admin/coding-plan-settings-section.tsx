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
import { Plus, RotateCcw, Save, Trash2 } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { useSystemConfig } from '@/hooks/use-system-config'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, parseQuotaFromDollars } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorSources } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  CODING_PLAN_ADMIN_QUERY_KEY,
  CODING_PLAN_READINESS_QUERY_KEY,
  getCodingPlanReadiness,
  createCodingPlanDraft,
  deleteCodingPlan,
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
  MAX_MODEL_PREFIX_LENGTH,
  MAX_MODEL_PREFIXES,
  WINDOW_UNITS,
  buildUpdatePayload,
  draftFromPlan,
  draftLongWindowSeconds,
  draftShortWindowSeconds,
  modelCoveredByPrefixes,
  parseModelPrefixes,
  serializeDraft,
  validateCodingPlanDraftFields,
  draftNumber,
  parseDraftNumber,
  type CodingPlanDraftField,
  type CodingPlanDraft,
} from '../lib/draft'
import { formatCodingWindowDuration, formatPlanPrice } from '../lib/format'
import { invalidateCodingPlanReaderQueries } from '../lib/invalidate-readers'
import {
  effectiveModelOrder,
  parseModelOrder,
  validateModelOrder,
} from '../lib/model-order'
import { mergeModelPrefixes, resolveModelScope } from '../lib/model-scope'
import {
  EMPTY_WORKBUDDY_LINK_TEMPLATE,
  WORKBUDDY_DEEPLINK_PROMPT_TEMPLATE,
  WORKBUDDY_DEEPLINK_URL_TEMPLATE,
  normalizeWorkBuddyLinkTemplate,
  validateWorkBuddyLinkTemplate,
  type WorkBuddyLinkTemplate,
} from '../lib/workbuddy-deeplink'
import type {
  CodingPlanAdminPayload,
  CodingPlanSettingsUpdatePayload,
  CodingPlanSiteBranding,
  CodingPlanView,
} from '../types'
import { CodingPlanInviteSettingsSection } from './coding-plan-invite-settings-section'
import { CodingPlanSubscriptionOpsSection } from './coding-plan-subscription-ops-section'
import { ModelScopeEditor } from './model-scope-editor'

/** Stable empty list so memo dependencies do not change on every render. */
const NO_PLANS: CodingPlanView[] = []
const NO_MODEL_OPTIONS: string[] = []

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

function FieldErrors({ errors, id }: { errors?: string[]; id?: string }) {
  if (!errors?.length) return null
  return (
    <div id={id} className='space-y-0.5'>
      {errors.map((message) => (
        <p key={message} role='alert' className='text-destructive text-xs'>
          {message}
        </p>
      ))}
    </div>
  )
}

function NumberField(props: {
  id: string
  label: string
  value: string
  errors?: string[]
  invalid?: boolean
  describedBy?: string
  quotaField?: string
  onChange: (value: string) => void
}) {
  const errorId = `${props.id}-error`
  const describedBy =
    [props.errors?.length ? errorId : null, props.describedBy]
      .filter(Boolean)
      .join(' ') || undefined
  return (
    <div className='space-y-1.5'>
      <Label htmlFor={props.id}>{props.label}</Label>
      <Input
        id={props.id}
        type='text'
        inputMode={props.quotaField ? 'decimal' : 'numeric'}
        aria-invalid={props.invalid || !!props.errors?.length}
        aria-describedby={describedBy}
        value={props.value}
        onChange={(event) => props.onChange(event.target.value)}
      />
      {props.quotaField && (
        <QuotaPreview field={props.quotaField} value={props.value} />
      )}
      <FieldErrors id={errorId} errors={props.errors} />
    </div>
  )
}

function WindowDurationField(props: {
  idPrefix: string
  label: string
  value: string
  unit: string
  errors?: string[]
  unitErrors?: string[]
  invalid?: boolean
  describedBy?: string
  onChange: (value: string, unit: string) => void
}) {
  const { t } = useTranslation()
  const valueId = `${props.idPrefix}-value`
  const errorId = `${valueId}-error`
  const unitErrorId = `${valueId}-unit-error`
  const describedBy =
    [props.errors?.length ? errorId : null, props.describedBy]
      .filter(Boolean)
      .join(' ') || undefined
  return (
    <div className='space-y-1.5'>
      <Label htmlFor={valueId}>{props.label}</Label>
      <div className='flex gap-2'>
        <Input
          id={valueId}
          type='text'
          inputMode='numeric'
          aria-invalid={props.invalid || !!props.errors?.length}
          aria-describedby={describedBy}
          value={props.value}
          onChange={(event) => props.onChange(event.target.value, props.unit)}
        />
        <NativeSelect
          aria-invalid={!!props.unitErrors?.length}
          aria-describedby={props.unitErrors?.length ? unitErrorId : undefined}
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
      <FieldErrors id={errorId} errors={props.errors} />
      <FieldErrors id={unitErrorId} errors={props.unitErrors} />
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
  const [workbuddyDraft, setWorkbuddyDraft] =
    useState<WorkBuddyLinkTemplate | null>(null)
  const [modelSearch, setModelSearch] = useState('')
  const [commonText, setCommonText] = useState<string | null>(null)
  const [commonModelSearch, setCommonModelSearch] = useState('')
  const [modelOrderText, setModelOrderText] = useState<string | null>(null)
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
    confirmText?: string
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
      invalidateCodingPlanReaderQueries(queryClient)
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

  const deleteMutation = useMutation({
    mutationFn: (id: number) => deleteCodingPlan(id),
    onSuccess: (_result, id) => {
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current
            ? {
                ...current,
                plans: current.plans.filter((plan) => plan.id !== id),
              }
            : current
      )
      setDrafts((current) => {
        const next = { ...current }
        delete next[id]
        return next
      })
      setSelectedId((current) => (current === id ? null : current))
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_READINESS_QUERY_KEY,
      })
      toast.success(t('Coding Plan deleted'))
      invalidateCodingPlanReaderQueries(queryClient)
    },
    onError: (error) => handleServerError(error, t('Failed to delete plan')),
  })

  const deletingActivePlan =
    deleteMutation.isPending && deleteMutation.variables === activePlan?.id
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
  } else {
    // 保存通用模型会影响每个 Coding 套餐的生效白名单：空列表会把「只靠通用模型」
    // 的套餐变成 0 条前缀，合并后超过上限也会让套餐保存/购买校验失败。
    for (const plan of plans) {
      if (!plan.coding_enabled) continue
      const mergedCount = mergeModelPrefixes(
        commonPrefixes,
        parseModelPrefixes((plan.coding_model_prefixes ?? []).join('\n'))
      ).length
      if (mergedCount === 0) {
        commonError = t(
          'At least one common model is required while a plan has no extra models'
        )
        break
      }
      if (mergedCount > MAX_MODEL_PREFIXES) {
        commonError = t(
          'Common and extra model prefixes cannot exceed 200 in total'
        )
        break
      }
    }
  }
  const hasCommonModels = savedCommonPrefixes.length > 0
  const issues = draft
    ? validateCodingPlanDraftFields(draft, {
        hasCommonModels,
        commonPrefixes: savedCommonPrefixes,
      })
    : []
  const blocked = issues.length > 0
  const fieldErrors = (field: CodingPlanDraftField) =>
    issues.filter((issue) => issue.field === field).map((issue) => t(issue.key))
  const windowDurationErrors = (
    field: 'shortWindowDuration' | 'longWindowDuration',
    forUnit: boolean
  ) =>
    issues
      .filter(
        (issue) =>
          issue.field === field &&
          (issue.key === 'Invalid window duration unit') === forUnit
      )
      .map((issue) => t(issue.key))
  const invalid = (field: CodingPlanDraftField) =>
    issues.some((issue) => issue.field === field)

  const modelOptions = data?.model_options ?? NO_MODEL_OPTIONS
  const savedModelOrder = data?.model_order ?? NO_MODEL_OPTIONS
  const modelOrderValue = modelOrderText ?? savedModelOrder.join('\n')
  const modelOrderNames = parseModelOrder(modelOrderValue)
  const modelOrderDirty =
    JSON.stringify(modelOrderNames) !== JSON.stringify(savedModelOrder)
  const modelOrderError = validateModelOrder(modelOrderNames) ?? ''
  const savedEffectiveOrder = effectiveModelOrder(modelOptions, savedModelOrder)
  const previewModelOrder = modelOrderDirty
    ? effectiveModelOrder(modelOptions, modelOrderNames)
    : savedEffectiveOrder
  const activePrefixes = draft ? parseModelPrefixes(draft.prefixesText) : []
  // 本套餐实际生效的白名单 = 通用模型 ∪ 本套餐额外前缀；额外前缀仍存在
  // coding_model_prefixes 列里（购买时与通用模型合并后快照进订阅）。
  const effectivePrefixes = mergeModelPrefixes(
    savedCommonPrefixes,
    activePrefixes
  )
  const { matched: matchedModels } = resolveModelScope(
    modelOptions,
    effectivePrefixes
  )
  const { matched: commonMatchedModels } = resolveModelScope(
    modelOptions,
    commonPrefixes
  )
  const savedCommonCount = resolveModelScope(modelOptions, savedCommonPrefixes)
    .matched.length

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

  const savedWorkbuddy = normalizeWorkBuddyLinkTemplate(data?.workbuddy_link)
  const workbuddyValue = workbuddyDraft ?? savedWorkbuddy
  const {
    template: workbuddyTemplate,
    urlError,
    promptError,
  } = validateWorkBuddyLinkTemplate(workbuddyValue)
  const workbuddyDirty =
    workbuddyTemplate.url_template !== savedWorkbuddy.url_template ||
    workbuddyTemplate.prompt_template !== savedWorkbuddy.prompt_template
  const usingWorkbuddyDefaults =
    !savedWorkbuddy.url_template && !savedWorkbuddy.prompt_template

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
    workbuddyDirty ||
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
      invalidateCodingPlanReaderQueries(queryClient)
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })

  const jobMutation = useMutation({
    mutationFn: (changes: CodingPlanSettingsUpdatePayload) =>
      updateCodingPlanSettings(changes),
    onSuccess: (result) => {
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current
            ? {
                ...current,
                ledger_audit_enabled:
                  result.ledger_audit_enabled ?? current.ledger_audit_enabled,
              }
            : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      toast.success(t('Setting saved'))
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })
  const pendingJobs = jobMutation.isPending ? jobMutation.variables : undefined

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
      invalidateCodingPlanReaderQueries(queryClient)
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
      invalidateCodingPlanReaderQueries(queryClient)
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })

  const modelOrderMutation = useMutation({
    mutationFn: (values: string[]) =>
      updateCodingPlanSettings({ model_order: values }),
    onSuccess: (result, values) => {
      const saved = result.model_order ?? values
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) =>
          current
            ? {
                ...current,
                model_order: saved,
                model_options: effectiveModelOrder(
                  current.model_options ?? [],
                  saved
                ),
              }
            : current
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setModelOrderText(null)
      toast.success(t('Model order saved'))
      invalidateCodingPlanReaderQueries(queryClient)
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
      invalidateCodingPlanReaderQueries(queryClient)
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
      invalidateCodingPlanReaderQueries(queryClient)
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })

  const workbuddyLinkMutation = useMutation({
    mutationFn: (value: WorkBuddyLinkTemplate) =>
      updateCodingPlanSettings({ workbuddy_link: value }),
    onSuccess: (result, value) => {
      const saved = result.workbuddy_link ?? value
      queryClient.setQueryData<CodingPlanAdminPayload>(
        CODING_PLAN_ADMIN_QUERY_KEY,
        (current) => (current ? { ...current, workbuddy_link: saved } : current)
      )
      void queryClient.invalidateQueries({
        queryKey: CODING_PLAN_ADMIN_QUERY_KEY,
      })
      setWorkbuddyDraft(null)
      useSystemConfigStore
        .getState()
        .setConfig({ codingPlanWorkBuddyLink: saved })
      invalidateCodingPlanReaderQueries(queryClient)
      toast.success(t('WorkBuddy deep link saved'))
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
      invalidateCodingPlanReaderQueries(queryClient)
    },
    onError: (error) => handleServerError(error, t('Failed to create plan')),
  })

  const patchDraft = (patch: Partial<CodingPlanDraft>) => {
    if (deletingActivePlan || !activePlan || !draft) return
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

  const handleSave = () => {
    if (
      !entry ||
      !dirty ||
      blocked ||
      stale ||
      saveMutation.isPending ||
      deletingActivePlan
    ) {
      return
    }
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
      if (
        (baseline.coding_team_seats ?? 0) > 0 ||
        (baseline.coding_seat_token_limit ?? 0) > 0
      ) {
        impacts.push(
          t('Saving will clear the team group count and per-group key limit.')
        )
      }
      if ((baseline.coding_seat_concurrency_limit ?? 0) > 0) {
        impacts.push(
          t('Saving will clear the default per-group concurrency limit.')
        )
      }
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

  const jobs = [
    {
      field: 'ledger_audit_enabled',
      label: t('Periodic ledger reconciliation'),
      description: t(
        'Run periodic ledger consistency checks and notify root administrators on mismatch. Off by default.'
      ),
    },
  ] as const

  return (
    <div className='flex flex-col gap-6'>
      <CodingPlanReadinessCard />
      <ConfirmDialog
        open={confirmation !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmation(null)
        }}
        title={confirmation?.title}
        confirmText={confirmation?.confirmText}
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
        <FieldGroup
          role='group'
          aria-labelledby='coding-plan-jobs'
          className='gap-3 rounded-xl border p-4'
        >
          <h3 id='coding-plan-jobs' className='text-sm font-semibold'>
            {t('Background jobs')}
          </h3>
          {jobs.map(({ field, label, description }) => (
            <Field key={field} orientation='horizontal' className='gap-4'>
              <FieldContent>
                <FieldLabel htmlFor={field}>{label}</FieldLabel>
                <FieldDescription
                  id={`${field}-description`}
                  className='text-xs'
                >
                  {description}
                </FieldDescription>
              </FieldContent>
              <Switch
                id={field}
                aria-describedby={`${field}-description`}
                checked={pendingJobs?.[field] ?? data?.[field] ?? false}
                disabled={jobMutation.isPending}
                onCheckedChange={(value) =>
                  jobMutation.mutate({ [field]: value })
                }
              />
            </Field>
          ))}
        </FieldGroup>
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
          <ModelScopeEditor
            catalog={modelOptions}
            prefixesText={commonValue}
            onPrefixesChange={setCommonText}
            search={commonModelSearch}
            onSearchChange={setCommonModelSearch}
            searchLabel={t('Search common models')}
            gridLabel={t('Common model list')}
            prefixFieldLabel={t('Common models')}
            idPrefix='coding-plan-common'
            error={commonError}
            addAriaLabel={(name) =>
              t('Add {{name}} to common models', { name })
            }
            clearSearchOnAdd
            matched={commonMatchedModels}
            summary={t('Included in every plan: {{count}} models', {
              count: commonMatchedModels.length,
            })}
          />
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
              htmlFor='coding-plan-model-order'
              className='text-sm font-semibold'
            >
              {t('Model display order')}
            </Label>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Shown in this order in the admin model grid, plan cards, landing page and console. Leave empty for the default order: newest release date first, then listing time.'
              )}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t(
                'One model name per line, top first. Models not listed follow the default order.'
              )}
            </p>
          </div>
          <Textarea
            id='coding-plan-model-order'
            rows={6}
            className='font-mono text-xs'
            spellCheck={false}
            placeholder={'qwen4-max\nkimi-k3.2-flash'}
            value={modelOrderValue}
            onChange={(event) => setModelOrderText(event.target.value)}
          />
          {modelOrderError ? (
            <p role='alert' className='text-destructive text-sm'>
              {t(modelOrderError)}
            </p>
          ) : null}
          {previewModelOrder.length > 0 ? (
            <p className='text-muted-foreground text-xs'>
              {t('Effective order: {{order}}', {
                order: previewModelOrder.join(' → '),
              })}
            </p>
          ) : null}
          <div className='flex flex-wrap gap-2'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={modelOptions.length === 0}
              onClick={() => setModelOrderText(savedEffectiveOrder.join('\n'))}
            >
              {t('Fill current order')}
            </Button>
            <Button
              type='button'
              size='sm'
              disabled={
                !modelOrderDirty ||
                Boolean(modelOrderError) ||
                modelOrderMutation.isPending
              }
              onClick={() => modelOrderMutation.mutate(modelOrderNames)}
            >
              {modelOrderMutation.isPending
                ? t('Saving...')
                : t('Save display order')}
            </Button>
            {savedModelOrder.length > 0 ? (
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={modelOrderMutation.isPending}
                onClick={() => modelOrderMutation.mutate([])}
              >
                {t('Reset to default order')}
              </Button>
            ) : null}
          </div>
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
        <div className='flex flex-col gap-3 rounded-xl border p-4'>
          <div className='space-y-1'>
            <Label className='text-sm font-semibold'>
              {t('WorkBuddy deep link')}
            </Label>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Used by the "Open in WorkBuddy" link on the API tokens page. Leave both templates empty to use the built-in defaults.'
              )}
            </p>
          </div>
          <div className='space-y-1.5'>
            <Label
              htmlFor='coding-plan-workbuddy-url'
              className='text-xs font-medium'
            >
              {t('Deep link URL template')}
            </Label>
            <Textarea
              id='coding-plan-workbuddy-url'
              disabled={workbuddyLinkMutation.isPending}
              aria-invalid={!!urlError}
              aria-describedby={
                urlError ? 'coding-plan-workbuddy-url-error' : undefined
              }
              rows={2}
              spellCheck={false}
              className='font-mono text-xs'
              placeholder={WORKBUDDY_DEEPLINK_URL_TEMPLATE}
              value={workbuddyValue.url_template}
              onChange={(event) =>
                setWorkbuddyDraft({
                  ...workbuddyValue,
                  url_template: event.target.value,
                })
              }
            />
            <FieldErrors
              id='coding-plan-workbuddy-url-error'
              errors={urlError ? [t(urlError)] : []}
            />
            <p className='text-muted-foreground text-xs'>
              {t('{prompt} is replaced with the percent-encoded prompt text.')}{' '}
              {t(
                'The URL also supports {base_url}, {key}, {label} and {hover} without encoding.'
              )}
            </p>
          </div>
          <div className='space-y-1.5'>
            <Label
              htmlFor='coding-plan-workbuddy-prompt'
              className='text-xs font-medium'
            >
              {t('Deep link prompt template')}
            </Label>
            <Textarea
              id='coding-plan-workbuddy-prompt'
              disabled={workbuddyLinkMutation.isPending}
              aria-invalid={!!promptError}
              aria-describedby={
                promptError ? 'coding-plan-workbuddy-prompt-error' : undefined
              }
              rows={10}
              spellCheck={false}
              className='min-h-56 font-mono text-xs'
              placeholder={WORKBUDDY_DEEPLINK_PROMPT_TEMPLATE}
              value={workbuddyValue.prompt_template}
              onChange={(event) =>
                setWorkbuddyDraft({
                  ...workbuddyValue,
                  prompt_template: event.target.value,
                })
              }
            />
            <FieldErrors
              id='coding-plan-workbuddy-prompt-error'
              errors={promptError ? [t(promptError)] : []}
            />
            <p className='text-muted-foreground text-xs'>
              {t(
                'Prompt variables: {base_url} (gateway /v1 URL), {key} (plaintext token), {label} (promo capsule), {hover} (capsule hover text).'
              )}
            </p>
          </div>
          {!urlError && !promptError && (
            <p className='text-muted-foreground text-xs'>
              {t('Templates are public. Use {key} instead of pasting a token.')}
            </p>
          )}
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              type='button'
              size='sm'
              disabled={
                !workbuddyDirty ||
                !!urlError ||
                !!promptError ||
                workbuddyLinkMutation.isPending
              }
              onClick={() => workbuddyLinkMutation.mutate(workbuddyTemplate)}
            >
              {workbuddyLinkMutation.isPending
                ? t('Saving...')
                : t('Save deep link')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={
                workbuddyLinkMutation.isPending ||
                (usingWorkbuddyDefaults && !workbuddyDirty)
              }
              onClick={() => {
                if (usingWorkbuddyDefaults) {
                  setWorkbuddyDraft(null)
                  return
                }
                workbuddyLinkMutation.mutate(EMPTY_WORKBUDDY_LINK_TEMPLATE)
              }}
            >
              {t('Restore defaults')}
            </Button>
          </div>
        </div>
        <div className='flex flex-wrap items-start justify-between gap-3'>
          <p className='text-muted-foreground max-w-prose text-sm'>
            {t(
              'Configure subscription plans as Coding Plans: model allowlist, short and long quota windows, concurrency slots, request rate limit and token limit. Saving only affects new purchases; existing subscriptions keep the snapshot taken at purchase time.'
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
                    aria-invalid={invalid('duration')}
                    aria-describedby={
                      invalid('duration')
                        ? 'coding-plan-duration-error'
                        : undefined
                    }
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
                    invalid={invalid('duration')}
                    describedBy={
                      invalid('duration')
                        ? 'coding-plan-duration-error'
                        : undefined
                    }
                    value={draft.customSeconds}
                    onChange={(value) => patchDraft({ customSeconds: value })}
                  />
                ) : (
                  <NumberField
                    id='coding-plan-duration-value'
                    label={t('Duration')}
                    invalid={invalid('duration')}
                    describedBy={
                      invalid('duration')
                        ? 'coding-plan-duration-error'
                        : undefined
                    }
                    value={draft.durationValue}
                    onChange={(value) => patchDraft({ durationValue: value })}
                  />
                )}
              </div>
              <FieldErrors
                id='coding-plan-duration-error'
                errors={fieldErrors('duration')}
              />

              <div className='grid gap-4 sm:grid-cols-3'>
                <div className='space-y-1.5'>
                  <Label htmlFor='coding-plan-title'>{t('Title')}</Label>
                  <Input
                    id='coding-plan-title'
                    aria-invalid={invalid('title')}
                    aria-describedby={
                      invalid('title') ? 'coding-plan-title-error' : undefined
                    }
                    value={draft.title}
                    onChange={(event) =>
                      patchDraft({ title: event.target.value })
                    }
                  />
                  <FieldErrors
                    id='coding-plan-title-error'
                    errors={fieldErrors('title')}
                  />
                </div>
                <div className='space-y-1.5'>
                  <Label htmlFor='coding-plan-price'>
                    {t('Purchase price')} ({activePlan.currency})
                  </Label>
                  <Input
                    id='coding-plan-price'
                    aria-invalid={invalid('priceAmount')}
                    aria-describedby={
                      invalid('priceAmount')
                        ? 'coding-plan-price-error'
                        : undefined
                    }
                    type='text'
                    inputMode='decimal'
                    value={draft.priceAmount}
                    onChange={(event) =>
                      patchDraft({ priceAmount: event.target.value })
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
                  <FieldErrors
                    id='coding-plan-price-error'
                    errors={fieldErrors('priceAmount')}
                  />
                </div>
                <div className='space-y-1.5'>
                  <Label htmlFor='coding-plan-total'>
                    {t('Monthly quota')}
                  </Label>
                  <Input
                    id='coding-plan-total'
                    aria-invalid={invalid('totalAmount')}
                    aria-describedby={
                      invalid('totalAmount')
                        ? 'coding-plan-total-error'
                        : undefined
                    }
                    type='text'
                    inputMode='decimal'
                    value={draft.totalAmount}
                    onChange={(event) =>
                      patchDraft({ totalAmount: event.target.value })
                    }
                  />
                  <QuotaPreview
                    field='total_amount'
                    value={draft.totalAmount}
                  />
                  <FieldErrors
                    id='coding-plan-total-error'
                    errors={fieldErrors('totalAmount')}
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
                  <FieldErrors
                    id='coding-plan-coding-enabled-error'
                    errors={fieldErrors('codingEnabled')}
                  />
                </div>
                <Switch
                  id='coding-plan-enabled'
                  aria-invalid={invalid('codingEnabled')}
                  aria-describedby={
                    invalid('codingEnabled')
                      ? 'coding-plan-coding-enabled-error'
                      : undefined
                  }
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
                      aria-invalid={invalid('subtitle')}
                      aria-describedby={
                        invalid('subtitle')
                          ? 'coding-plan-subtitle-error'
                          : undefined
                      }
                      value={draft.subtitle}
                      onChange={(event) =>
                        patchDraft({ subtitle: event.target.value })
                      }
                    />
                    <FieldErrors
                      id='coding-plan-subtitle-error'
                      errors={fieldErrors('subtitle')}
                    />
                  </div>
                  <NumberField
                    id='coding-plan-sort-order'
                    label={t('Sort order')}
                    value={draft.sortOrder}
                    errors={fieldErrors('sortOrder')}
                    onChange={(value) => patchDraft({ sortOrder: value })}
                  />
                  <NumberField
                    id='coding-plan-max-purchase'
                    label={t('Max purchases per user')}
                    value={draft.maxPurchasePerUser}
                    errors={fieldErrors('maxPurchasePerUser')}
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
                <div className='flex items-center justify-between gap-4 rounded-md border p-3'>
                  <div className='space-y-0.5'>
                    <Label
                      htmlFor='coding-plan-first-purchase-only'
                      className='text-sm'
                    >
                      {t('First-time purchase only')}
                    </Label>
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'Only accounts that have never purchased this plan can buy it; each account is limited to one lifetime purchase.'
                      )}
                    </p>
                  </div>
                  <Switch
                    id='coding-plan-first-purchase-only'
                    checked={draft.firstPurchaseOnly}
                    onCheckedChange={(checked) =>
                      patchDraft({ firstPurchaseOnly: Boolean(checked) })
                    }
                  />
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
                <Label>{t('Extra models (this plan only)')}</Label>
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Common models apply to every plan. Pick extra models below to add them to this plan.'
                  )}
                </p>
                <ModelScopeEditor
                  catalog={modelOptions}
                  inheritedPrefixes={savedCommonPrefixes}
                  prefixesText={draft.prefixesText}
                  onPrefixesChange={(next) =>
                    patchDraft({ prefixesText: next })
                  }
                  search={modelSearch}
                  onSearchChange={setModelSearch}
                  searchLabel={t('Search extra models')}
                  gridLabel={t('Extra model list')}
                  prefixFieldLabel={t('Model prefix allowlist')}
                  idPrefix='coding-plan'
                  error={fieldErrors('prefixes').join(' ') || undefined}
                  matched={matchedModels}
                  summary={t(
                    'This plan includes {{total}} models (common {{common}}, extra {{extra}})',
                    {
                      total: matchedModels.length,
                      common: savedCommonCount,
                      extra: matchedModels.length - savedCommonCount,
                    }
                  )}
                />
              </div>

              <div className='grid gap-4 sm:grid-cols-2 xl:grid-cols-4'>
                <WindowDurationField
                  idPrefix='coding-plan-short-window'
                  label={t('Short window duration')}
                  value={draft.shortWindowValue}
                  unit={draft.shortWindowUnit}
                  errors={windowDurationErrors('shortWindowDuration', false)}
                  unitErrors={windowDurationErrors('shortWindowDuration', true)}
                  invalid={invalid('windowDuration')}
                  describedBy={
                    invalid('windowDuration')
                      ? 'coding-plan-window-duration-error'
                      : undefined
                  }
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
                  errors={windowDurationErrors('longWindowDuration', false)}
                  unitErrors={windowDurationErrors('longWindowDuration', true)}
                  invalid={invalid('windowDuration')}
                  describedBy={
                    invalid('windowDuration')
                      ? 'coding-plan-window-duration-error'
                      : undefined
                  }
                  onChange={(value, unit) =>
                    patchDraft({ longWindowValue: value, longWindowUnit: unit })
                  }
                />
                <NumberField
                  id='coding-plan-window-5h'
                  quotaField='coding_window_5h_quota'
                  label={`${t('Short window quota')} (${formatCodingWindowDuration(draftShortWindowSeconds(draft), t)})`}
                  invalid={invalid('windowQuota')}
                  describedBy={
                    invalid('windowQuota')
                      ? 'coding-plan-window-quota-error'
                      : undefined
                  }
                  value={draft.window5hQuota}
                  errors={fieldErrors('window5hQuota')}
                  onChange={(value) => patchDraft({ window5hQuota: value })}
                />
                <NumberField
                  id='coding-plan-window-week'
                  quotaField='coding_window_week_quota'
                  label={`${t('Long window quota')} (${formatCodingWindowDuration(draftLongWindowSeconds(draft), t)})`}
                  invalid={invalid('windowQuota')}
                  describedBy={
                    invalid('windowQuota')
                      ? 'coding-plan-window-quota-error'
                      : undefined
                  }
                  value={draft.windowWeekQuota}
                  errors={fieldErrors('windowWeekQuota')}
                  onChange={(value) => patchDraft({ windowWeekQuota: value })}
                />
              </div>
              <FieldErrors
                id='coding-plan-window-duration-error'
                errors={fieldErrors('windowDuration')}
              />
              <FieldErrors
                id='coding-plan-window-quota-error'
                errors={fieldErrors('windowQuota')}
              />
              {parseQuotaFromDollars(draftNumber(draft.window5hQuota)) > 0 &&
                parseQuotaFromDollars(draftNumber(draft.window5hQuota)) ===
                  parseQuotaFromDollars(draftNumber(draft.windowWeekQuota)) && (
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
                  errors={fieldErrors('concurrencyLimit')}
                  onChange={(value) => patchDraft({ concurrencyLimit: value })}
                />
                <NumberField
                  id='coding-plan-token-limit'
                  label={t('Token limit')}
                  value={draft.tokenLimit}
                  errors={fieldErrors('tokenLimit')}
                  onChange={(value) => patchDraft({ tokenLimit: value })}
                />
                <NumberField
                  id='coding-plan-rpm-limit'
                  label={t('Rate limit (per minute)')}
                  value={draft.rpmLimit}
                  errors={fieldErrors('rpmLimit')}
                  onChange={(value) => patchDraft({ rpmLimit: value })}
                />
                <NumberField
                  id='coding-plan-reset-limit'
                  label={t('Included resets')}
                  value={draft.resetLimit}
                  errors={fieldErrors('resetLimit')}
                  onChange={(value) => patchDraft({ resetLimit: value })}
                />
              </div>
              <p className='text-muted-foreground -mt-2 text-xs'>
                {t(
                  'Window resets included with each purchase. Admins can also grant extra reset credits to a subscription. Rate limit is a sliding 60-second request cap per subscription; 0 means unlimited.'
                )}
              </p>

              <div className='space-y-4 rounded-lg border p-3'>
                <div className='space-y-0.5'>
                  <Label className='text-sm'>{t('Team')}</Label>
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Set the team group count to 0 for an individual plan, or 2 to 100 for a team plan. Changes apply to new purchases only.'
                    )}
                  </p>
                </div>
                <div className='grid gap-4 sm:grid-cols-3'>
                  <NumberField
                    id='coding-plan-team-seats'
                    label={t('Team group count')}
                    value={draft.teamSeats}
                    errors={fieldErrors('teamSeats')}
                    onChange={(value) => patchDraft({ teamSeats: value })}
                  />
                  <NumberField
                    id='coding-plan-seat-token-limit'
                    label={t('Per-group key limit')}
                    value={draft.seatTokenLimit}
                    errors={fieldErrors('seatTokenLimit')}
                    onChange={(value) => patchDraft({ seatTokenLimit: value })}
                  />
                  <NumberField
                    id='coding-plan-seat-concurrency-limit'
                    label={t('Default per-group concurrency limit')}
                    value={draft.seatConcurrencyLimit}
                    errors={fieldErrors('seatConcurrencyLimit')}
                    onChange={(value) =>
                      patchDraft({ seatConcurrencyLimit: value })
                    }
                  />
                </div>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Per-group key limit and default per-group concurrency limit apply to each group; 0 means no separate limit. The default per-group concurrency limit requires team groups and cannot exceed the subscription concurrency limit.'
                  )}
                </p>
              </div>

              <div className='flex flex-wrap items-center gap-2 border-t pt-4'>
                <Button
                  type='button'
                  size='sm'
                  onClick={handleSave}
                  disabled={
                    !dirty ||
                    blocked ||
                    stale ||
                    saveMutation.isPending ||
                    deletingActivePlan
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
                  disabled={
                    !dirty || saveMutation.isPending || deletingActivePlan
                  }
                >
                  <RotateCcw className='mr-1.5 size-3.5' />
                  {t('Reset')}
                </Button>
                {blocked && (
                  <span className='text-destructive text-xs'>
                    {t('Resolve the highlighted fields before saving.')}
                  </span>
                )}
                {dirty && (
                  <span className='text-muted-foreground text-xs'>
                    {t('Unsaved changes')}
                  </span>
                )}
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  className='text-destructive ml-auto'
                  disabled={deleteMutation.isPending || saveMutation.isPending}
                  onClick={() =>
                    setConfirmation({
                      title: `#${activePlan.id} ${activePlan.title}`,
                      confirmText: t('Delete'),
                      impacts: [
                        t('This action cannot be undone.'),
                        t(
                          'Only plans with no subscriptions or orders can be deleted. Expired subscriptions, failed or expired orders also count; take the plan off sale instead to keep history.'
                        ),
                        ...(dirty
                          ? [
                              t(
                                'Unsaved changes to this plan will be discarded.'
                              ),
                            ]
                          : []),
                      ],
                      submit: () => deleteMutation.mutate(activePlan.id),
                    })
                  }
                >
                  <Trash2 aria-hidden='true' />
                  {t('Delete plan')}
                </Button>
              </div>
            </article>
          ) : null}
        </div>
      )}

      <CodingPlanInviteSettingsSection
        plans={plans}
        displayCurrency={savedCurrency}
      />

      <CodingPlanSubscriptionOpsSection />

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

function QuotaPreview(props: { field: string; value: string }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const value = parseDraftNumber(props.value)
  return (
    <p className='text-muted-foreground text-xs'>
      {t('Raw quota')}{' '}
      <code>
        {props.field} ={' '}
        {value === null
          ? '—'
          : formatNumber(parseQuotaFromDollars(value), locale)}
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
