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
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { ApiduoAuthPanel } from '@/features/apiduo-auth/login-panel'
import { AuthLayout } from '@/features/auth/auth-layout'
import { TermsFooter } from '@/features/auth/components/terms-footer'
import {
  registrationAvailability,
  type RegistrationAvailability,
} from '@/features/auth/lib/registration-availability'
import { SignUp } from '@/features/auth/sign-up'
import { SignUpForm } from '@/features/auth/sign-up/components/sign-up-form'
import type { SystemStatus } from '@/features/auth/types'
import { statusQueryOptions } from '@/lib/status-query'

/**
 * 注册页的守卫层。
 *
 * 上游直接把 `SignUpForm` 铺在路由上，页面从不读注册开关：直链能进、表单能填，
 * 提交到 `/api/user/register` 才被后端拦下（`register_enabled` 与
 * `password_register_enabled` 是 AND 关系，只开前者会报「请使用第三方账号验证」）。
 * 只在登录页藏一个链接，挡不住任何人。
 *
 * 这里把「能不能注册」提前到渲染前，三种状态各自成页：
 * - 总开关关闭（或开着但没有任何可用方式）→ 注册暂未开放 + 返回登录；
 * - 只关了密码注册、但有第三方渠道 → 只显示第三方按钮；
 * - 其它 → 原样交给上游的 SignUp。
 */
export function ApiduoSignUp() {
  const { t } = useTranslation()
  // 注册开关是低频变更，但页面必须跟手：全局 status 有 5 分钟 staleTime，
  // 运营刚打开注册、用户刷新页面仍会看到旧的「已关闭」。这里强制回源一次，
  // 仍走 statusQueryOptions，与其余消费者共用同一个缓存条目。
  const { data, isError, isPending } = useQuery({
    ...statusQueryOptions,
    staleTime: 0,
  })

  if (isPending) {
    return (
      <AuthLayout>
        <p className='text-muted-foreground py-16 text-center text-sm'>
          {t('Loading site settings…')}
        </p>
      </AuthLayout>
    )
  }

  const status = (data as SystemStatus | null | undefined) ?? null
  // 状态接口失败时退回上游表单：此时既不能断言「注册已关闭」（是谎报），
  // 也不该把页面卡在加载态。真正的闸门仍在后端。
  if (isError || !status) {
    return <SignUp />
  }

  const availability = registrationAvailability(status)
  if (!availability.open) {
    return <SignUpClosed availability={availability} status={status} />
  }
  // Phone-first sign-up: SMS verification auto-creates an account and logs the user in
  // (subject to site-config mobile_register_enabled inside ApiduoAuthPanel). Password
  // registration (when enabled) stays available as an explicit tab.
  return (
    <AuthLayout>
      <div className='w-full space-y-6'>
        <div className='space-y-2'>
          <h2 className='text-center text-2xl font-semibold tracking-tight sm:text-left'>
            {t('Create an account')}
          </h2>
          <p className='text-muted-foreground text-left text-sm sm:text-base'>
            {t('Already have an account?')}{' '}
            <Link
              to='/sign-in'
              className='hover:text-primary font-medium underline underline-offset-4'
            >
              {t('Sign in')}
            </Link>
          </p>
        </div>
        <ApiduoAuthPanel
          variant='signup'
          passwordRegisterEnabled={availability.password}
          passwordForm={<SignUpForm />}
        />
        <TermsFooter
          variant='sign-up'
          status={status}
          className='text-center'
        />
      </div>
    </AuthLayout>
  )
}

function SignUpClosed({
  availability,
  status,
}: {
  availability: RegistrationAvailability
  status: SystemStatus
}) {
  const { t } = useTranslation()
  return (
    <AuthLayout>
      <div className='w-full space-y-6'>
        <div className='space-y-2'>
          <h2 className='text-center text-2xl font-semibold tracking-tight sm:text-left'>
            {t('Registration is currently closed')}
          </h2>
          <p className='text-muted-foreground text-left text-sm sm:text-base'>
            {availability.open
              ? t(
                  'No sign-up methods are available yet. Contact the administrator for an account or sign in with an existing one.'
                )
              : t(
                  'The administrator has closed registration. If you already have an account, sign in.'
                )}
          </p>
        </div>

        <Button
          className='w-full justify-center'
          render={<Link to='/sign-in' />}
        >
          {t('Back to login')}
        </Button>

        <TermsFooter
          variant='sign-up'
          status={status}
          className='text-center'
        />
      </div>
    </AuthLayout>
  )
}
