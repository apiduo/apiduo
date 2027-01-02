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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiduoAuthPanel } from '../login-panel'

const apiState = vi.hoisted(() => ({
  cfg: null as null | Record<string, unknown>,
  error: false,
  deferred: null as null | {
    resolve: (v: unknown) => void
    promise: Promise<unknown>
  },
}))

vi.mock('../api', () => ({
  fetchPhoneAuthSiteConfig: () => {
    if (apiState.error) return Promise.reject(new Error('network down'))
    if (apiState.deferred) return apiState.deferred.promise
    return Promise.resolve(apiState.cfg)
  },
  sendLoginSMS: vi.fn(),
  verifyLoginSMS: vi.fn(),
  startWechatLogin: vi.fn(),
}))

vi.mock('../human-verify', () => ({
  humanVerifyContextFromSiteConfig: () => ({}),
  setHumanVerifyContext: vi.fn(),
  runWithHumanVerify: vi.fn(),
}))

vi.mock('@/features/auth/sign-in/components/user-auth-form', () => ({
  UserAuthForm: () => <div>password-form</div>,
}))

vi.mock('@/features/auth/hooks/use-auth-redirect', () => ({
  useAuthRedirect: () => ({ handleLoginResult: vi.fn() }),
}))

const baseCfg = {
  auth_methods: ['mobile', 'password'],
  mobile_register_enabled: true,
  icp_number: '',
  sandbox_mode: false,
  resend_cooldown: 60,
  wechat_bind_phone_enabled: true,
  captcha_scene_id: '',
}

describe('ApiduoAuthPanel', () => {
  beforeEach(() => {
    apiState.cfg = baseCfg
    apiState.error = false
    apiState.deferred = null
  })

  it('site-config 未返回前显示骨架，不闪现密码表单', async () => {
    let resolveCfg: (v: unknown) => void = () => {}
    const promise = new Promise((r) => {
      resolveCfg = r
    })
    apiState.deferred = { promise, resolve: resolveCfg }
    render(<ApiduoAuthPanel />)

    expect(screen.getByTestId('apiduo-auth-loading')).toBeInTheDocument()
    expect(screen.queryByText('password-form')).toBeNull()

    resolveCfg(baseCfg)
    await waitFor(() => {
      expect(screen.getByText('password-form')).toBeInTheDocument()
    })
  })

  it('登录面板默认展示「用户名+密码」表单，点击手机号 Tab 可切到短信表单', async () => {
    const user = userEvent.setup()
    render(<ApiduoAuthPanel />)

    await waitFor(() => {
      expect(screen.getByText('password-form')).toBeInTheDocument()
    })
    // Password tab is the first tab in login mode
    const tabs = screen.getAllByRole('tab')
    expect(tabs[0]).toHaveTextContent('Password')
    expect(tabs[0]).toHaveAttribute('aria-selected', 'true')

    await user.click(screen.getByRole('tab', { name: 'SMS verification' }))
    expect(screen.getByPlaceholderText('Phone number (mainland China)')).toBeInTheDocument()
  })

  it('同时开放微信+手机号+密码时登录页仍默认密码且密码排首位，注册页默认手机号', async () => {
    apiState.cfg = { ...baseCfg, auth_methods: ['wechat', 'mobile', 'password'], password_login_enabled: true }
    const { unmount } = render(<ApiduoAuthPanel />)
    await waitFor(() => expect(screen.getByText('password-form')).toBeInTheDocument())
    const tabs = screen.getAllByRole('tab')
    expect(tabs.map((el) => el.textContent)).toEqual(['Password', 'SMS verification', 'WeChat login'])
    expect(tabs[0]).toHaveAttribute('aria-selected', 'true')
    unmount()

    render(<ApiduoAuthPanel variant='signup' />)
    await waitFor(() => expect(screen.getByPlaceholderText('Phone number (mainland China)')).toBeInTheDocument())
    const stabs = screen.getAllByRole('tab')
    expect(stabs[0]).toHaveTextContent('SMS verification')
  })

  it('注册页在 password_register_enabled=false 时只显示手机号与微信 Tab，绝不出现密码注册', async () => {
    apiState.cfg = {
      ...baseCfg,
      auth_methods: ['wechat', 'mobile', 'password'],
      password_login_enabled: true,
      password_register_enabled: false,
      mobile_register_enabled: true,
    }
    render(<ApiduoAuthPanel variant='signup' passwordRegisterEnabled passwordForm={<div>signup-password-form</div>} />)
    await waitFor(() => expect(screen.getByPlaceholderText('Phone number (mainland China)')).toBeInTheDocument())
    expect(screen.queryByRole('tab', { name: 'Password' })).toBeNull()
    expect(screen.queryByText('signup-password-form')).toBeNull()
    expect(screen.getByRole('tab', { name: 'SMS verification' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'WeChat login' })).toBeInTheDocument()
  })

  it('关闭密码登录时登录页回退默认手机号 Tab', async () => {
    apiState.cfg = { ...baseCfg, auth_methods: ['mobile', 'wechat'], password_login_enabled: false }
    render(<ApiduoAuthPanel />)
    await waitFor(() => expect(screen.getByPlaceholderText('Phone number (mainland China)')).toBeInTheDocument())
  })

  it('signup 模式下 mobile_register_enabled=false 时不展示手机号 Tab', async () => {
    apiState.cfg = { ...baseCfg, mobile_register_enabled: false }
    render(<ApiduoAuthPanel variant='signup' />)

    await waitFor(() => {
      expect(screen.getByText('password-form')).toBeInTheDocument()
    })
    expect(screen.queryByRole('tab', { name: 'SMS verification' })).toBeNull()
  })

  it('site-config 拉取失败时兜底显示密码表单', async () => {
    apiState.error = true
    render(<ApiduoAuthPanel />)

    await waitFor(() => {
      expect(screen.getByText('password-form')).toBeInTheDocument()
    })
  })
})
