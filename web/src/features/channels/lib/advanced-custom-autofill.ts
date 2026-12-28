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
import type {
  AdvancedCustomConverter,
  AdvancedCustomRoute,
  AdvancedCustomRouteAuth,
} from '../types'
import {
  getAdvancedCustomConverterDefaults,
  isAdvancedCustomManagementPath,
} from './advanced-custom'

/**
 * 入口自动补全：让 /v1/chat/completions、/v1/responses、/v1/messages 三个
 * 文本入口都可用。已有入口不动；缺的入口按「上游原生支持的入口」补直连路由
 * 或转换路由。
 *
 * 上游原生支持哪些入口有两个来源：已有路由表能推出的（本地、零成本），以及
 * 「探测上游端点」的空请求结果（确认路径存在与否，更权威）。两者合并后按
 * 质量 good 优先、同质量优先 responses（保留 Claude 的 web_search 编码）的
 * 顺序选目标入口。
 */

export const AUTOFILL_ENDPOINTS = [
  { key: 'chat', label: 'Chat', path: '/v1/chat/completions' },
  { key: 'responses', label: 'Responses', path: '/v1/responses' },
  { key: 'messages', label: 'Messages', path: '/v1/messages' },
] as const

export type AutofillEndpointKey = (typeof AUTOFILL_ENDPOINTS)[number]['key']

export const AUTOFILL_ENDPOINT_PATHS = Object.fromEntries(
  AUTOFILL_ENDPOINTS.map((endpoint) => [endpoint.key, endpoint.path])
) as Record<AutofillEndpointKey, string>

export type AutofillProbeVerdict =
  | 'native'
  | 'missing'
  | 'auth_failed'
  | 'unknown'
  | 'skipped'

export type AutofillProbeEndpoint = {
  state: AutofillProbeVerdict
  status_code?: number
  detail?: string
}

export type AutofillProbeData = {
  model?: string
  endpoints?: Partial<Record<AutofillEndpointKey, AutofillProbeEndpoint>>
}

export type AutofillProbeResponse = {
  success: boolean
  message?: string
  data?: AutofillProbeData
}

/** UI state of one probe run in the route editor. */
export type AutofillProbeState = {
  status: 'idle' | 'probing' | 'done' | 'error'
  data?: AutofillProbeData
  message?: string
}

export type AutofillRowKind =
  | 'existing'
  | 'added'
  | 'native'
  | 'convert'
  | 'probing'
  | 'unknown'
  | 'unsupported'

export type AutofillConverterQuality = 'good' | 'fair'

type ConverterEntry = {
  converter: AdvancedCustomConverter
  quality: AutofillConverterQuality
}

const CONVERTER_TABLE: Record<string, ConverterEntry> = {
  'chat->responses': {
    converter: 'openai_chat_completions_to_openai_responses',
    quality: 'good',
  },
  'chat->messages': {
    converter: 'openai_chat_completions_to_anthropic_messages',
    quality: 'fair',
  },
  'responses->chat': {
    converter: 'openai_responses_to_openai_chat_completions',
    quality: 'good',
  },
  'responses->messages': {
    converter: 'openai_responses_to_claude_messages',
    quality: 'fair',
  },
  'messages->responses': {
    converter: 'claude_messages_to_openai_responses',
    quality: 'fair',
  },
  'messages->chat': {
    converter: 'anthropic_messages_to_openai_chat_completions',
    quality: 'fair',
  },
}

// chat 与 responses 互转是 good；涉及 messages 是 fair。同质量时把
// responses 放前面：Claude 请求转 responses 能保留托管 web_search，转 chat 会被省略。
const TARGET_PREFERENCE: Record<AutofillEndpointKey, AutofillEndpointKey[]> = {
  chat: ['responses', 'messages'],
  responses: ['chat', 'messages'],
  messages: ['responses', 'chat'],
}

const CONVERTER_BY_ID = new Map<string, ConverterEntry>(
  Object.values(CONVERTER_TABLE).map((entry) => [entry.converter, entry])
)

export type AutofillRow = {
  endpoint: (typeof AUTOFILL_ENDPOINTS)[number]
  kind: AutofillRowKind
  converter: AdvancedCustomConverter
  upstreamPath: string
  target?: AutofillEndpointKey
  quality?: AutofillConverterQuality
  detail?: string
}

export type AutofillPlan = {
  rows: AutofillRow[]
  /** 点「一键补全」时要追加的路由（仅 native / convert 行）。 */
  drafts: AdvancedCustomRoute[]
}

export type BuildAutofillPlanInput = {
  routes: readonly AdvancedCustomRoute[]
  /** 探测结果；未探测或探测失败时为 null。 */
  probe?: AutofillProbeData | null
  probing?: boolean
  /** 由「一键补全」写进路由表的入口路径，用来区分「已有」与「已补全」。 */
  autofilledPaths?: ReadonlySet<string>
}

export function getAutofillEndpointLabel(key: AutofillEndpointKey): string {
  return (
    AUTOFILL_ENDPOINTS.find((endpoint) => endpoint.key === key)?.label || key
  )
}

/** 把上游路径归到三个文本入口之一；非文本入口或未知路径返回 null。 */
export function endpointKeyFromUpstreamPath(
  upstreamPath: string
): AutofillEndpointKey | null {
  const path = upstreamPath.trim().replace(/\/+$/, '')
  if (!path) return null
  if (path.endsWith('/responses/compact')) return null
  if (path.endsWith('/chat/completions')) return 'chat'
  if (path.endsWith('/responses')) return 'responses'
  if (path.endsWith('/messages')) return 'messages'
  return null
}

function isForwardingRoute(route: AdvancedCustomRoute): boolean {
  return !isAdvancedCustomManagementPath((route.incoming_path || '').trim())
}

function normalizeConverter(
  converter: AdvancedCustomRoute['converter']
): AdvancedCustomConverter {
  return ((converter || 'none').trim() || 'none') as AdvancedCustomConverter
}

/** 由已有路由推导出的上游原生入口 → 实际使用过的上游路径。 */
export function deriveNativeEndpoints(
  routes: readonly AdvancedCustomRoute[]
): Map<AutofillEndpointKey, string> {
  const native = new Map<AutofillEndpointKey, string>()
  for (const route of routes) {
    if (!isForwardingRoute(route)) continue
    const converter = normalizeConverter(route.converter)
    const explicitUpstream = (route.upstream_path || '').trim()
    const explicitKey = endpointKeyFromUpstreamPath(explicitUpstream)
    if (explicitKey) {
      if (!native.has(explicitKey)) native.set(explicitKey, explicitUpstream)
      continue
    }
    if (converter === 'none') continue
    const defaults = getAdvancedCustomConverterDefaults(
      converter,
      (route.incoming_path || '').trim()
    )
    const targetKey = endpointKeyFromUpstreamPath(defaults.upstream_path)
    if (targetKey && !native.has(targetKey)) {
      native.set(targetKey, defaults.upstream_path)
    }
  }
  return native
}

/**
 * 已有路由推导 + 探测结果合并成的原生入口集合。
 *
 * 探测到的 native 覆盖为在线路径（即使已有路由没写），探测到的 missing 一律
 * 移除；auth_failed / skipped / unknown 不改推导结果，保留原方案。
 */
export function resolveNativeEndpoints(
  routes: readonly AdvancedCustomRoute[],
  probe?: AutofillProbeData | null
): Map<AutofillEndpointKey, string> {
  const native = deriveNativeEndpoints(routes)
  const endpoints = probe?.endpoints
  if (!endpoints) return native
  for (const endpoint of AUTOFILL_ENDPOINTS) {
    const verdict = endpoints[endpoint.key]?.state
    if (verdict === 'native') {
      if (!native.has(endpoint.key)) native.set(endpoint.key, endpoint.path)
    } else if (verdict === 'missing') {
      native.delete(endpoint.key)
    }
  }
  return native
}

function findRoute(
  routes: readonly AdvancedCustomRoute[],
  path: string
): AdvancedCustomRoute | undefined {
  return routes.find(
    (route) =>
      isForwardingRoute(route) && (route.incoming_path || '').trim() === path
  )
}

function converterTarget(
  entry: ConverterEntry,
  path: string
): AutofillEndpointKey | undefined {
  const defaults = getAdvancedCustomConverterDefaults(entry.converter, path)
  return endpointKeyFromUpstreamPath(defaults.upstream_path) || undefined
}

/** 新补路由的鉴权：沿用渠道已有路由的 auth；全新渠道用转换器默认 auth。 */
function pickDraftAuth(
  routes: readonly AdvancedCustomRoute[],
  fallbackAuth?: AdvancedCustomRouteAuth
): AdvancedCustomRouteAuth | undefined {
  const forwarding = routes.filter(isForwardingRoute)
  if (forwarding.length > 0) {
    const existing = forwarding.find((route) => route.auth)
    return existing?.auth
  }
  return fallbackAuth
}

function buildDraftRoute(
  incomingPath: string,
  upstreamPath: string,
  converter: AdvancedCustomConverter,
  auth: AdvancedCustomRouteAuth | undefined
): AdvancedCustomRoute {
  const route: AdvancedCustomRoute = {
    incoming_path: incomingPath,
    upstream_path: upstreamPath,
    converter,
  }
  if (auth) route.auth = { ...auth }
  return route
}

export function buildAutofillPlan(input: BuildAutofillPlanInput): AutofillPlan {
  const { routes, probe, probing = false, autofilledPaths } = input
  const forwarding = routes.filter(isForwardingRoute)
  const native = resolveNativeEndpoints(routes, probe)
  const hasAnyRoute = forwarding.length > 0
  const probeDone = Boolean(probe?.endpoints)

  const rows: AutofillRow[] = []
  const drafts: AdvancedCustomRoute[] = []

  for (const endpoint of AUTOFILL_ENDPOINTS) {
    const detail = probe?.endpoints?.[endpoint.key]?.detail
    const existing = findRoute(routes, endpoint.path)
    if (existing) {
      const converter = normalizeConverter(existing.converter)
      const entry =
        converter === 'none' ? undefined : CONVERTER_BY_ID.get(converter)
      const target = entry ? converterTarget(entry, endpoint.path) : undefined
      rows.push({
        endpoint,
        kind: autofilledPaths?.has(endpoint.path) ? 'added' : 'existing',
        converter,
        upstreamPath: (existing.upstream_path || '').trim(),
        target,
        quality: entry?.quality,
        detail,
      })
      continue
    }

    if (probing) {
      rows.push({
        endpoint,
        kind: 'probing',
        converter: 'none',
        upstreamPath: endpoint.path,
        detail,
      })
      continue
    }

    if (native.has(endpoint.key)) {
      const upstreamPath = native.get(endpoint.key) || endpoint.path
      rows.push({
        endpoint,
        kind: 'native',
        converter: 'none',
        upstreamPath,
        detail,
      })
      const defaults = getAdvancedCustomConverterDefaults('none', endpoint.path)
      drafts.push(
        buildDraftRoute(
          endpoint.path,
          upstreamPath,
          'none',
          pickDraftAuth(routes, defaults.auth)
        )
      )
      continue
    }

    const target = TARGET_PREFERENCE[endpoint.key].find((candidate) =>
      native.has(candidate)
    )
    if (target) {
      const entry = CONVERTER_TABLE[`${endpoint.key}->${target}`]
      const upstreamPath = native.get(target) || AUTOFILL_ENDPOINT_PATHS[target]
      rows.push({
        endpoint,
        kind: 'convert',
        converter: entry.converter,
        upstreamPath,
        target,
        quality: entry.quality,
        detail,
      })
      const defaults = getAdvancedCustomConverterDefaults(
        entry.converter,
        endpoint.path
      )
      drafts.push(
        buildDraftRoute(
          endpoint.path,
          upstreamPath,
          entry.converter,
          pickDraftAuth(routes, defaults.auth)
        )
      )
      continue
    }

    // 没有任何可用上游入口：刚新建、路由为空的渠道先提示探测。
    if (!hasAnyRoute && !probeDone) {
      rows.push({
        endpoint,
        kind: 'unknown',
        converter: 'none',
        upstreamPath: endpoint.path,
        detail,
      })
      continue
    }
    rows.push({
      endpoint,
      kind: 'unsupported',
      converter: 'none',
      upstreamPath: endpoint.path,
      detail,
    })
  }

  return { rows, drafts }
}

/** 探测结果里存在鉴权失败时，取第一个失败的详情用于错误提示。 */
export function findProbeAuthFailure(
  probe: AutofillProbeData | null | undefined
): { endpoint: string; detail?: string; statusCode?: number } | null {
  const endpoints = probe?.endpoints
  if (!endpoints) return null
  for (const endpoint of AUTOFILL_ENDPOINTS) {
    const result = endpoints[endpoint.key]
    if (result?.state === 'auth_failed') {
      return {
        endpoint: endpoint.key,
        detail: result.detail,
        statusCode: result.status_code,
      }
    }
  }
  return null
}
