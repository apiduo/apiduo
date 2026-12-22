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
/**
 * 渠道级图片协议（`settings.image_protocol`）的读写。
 *
 * 协议本身的语义在后端：`enabled` / `upstream` / `primary_path` / `edit_path`。
 * 这里只做「保留其它设置、剪掉空字段、关掉就删键」的收敛，避免页面上出现
 * `{"enabled": false}` 这种既占位又误导的存储形态。
 */

export type ImageProtocolSettings = {
  enabled?: boolean
  upstream?: string
  edit_path?: string
  enhance?: ImageEnhanceSettings | null
}

/** 编排里一次模型调用。size/prompt 的取值与后端 dto 包的 EnhanceSize / EnhancePrompt 常量一一对应。 */
export type ImageEnhanceStep = {
  model?: string
  /** 选路分组；空 = 跟随调用方的分组。 */
  group?: string
  size?: 'target' | 'none'
  prompt?: 'none' | 'client' | 'fixed'
  prompt_value?: string
}

export type ImageEnhanceSettings = {
  enabled?: boolean
  /** 输出上限（长边）：请求超过就截断执行，不报错。0 表示不限。 */
  max_output?: number
  /** 面积准入上限（总像素）；超限在基座生成前拒绝，0 或缺席不额外限制。 */
  max_output_pixels?: number
  /**
   * 基座这一步能出的长边上限（像素）。0 表示不声明。
   *
   * 不参与倍率计算：倍率永远是「步骤要交付的 size ÷ 基座实际出图的 size」。
   * 它只决定发往基座的 size 截到多少，让「客户要 8K、基座只出 4K」成为
   * 可交付的请求而不是 400。
   */
  base_max_size?: number
  /** 整条链的预算秒数；0 用后端默认 90。 */
  timeout_seconds?: number
  steps?: ImageEnhanceStep[]
}

/** 后端 `dto.MaxEnhanceSteps`：基础生图之外最多再追加两步。 */
export const MAX_ENHANCE_STEPS = 2

/**
 * 上游的图像端点约定。label 只描述**协议形状**，不绑型号：
 * 方舟换一代模型（seedream 5 / 6）布局不变，写死型号的选项会在下一代
 * 变成错误信息；OpenAI 这边同理，dall-e / gpt-image-1 / gpt-image-2 都是
 * 同一套 generations + edits 布局。
 *
 * `value` 是存储值，直接写协议名（ark / openai）；不保留历史型号名，
 * 旧配置在渠道编辑页重新选一次即可。
 */
export const IMAGE_PROTOCOL_UPSTREAMS = [
  { value: 'ark', label: 'ARK protocol (single endpoint)' },
  { value: 'openai', label: 'OpenAI protocol (dual endpoint)' },
  { value: 'gemini', label: 'Gemini protocol (generateContent)' },
] as const

const DEFAULT_UPSTREAM = IMAGE_PROTOCOL_UPSTREAMS[0].value

/**
 * 与后端 `dto.NormalizeImageUpstream` 同一份映射。
 *
 * 0.0.74 之前存储值写的是型号名（seedream / gpt-image-2），改名成协议名时
 * 没有做数据迁移：老渠道的 settings 里仍是旧字符串。后端已在读取侧兼容
 * （否则每次图片请求都 400），前端也得跟上——否则下拉里找不到匹配项，
 * 界面上直接显示一个裸的 `seedream`，用户既看不懂也选不回原值。
 */
export function normalizeImageUpstream(raw: string): string {
  switch (raw.trim().toLowerCase()) {
    case 'seedream':
      return 'ark'
    case 'gpt-image-2':
      return 'openai'
    default:
      // 未知值也收敛成小写，与后端 `strings.ToLower` 一致：
      // 两边归一口径不同时，界面上会出现「选了但存不回去」的假象。
      return raw.trim().toLowerCase()
  }
}

function parseSettings(settingsJson?: string): Record<string, unknown> {
  if (!settingsJson?.trim()) return {}
  try {
    const parsed: unknown = JSON.parse(settingsJson)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>
    }
  } catch {
    // 坏 JSON 当空设置：页面上的改动会整体覆盖，和保存行为一致。
  }
  return {}
}

function trimmed(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

/** 非负整数；非法值一律 0（= 不设）。负数和 NaN 落到 0 比保留原值安全。 */
function nonNegativeInt(value: unknown): number {
  const parsed = typeof value === 'number' ? value : Number(value)
  if (!Number.isFinite(parsed) || parsed <= 0) return 0
  return Math.floor(parsed)
}

function readEnhanceStep(raw: unknown): ImageEnhanceStep | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const step = raw as Record<string, unknown>
  // model 为空也要保留：开关刚打开时第一步还没填，丢了它这个开关就永远打不开
  // （写回时被过滤 → 读回来是 null → 开关回到关闭）。非法由后端校验拦。
  const model = trimmed(step.model)
  const size = trimmed(step.size).toLowerCase()
  const prompt = trimmed(step.prompt).toLowerCase()
  const result: ImageEnhanceStep = {
    model,
    size: size === 'none' ? 'none' : 'target',
    prompt:
      prompt === 'client' || prompt === 'fixed'
        ? (prompt as 'client' | 'fixed')
        : 'none',
    prompt_value: trimmed(step.prompt_value),
  }
  // 空分组不落键：缺这个键才等于「跟随调用方」，也保证老配置的往返结果不变。
  const group = trimmed(step.group)
  if (group) result.group = group
  return result
}

/**
 * 读 `image_protocol.enhance`。
 *
 * `steps` 不是数组、或某一步没有 model 时整步丢弃：编排少一步比多一步安全 ——
 * 多一步会真的多调一次上游，少一步只是行为退化成今天的样子。
 */
function readEnhance(raw: unknown): ImageEnhanceSettings | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const config = raw as Record<string, unknown>
  const steps = Array.isArray(config.steps)
    ? config.steps
        .map(readEnhanceStep)
        .filter((step): step is ImageEnhanceStep => step !== null)
        .slice(0, MAX_ENHANCE_STEPS)
    : []
  const enabled = config.enabled === true
  // 没开、或开了却没有一步可执行，都当没配：写回时同样不落键，
  // 读与写对「空编排」的口径必须一致，否则页面保存一次就会多出一个空壳。
  if (!enabled || steps.length === 0) return null
  const settings: ImageEnhanceSettings = {
    enabled: true,
    max_output: nonNegativeInt(config.max_output),
    timeout_seconds: nonNegativeInt(config.timeout_seconds),
    steps,
  }
  // 0 不落键：读取结果必须与「从来没有过这个字段」逐字相同，否则老配置的
  // 往返断言会被一个新出现的 0 打破。
  const baseMaxSize = nonNegativeInt(config.base_max_size)
  if (baseMaxSize > 0) settings.base_max_size = baseMaxSize
  const maxOutputPixels = nonNegativeInt(config.max_output_pixels)
  if (maxOutputPixels > 0) settings.max_output_pixels = maxOutputPixels
  return settings
}

/**
 * 写 `image_protocol.enhance`。
 *
 * 白名单重建：只保留这里列出的键。给 `ImageEnhanceStep` /
 * `ImageEnhanceSettings` 加字段时必须同时改这里，否则新字段会被静默吞掉
 * ——`normalizeAdvancedAsyncConfig` 吞掉 `billing.factors` 就是这么来的。
 */
function writeEnhance(
  next: ImageEnhanceSettings | null | undefined
): Record<string, unknown> | null {
  if (!next?.enabled) return null
  const steps = (next.steps ?? [])
    .map((step) => {
      const model = trimmed(step.model)
      const entry: Record<string, unknown> = {
        model,
        size: step.size === 'none' ? 'none' : 'target',
        prompt:
          step.prompt === 'client' || step.prompt === 'fixed'
            ? step.prompt
            : 'none',
      }
      // 空分组不落键：存储里缺这个键才等于「跟随调用方」，
      // 写成 "" 会让后端拿空串去选路。
      const group = trimmed(step.group)
      if (group) entry.group = group
      // fixed 选中态必须保留，哪怕文本还没填：输入框只在 prompt === 'fixed'
      // 时渲染，在这里退回 none 会让「固定文本」一点击就被打回「不传提示词」，
      // 用户永远没有机会输入文本（选中即被写回覆盖）。空文本不落 prompt_value
      // 键，保存时由后端校验拦下缺失的固定文本。
      if (entry.prompt === 'fixed') {
        const value = trimmed(step.prompt_value)
        if (value) entry.prompt_value = value
      }
      return entry
    })
    .slice(0, MAX_ENHANCE_STEPS)
  if (steps.length === 0) return null
  const config: Record<string, unknown> = { enabled: true, steps }
  const maxOutput = nonNegativeInt(next.max_output)
  if (maxOutput > 0) config.max_output = maxOutput
  const maxOutputPixels = nonNegativeInt(next.max_output_pixels)
  if (maxOutputPixels > 0) config.max_output_pixels = maxOutputPixels
  const baseMaxSize = nonNegativeInt(next.base_max_size)
  if (baseMaxSize > 0) config.base_max_size = baseMaxSize
  const timeout = nonNegativeInt(next.timeout_seconds)
  if (timeout > 0) config.timeout_seconds = timeout
  return config
}

export function readImageProtocol(
  settingsJson?: string
): ImageProtocolSettings | null {
  const raw = parseSettings(settingsJson).image_protocol
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const config = raw as Record<string, unknown>
  const enabled = config.enabled === true
  const enhance = readEnhance(config.enhance)
  return {
    enabled,
    upstream: normalizeImageUpstream(
      trimmed(config.upstream) || DEFAULT_UPSTREAM
    ),
    edit_path: trimmed(config.edit_path),
    // 没配编排时不出现这个键：读取结果与「从来没有过功能」逐字相同，
    // 老配置的往返断言不会被一个新出现的 null 打破。
    ...(enhance ? { enhance } : {}),
  }
}

export function writeImageProtocol(
  settingsJson: string | undefined,
  next: ImageProtocolSettings | null
): string {
  const settings = parseSettings(settingsJson)
  if (!next?.enabled) {
    delete settings.image_protocol
    return JSON.stringify(settings)
  }
  const config: Record<string, unknown> = {
    enabled: true,
    upstream: trimmed(next.upstream) || DEFAULT_UPSTREAM,
  }
  // 主端点只有 settings.primary_endpoint 一处，协议里不再存 primary_path：
  // 两个字段并存时谁生效取决于读取顺序，界面会照 A 显示、请求按 B 发。
  // 这里不写它，老配置下次保存时自然被清掉。
  if (trimmed(next.edit_path)) config.edit_path = trimmed(next.edit_path)
  // 编排：没有步骤就不写键，避免存储里留一个「开了但没配」的空壳。
  const enhance = writeEnhance(next.enhance)
  if (enhance) config.enhance = enhance
  settings.image_protocol = config
  return JSON.stringify(settings)
}
