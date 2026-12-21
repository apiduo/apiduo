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
import Anthropic from '@lobehub/icons/es/Anthropic/components/Mono.js'
import Claude from '@lobehub/icons/es/Claude/components/Mono.js'
import DeepSeek from '@lobehub/icons/es/DeepSeek/components/Mono.js'
import Flux from '@lobehub/icons/es/Flux/components/Mono.js'
import Gemini from '@lobehub/icons/es/Gemini/components/Mono.js'
import Google from '@lobehub/icons/es/Google/components/Mono.js'
import Grok from '@lobehub/icons/es/Grok/components/Mono.js'
import Jimeng from '@lobehub/icons/es/Jimeng/components/Mono.js'
import Kling from '@lobehub/icons/es/Kling/components/Mono.js'
import Midjourney from '@lobehub/icons/es/Midjourney/components/Mono.js'
import Mistral from '@lobehub/icons/es/Mistral/components/Mono.js'
import NanoBanana from '@lobehub/icons/es/NanoBanana/components/Mono.js'
import OpenAI from '@lobehub/icons/es/OpenAI/components/Mono.js'
import Qwen from '@lobehub/icons/es/Qwen/components/Mono.js'
import Sora from '@lobehub/icons/es/Sora/components/Mono.js'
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
import type { IconType } from '@lobehub/icons/es/types'

/**
 * Logo marks for the sign-in aggregation network, from `@lobehub/icons` (the
 * same source the playground and the logs page already use).
 *
 * All are the Mono cut: the marks sit on glass chips tinted by the active site
 * template, so they inherit `currentColor` instead of fighting the surface with
 * a fixed brand colour. Static imports keep the login chunk self-contained —
 * the marks are on the first paint and never pop in after a lazy chunk lands.
 */
export type BrandMarkKey =
  | 'openai'
  | 'anthropic'
  | 'gemini'
  | 'deepseek'
  | 'qwen'
  | 'grok'
  | 'mistral'
  | 'claude'
  | 'nanoBanana'
  | 'jimeng'
  | 'flux'
  | 'midjourney'
  | 'sora'
  | 'google'
  | 'kling'

export const BRAND_MARKS: Record<BrandMarkKey, IconType> = {
  openai: OpenAI,
  anthropic: Anthropic,
  gemini: Gemini,
  deepseek: DeepSeek,
  qwen: Qwen,
  grok: Grok,
  mistral: Mistral,
  claude: Claude,
  nanoBanana: NanoBanana,
  jimeng: Jimeng,
  flux: Flux,
  midjourney: Midjourney,
  sora: Sora,
  google: Google,
  kling: Kling,
}
