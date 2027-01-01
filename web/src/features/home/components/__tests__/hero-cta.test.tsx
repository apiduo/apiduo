import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { Hero } from '../sections/hero'

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    to,
    children,
    ...rest
  }: {
    to: string
    children?: React.ReactNode
  }) => (
    <a href={to} {...rest}>
      {children}
    </a>
  ),
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: { docs_link: '' } }),
}))

vi.mock('../hero-terminal-demo', () => ({
  HeroTerminalDemo: () => <div data-testid='hero-terminal' />,
}))

afterEach(() => {
  cleanup()
})

describe('Home Hero 按钮去重', () => {
  it('登录态首屏主按钮指向 API 密钥页 /keys（不再与顶栏「控制台」同指 /dashboard）', () => {
    render(<Hero isAuthenticated={true} />)
    const dashLinks = Array.from(
      document.querySelectorAll('a[href="/dashboard"]')
    )
    expect(dashLinks).toHaveLength(0)
    const keyLinks = Array.from(document.querySelectorAll('a[href="/keys"]'))
    expect(keyLinks.length).toBeGreaterThanOrEqual(1)
    expect(keyLinks[0].textContent).toContain('API Keys')
    expect(screen.getByText('Docs')).toBeInTheDocument()
  })

  it('未登录首屏保留 开始使用(/sign-up) 与 查看定价(/pricing)', () => {
    render(<Hero isAuthenticated={false} />)
    expect(document.querySelector('a[href="/sign-up"]')).not.toBeNull()
    expect(document.querySelector('a[href="/pricing"]')).not.toBeNull()
  })
})
