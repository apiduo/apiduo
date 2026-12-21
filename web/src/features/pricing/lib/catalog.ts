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
import type { Modality, ModelCapability } from '../types'

/** Display key of each modality. Values are i18n source strings. */
export const MODALITY_LABEL: Record<Modality, string> = {
  text: 'Text',
  image: 'Image',
  audio: 'Audio',
  video: 'Video',
  file: 'File',
}

/** Display key of each capability. Values are i18n source strings. */
export const CAPABILITY_LABEL: Record<ModelCapability, string> = {
  function_calling: 'Function calling',
  streaming: 'Streaming',
  vision: 'Vision',
  json_mode: 'JSON mode',
  structured_output: 'Structured output',
  reasoning: 'Reasoning',
  system_prompt: 'System prompt',
  web_search: 'Web search',
  code_interpreter: 'Code interpreter',
  caching: 'Caching',
  embeddings: 'Embeddings',
}

/**
 * 能力分两类：模型能干什么（capability）与怎么调（protocol）。
 *
 * `streaming` 不是模型特性：同一个模型换个端点、换个请求参数就没有 SSE。
 * 把它和「视觉」「推理」放在同一组里，结果是恒真的项占掉分面首屏和矩阵首列
 * （本地 45/49 个模型都声明流式），反而把真正有区分度的项挤下去。
 */
export const PROTOCOL_CAPABILITIES: ModelCapability[] = [
  'function_calling',
  'json_mode',
  'structured_output',
  'caching',
  'streaming',
  'system_prompt',
]

/** 矩阵列的顺序：先模型能力，再调用协议；不按出现次数排。 */
export const CAPABILITY_ORDER: ModelCapability[] = [
  'vision',
  'reasoning',
  'web_search',
  'code_interpreter',
  'embeddings',
  ...PROTOCOL_CAPABILITIES,
]

export const isProtocolCapability = (value: string): boolean =>
  PROTOCOL_CAPABILITIES.includes(value as ModelCapability)

/**
 * 131072 tokens is written as "131K": the catalog stores the exact number, and
 * callers compare magnitudes, not the last three digits.
 */
export const formatContext = (tokens: number) =>
  tokens >= 1000 ? `${Math.round(tokens / 1000)}K` : String(tokens)
