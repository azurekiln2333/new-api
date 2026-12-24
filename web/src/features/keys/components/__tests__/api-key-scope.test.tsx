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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import type { AdminPermissionMatrix } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeysDialogs } from '../api-keys-dialogs'
import { ApiKeysProvider } from '../api-keys-provider'
import { ApiKeysTable } from '../api-keys-table'

const ownerKey = apiKeySchema.parse({
  id: 7,
  name: 'own-production',
  key: 'demo********1234',
  status: 1,
  remain_quota: 40_000_000,
  used_quota: 60_000_000,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 0,
  accessed_time: 0,
  group: 'default',
  model_limits_enabled: false,
})
const otherKey = { ...ownerKey, id: 8, name: 'other-production', user_id: 2 }

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []

function setUser(role: number, permissions?: AdminPermissionMatrix) {
  const state = useAuthStore.getState()
  useAuthStore.setState({
    auth: {
      ...state.auth,
      user: {
        id: 1,
        username: 'root-user',
        role,
        permissions: { admin_permissions: permissions },
      },
      session: {
        sid: 'sid-1',
        current: true,
        login_method: 'password',
        ip: '192.0.2.1',
        user_agent: 'test',
        created_at: 1,
        last_active_at: 1,
        expires_at: 4_102_444_800,
      },
    },
  })
}

function KeysPage() {
  return (
    <ApiKeysProvider>
      <ApiKeysTable />
      <ApiKeysDialogs />
      <Toaster />
    </ApiKeysProvider>
  )
}

async function renderKeysPage(
  options: {
    role?: number
    permissions?: AdminPermissionMatrix
    initialEntry?: string
    itemsForScope?: (scope: string | null) => ApiKey[]
  } = {}
) {
  const {
    role = 100,
    permissions = {},
    initialEntry = '/keys/',
    itemsForScope,
  } = options
  setUser(role, permissions)
  const requests: string[] = []
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    requests.push(url)
    if (url === '/api/user/models') {
      return { data: { success: true, data: ['model-10'] } }
    }
    if (url.startsWith('/api/token/')) {
      const scope = new URL(url, 'http://x').searchParams.get('scope')
      let items = [ownerKey]
      if (itemsForScope) {
        items = itemsForScope(scope)
      } else if (scope === 'all') {
        items = [otherKey, ownerKey]
      }
      return { data: { success: true, data: { items, total: items.length } } }
    }
    return { data: { success: true, data: { default: { ratio: 1 } } } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'fake-key-for-test-only' } },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const keysRoute = createRoute({
    getParentRoute: () => auth,
    path: 'keys/',
    component: KeysPage,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([keysRoute])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  await router.load()
  const view = render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText('own-production')
  return { requests, post, router, view }
}

function ownerScopeSelect() {
  return screen.getByRole('combobox', { name: 'Owner' })
}

async function chooseOwnerScope(
  user: ReturnType<typeof userEvent.setup>,
  label: 'My keys' | 'All users'
) {
  await user.click(ownerScopeSelect())
  await user.click(await screen.findByRole('option', { name: label }))
}

function ownerScopeValue() {
  return ownerScopeSelect().textContent?.trim()
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})
afterEach(() => {
  cleanup()
  toast.dismiss()
  localStorage.clear()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.setState(useAuthStore.getInitialState(), true)
})

it('requests only the caller tokens by default for an administrator with api_token.read', async () => {
  const { requests } = await renderKeysPage({
    role: 100,
    permissions: { api_token: { read: true } },
  })
  await waitFor(() =>
    expect(requests.some((url) => url.startsWith('/api/token/'))).toBe(true)
  )
  const listRequest = requests.find((url) => url.startsWith('/api/token/'))
  expect(listRequest).toBeDefined()
  expect(listRequest).not.toContain('scope=all')
  expect(
    screen.queryByRole('columnheader', { name: 'User' })
  ).not.toBeInTheDocument()
})

it('keeps chat and overview key pickers on the default own scope', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/models') {
      return { data: { success: true, data: [] } }
    }
    if (url.startsWith('/api/token/')) {
      return { data: { success: true, data: { items: [ownerKey], total: 1 } } }
    }
    return { data: { success: true, data: {} } }
  })
  const { fetchActiveChatKey } =
    await import('@/features/chat/hooks/use-active-chat-key')
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'fake-key-for-test-only' } },
  })
  await fetchActiveChatKey()
  const calls = get.mock.calls.map(([url]) => String(url))
  expect(calls).toContain('/api/token/?p=1&size=50')
  expect(calls.some((url) => url.includes('scope=all'))).toBe(false)
  get.mockRestore()
})

it('shows the owner filter only to administrators with api_token.read', async () => {
  await renderKeysPage({
    role: 100,
    permissions: { api_token: { read: true } },
  })
  expect(ownerScopeSelect()).toBeInTheDocument()
  cleanup()
  await renderKeysPage({ role: 1 })
  expect(
    screen.queryByRole('combobox', { name: 'Owner' })
  ).not.toBeInTheDocument()
})

it('shows My keys by default, All users in the all view, and every clear path returns to own keys', async () => {
  const user = userEvent.setup()
  const { requests } = await renderKeysPage({
    role: 100,
    permissions: { api_token: { read: true } },
    initialEntry: '/keys/?page=2',
  })
  expect(ownerScopeValue()).toBe('My keys')

  await chooseOwnerScope(user, 'All users')
  await screen.findByText('other-production')
  expect(ownerScopeValue()).toBe('All users')

  // Switching back to My keys clears owner and returns to page 1.
  await chooseOwnerScope(user, 'My keys')
  await waitFor(() => expect(requests.at(-1) ?? '').not.toContain('scope=all'))
  await screen.findByText('own-production')
  expect(screen.queryByText('other-production')).not.toBeInTheDocument()
  expect(ownerScopeValue()).toBe('My keys')
  expect(requests.at(-1) ?? '').not.toContain('page=2')

  await chooseOwnerScope(user, 'All users')
  await screen.findByText('other-production')
  const ownRow = screen.getByText('own-production').closest('tr')
  expect(ownRow).not.toBeNull()
  if (!ownRow) {
    return
  }
  await user.click(within(ownRow).getByRole('checkbox'))
  expect(within(ownRow).getByRole('checkbox')).toBeChecked()
  expect(
    screen.getByRole('button', { name: 'Clear selection' })
  ).toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: /Reset/ }))
  await waitFor(() => expect(requests.at(-1) ?? '').not.toContain('scope=all'))
  await screen.findByText('own-production')
  expect(screen.queryByText('other-production')).not.toBeInTheDocument()
  expect(ownerScopeValue()).toBe('My keys')
  expect(screen.queryByText(/API key$/)).not.toBeInTheDocument()
  expect(requests.at(-1) ?? '').not.toContain('page=2')
})

it('switches to all users with scope=all, resets page, clears selection and shows the user column', async () => {
  const user = userEvent.setup()
  const { requests } = await renderKeysPage({
    role: 100,
    permissions: { api_token: { read: true } },
    initialEntry: '/keys/?page=2',
  })
  await chooseOwnerScope(user, 'All users')
  await waitFor(() =>
    expect(requests.some((url) => url.includes('scope=all'))).toBe(true)
  )
  await screen.findByText('other-production')
  expect(screen.getByRole('columnheader', { name: 'User' })).toBeInTheDocument()
  const allRequest = requests.find((url) => url.includes('scope=all'))
  expect(allRequest).toBeDefined()
  expect(allRequest).not.toContain('page=2')
  expect(screen.queryByText('other-production')).toBeInTheDocument()
})

it('disables non-delete actions on other users rows in the all view', async () => {
  const user = userEvent.setup()
  await renderKeysPage({
    role: 100,
    permissions: { api_token: { read: true } },
  })
  await chooseOwnerScope(user, 'All users')
  const otherRow = (await screen.findByText('other-production')).closest('tr')
  expect(otherRow).not.toBeNull()
  if (!otherRow) {
    return
  }
  expect(
    within(otherRow).getByRole('button', { name: 'Disable' })
  ).toBeDisabled()
  expect(within(otherRow).getByRole('button', { name: 'Edit' })).toBeDisabled()
  expect(
    within(otherRow).getByRole('button', { name: 'Import configuration' })
  ).toBeDisabled()
  expect(within(otherRow).getAllByRole('button')[0].tagName).toBe('BUTTON')
  await user.click(within(otherRow).getByRole('button', { name: 'Open menu' }))
  const menuItems = screen.getAllByRole('menuitem')
  expect(
    menuItems.find((item) => item.textContent?.includes('Copy Key'))
  ).toHaveAttribute('aria-disabled', 'true')
  expect(
    menuItems.find((item) => item.textContent?.includes('Rotate Key'))
  ).toHaveAttribute('aria-disabled', 'true')
  const deleteItem = menuItems.find((item) =>
    item.textContent?.includes('Delete')
  )
  expect(deleteItem).not.toHaveAttribute('aria-disabled', 'true')
  await user.keyboard('{Escape}')
  const ownRow = screen.getByText('own-production').closest('tr')
  expect(ownRow).not.toBeNull()
  if (!ownRow) {
    return
  }
  expect(within(ownRow).getByRole('button', { name: 'Disable' })).toBeEnabled()
  expect(within(ownRow).getByRole('button', { name: 'Edit' })).toBeEnabled()
  expect(within(otherRow).getByRole('checkbox')).toHaveAttribute(
    'aria-disabled',
    'true'
  )
  expect(within(ownRow).getByRole('checkbox')).not.toHaveAttribute(
    'aria-disabled',
    'true'
  )
  await user.click(within(ownRow).getByRole('checkbox'))
  expect(within(ownRow).getByRole('checkbox')).toBeChecked()
})
