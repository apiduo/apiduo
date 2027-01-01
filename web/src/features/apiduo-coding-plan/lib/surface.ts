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
import { useSystemConfigStore } from '@/stores/system-config-store'

/**
 * 实例级门面（surface）。
 *
 * - full：apiduo 全站壳（当前默认）。
 * - coding：独立运营极简门面（APIDUO_SURFACE=coding）：落地页 `/`、控制台 `/console`、
 *   仅白名单路由可达、无侧栏。surface 不是权限边界，鉴权仍由服务端路由/角色承担。
 */
export type CodingSurface = 'full' | 'coding'

export type CodingPlanPage = 'landing' | 'console' | 'admin'

export function resolveCodingSurface(value: unknown): CodingSurface {
  return value === 'coding' ? 'coding' : 'full'
}

/** 非 Hook 读取：路由 beforeLoad 守卫与登录后默认落点用。 */
export function currentCodingSurface(): CodingSurface {
  const fromStore = useSystemConfigStore.getState().config.surface
  if (fromStore === 'coding') return 'coding'
  // 启动早期 store 尚未同步接口结果时，回退本域名 localStorage 上次成功的 status 快照；
  // localStorage 按 origin 隔离，不会跨站污染。
  try {
    if (typeof window !== 'undefined') {
      const raw = window.localStorage.getItem('status')
      if (raw) {
        const parsed = JSON.parse(raw) as { surface?: unknown } | null
        if (parsed && parsed.surface === 'coding') return 'coding'
      }
    }
  } catch {
    // ignore storage/JSON errors
  }
  return 'full'
}

export function useCodingSurface(): CodingSurface {
  return useSystemConfigStore((state) =>
    resolveCodingSurface(state.config.surface)
  )
}

/** 按门面返回落地页、控制台与配置页路径。 */
export function codingPlanPath(
  surface: CodingSurface,
  page: CodingPlanPage
): string {
  if (page === 'admin') return '/system-settings/site/coding-plan'
  if (surface === 'coding') return page === 'console' ? '/console' : '/'
  return page === 'console' ? '/coding-plan/console' : '/coding-plan'
}

/** 登录成功且未带 redirect 时的默认落点：coding 门面回控制台，full 门面维持 dashboard。 */
export function defaultAuthenticatedPath(): string {
  return currentCodingSurface() === 'coding' ? '/console' : '/dashboard'
}

/** coding 门面对外公开 origin（接入命令展示）；full 门面保持当前浏览器 origin。 */
export function useCodingPublicOrigin(): string {
  const surface = useCodingSurface()
  const configured = useSystemConfigStore(
    (state) => state.config.codingPublicOrigin?.trim() ?? ''
  )
  if (surface === 'coding' && configured) {
    return configured.replace(/\/+$/, '')
  }
  return typeof window !== 'undefined' ? window.location.origin : ''
}

function normalizePathname(pathname: string): string {
  if (!pathname) return '/'
  const trimmed = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname
  return trimmed || '/'
}

/**
 * coding 门面路由白名单：登录/注册/找回密码、控制台、安全设置、法务、首启 setup、错误页、
 * 单点配置页直链与旧控制台入口（由路由重定向到 `/console`）。
 * 其余全站页面一律由根守卫重定向 `/`。
 */
const CODING_SURFACE_ALLOWED_EXACT = new Set([
  '/',
  '/console',
  '/sign-in',
  '/sign-up',
  '/register',
  '/forgot-password',
  '/reset',
  '/oauth',
  '/otp',
  '/user/reset',
  '/security',
  '/privacy-policy',
  '/user-agreement',
  '/setup',
  '/401',
  '/403',
  '/404',
  '/500',
  '/503',
  '/system-settings/site/coding-plan',
  // 落地页在 coding 门面下与 `/` 共用同一组件；旧控制台入口重定向到 `/console`。
  '/coding-plan',
  '/coding-plan/console',
])

const CODING_SURFACE_ALLOWED_PREFIXES = [
  '/oauth/',
  '/security/',
  '/setup/',
  '/errors/',
]

/** 判断 coding 门面下某路径是否放行。full 门面不走本判断。 */
export function isCodingSurfacePathAllowed(pathname: string): boolean {
  const path = normalizePathname(pathname)
  if (CODING_SURFACE_ALLOWED_EXACT.has(path)) return true
  return CODING_SURFACE_ALLOWED_PREFIXES.some((prefix) =>
    path.startsWith(prefix)
  )
}

/** 套餐卡 CTA 链接：直达控制台对应套餐购买弹窗，未登录把 plan 参数透传进 redirect。 */
export function planCheckoutHref(ctaHref: string, planId: number): string {
  if (ctaHref.startsWith('/sign-in')) {
    const [base, query] = ctaHref.split('?')
    const params = new URLSearchParams(query || '')
    const redirectTo = params.get('redirect') || '/console'
    const sep = redirectTo.includes('?') ? '&' : '?'
    params.set('redirect', `${redirectTo}${sep}plan=${planId}`)
    return `${base}?${params.toString()}`
  }
  const [base, hash] = ctaHref.split('#')
  const [path, query] = base.split('?')
  const params = new URLSearchParams(query || '')
  params.set('plan', String(planId))
  return `${path}?${params.toString()}${hash ? `#${hash}` : ''}`
}
