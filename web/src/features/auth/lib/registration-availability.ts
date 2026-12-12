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
import type { SystemStatus } from '../types'

/**
 * 是否配置了任一第三方登录渠道。
 *
 * 只作为「有没有不靠密码的注册路径」的判据，配置了不代表当前可用；
 * 可用性还要叠加 register_enabled（后端 controller/oauth.go 只在新建用户时看它）。
 */
export function hasOAuthProvider(
  status: SystemStatus | null | undefined
): boolean {
  if (!status) return false
  return Boolean(
    status.wechat_login ||
      status.github_oauth ||
      status.discord_oauth ||
      status.oidc_enabled ||
      status.linuxdo_oauth ||
      status.telegram_oauth ||
      (status.custom_oauth_providers?.length ?? 0) > 0
  )
}

export type RegistrationAvailability = {
  /** 总开关：关闭时后端两条注册路径都拒绝（controller/user.go:218、oauth.go:479） */
  open: boolean
  /** 密码表单是否可用：与总开关是 AND 关系（controller/user.go:222） */
  password: boolean
  /** 第三方注册是否可用：只需要总开关 + 至少配了一个渠道 */
  oauth: boolean
  /** 是否存在任何一种能走通的注册方式；false 时注册页与登录页入口都不该出现 */
  any: boolean
}

/**
 * 注册可用性判据，登录页入口与注册页守卫共用一份，避免各算一套。
 *
 * 三条硬约束：
 * 1. `self_use_mode_enabled` **不参与**。它的语义是「单用户自用，不对外运营」，
 *    把它当注册开关用，会让「关掉自用模式」这种与注册无关的操作影响注册可见性
 *    （2026-11-30 jieapi.com 就是这样丢的注册入口）。
 * 2. `oauth_register_enabled` **不参与**：后端从未下发该字段，前端默认 true
 *    等于永远显示，注册关闭时点进去只会报错。
 * 3. 总开关关闭时三种方式全 false，页面必须整体收起，而不是让用户填完才失败。
 */
export function registrationAvailability(
  status: SystemStatus | null | undefined
): RegistrationAvailability {
  const open = status?.register_enabled !== false
  const password = open && status?.password_register_enabled !== false
  const oauth = open && hasOAuthProvider(status)

  return { open, password, oauth, any: password || oauth }
}
