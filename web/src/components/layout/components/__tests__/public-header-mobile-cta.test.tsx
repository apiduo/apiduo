import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { PublicHeader } from '../public-header'

const navState = vi.hoisted(() => ({
  links: [] as Array<{
    title: string
    href: string
    external?: boolean
    disabled?: boolean
  }>,
}))

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    to,
    children,
    ...rest
  }: {
    to: string
    children?: React.ReactNode
    [k: string]: unknown
  }) => (
    <a href={to} {...(rest as Record<string, unknown>)}>
      {children}
    </a>
  ),
  useNavigate: () => vi.fn(),
  useRouterState: () => ({ location: { pathname: '/' } }),
}))

vi.mock('@/hooks/use-top-nav-links', () => ({
  useTopNavLinks: () => navState.links,
}))

vi.mock('@/hooks/use-notifications', () => ({
  useNotifications: () => ({
    popoverOpen: false,
    setPopoverOpen: vi.fn(),
    unreadCount: 0,
    activeTab: 'all',
    setActiveTab: vi.fn(),
    notice: null,
    announcements: [],
    loading: false,
    retry: vi.fn(),
    markAnnouncementAsRead: vi.fn(),
    markAllAsRead: vi.fn(),
  }),
}))

vi.mock('@/hooks/use-admin', () => ({ useIsAdmin: () => false }))
vi.mock('@/components/language-switcher', () => ({
  LanguageSwitcher: () => null,
}))
vi.mock('@/components/theme-switch', () => ({ ThemeSwitch: () => null }))
vi.mock('@/components/notification-popover', () => ({
  NotificationPopover: () => null,
}))
vi.mock('@/components/profile-dropdown', () => ({
  ProfileDropdown: () => <div data-testid='profile-dropdown' />,
}))
vi.mock('@/features/system-update/system-update-action', () => ({
  SystemUpdateAction: () => null,
}))
vi.mock('@/components/header-logo', () => ({ HeaderLogo: () => null }))
vi.mock('@/components/dialog', () => ({ Dialog: () => null }))

beforeEach(() => {
  navState.links = [
    { title: 'Home', href: '/' },
    { title: 'Console', href: '/dashboard' },
  ]
  useAuthStore.getState().auth.setUser({ id: 1, username: 'u1', role: 1 })
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset('complete')
})

function openMobileMenu() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <PublicHeader />
    </QueryClientProvider>
  )
  fireEvent.click(
    screen.getByRole('button', { name: /Toggle navigation menu|切换导航菜单/ })
  )
}

describe('PublicHeader 移动端抽屉按钮去重', () => {
  it('已登录且顶部导航含 /dashboard 时，抽屉内只有 1 个 /dashboard 链接（底部重复按钮不渲染）', () => {
    openMobileMenu()
    const menu = document.getElementById('public-mobile-menu')!
    const dashLinks = Array.from(menu.querySelectorAll('a[href="/dashboard"]'))
    expect(dashLinks).toHaveLength(1)
    expect(screen.queryByText('Go to Dashboard')).not.toBeInTheDocument()
  })

  it('已登录但后台关闭顶部「控制台」导航项时，底部「Go to Dashboard」兜底保留', () => {
    navState.links = [{ title: 'Home', href: '/' }]
    openMobileMenu()
    const menu = document.getElementById('public-mobile-menu')!
    const dashLinks = Array.from(menu.querySelectorAll('a[href="/dashboard"]'))
    expect(dashLinks).toHaveLength(1)
    expect(dashLinks[0].textContent).toContain('Go to Dashboard')
  })

  it('未登录时抽屉底部「Sign in」正常保留，不被误隐藏', () => {
    useAuthStore.getState().auth.setUser(null)
    openMobileMenu()
    const menu = document.getElementById('public-mobile-menu')!
    const signInLinks = Array.from(menu.querySelectorAll('a[href="/sign-in"]'))
    expect(signInLinks.length).toBeGreaterThanOrEqual(1)
  })
})
