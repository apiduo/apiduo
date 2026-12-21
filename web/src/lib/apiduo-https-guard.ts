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
 * 生产站点只允许 HTTPS 承载会话。
 *
 * Refresh Cookie 带 Secure 属性：页面若落在 http:// 源上，浏览器既不会保存它，
 * 也不会把脚本可读的提示 Cookie 暴露给 document.cookie，表现为「登录成功但刷新即掉线」。
 * nginx 的 80→443 跳转挡不住浏览器扩展、内置加速器把页面呈现为 http 源的情况，这里在
 * 启动最早期把这类页面整页替换到同源 https。本地与内网地址不受影响。
 */
const LOOPBACK_OR_PRIVATE =
  /^(localhost|127\.|\[?::1\]?|10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/i

export interface LocationLike {
  protocol: string
  hostname: string
  host: string
  pathname: string
  search: string
  hash: string
}

export function httpsRedirectTarget(location: LocationLike): string | null {
  if (location.protocol !== 'http:' || LOOPBACK_OR_PRIVATE.test(location.hostname)) {
    return null
  }
  return `https://${location.host}${location.pathname}${location.search}${location.hash}`
}

export function enforceHttpsOrigin(): void {
  if (typeof window === 'undefined') return
  const target = httpsRedirectTarget(window.location)
  if (target) window.location.replace(target)
}
