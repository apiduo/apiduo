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
import { Link, Outlet, useRouterState } from '@tanstack/react-router'
import { CreditCard, KeyRound, LogOut, Menu, ShieldCheck } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LanguageSwitcher } from '@/components/language-switcher'
import { SignOutDialog } from '@/components/sign-out-dialog'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { AccountSecurityDialog } from '@/features/apiduo-auth/account-security-dialog'
import { useSystemConfig } from '@/hooks/use-system-config'
import { useUserDisplay } from '@/hooks/use-user-display'
import { getUserAvatarFallback, getUserAvatarStyle } from '@/lib/avatar'
import { useAuthStore } from '@/stores/auth-store'

import { useCodingPlanDisplayName } from '../lib/display-name'
import { CodingShellSidebar } from './coding-shell-sidebar'

import './coding-surface.css'

/** 页脚版权年份：进程启动/模块加载时取一次，渲染期不读时钟。 */
const FOOTER_YEAR = new Date().getFullYear()

/**
 * 独立运营极简壳（surface=coding）：
 * 左侧导航在移动端收为抽屉，顶栏和页脚固定在内容区之外。
 * 鉴权仍由 `_authenticated` 路由守卫负责。
 */
export function CodingStandaloneLayout() {
  const { t } = useTranslation()
  const { systemName, logo } = useSystemConfig()
  const displayName = useCodingPlanDisplayName()
  const user = useAuthStore((state) => state.auth.user)
  const { displayName: userName } = useUserDisplay(user)
  const [signOutOpen, setSignOutOpen] = useState(false)
  const [phoneAuthOpen, setPhoneAuthOpen] = useState(false)
  const [mobileNavOpen, setMobileNavOpen] = useState(false)
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  })

  const avatarName = user?.username || userName || ''
  const avatarFallback = getUserAvatarFallback(avatarName)
  const avatarStyle = useMemo(
    () => getUserAvatarStyle(avatarName),
    [avatarName]
  )

  useEffect(() => {
    if (!mobileNavOpen) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setMobileNavOpen(false)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [mobileNavOpen])

  let pageTitle = displayName
  if (pathname === '/security' || pathname.startsWith('/security/')) {
    pageTitle = t('Security & Access')
  }

  return (
    <div className='cs-surface cs-shell flex h-svh flex-col overflow-hidden'>
      <header className='cs-header'>
        <div className='cs-header-in'>
          <div className='flex min-w-0 items-center gap-2'>
            <button
              type='button'
              className='cs-nav-toggle'
              aria-label={t('Toggle navigation menu')}
              aria-expanded={mobileNavOpen}
              onClick={() => setMobileNavOpen(true)}
            >
              <Menu className='size-5' aria-hidden />
            </button>
            <a href='/' className='cs-brand cs-mobile-brand'>
              <span className='cs-brand-mark'>
                {logo ? <img src={logo} alt='' /> : 'a·'}
              </span>
              <span className='cs-brand-name'>{systemName}</span>
              <span className='cs-brand-tag'>{displayName}</span>
            </a>
            <span className='cs-header-title'>{pageTitle}</span>
          </div>

          <div className='cs-header-right'>
            <LanguageSwitcher />
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger
                render={
                  <Button variant='ghost' className='relative size-8 p-0' />
                }
              >
                <Avatar className='size-7'>
                  <AvatarFallback
                    className='text-[11px] font-semibold text-white'
                    style={avatarStyle}
                  >
                    {avatarFallback}
                  </AvatarFallback>
                </Avatar>
              </DropdownMenuTrigger>
              <DropdownMenuContent
                align='end'
                sideOffset={8}
                className='cs-surface cs-dialog w-52'
              >
                <div className='truncate px-1.5 py-1.5 text-sm font-medium'>
                  {userName || user?.username || ''}
                </div>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  onClick={() => {
                    window.location.href = '/console'
                  }}
                >
                  <CreditCard className='size-4' />
                  {t('Console')}
                </DropdownMenuItem>
                <DropdownMenuItem
                  onClick={() => {
                    window.location.href = '/security'
                  }}
                >
                  <ShieldCheck className='size-4' />
                  {t('Security & Access')}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => setPhoneAuthOpen(true)}>
                  <KeyRound className='size-4' />
                  {t('Phone & WeChat login')}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  variant='destructive'
                  onClick={() => setSignOutOpen(true)}
                >
                  <LogOut className='size-4' />
                  {t('Sign out')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>
      </header>

      <div className='cs-shell-body'>
        {mobileNavOpen && (
          <button
            type='button'
            className='cs-sidebar-overlay lg:hidden'
            aria-label={t('Close')}
            onClick={() => setMobileNavOpen(false)}
          />
        )}
        <CodingShellSidebar
          pathname={pathname}
          open={mobileNavOpen}
          onNavigate={() => setMobileNavOpen(false)}
        />
        <div className='cs-shell-main'>
          <Outlet />
        </div>
      </div>

      <footer className='cs-footer'>
        <span>
          © {FOOTER_YEAR} {systemName} · {displayName}
        </span>
        <div className='cs-footer-links'>
          <Link to='/privacy-policy'>{t('Privacy Policy')}</Link>
          <Link to='/user-agreement'>{t('User Agreement')}</Link>
        </div>
      </footer>

      <SignOutDialog open={signOutOpen} onOpenChange={setSignOutOpen} />
      <AccountSecurityDialog
        open={phoneAuthOpen}
        onOpenChange={setPhoneAuthOpen}
      />
    </div>
  )
}
