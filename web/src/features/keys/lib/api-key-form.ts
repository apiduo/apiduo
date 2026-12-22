import type { TFunction } from 'i18next'
import { z } from 'zod'

import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import { DEFAULT_GROUP } from '../constants'
import type { ApiKey, ApiKeyFormData } from '../types'

// ============================================================================
// Form Schema
// ============================================================================

export function getApiKeyFormSchema(t: TFunction, maxAutoGroups = 5) {
  const autoGroupLimit =
    Number.isInteger(maxAutoGroups) && maxAutoGroups > 0 ? maxAutoGroups : 5

  return z
    .object({
      name: z.string().min(1, t('Please enter a name')),
      remain_quota_dollars: z.number().optional(),
      expired_time: z.date().nullable(),
      unlimited_quota: z.boolean(),
      // APIDUO:token-permissions:BEGIN
      model_limits_enabled: z.boolean(),
      // APIDUO:token-permissions:END
      model_limits: z.array(z.string()),
      /* APIDUO:key-model-mapping:BEGIN */
      model_mapping: z.array(
        z.object({ alias: z.string(), target: z.string() })
      ),
      model_mapping_passthrough: z.boolean(),
      /* APIDUO:key-model-mapping:END */
      allow_ips: z.string().optional(),
      allow_user_quota_query: z.boolean(),
      group: z.string().optional(),
      auto_groups_mode: z.enum(['inherit', 'custom']),
      auto_groups: z.array(z.string()),
      cross_group_retry: z.boolean().optional(),
      tokenCount: z.number().min(1).optional(),
    })
    .superRefine((data, ctx) => {
      if (data.group === 'auto') {
        if (
          data.auto_groups_mode === 'custom' &&
          data.auto_groups.length === 0
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t(
              'Select at least one Auto group or restore global Auto.'
            ),
          })
        }

        if (data.auto_groups.length > autoGroupLimit) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Select at most {{max}} Auto groups', {
              max: autoGroupLimit,
            }),
          })
        }

        if (new Set(data.auto_groups).size !== data.auto_groups.length) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Auto groups must not contain duplicates'),
          })
        }
      }

      if (data.unlimited_quota) {
        return
      }

      if (
        data.remain_quota_dollars === undefined ||
        data.remain_quota_dollars < 0
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['remain_quota_dollars'],
          message: t('Quota must be zero or greater'),
        })
      }
    })
}

export type ApiKeyFormValues = z.infer<ReturnType<typeof getApiKeyFormSchema>>

// ============================================================================
// Form Defaults
// ============================================================================

export const API_KEY_FORM_DEFAULT_VALUES: ApiKeyFormValues = {
  name: '',
  remain_quota_dollars: 10,
  expired_time: null,
  unlimited_quota: true,
  // APIDUO:token-permissions:BEGIN
  model_limits_enabled: false,
  // APIDUO:token-permissions:END
  model_limits: [],
  /* APIDUO:key-model-mapping:BEGIN */
  model_mapping: [],
  model_mapping_passthrough: false,
  /* APIDUO:key-model-mapping:END */
  allow_ips: '',
  allow_user_quota_query: true,
  group: DEFAULT_GROUP,
  auto_groups_mode: 'inherit',
  auto_groups: [],
  cross_group_retry: true,
  tokenCount: 1,
}

export function getApiKeyFormDefaultValues(
  defaultUseAutoGroup: boolean
): ApiKeyFormValues {
  return {
    ...API_KEY_FORM_DEFAULT_VALUES,
    group: defaultUseAutoGroup ? 'auto' : DEFAULT_GROUP,
    auto_groups_mode: 'inherit',
    auto_groups: [],
    cross_group_retry: defaultUseAutoGroup,
  }
}

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform form data to API payload
 */
export function transformFormDataToPayload(
  data: ApiKeyFormValues
): ApiKeyFormData {
  return {
    name: data.name,
    remain_quota: data.unlimited_quota
      ? 0
      : parseQuotaFromDollars(data.remain_quota_dollars || 0),
    expired_time: data.expired_time
      ? Math.floor(data.expired_time.getTime() / 1000)
      : -1,
    unlimited_quota: data.unlimited_quota,
    // APIDUO:token-permissions:BEGIN
    model_limits_enabled: data.model_limits_enabled,
    // APIDUO:token-permissions:END
    model_limits: data.model_limits.join(','),
    /* APIDUO:key-model-mapping:BEGIN */
    model_mapping: serializeModelMapping(data.model_mapping),
    model_mapping_passthrough: data.model_mapping_passthrough,
    /* APIDUO:key-model-mapping:END */
    allow_ips: data.allow_ips || '',
    allow_user_quota_query: data.allow_user_quota_query,
    group: data.group || '',
    auto_groups:
      data.group === 'auto' && data.auto_groups_mode === 'custom'
        ? data.auto_groups
        : [],
    cross_group_retry: data.group === 'auto' ? !!data.cross_group_retry : false,
  }
}

/**
 * Transform API key data to form defaults
 */
export function transformApiKeyToFormDefaults(
  apiKey: ApiKey,
  availableAutoGroups: string[] = [],
  maxAutoGroups = 5
): ApiKeyFormValues {
  const availableSet = new Set(availableAutoGroups)
  const storedAutoGroups = apiKey.auto_groups ?? []
  const autoGroups = storedAutoGroups
    .filter((group) => availableSet.has(group))
    .slice(0, Math.max(0, maxAutoGroups))
  const autoGroupsMode = storedAutoGroups.length > 0 ? 'custom' : 'inherit'

  return {
    name: apiKey.name,
    remain_quota_dollars: apiKey.unlimited_quota
      ? 0
      : quotaUnitsToDollars(apiKey.remain_quota),
    expired_time:
      apiKey.expired_time > 0 ? new Date(apiKey.expired_time * 1000) : null,
    unlimited_quota: apiKey.unlimited_quota,
    /* APIDUO:key-model-mapping:BEGIN */
    model_mapping: parseModelMapping(apiKey.model_mapping),
    model_mapping_passthrough: apiKey.model_mapping_passthrough ?? false,
    /* APIDUO:key-model-mapping:END */
    // APIDUO:token-permissions:BEGIN
    model_limits_enabled: apiKey.model_limits_enabled,
    // APIDUO:token-permissions:END
    model_limits: apiKey.model_limits
      ? apiKey.model_limits.split(',').filter(Boolean)
      : [],
    allow_ips: apiKey.allow_ips || '',
    allow_user_quota_query: !!apiKey.allow_user_quota_query,
    group: apiKey.group || DEFAULT_GROUP,
    auto_groups_mode: autoGroupsMode,
    auto_groups: autoGroups,
    cross_group_retry: !!apiKey.cross_group_retry,
    tokenCount: 1,
  }
}

/* APIDUO:key-model-mapping:BEGIN */
/**
 * 把表格行序列化成服务端要的 JSON 字符串。
 *
 * 空行被丢掉：用户在最后一格输入到一半时保存，不该因为半行数据整单失败。
 * 全部为空返回空串 —— 服务端把空串当「未启用」，与「空对象」语义不同。
 */
export function serializeModelMapping(
  rows: Array<{ alias: string; target: string }>
): string {
  const entries = rows
    .map((row) => [row.alias.trim(), row.target.trim()] as const)
    .filter(([alias, target]) => alias.length > 0 && target.length > 0)
  if (entries.length === 0) return ''
  return JSON.stringify(Object.fromEntries(entries))
}

/**
 * 把服务端的 JSON 字符串还原成表格行。
 *
 * 坏数据返回空表而不是抛错：这条 key 的其余字段仍然可编辑，
 * 不该因为一处历史脏数据让整个抽屉打不开。
 */
export function parseModelMapping(
  raw: string | null | undefined
): Array<{ alias: string; target: string }> {
  if (!raw || raw.trim() === '') return []
  try {
    const parsed = JSON.parse(raw) as Record<string, unknown>
    return Object.entries(parsed)
      .filter(([, target]) => typeof target === 'string')
      .map(([alias, target]) => ({ alias, target: target as string }))
  } catch {
    return []
  }
}
/* APIDUO:key-model-mapping:END */
