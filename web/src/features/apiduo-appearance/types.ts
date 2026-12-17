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
 * The shapes `apiduo-appearance.css` knows how to draw.
 *
 * Closed set. The server validates against the same list: a style the
 * stylesheet does not implement would leave apiduo surfaces undecorated, which
 * reads as a bug rather than as a choice.
 */
export const APIDUO_EFFECT_STYLES = [
  'flow',
  'rainbow',
  'spotlight',
  'sheen',
  'pulse',
  'none',
] as const

export type ApiduoEffectStyle = (typeof APIDUO_EFFECT_STYLES)[number]

/**
 * Site-wide looks. `classic` is the upstream appearance (no override); the
 * rest map one-to-one onto the visual families drawn by
 * `web/src/styles/apiduo-tech.css`:
 *
 *   neon       深色霓虹 / 赛博科技 (dark canvas, cyan-pink neon, scanlines, grid)
 *   glass      玻璃拟态 Glassmorphism (frosted translucent cards on colour glow)
 *   swiss      未来极简 / 瑞士网格 (whitespace, strict grid, ink + one accent)
 *   tech-aurora Aurora / 流体渐变 (mesh gradient aurora blobs, violet/cyan/green)
 *   hud        3D 空间 / 全息 HUD (deep space, cyan-amber instrumentation)
 *   terminal   终端 / 代码美学 (green-screen mono, prompt framing)
 *   bento      Bento / 参数化卡片 (bright tiled cards, vivid multi-accent)
 *   brutal     科技粗野主义 Tech Brutalism (thick ink borders, hard shadows)
 *   y2k        Retro-Futurism / Y2K (chrome pink-cyan-violet, star field)
 *   enterprise 企业可信 AI 风 (light canvas, clear blue-slate, calm)
 *
 * Must stay in step with `ApiduoTemplates` on the server: an id missing there
 * is rejected on save, and a missing stylesheet rule would silently look like
 * no template at all.
 */
export const APIDUO_SITE_TEMPLATES = [
  'classic',
  'neon',
  'glass',
  'swiss',
  'tech-aurora',
  'hud',
  'terminal',
  'bento',
  'brutal',
  'y2k',
  'enterprise',
  'christmas',
  'new-year',
] as const

export type ApiduoSiteTemplateId = (typeof APIDUO_SITE_TEMPLATES)[number]

/**
 * Site-wide palettes.
 *
 * `''` means no holiday. The rest must stay in step with `ApiduoHolidays` on
 * the server: the console offers what the server will accept, and an unknown
 * value there is normalised away rather than stored.
 */
export const APIDUO_HOLIDAY_IDS = [
  'spring-festival',
  'mid-autumn',
  'national-day',
  'halloween',
  'christmas',
] as const

export type ApiduoHolidayId = (typeof APIDUO_HOLIDAY_IDS)[number]

export type ApiduoHoliday = '' | ApiduoHolidayId

/**
 * Per-hostname override of the sign-in copy.
 *
 * `host` is a bare hostname (`aapi.cn`) or a subdomain wildcard
 * (`*.example.com`). Empty text fields inherit the site-wide `login_*` value,
 * which itself falls back to the localized built-in default; an omitted
 * `domain_enabled` inherits the site switch while an explicit boolean
 * overrides it for this host only.
 */
export type ApiduoLoginDomainRule = {
  host: string
  slogan?: string
  subtitle?: string
  domain_slogan?: string
  domain_label?: string
  domain_url?: string
  domain_enabled?: boolean
}

/** Payload of `GET /api/appearance`. */
export type ApiduoAppearance = {
  /** Site-wide template; independent of `enabled`. */
  template: ApiduoSiteTemplateId
  enabled: boolean
  style: ApiduoEffectStyle
  /** Any CSS colour. Empty means "follow the theme". */
  color: string
  speed_ms: number
  ring_px: number
  tail_deg: number
  glow: boolean
  holiday: ApiduoHoliday
  /** MM-DD. Both empty means "on whenever a holiday is named". */
  holiday_from: string
  holiday_to: string
  /**
   * Sign-in page copy, editable per site (white-label instances differ by
   * domain). Empty fields fall back to the localized built-in default in
   * `features/apiduo-login/slogan.ts`, so an untouched install keeps the
   * shipped slogan in every language.
   */
  login_slogan: string
  login_subtitle: string
  login_domain_slogan: string
  login_domain: string
  login_domain_url: string
  /** False hides the whole domain badge (slogan line + domain). */
  login_domain_enabled: boolean
  /** Hostname-matched overrides of the fields above. */
  login_domain_rules: ApiduoLoginDomainRule[]
}

export type ApiduoAppearanceResponse = {
  success: boolean
  message: string
  data: ApiduoAppearance
}

/**
 * The shape the provider writes into `:root`.
 *
 * Kept separate from {@link ApiduoAppearance} because the console edits
 * snapshots taken at load time, and the runtime only ever needs the derived
 * CSS variables.
 */
export type ApiduoAppearanceVars = {
  color?: string
  speed: string
  ring: string
  tail: string
  glow: boolean
  style: ApiduoEffectStyle
}
