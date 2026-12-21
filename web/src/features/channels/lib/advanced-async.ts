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
  AdvancedAsyncConfig,
  AdvancedAsyncFields,
  AdvancedAsyncQuery,
  AdvancedAsyncSubmit,
  AdvancedCustomRouteAuth,
} from '../types'

export const CHANNEL_TYPE_ADVANCED_ASYNC = 8001

export const ADVANCED_ASYNC_TASK_STATUSES = [
  'NOT_START',
  'SUBMITTED',
  'QUEUED',
  'IN_PROGRESS',
  'SUCCESS',
  'FAILURE',
  'UNKNOWN',
] as const

// APIDUO:image-async:BEGIN
/** 同步的 OpenAI Images 入口。异步协议不得复用它。 */
export const ADVANCED_ASYNC_SYNC_IMAGES_PATH = '/v1/images/generations'
// 8001 只做异步，这些同步入口不能被任何协议声明为入站路径。
export const ADVANCED_ASYNC_SYNC_ENTRY_PATHS = [
  ADVANCED_ASYNC_SYNC_IMAGES_PATH,
  '/v1/images/edits',
]

// 同步桥的上下限与后端 Validate 一致：前端先拦，运营不必等到保存失败。
export const ADVANCED_ASYNC_SYNC_BRIDGE_MAX_WAIT_SECONDS = 300
export const ADVANCED_ASYNC_SYNC_BRIDGE_MIN_POLL_MS = 500
export const ADVANCED_ASYNC_SYNC_BRIDGE_MAX_POLL_MS = 10000
export const ADVANCED_ASYNC_SYNC_BRIDGE_DEFAULT_POLL_MS = 2000

/**
 * 内置图像异步协议的默认入口（下游端点，可改）。
 *
 * 取网关自有的别名 /async/v1/images/generations，而不是静态路由
 * /v1/images/generations/async：后者命中后不经过分发器，图片动作头没人设置，
 * 任务会被记成视频动作；别名由分发器改道，动作正确。
 */
export const ADVANCED_ASYNC_IMAGE_ENTRY_PATH = '/async/v1/images/generations'

/**
 * 方舟协议的三条内置入口，客户端 base URL 怎么写都能对上：
 *
 *   base = https://apiduo.cn          → /contents/generations/tasks
 *   base = https://apiduo.cn/v1       → /v1/contents/generations/tasks
 *   base = https://apiduo.cn/api/v3   → /api/v3/contents/generations/tasks
 *
 * 前两条是网关的静态路由，第三条是 doubao 插件原生入口（模型不被插件
 * 认领时转交任务中继）。三条都不需要运营手填，这里只是把它们显示出来。
 */
export const ADVANCED_ASYNC_ARK_ENTRY_PATHS = [
  '/v1/contents/generations/tasks',
  '/contents/generations/tasks',
  '/api/v3/contents/generations/tasks',
]
// APIDUO:image-async:END

// APIDUO:builtin-upstream:BEGIN
/**
 * 方舟任务协议的上游报文模板。
 *
 * 单独成常量，而不是从协议预设里取：protocol 是客户端看到的形状，upstream
 * 是网关跟上游说话的形状，两者可以交叉（客户端用 Images 形状、上游是方舟）。
 * 固化成一份以后，运营只需要选一次，不用逐格填 dot-path、状态映射与 ID 位置。
 *
 * 模板只描述报文形状：路径是相对渠道 base URL 的，鉴权保留运营手填的值。
 */
export const ARK_TASK_UPSTREAM: Pick<
  AdvancedAsyncConfig,
  'submit' | 'query' | 'fields' | 'billing'
> = {
  submit: {
    upstream_path: '/api/v3/contents/generations/tasks',
    method: 'POST',
    content_type: 'json',
    auth: { type: 'header', name: 'Authorization', value: 'Bearer {api_key}' },
  },
  query: {
    upstream_path: '/api/v3/contents/generations/tasks/{task_id}',
    method: 'GET',
    task_id_param: 'task_id',
    task_id_location: 'path',
    auth: { type: 'header', name: 'Authorization', value: 'Bearer {api_key}' },
  },
  fields: {
    task_id_path: ['id'],
    task_id_paths: [['id'], ['task_id']],
    status_path: ['status'],
    result_url_path: ['content', 'video_url'],
    error_path: ['error', 'message'],
    status_map: {
      queued: 'QUEUED',
      running: 'IN_PROGRESS',
      succeeded: 'SUCCESS',
      failed: 'FAILURE',
      cancelled: 'FAILURE',
      expired: 'FAILURE',
    },
  },
  billing: {
    duration_path: ['duration'],
    default_seconds: 5,
  },
}

/**
 * 上游报文来源。ark 是固化模板（值仍然走自定义报文执行路径），mps 是网关
 * 内置驱动（upstream 落库），custom 由运营逐格描述。
 */
export type AdvancedAsyncUpstreamDriver = 'ark' | 'custom' | 'mps'

/**
 * 第一项必须是方舟：它覆盖绝大多数异步渠道，选一次即可提交，不需要理解
 * 报文形状。自定义报文排在后面，只有上游确实偏离模板时才需要它。
 */
// 顺序即推荐顺序：方舟是默认档，排第一；自定义是兜底，永远垫底。
export const ADVANCED_ASYNC_UPSTREAMS = [
  { value: 'ark', label: 'Ark task API' },
  { value: 'mps', label: 'Tencent MPS super resolution' },
  { value: 'custom', label: 'Custom wire format' },
] as const

/** 从配置推断当前用的是哪一档；模板被改过就退化成自定义。 */
export function detectAdvancedAsyncUpstream(
  config: AdvancedAsyncConfig
): AdvancedAsyncUpstreamDriver {
  const upstream = (config.upstream || '').trim().toLowerCase()
  if (upstream) return upstream === 'mps' ? 'mps' : 'custom'
  return isArkTaskUpstream(config) ? 'ark' : 'custom'
}

/**
 * 判断配置是否原封不动地落在方舟模板上。
 *
 * 只比对决定执行结果的字段，鉴权不参与：模板从不覆盖运营填的密钥，换一个
 * 密钥不该让「这是模板」失效。比对全部字段而不是只看路径，是为了让「改过
 * 一处」的配置立刻回到可编辑的自定义视图 —— 否则运营改完再打开，改动会被
 * 只读摘要藏起来。
 */
export function isArkTaskUpstream(config: AdvancedAsyncConfig): boolean {
  const submit = config.submit
  const query = config.query
  const fields = config.fields
  const billing = config.billing
  const sortEntries = (map: Record<string, string> | undefined) =>
    Object.entries(map || {}).sort(([left], [right]) =>
      left.localeCompare(right)
    )
  return (
    JSON.stringify({
      submit: [
        submit?.upstream_path,
        (submit?.method || 'POST').toUpperCase(),
        submit?.content_type || 'json',
      ],
      query: [
        query?.upstream_path,
        (query?.method || 'GET').toUpperCase(),
        query?.task_id_param || 'task_id',
        query?.task_id_location || 'query',
      ],
      fields: [
        fields?.task_id_paths?.length
          ? fields.task_id_paths
          : [fields?.task_id_path || []],
        fields?.status_path || [],
        fields?.result_url_path || [],
        fields?.progress_path || [],
        fields?.error_path || [],
        sortEntries(fields?.status_map),
      ],
      billing: [billing?.duration_path || [], billing?.default_seconds || 0],
    }) ===
    JSON.stringify({
      submit: [
        ARK_TASK_UPSTREAM.submit.upstream_path,
        ARK_TASK_UPSTREAM.submit.method,
        ARK_TASK_UPSTREAM.submit.content_type,
      ],
      query: [
        ARK_TASK_UPSTREAM.query.upstream_path,
        ARK_TASK_UPSTREAM.query.method,
        ARK_TASK_UPSTREAM.query.task_id_param,
        ARK_TASK_UPSTREAM.query.task_id_location,
      ],
      fields: [
        ARK_TASK_UPSTREAM.fields.task_id_paths,
        ARK_TASK_UPSTREAM.fields.status_path,
        ARK_TASK_UPSTREAM.fields.result_url_path,
        ARK_TASK_UPSTREAM.fields.progress_path || [],
        ARK_TASK_UPSTREAM.fields.error_path,
        sortEntries(ARK_TASK_UPSTREAM.fields.status_map),
      ],
      billing: [
        ARK_TASK_UPSTREAM.billing?.duration_path,
        ARK_TASK_UPSTREAM.billing?.default_seconds,
      ],
    })
  )
}

/**
 * 应用一档上游报文来源，只动上游那一段。
 *
 * 不碰 protocol / incoming_paths：客户端形状由协议下拉单独决定。鉴权与计费
 * 系数保留，它们是模板永远无法重建的运营输入。
 */
export function applyAdvancedAsyncUpstream(
  current: AdvancedAsyncConfig,
  driver: AdvancedAsyncUpstreamDriver
): AdvancedAsyncConfig {
  if (driver === 'ark') {
    return normalizeAdvancedAsyncConfig({
      ...current,
      upstream: undefined,
      ...ARK_TASK_UPSTREAM,
      submit: { ...ARK_TASK_UPSTREAM.submit, auth: current.submit?.auth },
      query: { ...ARK_TASK_UPSTREAM.query, auth: current.query?.auth },
      billing: {
        ...ARK_TASK_UPSTREAM.billing,
        factors: current.billing?.factors,
      },
    })
  }
  if (driver === 'mps') {
    // 内置驱动自带端点，stale 路径会触发「必须填 Base URL」的校验。
    return normalizeAdvancedAsyncConfig({
      ...current,
      upstream: 'mps',
      submit: { ...current.submit, upstream_path: '' },
      query: { ...current.query, upstream_path: '' },
    })
  }
  return normalizeAdvancedAsyncConfig({ ...current, upstream: undefined })
}

/** MPS 驱动的默认参数。桶与地域必须同账号同地域，所以桶留空由运营填。 */
export function createMPSUpstreamConfig(): Record<string, unknown> {
  return {
    bucket: '',
    region: 'ap-guangzhou',
    output_bucket: '',
    output_region: '',
    object_prefix: 'apiduo/sr/',
    sr_type: 'standard',
    percent_max: 10,
  }
}

/** 内置上游的最小必填项。与驱动侧的 Validate 对齐，前端先拦一道。 */
export function validateBuiltinUpstreamConfig(
  upstream: string,
  config: Record<string, unknown> | undefined
): string | null {
  if (!upstream) return null
  if (upstream === 'mps') {
    if (!String(config?.bucket ?? '').trim()) {
      return 'MPS needs a bucket: the upstream only reads objects from COS'
    }
    if (!String(config?.region ?? '').trim()) {
      return 'MPS needs the bucket region'
    }
  }
  return null
}
// APIDUO:builtin-upstream:END

/**
 * 新建配置的默认值就是方舟模板：绝大多数异步渠道接的是方舟任务协议，
 * 打开对话框即可保存，只有真正偏离模板的渠道才需要动下面的字段。
 */
export function createAdvancedAsyncConfig(): AdvancedAsyncConfig {
  return normalizeAdvancedAsyncConfig({
    protocol: 'ark',
    incoming_paths: [...ADVANCED_ASYNC_ARK_ENTRY_PATHS],
    ...ARK_TASK_UPSTREAM,
  })
}

export function parseAdvancedAsyncConfig(
  value: string | undefined
): AdvancedAsyncConfig | null {
  if (!value?.trim()) return null
  try {
    const parsed = JSON.parse(value)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return null
    }
    return normalizeAdvancedAsyncConfig(parsed as AdvancedAsyncConfig)
  } catch {
    return null
  }
}

export function stringifyAdvancedAsyncConfig(
  config: AdvancedAsyncConfig
): string {
  return JSON.stringify(normalizeAdvancedAsyncConfig(config), null, 2)
}

export function normalizeAdvancedAsyncConfig(
  config: AdvancedAsyncConfig
): AdvancedAsyncConfig {
  const submit: AdvancedAsyncSubmit = {
    upstream_path: (config.submit?.upstream_path || '').trim(),
    method: (config.submit?.method || 'POST').toUpperCase(),
    content_type: config.submit?.content_type || 'json',
    auth: normalizeAuth(config.submit?.auth),
  }
  const query: AdvancedAsyncQuery = {
    upstream_path: (config.query?.upstream_path || '').trim(),
    method: (config.query?.method || 'GET').toUpperCase(),
    task_id_param: (config.query?.task_id_param || 'task_id').trim(),
    task_id_location: config.query?.task_id_location || 'query',
    auth: normalizeAuth(config.query?.auth),
  }
  const fields = normalizeFields(config.fields)
  // A disabled bridge is dropped instead of stored: a permanent
  // `enabled:false` block reads like a switch someone forgot to flip, and the
  // backend treats an absent block as "this channel serves async only".
  //
  // 同步桥只属于 images 协议。切到 ark 后界面上不再显示这个开关，残留的块
  // 却会让后端 Validate 拒绝保存（"sync_bridge is only supported for the
  // images protocol"），而运营在表单里找不到任何相关控件。
  const protocol = (config.protocol || 'custom').trim().toLowerCase()
  const bridge =
    protocol === 'images' && config.sync_bridge?.enabled
      ? {
          enabled: true,
          max_wait_seconds: config.sync_bridge.max_wait_seconds || undefined,
          poll_interval_ms: config.sync_bridge.poll_interval_ms || undefined,
        }
      : undefined
  // 内置上游的两个键必须原样带过：上游驱动的参数集合随驱动而异，白名单
  // 重建会把新版本写的字段吞掉（与 billing.factors 是同一类事故）。
  const upstream = (config.upstream || '').trim().toLowerCase()
  const upstreamConfig =
    config.upstream_config && Object.keys(config.upstream_config).length > 0
      ? config.upstream_config
      : undefined
  return {
    protocol,
    upstream: upstream || undefined,
    upstream_config: upstreamConfig,
    incoming_paths: (config.incoming_paths || [])
      .map(normalizeIncomingPath)
      .filter(Boolean),
    submit,
    query,
    fields,
    sync_bridge: bridge,
    billing: {
      duration_path: (config.billing?.duration_path || [])
        .map((s) => s.trim())
        .filter(Boolean),
      default_seconds: config.billing?.default_seconds || undefined,
      token_fallback_price: config.billing?.token_fallback_price || undefined,
      // Carried through untouched: the panel cannot edit this table, so any
      // rebuild that drops it silently removes a live resolution surcharge.
      factors: config.billing?.factors?.length
        ? config.billing.factors
        : undefined,
    },
  }
}

/**
 * 入站路径除非带 {model} 否则是逐字相等：尾斜杠会让同一入口变成两条
 * 不同路径，保存时不报错、客户端却永远拿不到任务号。与后端 Validate 对齐。
 */
function normalizeIncomingPath(path: string): string {
  const trimmed = path.trim()
  return trimmed === '/' ? trimmed : trimmed.replace(/\/+$/, '')
}

function normalizeAuth(
  auth: AdvancedCustomRouteAuth | undefined
): AdvancedCustomRouteAuth | undefined {
  if (!auth) return undefined
  return {
    type: auth.type || 'header',
    name: (auth.name || '').trim(),
    value: (auth.value || '').trim(),
  }
}

function normalizeFields(
  fields: AdvancedAsyncFields | undefined
): AdvancedAsyncFields {
  const statusMap: Record<string, string> = {}
  for (const [vendorStatus, gatewayStatus] of Object.entries(
    fields?.status_map || {}
  )) {
    const key = vendorStatus.trim()
    const value = gatewayStatus.trim().toUpperCase()
    if (key && value) statusMap[key] = value
  }
  // 任务号拼写随上游不同（方舟 id、海螺 task_id），候选按顺序尝试、首个非空
  // 生效；旧的单条 task_id_path 在列表缺席时充当唯一候选，与后端同规则。
  const taskIDCandidates = (fields?.task_id_paths || [])
    .map((path) => (path || []).map((s) => s.trim()).filter(Boolean))
    .filter((path) => path.length > 0)
  const taskIDPath = (fields?.task_id_path || [])
    .map((s) => s.trim())
    .filter(Boolean)
  return {
    task_id_path: taskIDCandidates[0] || taskIDPath,
    task_id_paths: taskIDCandidates.length > 0 ? taskIDCandidates : undefined,
    status_path: (fields?.status_path || [])
      .map((s) => s.trim())
      .filter(Boolean),
    result_url_path: (fields?.result_url_path || [])
      .map((s) => s.trim())
      .filter(Boolean),
    progress_path: (fields?.progress_path || [])
      .map((s) => s.trim())
      .filter(Boolean),
    error_path: (fields?.error_path || []).map((s) => s.trim()).filter(Boolean),
    completion_tokens_path: (fields?.completion_tokens_path || [])
      .map((s) => s.trim())
      .filter(Boolean),
    total_tokens_path: (fields?.total_tokens_path || [])
      .map((s) => s.trim())
      .filter(Boolean),
    status_map: Object.keys(statusMap).length > 0 ? statusMap : undefined,
  }
}

export type AdvancedAsyncValidationError = { message: string }

export function validateAdvancedAsyncConfig(
  config: AdvancedAsyncConfig | null
): AdvancedAsyncValidationError | null {
  if (!config) {
    return { message: 'Async configuration is required' }
  }
  for (const path of config.incoming_paths || []) {
    if (!path.startsWith('/')) {
      return { message: 'Incoming path must start with /' }
    }
  }
  // 8001 的入站列表不能声明同步入口：那会把同步请求交给异步配置去处理。
  // 同步入口只能由渠道级的 sync_bridge 显式认领，见下面的校验。
  if (
    (config.incoming_paths || []).some((path) =>
      ADVANCED_ASYNC_SYNC_ENTRY_PATHS.includes(path.trim())
    )
  ) {
    return {
      message:
        'Async channels never serve synchronous traffic; /v1/images/generations cannot be an incoming path',
    }
  }
  if (config.sync_bridge?.enabled) {
    if ((config.protocol || 'custom').trim().toLowerCase() !== 'images') {
      return {
        message: 'sync_bridge is only supported for the images protocol',
      }
    }
    const wait = config.sync_bridge.max_wait_seconds || 0
    if (wait < 1 || wait > ADVANCED_ASYNC_SYNC_BRIDGE_MAX_WAIT_SECONDS) {
      return {
        message: `sync_bridge.max_wait_seconds must be between 1 and ${ADVANCED_ASYNC_SYNC_BRIDGE_MAX_WAIT_SECONDS} seconds`,
      }
    }
    const interval = config.sync_bridge.poll_interval_ms
    if (
      interval !== undefined &&
      (interval < ADVANCED_ASYNC_SYNC_BRIDGE_MIN_POLL_MS ||
        interval > ADVANCED_ASYNC_SYNC_BRIDGE_MAX_POLL_MS)
    ) {
      return {
        message: `sync_bridge.poll_interval_ms must be between ${ADVANCED_ASYNC_SYNC_BRIDGE_MIN_POLL_MS} and ${ADVANCED_ASYNC_SYNC_BRIDGE_MAX_POLL_MS} ms`,
      }
    }
  }
  const builtinUpstream = (config.upstream || '').trim()
  if (builtinUpstream) {
    // 内置驱动自带端点、动作、签名与字段路径，submit/query/fields 留空是
    // 正常的；只有驱动自己的必填项要在保存前拦住。
    const upstreamError = validateBuiltinUpstreamConfig(
      builtinUpstream,
      config.upstream_config
    )
    return upstreamError ? { message: upstreamError } : null
  }
  if (!config.submit?.upstream_path?.trim()) {
    return { message: 'Submit upstream path is required' }
  }
  if (!isFullHttpURLOrAbsolutePath(config.submit.upstream_path)) {
    return {
      message:
        'Submit upstream path must be a full URL or a path starting with /',
    }
  }
  if (!config.query?.upstream_path?.trim()) {
    return { message: 'Query upstream path is required' }
  }
  if (!isFullHttpURLOrAbsolutePath(config.query.upstream_path)) {
    return {
      message:
        'Query upstream path must be a full URL or a path starting with /',
    }
  }
  if (
    config.query.task_id_location === 'path' &&
    !config.query.upstream_path.includes('{task_id}')
  ) {
    return {
      message:
        'Query path must contain {task_id} when the id travels in the path',
    }
  }
  const hasTaskIDPath =
    (config.fields?.task_id_paths || []).some(
      (path) => (path || []).length > 0
    ) || Boolean(config.fields?.task_id_path?.length)
  if (!hasTaskIDPath) {
    return { message: 'Task id path is required' }
  }
  if (!config.fields?.status_path?.length) {
    return { message: 'Status path is required' }
  }
  for (const [vendorStatus, gatewayStatus] of Object.entries(
    config.fields.status_map || {}
  )) {
    if (!ADVANCED_ASYNC_TASK_STATUSES.includes(gatewayStatus as never)) {
      return {
        message: `Status mapping for "${vendorStatus}" is not a task status`,
      }
    }
  }
  const submitAuthError = validateAuth(config.submit.auth)
  if (submitAuthError) return { message: submitAuthError }
  const queryAuthError = validateAuth(config.query.auth)
  if (queryAuthError) return { message: queryAuthError }
  return null
}

function validateAuth(
  auth: AdvancedCustomRouteAuth | undefined
): string | null {
  if (!auth || auth.type === 'none') return null
  if (auth.type !== 'header' && auth.type !== 'query') {
    return 'Auth type is invalid'
  }
  if (!auth.name?.trim()) return 'Auth name is required'
  if (!auth.value?.trim()) return 'Auth value is required'
  return null
}

function isFullHttpURLOrAbsolutePath(value: string): boolean {
  if (value.startsWith('/')) return !value.startsWith('//')
  try {
    const parsed = new URL(value)
    return (
      Boolean(parsed.host) &&
      (parsed.protocol === 'http:' || parsed.protocol === 'https:')
    )
  } catch {
    return false
  }
}

export function parsePathInput(value: string): string[] {
  return value
    .split(/[.,]/)
    .map((segment) => segment.trim())
    .filter(Boolean)
}

export function formatPathInput(path: string[] | undefined): string {
  return (path || []).join('.')
}

export function parseStatusMapInput(value: string): Record<string, string> {
  const map: Record<string, string> = {}
  for (const line of value.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed) continue
    const separator = trimmed.includes('=') ? '=' : ':'
    const index = trimmed.indexOf(separator)
    if (index <= 0) continue
    const key = trimmed.slice(0, index).trim()
    const status = trimmed
      .slice(index + 1)
      .trim()
      .toUpperCase()
    if (key && status) map[key] = status
  }
  return map
}

export function formatStatusMapInput(
  map: Record<string, string> | undefined
): string {
  return Object.entries(map || {})
    .map(([key, value]) => `${key} = ${value}`)
    .join('\n')
}

// APIDUO:advanced-async-preset:BEGIN
//
// 协议预设：面板让人回答的是「这条渠道说哪一套内置协议」，而不是「对方
// query 端点的状态字段在第几层 dot-path」。协议固定的是**形状**与默认值，
// 不固定地址 —— 同一套形状在不同供应商那里路径并不一致，所以上下游端点
// 始终可改，预设只是把常见值填好。
export type AdvancedAsyncProtocol = 'images' | 'ark' | 'custom'

export type AdvancedAsyncProtocolPreset = {
  value: AdvancedAsyncProtocol
  label: string
  description: string
  /** Custom keeps whatever the operator already typed. */
  config?: AdvancedAsyncConfig
}

// 内置 images 形状：提交拿任务号，GET <入站>/{id} 拿标准 Images 响应。
// 入站默认 /async/v1/images/generations（网关别名），与同步入口分开。
const IMAGES_CONFIG: AdvancedAsyncConfig = {
  protocol: 'images',
  incoming_paths: [ADVANCED_ASYNC_IMAGE_ENTRY_PATH],
  submit: {
    upstream_path: '/v1/images/generations',
    method: 'POST',
    content_type: 'json',
    auth: { type: 'header', name: 'Authorization', value: 'Bearer {api_key}' },
  },
  query: {
    upstream_path: '/v1/images/generations/{task_id}',
    method: 'GET',
    task_id_param: 'task_id',
    task_id_location: 'path',
    auth: { type: 'header', name: 'Authorization', value: 'Bearer {api_key}' },
  },
  fields: {
    task_id_path: ['id'],
    task_id_paths: [['id'], ['task_id']],
    status_path: ['status'],
    result_url_path: ['data', '0', 'url'],
    error_path: ['error', 'message'],
    status_map: {
      queued: 'QUEUED',
      pending: 'QUEUED',
      in_progress: 'IN_PROGRESS',
      processing: 'IN_PROGRESS',
      completed: 'SUCCESS',
      succeeded: 'SUCCESS',
      failed: 'FAILURE',
    },
  },
}

// 内置方舟任务形状：提交与查询都在 /api/v3/contents/generations/tasks，
// 入站沿用网关自有的 /v1/video/generations；方舟原生路径由别名转发过来。
// 上游那一段直接复用 ARK_TASK_UPSTREAM，模板只有一份。
const ARK_CONFIG: AdvancedAsyncConfig = {
  protocol: 'ark',
  incoming_paths: [...ADVANCED_ASYNC_ARK_ENTRY_PATHS],
  ...ARK_TASK_UPSTREAM,
}

export const ADVANCED_ASYNC_PROTOCOLS: AdvancedAsyncProtocolPreset[] = [
  {
    value: 'images',
    label: 'Images',
    description:
      'Submit answers a task id; GET <incoming>/{id} answers a standard Images response.',
    config: IMAGES_CONFIG,
  },
  {
    value: 'ark',
    label: 'Ark',
    description:
      'Volcengine Ark task API: POST /api/v3/contents/generations/tasks, polled by task id.',
    config: ARK_CONFIG,
  },
]

// 本期只提供两种客户端形状：Images 与 Ark。两者都只要求「上游本身返回任务号」，
// 差别只在轮询回来的响应长什么样。custom 不再作为可选项 —— 历史配置（字段缺失
// 或写成 custom）仍要能打开，所以单独留一条只读项。
export const ADVANCED_ASYNC_LEGACY_PROTOCOL: AdvancedAsyncProtocolPreset = {
  value: 'custom',
  label: 'Custom (legacy)',
  description:
    'Saved before the protocol was narrowed to Images and Ark. Pick one of them to rewrite the shape.',
}

// detectAdvancedAsyncProtocol reads the persisted protocol first and only
// falls back to endpoint heuristics for configs written before it existed.
export function detectAdvancedAsyncProtocol(
  config: AdvancedAsyncConfig
): AdvancedAsyncProtocol {
  if (!config) return 'custom'
  const declared = (config.protocol || '').trim().toLowerCase()
  if (declared === 'images' || declared === 'ark') return declared
  const upstream = (config.submit?.upstream_path || '').trim()
  if (upstream === '/api/v3/contents/generations/tasks') return 'ark'
  if (upstream.startsWith(ADVANCED_ASYNC_SYNC_IMAGES_PATH)) return 'images'
  return 'custom'
}

// applyAdvancedAsyncProtocol swaps in a preset while keeping what a preset can
// never reconstruct. Auth usually carries a hand-written template, and the
// factor table has no editor at all, so resetting either loses operator input.
export function applyAdvancedAsyncProtocol(
  current: AdvancedAsyncConfig,
  protocol: AdvancedAsyncProtocol
): AdvancedAsyncConfig {
  const preset = ADVANCED_ASYNC_PROTOCOLS.find(
    (candidate) => candidate.value === protocol
  )
  if (!preset?.config) return current
  return normalizeAdvancedAsyncConfig({
    ...preset.config,
    protocol,
    submit: { ...preset.config.submit, auth: current.submit?.auth },
    query: { ...preset.config.query, auth: current.query?.auth },
    billing: {
      ...preset.config.billing,
      factors: current.billing?.factors,
    },
  })
}
// APIDUO:advanced-async-preset:END

export function getAdvancedAsyncStats(value: string | undefined): {
  configured: boolean
  valid: boolean
  incomingPaths: string[]
} {
  const config = parseAdvancedAsyncConfig(value)
  if (!config) return { configured: false, valid: false, incomingPaths: [] }
  return {
    configured: true,
    valid: validateAdvancedAsyncConfig(config) === null,
    incomingPaths: config.incoming_paths || [],
  }
}
