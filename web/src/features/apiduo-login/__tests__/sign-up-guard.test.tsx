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

vi.mock('@/features/auth/sign-up', () => ({
  SignUp: () => <div>upstream-sign-up</div>,
}))

vi.mock('@/features/auth/sign-up/components/sign-up-form', () => ({
  SignUpForm: ({ oauthOnly }: { oauthOnly?: boolean }) => (
    <div>{oauthOnly ? 'sign-up-form-oauth-only' : 'sign-up-form-full'}</div>
  ),
}))

vi.mock('@/features/auth/components/terms-footer', () => ({
  TermsFooter: () => null,
}))

function renderWith(status: Partial<SystemStatus>) {
  state.status = status as SystemStatus
  render(<ApiduoSignUp />)
}

describe('ApiduoSignUp 守卫', () => {
  beforeEach(() => {
    state.status = null
  })

  it('注册总开关关闭时不渲染表单，只给已关闭提示', () => {
    renderWith({ register_enabled: false })

    expect(screen.getByText('Registration is currently closed')).toBeInTheDocument()
    expect(screen.getByText(/The administrator has closed registration/)).toBeInTheDocument()
    expect(screen.queryByText('upstream-sign-up')).toBeNull()
  })

  it('只关密码注册且没有第三方渠道时，同样不渲染表单', () => {
    renderWith({ register_enabled: true, password_register_enabled: false })

    expect(screen.getByText('Registration is currently closed')).toBeInTheDocument()
    expect(screen.getByText(/No sign-up methods are available yet/)).toBeInTheDocument()
    expect(screen.queryByText('upstream-sign-up')).toBeNull()
  })

  it('只关密码注册但有第三方渠道时，只给第三方按钮', () => {
    renderWith({
      register_enabled: true,
      password_register_enabled: false,
      github_oauth: true,
    })

    expect(screen.getByText('sign-up-form-oauth-only')).toBeInTheDocument()
    expect(screen.queryByText('upstream-sign-up')).toBeNull()
    expect(screen.queryByText('Registration is currently closed')).toBeNull()
  })

  it('两种方式都开着时交给上游表单', () => {
    renderWith({ register_enabled: true, password_register_enabled: true })

    expect(screen.getByText('upstream-sign-up')).toBeInTheDocument()
  })

  it('自用模式不再决定注册页是否可用', () => {
    renderWith({
      register_enabled: true,
      password_register_enabled: true,
      self_use_mode_enabled: true,
    })

    expect(screen.getByText('upstream-sign-up')).toBeInTheDocument()
  })
})
