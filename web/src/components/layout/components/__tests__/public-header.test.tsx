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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import type { AnchorHTMLAttributes } from 'react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { SESSION_HINT_COOKIE_NAME } from '@/lib/session-hint'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { PublicHeader } from '../public-header'

vi.mock('@tanstack/react-router', () => ({
  Link: (
    props: AnchorHTMLAttributes<HTMLAnchorElement> & { to?: string } & Record<
        string,
        unknown
      >
  ) => {
    const { to, ...rest } = props
    return <a {...rest} href={typeof to === 'string' ? to : '#'} />
  },
  useNavigate: () => vi.fn(),
  useRouterState: () => ({ location: { pathname: '/' } }),
}))
vi.mock('@/hooks/use-notifications', () => ({
  useNotifications: () => ({
    popoverOpen: false,
    setPopoverOpen: vi.fn(),
    unreadCount: 0,
    activeTab: 'notice',
    setActiveTab: vi.fn(),
    notice: '',
    announcements: [],
    loading: false,
  }),
}))
vi.mock('@/hooks/use-top-nav-links', () => ({
  useTopNavLinks: () => [],
}))
vi.mock('@/components/language-switcher', () => ({
  LanguageSwitcher: () => null,
}))
vi.mock('@/components/theme-switch', () => ({
  ThemeSwitch: () => null,
}))
vi.mock('@/components/notification-popover', () => ({
  NotificationPopover: () => null,
}))
vi.mock('@/components/user-avatar', () => ({
  UserAvatar: ({ name }: { name: string }) => (
    <span data-testid='user-avatar'>{name}</span>
  ),
}))
vi.mock('../components/header-logo', () => ({
  HeaderLogo: () => <span data-testid='header-logo' />,
}))

const originalConfig = useSystemConfigStore.getState().config
let queryClient: QueryClient | undefined

function renderHeader(): void {
  useSystemConfigStore.getState().setConfig({})
  queryClient = new QueryClient()
  queryClient.setQueryData(STATUS_QUERY_KEY, {})
  render(
    <QueryClientProvider client={queryClient}>
      <PublicHeader />
    </QueryClientProvider>
  )
}

function setHref(href: string): void {
  window.history.replaceState({}, '', href)
}

function clearCookies(): void {
  document.cookie = `${SESSION_HINT_COOKIE_NAME}=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/`
}

function setCookie(cookie: string): void {
  document.cookie = cookie
}

const signedInUser: AuthUser = { id: 1, username: 'alice', role: 1 }

afterEach(() => {
  cleanup()
  queryClient?.clear()
  useSystemConfigStore.setState({ config: originalConfig })
  useAuthStore.getState().auth.reset('idle')
  clearCookies()
  setHref('/')
})

describe('public header auth state', () => {
  test('shows a neutral placeholder instead of Sign in while a hinted session is being checked', () => {
    setHref('/')
    setCookie(`${SESSION_HINT_COOKIE_NAME}=1; path=/`)
    useAuthStore.getState().auth.reset('checking')
    renderHeader()

    expect(screen.queryByRole('link', { name: 'Sign in' })).toBeNull()
    expect(screen.queryByTestId('user-avatar')).toBeNull()
  })

  test('shows Sign in for anonymous visitors once the check completes', () => {
    setHref('/')
    useAuthStore.getState().auth.reset('complete')
    renderHeader()

    expect(screen.getByRole('link', { name: 'Sign in' })).toHaveAttribute(
      'href',
      '/sign-in'
    )
  })

  test('shows Sign in while checking when no session hint exists', () => {
    setHref('/')
    useAuthStore.getState().auth.reset('checking')
    renderHeader()

    expect(screen.getByRole('link', { name: 'Sign in' })).toBeVisible()
  })

  test('shows the dashboard avatar for a restored session', () => {
    setHref('/')
    useAuthStore.getState().auth.reset('complete')
    useAuthStore.getState().auth.setUser(signedInUser)
    renderHeader()

    expect(screen.getByRole('link', { name: 'Go to Dashboard' })).toHaveAttribute(
      'href',
      '/dashboard'
    )
    expect(screen.queryByRole('link', { name: 'Sign in' })).toBeNull()
  })
})
