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
import { describe, expect, it } from 'vitest'

import type { SystemStatus } from '@/features/auth/types'

import {
  hasOAuthProvider,
  registrationAvailability,
} from '../registration-availability'

function status(patch: Partial<SystemStatus>): SystemStatus {
  return { ...patch } as SystemStatus
}

describe('registrationAvailability', () => {
  it('总开关关闭时三种方式全关，哪怕密码注册还开着', () => {
    expect(
      registrationAvailability(
        status({
          register_enabled: false,
          password_register_enabled: true,
          github_oauth: true,
        })
      )
    ).toEqual({ open: false, password: false, oauth: false, any: false })
  })

  it('只关密码注册、有第三方渠道时，只剩第三方这一条路', () => {
    expect(
      registrationAvailability(
        status({
          register_enabled: true,
          password_register_enabled: false,
          github_oauth: true,
        })
      )
    ).toEqual({ open: true, password: false, oauth: true, any: true })
  })

  it('只关密码注册、又没有任何第三方渠道时，视为不可注册', () => {
    expect(
      registrationAvailability(
        status({ register_enabled: true, password_register_enabled: false })
      )
    ).toEqual({ open: true, password: false, oauth: false, any: false })
  })

  it('自用模式不参与判定：注册开关开着就有入口', () => {
    // 2026-11-30 jieapi.com 的事故：自用模式把注册入口连带藏了，
    // 而 /api/user/register 仍然接受注册，入口与后端不一致。
    expect(
      registrationAvailability(
        status({ register_enabled: true, self_use_mode_enabled: true })
      ).any
    ).toBe(true)
  })

  it('oauth_register_enabled 是幽灵字段，后端从不下发，不能拿它当开关', () => {
    expect(
      registrationAvailability(
        status({ register_enabled: true, oauth_register_enabled: false, github_oauth: true })
      ).oauth
    ).toBe(true)
  })

  it('status 还没到手时不谎报关闭（沿用后端默认开着）', () => {
    expect(registrationAvailability(null)).toEqual({
      open: true,
      password: true,
      oauth: false,
      any: true,
    })
  })
})

describe('hasOAuthProvider', () => {
  it('任一方渠道配置了即为 true', () => {
    expect(hasOAuthProvider(status({ wechat_login: true }))).toBe(true)
    expect(hasOAuthProvider(status({ oidc_enabled: true }))).toBe(true)
    expect(hasOAuthProvider(status({ telegram_oauth: true }))).toBe(true)
    expect(
      hasOAuthProvider(
        status({
          custom_oauth_providers: [
            {
              id: 1,
              name: 'GitLab',
              slug: 'gitlab',
              icon: '',
              client_id: '',
              authorization_endpoint: '',
              scopes: '',
            },
          ],
        })
      )
    ).toBe(true)
  })

  it('都没配置时为 false', () => {
    expect(hasOAuthProvider(status({}))).toBe(false)
    expect(hasOAuthProvider(null)).toBe(false)
  })
})
