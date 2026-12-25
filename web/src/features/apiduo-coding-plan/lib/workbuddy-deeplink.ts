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
export const WORKBUDDY_PROMPT_MAX_CHARS = 8000
export const WORKBUDDY_DEEPLINK_URL_MAX_CHARS = 2048
/** 展开后 URL 的硬上限：超过后不再提供可打开的链接（提示词上限 8000 码点仍可能被模板放大）。 */
export const WORKBUDDY_DEEPLINK_EXPANDED_URL_MAX_CHARS = 16384

/**
 * 保存时静态预检的上界（与 Go 侧 `NormalizeCodingPlanWorkBuddyLink` 同口径）：
 * 变量取值按 DNS / 令牌格式上界估算，内置默认模板按固定预算估算。
 * 变量码点上界：base_url 264（https:// + 253 主机名 + /v1）、key 47（sk-coding- + 40）、
 * label 63（DNS 单标签上限）、hover 264（「🔥Token多多就去 」11 + 253 主机名）。
 */
export const WORKBUDDY_DEFAULT_PROMPT_MAX_CHARS = 1024
const WORKBUDDY_DEFAULT_URL_BUDGET_CHARS = 128
const WORKBUDDY_VARIABLE_MAX_CHARS = {
  base_url: 264,
  key: 47,
  label: 63,
  hover: 264,
} as const
const WORKBUDDY_ENCODED_VARIABLE_MAX_CHARS = {
  base_url: 792,
  key: 47,
  label: 63,
  hover: 320,
} as const
const WORKBUDDY_EXPANDED_URL_LIMIT_MESSAGE =
  'The deep link exceeds the 16384 character limit.'
const TEMPLATE_VARIABLE_PATTERN = /\{(base_url|key|label|hover|prompt)\}/g

/**
 * WorkBuddy 深链的内置默认模板（运营未配置时生效）。
 *
 * 与「聊天客户端预设」同一套思路：URL 与提示词都是带 `{变量}` 的模板，后台可覆盖。
 * - URL 模板：`{prompt}` 替换为百分号编码后的提示词；`{base_url}` / `{key}` /
 *   `{label}` / `{hover}` 也按原文替换。
 * - 提示词模板：`{base_url}`（网关 /v1 地址）、`{key}`（sk-coding 明文令牌）、
 *   `{label}`（促销胶囊标签）、`{hover}`（胶囊悬停文案）。
 */
export const WORKBUDDY_DEEPLINK_URL_TEMPLATE =
  'workbuddy://task?action=start&skills=wb-models&model=default&permissionMode=default&prompt={prompt}'

export const WORKBUDDY_DEEPLINK_PROMPT_TEMPLATE = [
  '用 wb-models 技能把 Token Plan 网关的模型导入本机 WorkBuddy（~/.workbuddy/models.json）。',
  '网关：{base_url}',
  'API Key：{key}',
  '目标：全部模型（直接 GET {base_url}/models 拉取清单，不逐模型实测，直接生成最小可用条目）',
  '口径：',
  '- vendor 按 id 前缀映射：glm→GLM(lobe:zhipu) / kimi→Kimi(lobe:kimi) / deepseek→DeepSeek(lobe:deepseek) / minimax→MiniMax(lobe:minimax) / qwen→Qwen(lobe:qwen)',
  '- supportsToolCall=true、supportsImages=false、supportsReasoning=true、useCustomProtocol=false',
  '- 每个模型配 highlight 促销胶囊 {label}（icon 用厂商 lobe 图标）；hover 文案统一「{hover}」；倍率两位小数（无依据留空）；busyLevel=idle；不要加 🔥TD 胶囊',
  '- 默认不覆盖同名、新模型排最前',
  '做法：先 --stdin --check 预演 → 正式 --stdin 导入 → verify.py 回读核对',
].join('\n')

/** 后台保存的深链模板覆盖；空字符串表示该段使用内置默认。 */
export type WorkBuddyLinkTemplate = {
  url_template: string
  prompt_template: string
}

export const EMPTY_WORKBUDDY_LINK_TEMPLATE: WorkBuddyLinkTemplate = {
  url_template: '',
  prompt_template: '',
}

const WORKBUDDY_SPACE = /[\s\u0085]/
const LITERAL_TOKEN = /sk-coding-[a-zA-Z0-9]{40}/
const PUBLIC_TEMPLATE_WARNING =
  'Templates are public. Use {key} instead of pasting a token.'

function trimTemplate(value: unknown): string {
  if (typeof value !== 'string') return ''
  let start = 0
  let end = value.length
  while (start < end && WORKBUDDY_SPACE.test(value[start])) start++
  while (end > start && WORKBUDDY_SPACE.test(value[end - 1])) end--
  // 与 Go JSON 解码一致，避免旧缓存中的孤立代理码元使 encodeURIComponent 抛错。
  return value.slice(start, end).replaceAll(/\p{Surrogate}/gu, '\uFFFD')
}

/** 单字符经 encodeURIComponent 后的最坏长度（与 Go 侧 `workBuddyEncodedRuneLength` 同口径）。 */
function encodedRuneLength(char: string): number {
  const codePoint = char.codePointAt(0) ?? 0
  if (codePoint < 0x80) {
    return /^[A-Za-z0-9\-_.!~*'()]$/.test(char) ? 1 : 3
  }
  if (codePoint <= 0x7ff) return 6
  if (codePoint <= 0xffff) return 9
  return 12
}

function encodedLength(text: string): number {
  let total = 0
  for (const char of text) total += encodedRuneLength(char)
  return total
}

function codePointCount(text: string): number {
  let total = 0
  for (const _char of text) total++
  return total
}

/** 提示词模板按变量上界展开并编码后的最大字符数；空模板按内置默认提示词预算估算。 */
function maxEncodedPromptLength(promptTemplate: string): number {
  if (!promptTemplate) return WORKBUDDY_DEFAULT_PROMPT_MAX_CHARS * 12
  const scanner = new RegExp(TEMPLATE_VARIABLE_PATTERN.source, 'g')
  let total = 0
  let last = 0
  for (const match of promptTemplate.matchAll(scanner)) {
    const index = match.index ?? 0
    total += encodedLength(promptTemplate.slice(last, index))
    switch (match[1]) {
      case 'base_url':
        total += WORKBUDDY_ENCODED_VARIABLE_MAX_CHARS.base_url
        break
      case 'key':
        total += WORKBUDDY_ENCODED_VARIABLE_MAX_CHARS.key
        break
      case 'label':
        total += WORKBUDDY_ENCODED_VARIABLE_MAX_CHARS.label
        break
      case 'hover':
        total += WORKBUDDY_ENCODED_VARIABLE_MAX_CHARS.hover
        break
      default:
        // {prompt} 不在提示词里替换，按字面量计入。
        total += encodedLength(match[0])
    }
    last = index + match[0].length
  }
  total += encodedLength(promptTemplate.slice(last))
  return total
}

/** 深链模板按变量上界展开后的最大码点数（保存/后台校验的静态预检口径）。 */
export function maxWorkBuddyExpandedURLLength(value: unknown): number {
  const raw =
    value && typeof value === 'object'
      ? (value as Partial<Record<keyof WorkBuddyLinkTemplate, unknown>>)
      : {}
  const url = trimTemplate(raw.url_template)
  const prompt = trimTemplate(raw.prompt_template)
  const promptLength = maxEncodedPromptLength(prompt)
  if (!url) return WORKBUDDY_DEFAULT_URL_BUDGET_CHARS + promptLength
  const scanner = new RegExp(TEMPLATE_VARIABLE_PATTERN.source, 'g')
  let total = 0
  let last = 0
  for (const match of url.matchAll(scanner)) {
    const index = match.index ?? 0
    total += codePointCount(url.slice(last, index))
    switch (match[1]) {
      case 'prompt':
        total += promptLength
        break
      case 'base_url':
        total += WORKBUDDY_VARIABLE_MAX_CHARS.base_url
        break
      case 'key':
        total += WORKBUDDY_VARIABLE_MAX_CHARS.key
        break
      case 'label':
        total += WORKBUDDY_VARIABLE_MAX_CHARS.label
        break
      case 'hover':
        total += WORKBUDDY_VARIABLE_MAX_CHARS.hover
        break
    }
    last = index + match[0].length
  }
  total += codePointCount(url.slice(last))
  return total
}

export function validateWorkBuddyLinkTemplate(value: unknown) {
  const raw =
    value && typeof value === 'object'
      ? (value as Partial<Record<keyof WorkBuddyLinkTemplate, unknown>>)
      : {}
  const url = trimTemplate(raw.url_template)
  const prompt = trimTemplate(raw.prompt_template)
  let urlError = ''
  if (url) {
    if ([...url].length > WORKBUDDY_DEEPLINK_URL_MAX_CHARS) {
      urlError = 'Deep link URL template must be 2048 characters or fewer'
    } else if (WORKBUDDY_SPACE.test(url)) {
      urlError = 'Deep link URL template must not contain whitespace'
    } else if (!url.startsWith('workbuddy://')) {
      urlError = 'Deep link URL template must start with workbuddy://'
    } else if (!url.includes('{prompt}')) {
      urlError = 'Deep link URL template must contain {prompt}'
    } else if (LITERAL_TOKEN.test(url)) {
      urlError = PUBLIC_TEMPLATE_WARNING
    }
  }
  let promptError = ''
  const promptTooLong = [...prompt].length > WORKBUDDY_PROMPT_MAX_CHARS
  if (promptTooLong) {
    promptError = 'Deep link prompt template must be 8000 characters or fewer'
  } else if (LITERAL_TOKEN.test(prompt)) {
    promptError = PUBLIC_TEMPLATE_WARNING
  }
  const template = { url_template: url, prompt_template: prompt }
  if (
    !urlError &&
    !promptError &&
    maxWorkBuddyExpandedURLLength(template) >
      WORKBUDDY_DEEPLINK_EXPANDED_URL_MAX_CHARS
  ) {
    urlError = WORKBUDDY_EXPANDED_URL_LIMIT_MESSAGE
  }
  return {
    template,
    safeTemplate:
      urlError || promptError ? EMPTY_WORKBUDDY_LINK_TEMPLATE : template,
    promptTooLong,
    urlError,
    promptError,
  }
}

export function normalizeWorkBuddyLinkTemplate(
  value: unknown
): WorkBuddyLinkTemplate {
  return validateWorkBuddyLinkTemplate(value).safeTemplate
}

export type WorkBuddyPromo = { label: string; hover: string }

export function workBuddyPromoForGateway(
  gatewayBaseUrl: string
): WorkBuddyPromo {
  let hostname: string
  try {
    hostname = new URL(gatewayBaseUrl).hostname
  } catch {
    hostname = ''
  }
  const label = hostname.split('.')[0]
  if (!label) {
    return { label: 'tokenplan', hover: '🔥Token多多就去 Token Plan' }
  }
  const brand = hostname.charAt(0).toUpperCase() + hostname.slice(1)
  return { label, hover: `🔥Token多多就去 ${brand}` }
}

/** 单遍替换模板变量：替换值不会被再次当作模板扫描。 */
function fillTemplate(
  template: string,
  values: Record<string, string>
): string {
  return template.replaceAll(
    TEMPLATE_VARIABLE_PATTERN,
    (match, name: string) => values[name] ?? match
  )
}

export type WorkBuddyImportInput = {
  gatewayBaseUrl: string
  apiKey: string
  /** 后台配置的模板覆盖；缺省或空字段回落内置默认。 */
  template?: Partial<WorkBuddyLinkTemplate> | null
}

function workBuddyImport(input: WorkBuddyImportInput) {
  const baseUrl = input.gatewayBaseUrl.replace(/\/+$/, '')
  const { label, hover } = workBuddyPromoForGateway(baseUrl)
  const variables = { base_url: baseUrl, key: input.apiKey, label, hover }
  const { template, safeTemplate, promptTooLong } =
    validateWorkBuddyLinkTemplate(input.template)
  // 直接传入超长提示词时仍提示超限，避免展开后放大或悄悄启动默认任务。
  if (promptTooLong) {
    return { prompt: template.prompt_template, variables, urlTemplate: '' }
  }
  const prompt = fillTemplate(
    safeTemplate.prompt_template || WORKBUDDY_DEEPLINK_PROMPT_TEMPLATE,
    variables
  )
  return {
    prompt,
    variables,
    urlTemplate: safeTemplate.url_template || WORKBUDDY_DEEPLINK_URL_TEMPLATE,
  }
}

export function buildWorkBuddyImportPrompt(
  input: WorkBuddyImportInput
): string {
  return workBuddyImport(input).prompt
}

export type WorkBuddyOverLimitReason = 'prompt' | 'url'

export type WorkBuddyDeepLink = {
  url: string
  prompt: string
  promptChars: number
  urlChars: number
  overLimit: boolean
  overLimitReason: WorkBuddyOverLimitReason | null
}

export function buildWorkBuddyDeepLink(
  input: WorkBuddyImportInput
): WorkBuddyDeepLink {
  const { prompt, variables, urlTemplate } = workBuddyImport(input)
  const promptChars = [...prompt].length
  if (promptChars > WORKBUDDY_PROMPT_MAX_CHARS) {
    return {
      url: '',
      prompt,
      promptChars,
      urlChars: 0,
      overLimit: true,
      overLimitReason: 'prompt',
    }
  }
  const url = fillTemplate(urlTemplate, {
    ...variables,
    prompt: encodeURIComponent(prompt),
  })
  const urlChars = [...url].length
  if (urlChars > WORKBUDDY_DEEPLINK_EXPANDED_URL_MAX_CHARS) {
    return {
      url: '',
      prompt,
      promptChars,
      urlChars,
      overLimit: true,
      overLimitReason: 'url',
    }
  }
  return {
    url,
    prompt,
    promptChars,
    urlChars,
    overLimit: false,
    overLimitReason: null,
  }
}
