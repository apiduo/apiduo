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
  AdvancedCustomConfig,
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
  {
    key: 'gemini',
    label: 'Gemini',
    path: '/v1beta/models/{model}:generateContent',
  },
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
  /** English evidence sentence; kept for audit and as a fallback. */
  detail?: string
  /** Machine-readable reason; the console translates it and appends the snippet. */
  detail_code?: string
  /** Redacted, truncated upstream text that explains the verdict. */
  detail_snippet?: string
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

/**
 * 探测请求体（两个探测接口共用）。已保存渠道里留空/省略的字段沿用存储值，
 * 传入的字段按表单当前编辑值覆盖（不会写回渠道）；草稿渠道直接使用这些字段。
 */
export type AutofillProbePayload = {
  base_url?: string
  key?: string
  model?: string
  proxy?: string
  header_override?: string
  primary_endpoint?: string
  advanced_custom?: AdvancedCustomConfig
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

export type AutofillConverterQuality = 'good' | 'fair' | 'discouraged'

/**
 * English message keys for probe detail codes. The dialog translates the key
 * and formats `POST {} → <status> · <reason>: <snippet>`; unknown codes fall
 * back to the raw `detail` sentence from the server.
 */
export const PROBE_DETAIL_MESSAGE_KEYS: Record<string, string> = {
  endpoint_exists: 'endpoint exists',
  endpoint_responded: 'endpoint responded',
  not_found: 'not found',
  authentication_failed: 'authentication failed',
  html_response: 'HTML response, not an API endpoint',
  unexpected_status: 'unexpected status',
  probe_timed_out: 'probe timed out',
  network_error: 'network error',
  skipped_auth_failed: 'skipped after authentication failure',
  invalid_probe_request: 'invalid probe request',
  invalid_header_override: 'invalid header override',
  client_unavailable: 'failed to build HTTP client',
  model_required: 'model name is required to probe the Gemini endpoint',
}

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
  'chat->gemini': {
    converter: 'openai_chat_completions_to_gemini_generate_content',
    quality: 'fair',
  },
  'responses->gemini': {
    converter: 'openai_responses_to_gemini_generate_content',
    quality: 'fair',
  },
  'gemini->chat': {
    converter: 'gemini_generate_content_to_openai_chat_completions',
    quality: 'fair',
  },
  'gemini->responses': {
    converter: 'gemini_generate_content_to_openai_responses',
    quality: 'fair',
  },
  'messages->gemini': {
    converter: 'claude_messages_to_gemini_generate_content',
    quality: 'discouraged',
  },
  'gemini->messages': {
    converter: 'gemini_generate_content_to_claude_messages',
    quality: 'discouraged',
  },
}

// chat 与 responses 互转是 good；涉及 messages 是 fair。同质量时把
// responses 放前面：Claude 请求转 responses 能保留托管 web_search，转 chat 会被省略。
const TARGET_PREFERENCE: Record<AutofillEndpointKey, AutofillEndpointKey[]> = {
  chat: ['responses', 'messages', 'gemini'],
  responses: ['chat', 'messages', 'gemini'],
  messages: ['responses', 'chat', 'gemini'],
  gemini: ['responses', 'chat', 'messages'],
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
  detailCode?: string
  detailSnippet?: string
  detailStatus?: number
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

/**
 * 识别 base_url 里自带的 API 路径后缀（如 https://host/v1 或 …/v1/chat/completions）。
 * 转发与探测都直接在 base_url 后拼接 /v1/… 路径，这类写法会被拼成 /v1/v1/…，
 * 返回 true 供界面提示把路径写进路由的 upstream_path。
 */
export function baseUrlHasApiPathSuffix(baseUrl?: string | null): boolean {
  const trimmed = (baseUrl || '').trim()
  if (!trimmed) return false
  let pathname = ''
  try {
    pathname = new URL(trimmed).pathname
  } catch {
    return false
  }
  const normalized = pathname.replace(/\/+$/, '').toLowerCase()
  if (!normalized || normalized === '/') return false
  const segments = normalized.split('/').filter(Boolean)
  if (segments.includes('v1')) return true
  return [
    '/chat/completions',
    '/completions',
    '/responses',
    '/messages',
    '/embeddings',
  ].some((suffix) => normalized.endsWith(suffix))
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
  if (
    path.includes(':generateContent') ||
    path.includes(':streamGenerateContent')
  ) {
    return 'gemini'
  }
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

function routeMatchesEndpoint(
  route: AdvancedCustomRoute,
  endpoint: (typeof AUTOFILL_ENDPOINTS)[number]
): boolean {
  if (!isForwardingRoute(route)) return false
  const incoming = (route.incoming_path || '').trim()
  if (endpoint.key === 'gemini') {
    return (
      incoming.includes(':generateContent') ||
      incoming.includes(':streamGenerateContent')
    )
  }
  return incoming === endpoint.path
}

function findRoute(
  routes: readonly AdvancedCustomRoute[],
  endpoint: (typeof AUTOFILL_ENDPOINTS)[number]
): AdvancedCustomRoute | undefined {
  return routes.find((route) => routeMatchesEndpoint(route, endpoint))
}

function converterTarget(
  entry: ConverterEntry,
  path: string
): AutofillEndpointKey | undefined {
  const defaults = getAdvancedCustomConverterDefaults(entry.converter, path)
  return endpointKeyFromUpstreamPath(defaults.upstream_path) || undefined
}

function authSignature(auth: AdvancedCustomRouteAuth | undefined): string {
  if (!auth) return ''
  return [
    (auth.type || '').trim().toLowerCase(),
    (auth.name || '').trim().toLowerCase(),
    (auth.value || '').trim(),
  ].join('|')
}

// 三个文本入口的原生默认 auth：chat/responses 是 Bearer，messages 是 x-api-key。
const DEFAULT_ROUTE_AUTH_SIGNATURES = new Set(
  AUTOFILL_ENDPOINTS.map((endpoint) =>
    authSignature(
      getAdvancedCustomConverterDefaults('none', endpoint.path).auth
    )
  )
)

/** 一条已有路由实际发往的上游端点（显式 upstream_path、转换器目标或入口本身）。 */
function routeTargetEndpointKey(
  route: AdvancedCustomRoute
): AutofillEndpointKey | null {
  const explicit = endpointKeyFromUpstreamPath(
    (route.upstream_path || '').trim()
  )
  if (explicit) return explicit
  const incoming = (route.incoming_path || '').trim()
  const converter = normalizeConverter(route.converter)
  if (converter === 'none') return endpointKeyFromUpstreamPath(incoming)
  const defaults = getAdvancedCustomConverterDefaults(converter, incoming)
  return endpointKeyFromUpstreamPath(defaults.upstream_path)
}

/**
 * 新补路由的鉴权：
 * 1. 已有路由全部使用同一个「非默认」自定义 auth（自定义 header、query key、
 *    none 等）时整体继承——上游的鉴权方式通常是渠道级一致的；
 * 2. 否则沿用发往同一上游端点的已有路由的 auth（例如 chat 路由显式用
 *    x-api-key，则转 chat 的新路由也用它）；
 * 3. 都没有时退回目标入口的默认 auth：原生 messages 用 x-api-key，其余
 *    Bearer；转换路由用转换器默认值。
 */
function pickDraftAuth(
  routes: readonly AdvancedCustomRoute[],
  targetKey: AutofillEndpointKey,
  fallbackAuth?: AdvancedCustomRouteAuth
): AdvancedCustomRouteAuth | undefined {
  const forwarding = routes.filter(isForwardingRoute)
  if (forwarding.length === 0) return fallbackAuth
  const explicit = forwarding.filter((route) => route.auth)
  if (explicit.length === 0) return undefined

  const shared = explicit[0].auth as AdvancedCustomRouteAuth
  const sharedSignature = authSignature(shared)
  const allShareAuth =
    explicit.length === forwarding.length &&
    explicit.every((route) => authSignature(route.auth) === sharedSignature)
  if (allShareAuth && !DEFAULT_ROUTE_AUTH_SIGNATURES.has(sharedSignature)) {
    return { ...shared }
  }

  const targetMates = forwarding.filter(
    (route) => routeTargetEndpointKey(route) === targetKey
  )
  if (targetMates.length > 0 && targetMates.every((route) => route.auth)) {
    const mateAuth = targetMates[0].auth as AdvancedCustomRouteAuth
    const mateSignature = authSignature(mateAuth)
    if (
      targetMates.every((route) => authSignature(route.auth) === mateSignature)
    ) {
      return { ...mateAuth }
    }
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
    const probeEndpoint = probe?.endpoints?.[endpoint.key]
    const detail = probeEndpoint?.detail
    const detailCode = probeEndpoint?.detail_code
    const detailSnippet = probeEndpoint?.detail_snippet
    const detailStatus = probeEndpoint?.status_code
    const existing = findRoute(routes, endpoint)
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
        detailCode,
        detailSnippet,
        detailStatus,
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
        detailCode,
        detailSnippet,
        detailStatus,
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
        detailCode,
        detailSnippet,
        detailStatus,
      })
      const defaults = getAdvancedCustomConverterDefaults('none', endpoint.path)
      drafts.push(
        buildDraftRoute(
          endpoint.path,
          upstreamPath,
          'none',
          pickDraftAuth(routes, endpoint.key, defaults.auth)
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
        detailCode,
        detailSnippet,
        detailStatus,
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
          pickDraftAuth(routes, target, defaults.auth)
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
        detailCode,
        detailSnippet,
        detailStatus,
      })
      continue
    }
    rows.push({
      endpoint,
      kind: 'unsupported',
      converter: 'none',
      upstreamPath: endpoint.path,
      detail,
      detailCode,
      detailSnippet,
      detailStatus,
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
