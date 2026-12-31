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
 * What an image model can be asked for.
 *
 * The console does not ship a per-model parameter schema yet — the MCP
 * registry has one (`parameters.aspect_ratio` / `.resolution`) but it is not
 * exposed to the playground, so this table is a name-pattern stand-in. It is
 * deliberately conservative in one direction only: an unknown model is given
 * the full ratio matrix, because a DiT model that rejects a size answers with
 * a clear upstream error, while a picker that hides every ratio but 1:1 makes
 * the feature look broken for models that would have accepted them.
 *
 * Sizes are derived from an *area class* plus the ratio, not stored per
 * combination: 1K is 1024×1024 at 1:1 and 1360×768 at 16:9, which is how the
 * upstreams actually behave. Snapping to 16 px keeps the numbers legible and
 * off odd widths that some providers round anyway.
 */

export interface RatioSpec {
  id: string
  ar: number
  section: 'land' | 'sq' | 'port'
  /** `auto` means "let the model pick"; no size is sent. */
  auto?: boolean
}

export const RATIOS: readonly RatioSpec[] = [
  { id: 'auto', ar: 1, section: 'sq', auto: true },
  { id: '21:9', ar: 21 / 9, section: 'land' },
  { id: '2:1', ar: 2, section: 'land' },
  { id: '16:9', ar: 16 / 9, section: 'land' },
  { id: '3:2', ar: 1.5, section: 'land' },
  { id: '4:3', ar: 4 / 3, section: 'land' },
  { id: '5:4', ar: 1.25, section: 'land' },
  { id: '1:1', ar: 1, section: 'sq' },
  { id: '4:5', ar: 0.8, section: 'port' },
  { id: '3:4', ar: 0.75, section: 'port' },
  { id: '2:3', ar: 2 / 3, section: 'port' },
  { id: '9:16', ar: 9 / 16, section: 'port' },
  { id: '1:2', ar: 0.5, section: 'port' },
  { id: '9:21', ar: 9 / 21, section: 'port' },
] as const

export const RATIO_SECTIONS: ReadonlyArray<['land' | 'sq' | 'port', string]> = [
  ['land', 'Landscape'],
  ['sq', 'Square'],
  ['port', 'Portrait'],
]

export interface ResolutionSpec {
  id: string
  area: number
  label: string
  note: string
}

export const RESOLUTIONS: readonly ResolutionSpec[] = [
  { id: '768', area: 768 * 768, label: '768', note: 'Draft' },
  { id: '1024', area: 1024 * 1024, label: '1K', note: 'Standard' },
  { id: '1536', area: 1536 * 1536, label: '1.5K', note: 'High' },
  { id: '2048', area: 2048 * 2048, label: '2K', note: 'Upscaled' },
] as const

export function ratioOf(id: string): RatioSpec {
  return RATIOS.find((item) => item.id === id) ?? RATIOS[7]
}

export function resolutionOf(id: string): ResolutionSpec {
  return RESOLUTIONS.find((item) => item.id === id) ?? RESOLUTIONS[1]
}

const snap = (value: number) => Math.max(16, Math.round(value / 16) * 16)

/**
 * Pixel size for a (ratio, resolution) pair. Returns `undefined` for `auto`,
 * where sending a size at all would override the model's own choice.
 */
export function sizeFor(
  ratioId: string,
  resolutionId: string
): string | undefined {
  const ratio = ratioOf(ratioId)
  if (ratio.auto) return undefined
  const { area } = resolutionOf(resolutionId)
  const width = snap(Math.sqrt(area * ratio.ar))
  const height = snap(Math.sqrt(area / ratio.ar))
  return `${width}x${height}`
}

export interface ModelImageCapability {
  ratios: string[]
  resolutions: string[]
  maxCount: number
  /**
   * 参考图容量，0 = 该模型没有已知的编辑入口。与 ratios 同一哲学：只声明
   * 有把握的家族，未知家族给 0（不显示入口），因为一个不收参考图的渠道
   * 对 multipart 的回答是上游报错，而一个被静默丢弃参考图的渠道会假装
   * 成功——后者才是不能给的。
   */
  maxRefs: number
}

const ALL_RATIOS = RATIOS.map((item) => item.id)
const ALL_RES = RESOLUTIONS.map((item) => item.id)

/**
 * Families whose size argument is an enum, not a free pair. Sending anything
 * outside it is rejected upstream, so the picker must not offer it.
 */
const FIXED: ReadonlyArray<{
  match: RegExp
  ratios: string[]
  resolutions?: string[]
  maxCount?: number
  /** 编辑入口的参考图容量；缺省 0（不显示参考图入口） */
  maxRefs?: number
}> = [
  // DALL·E 3 takes exactly three shapes and one size, and n is always 1.
  // It has no edits endpoint that takes a reference at all.
  {
    match: /dall-e-3/i,
    ratios: ['1:1', '3:2', '2:3'],
    resolutions: ['1024'],
    maxCount: 1,
  },
  {
    match: /gpt-image-1/i,
    ratios: ['1:1', '3:2', '2:3'],
    resolutions: ['1024'],
    maxRefs: 16,
  },
  // DALL·E 2 is the one model whose edits endpoint takes exactly one square
  // PNG — the original /v1/images/edits contract.
  {
    match: /dall-e-2/i,
    ratios: ['1:1'],
    resolutions: ['1024'],
    maxCount: 1,
    maxRefs: 1,
  },
  // SD 1.5/XL inherit the 1024-ish buckets their LoRAs were trained on.
  {
    match: /(^|\/)sd[-_.]?(1\.5|xl|3)/i,
    ratios: ['1:1', '3:2', '2:3', '16:9', '9:16'],
    resolutions: ['768', '1024'],
  },
]

/**
 * 参考图容量按家族给，不按渠道给：同一家族的编辑契约是模型定的，不是渠道
 * 定的。数字与各家文档对齐——gpt-image-1 十六张、FLUX 3 十张（与 MCP 注册表
 * 的 max_ref_images 一致）、Seedream 十张（Ark 图生图上限）。没写进表里的
 * 家族一律 0：宁缺入口，不给一个会被静默丢弃参考图的入口。
 */
const REF_LIMITS: ReadonlyArray<{ match: RegExp; max: number }> = [
  { match: /(?:^|[/._-])flux(?:[/._-]|$)/i, max: 10 },
  { match: /seedream/i, max: 10 },
]

export function capabilityFor(model: string): ModelImageCapability {
  const fixed = FIXED.find((entry) => entry.match.test(model))
  if (fixed) {
    return {
      ratios: fixed.ratios,
      resolutions: fixed.resolutions ?? ['1024'],
      maxCount: fixed.maxCount ?? 4,
      maxRefs: fixed.maxRefs ?? refLimitOf(model),
    }
  }
  return {
    ratios: ALL_RATIOS,
    resolutions: ALL_RES,
    maxCount: 4,
    maxRefs: refLimitOf(model),
  }
}

function refLimitOf(model: string): number {
  return REF_LIMITS.find((entry) => entry.match.test(model))?.max ?? 0
}

// ---------------------------------------------------------------------------
// Contract-driven capability projection (primary path).
// capabilityFor() above is retained ONLY as a fallback for models that publish
// no operation_contracts.
// ---------------------------------------------------------------------------

/**
 * Map a model's image generation contract onto the composer's capability shape.
 * - size enum in pixels → exact pixel-derived ratios & resolutions;
 * - size value_format tier → 1K/1.5K/2K/3K/4K buckets restricted to SizeTiers (mapped to 1024/1536/2048);
 * - image param with max_items=0 or absent when hidden → maxRefs = 0;
 * - maxRefs unknown (param present, max_items undefined) → 0 refs on file multipart fallback,
 *   while contract JSON image[] mode still allows refs (caller checks image param existence separately).
 */
export function capabilityFromContract(
  view: import('@/lib/operation-contracts').OperationContractSummary
): ModelImageCapability {
  const sizeParam = view.params?.size
  const imageParam = view.params?.image
  const nParam = view.params?.n
  const ratioParam = view.params?.aspect_ratio

  let ratios: string[] = [...ALL_RATIOS]
  let resolutions: string[] = [...ALL_RES]

  // Ratios from explicit aspect_ratio enum if declared.
  if (ratioParam?.enum && ratioParam.enum.length > 0) {
    const allowed = ratioParam.enum
      .filter((v): v is string => typeof v === 'string')
      .map((r) => (RATIOS.some((x) => x.id === r) ? r : null))
      .filter((r): r is string => r !== null)
    if (allowed.length > 0) ratios = allowed
  } else if (sizeParam?.enum && sizeParam.enum.length > 0) {
    const values = sizeParam.enum.filter((v): v is string => typeof v === 'string')
    const pixelValues = values
      .map((v) => {
        const m = /^(\d+)x(\d+)$/.exec(v)
        return m ? { w: Number(m[1]), h: Number(m[2]) } : null
      })
      .filter((x): x is { w: number; h: number } => x !== null && x.w > 0 && x.h > 0)

    if (pixelValues.length > 0) {
      // Match each enum pixel size against RATIOS by its TRUE aspect ratio (w/h), not sizeFor() rounding.
      const matchedRatios = new Set<string>()
      for (const { w, h } of pixelValues) {
        const actualAr = w / h
        for (const r of RATIOS) {
          if (r.auto) continue
          if (Math.abs(actualAr - r.ar) / actualAr < 0.03) matchedRatios.add(r.id)
        }
      }
      // Pixel enum is a closed domain: only offer ratios the enum can produce (plus auto if size is optional).
      ratios = RATIOS.filter((r) => !r.auto && matchedRatios.has(r.id)).map((r) => r.id)
      if (!sizeParam.required) ratios = ['auto', ...ratios]
      if (ratios.length === 0 && !sizeParam.required) ratios = ['auto']
      // Resolutions from actual pixel areas.
      const resIds = new Set<string>()
      for (const { w, h } of pixelValues) {
        const area = w * h
        resIds.add(area <= 900 * 900 ? '768' : area <= 1250 * 1250 ? '1024' : area <= 1750 * 1750 ? '1536' : '2048')
      }
      resolutions = ALL_RES.filter((id) => resIds.has(id))
    } else {
      // Tier presets (e.g. 1K, 1.5K, 2K, 4K): map to closest available area bucket and keep ALL_RATIOS.
      const mappedRes: string[] = []
      for (const v of values) {
        const upper = v.toUpperCase()
        if (upper === '1K') mappedRes.push('1024')
        else if (upper === '1.5K') mappedRes.push('1536')
        else if (upper === '2K') mappedRes.push('2048')
        else if (upper === '4K' || upper === '3K') mappedRes.push('2048')
      }
      if (mappedRes.length > 0) {
        resolutions = ALL_RES.filter((id) => mappedRes.includes(id))
      }
    }
  }

  // Reference image capacity (contract first; never invent ref support).
  let maxRefs = 0
  if (imageParam) {
    if (imageParam.max_items !== undefined) {
      maxRefs = imageParam.max_items
    } else {
      maxRefs = 16
    }
  }

  const maxCount = view.async
    ? 1
    : nParam?.max !== undefined
      ? Math.max(1, Math.floor(nParam.max))
      : 4

  return { ratios, resolutions, maxCount, maxRefs }
}

/** Primary lookup: contract first, name-pattern regex only when contract is missing. */
export function capabilityForModel(
  model: string,
  contracts?: ReadonlyArray<import('@/lib/operation-contracts').OperationContractSummary>,
  preferredOperations: readonly string[] = ['images.generate', 'video.ark.create']
): ModelImageCapability {
  if (contracts && contracts.length > 0) {
    for (const op of preferredOperations) {
      const found = contracts.find((c) => c.operation === op)
      if (found) return capabilityFromContract(found)
    }
  }
  return capabilityFor(model)
}
