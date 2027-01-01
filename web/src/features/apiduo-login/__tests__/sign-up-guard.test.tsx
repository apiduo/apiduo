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
import { render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { SystemStatus } from '@/features/auth/types'

import { ApiduoSignUp } from '../sign-up-guard'

const state = vi.hoisted(() => ({ status: null as SystemStatus | null }))

vi.mock('@tanstack/react-query', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-query')>()),
  useQuery: () => ({ data: state.status }),
}))

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: React.ReactNode }) => <a href='#'>{children}</a>,
}))

vi.mock('@/features/auth/auth-layout', () => ({
  AuthLayout: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
}))

vi.mock('@/features/auth/sign-up/components/sign-up-form', () => ({
  SignUpForm: () => <div>sign-up-form-password</div>,
}))

vi.mock('@/features/auth/components/terms-footer', () => ({
  TermsFooter: () => null,
}))

vi.mock('@/features/apiduo-auth/login-panel', () => ({
  ApiduoAuthPanel: ({
    variant,
    passwordRegisterEnabled,
    passwordForm,
  }: {
    variant?: string
    passwordRegisterEnabled?: boolean
    passwordForm?: React.ReactNode
  }) => (
    <div data-testid='apiduo-signup-panel' data-variant={variant}>
      <div>phone-sms-register</div>
      {passwordRegisterEnabled ? passwordForm : null}
    </div>
  ),
}))

function renderWith(status: Partial<SystemStatus>) {
  state.status = status as SystemStatus
  render(<ApiduoSignUp />)
}

describe('ApiduoSignUp 守卫（手机号优先注册）', () => {
  beforeEach(() => {
    state.status = null
  })

  it('注册总开关关闭时不渲染表单，只给已关闭提示', () => {
    renderWith({ register_enabled: false })

    expect(screen.getByText('Registration is currently closed')).toBeInTheDocument()
    expect(screen.getByText(/The administrator has closed registration/)).toBeInTheDocument()
    expect(screen.queryByTestId('apiduo-signup-panel')).toBeNull()
  })

  it('注册开着时渲染手机号优先注册面板，密码表单作为 Tab 保留', () => {
    renderWith({ register_enabled: true, password_register_enabled: true })

    const panel = screen.getByTestId('apiduo-signup-panel')
    expect(panel.getAttribute('data-variant')).toBe('signup')
    expect(screen.getByText('phone-sms-register')).toBeInTheDocument()
    expect(screen.getByText('sign-up-form-password')).toBeInTheDocument()
    expect(screen.queryByText('Registration is currently closed')).toBeNull()
  })

  it('只关密码注册时仍开放手机号验证码注册，但不传密码表单', () => {
    renderWith({ register_enabled: true, password_register_enabled: false })

    expect(screen.getByText('phone-sms-register')).toBeInTheDocument()
    expect(screen.queryByText('sign-up-form-password')).toBeNull()
    expect(screen.queryByText('Registration is currently closed')).toBeNull()
  })

  it('自用模式不阻止手机号注册页', () => {
    renderWith({
      register_enabled: true,
      password_register_enabled: false,
      self_use_mode_enabled: true,
    })

    expect(screen.getByText('phone-sms-register')).toBeInTheDocument()
  })
})
