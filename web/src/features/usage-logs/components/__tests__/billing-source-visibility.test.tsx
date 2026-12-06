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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { usageLogSchema } from '../../data/schema'
import { UsageLogsProvider, useLogsViewScope } from '../usage-logs-provider'
import { UsageLogsTable } from '../usage-logs-table'

function LogsFixture() {
  const { setViewScope } = useLogsViewScope()
  return (
    <>
      {(['all', 'self', 'others'] as const).map((scope) => (
        <button key={scope} type='button' onClick={() => setViewScope(scope)}>
          Scope {scope}
        </button>
      ))}
      <UsageLogsTable logCategory='common' />
    </>
  )
}

async function renderLogs(props: {
  role: number
  enabledPlans: boolean[]
  activeSubscription: boolean
  initialEntry?: string
}) {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'tester', role: props.role })
  const records = ['wallet', 'subscription'].map((source, index) =>
    usageLogSchema.parse({
      id: index + 1,
      user_id: 1,
      created_at: 1788840000,
      type: 2,
      content: '',
      quota: 5000,
      other: JSON.stringify({ billing_source: source }),
    })
  )
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { quota: 0, rpm: 0, tpm: 0 }
    if (url === '/api/subscription/admin/plans') {
      data = props.enabledPlans.map((enabled) => ({ plan: { enabled } }))
    } else if (url === '/api/subscription/self') {
      data = {
        subscriptions: props.activeSubscription
          ? [{ subscription: { status: 'active' } }]
          : [],
        all_subscriptions: [{ subscription: { status: 'expired' } }],
      }
    } else if (
      url.startsWith('/api/log?') ||
      url.startsWith('/api/log/self?')
    ) {
      data = { items: records, total: records.length }
    } else if (url === '/api/group/') {
      data = []
    } else if (url === '/api/user/self/groups') {
      data = {}
    }
    return { data: { success: true, data } }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: LogsFixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({
      initialEntries: [props.initialEntry ?? '/usage-logs/common'],
    }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <RouterProvider router={router} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  await screen.findAllByText('$0.01')
  await waitFor(() => expect(client.isFetching()).toBe(0))
  return client
}

afterEach(() => {
  cleanup()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  localStorage.clear()
})

test.each([{ enabledPlans: [] }, { enabledPlans: [false] }])(
  'hides the wallet icon in admin view when no plan is enabled but keeps the subscription marker ($enabledPlans)',
  async ({ enabledPlans }) => {
    await renderLogs({
      role: ROLE.ADMIN,
      enabledPlans,
      activeSubscription: true,
    })

    expect(
      screen.queryByRole('img', { name: 'Wallet' })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
  }
)

test('shows both source icons in admin view when any system plan is enabled', async () => {
  await renderLogs({
    role: ROLE.ADMIN,
    enabledPlans: [false, true],
    activeSubscription: false,
  })

  expect(screen.getByRole('img', { name: 'Wallet' })).toBeVisible()
  expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
})

test('keeps the subscription marker on a subscription-billed log for a user with only expired subscriptions', async () => {
  await renderLogs({
    role: ROLE.USER,
    enabledPlans: [true],
    activeSubscription: false,
  })

  expect(screen.queryByRole('img', { name: 'Wallet' })).not.toBeInTheDocument()
  expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
})

test('shows both source icons for a user with an active subscription', async () => {
  await renderLogs({
    role: ROLE.USER,
    enabledPlans: [],
    activeSubscription: true,
  })

  expect(screen.getByRole('img', { name: 'Wallet' })).toBeVisible()
  expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
})

test.each([ROLE.ADMIN, ROLE.SUPER_ADMIN])(
  'preserves administrator columns, source visibility and preferences in every row scope for role %s',
  async (role) => {
    const user = userEvent.setup()
    const tier = role === ROLE.SUPER_ADMIN ? 'root' : 'admin'
    const preferenceKey = `usage-logs:common:${tier}:column-visibility`
    localStorage.setItem(preferenceKey, JSON.stringify({ token_name: false }))
    const client = await renderLogs({
      role,
      enabledPlans: [true],
      activeSubscription: false,
    })
    const headers = () =>
      screen.getAllByRole('columnheader').map((header) => header.textContent)
    const originalHeaders = headers()
    expect(originalHeaders).toContain('Channel')
    expect(originalHeaders).toContain('User')
    expect(originalHeaders).not.toContain('Token')
    expect(screen.getByRole('img', { name: 'Wallet' })).toBeVisible()

    for (const scope of ['self', 'others', 'all']) {
      await user.click(screen.getByRole('button', { name: `Scope ${scope}` }))
      await waitFor(() => {
        const urls = vi.mocked(api.get).mock.calls.map(([url]) => String(url))
        for (const path of ['/api/log?', '/api/log/stat?']) {
          expect(
            urls.some(
              (url) =>
                url.startsWith(path) &&
                new URL(url, 'http://localhost').searchParams.get(
                  'user_scope'
                ) === scope
            )
          ).toBe(true)
        }
      })
      await waitFor(() => expect(client.isFetching()).toBe(0))
      expect(headers()).toEqual(originalHeaders)
      expect(screen.getByRole('img', { name: 'Wallet' })).toBeVisible()
      expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
      expect(JSON.parse(localStorage.getItem(preferenceKey) ?? '{}')).toEqual({
        token_name: false,
      })
      expect(
        localStorage.getItem('usage-logs:common:self:column-visibility')
      ).toBeNull()
    }
    const urls = vi.mocked(api.get).mock.calls.map(([url]) => String(url))
    expect(urls.some((url) => url.startsWith('/api/log/self'))).toBe(false)
    expect(urls).not.toContain('/api/subscription/self')
    expect(urls).toContain('/api/subscription/admin/plans')
  }
)

test('keeps every list request on the applied URL predicate while table filters catch up', async () => {
  const user = userEvent.setup()
  const client = await renderLogs({
    role: ROLE.ADMIN,
    enabledPlans: [],
    activeSubscription: false,
    initialEntry: '/usage-logs/common?model=previous-model',
  })
  const model = screen.getByPlaceholderText('Model Name')
  await user.clear(model)
  await user.type(model, 'current-model')
  await user.click(screen.getByRole('button', { name: /^Expand/ }))
  await user.type(screen.getByPlaceholderText('Request ID'), 'current-request')
  await user.click(screen.getByRole('button', { name: 'Search' }))

  await waitFor(() => {
    const urls = vi.mocked(api.get).mock.calls.map(([url]) => String(url))
    for (const path of ['/api/log?', '/api/log/stat?']) {
      expect(
        urls.some(
          (url) =>
            url.startsWith(path) &&
            new URL(url, 'http://localhost').searchParams.get('request_id') ===
              'current-request'
        )
      ).toBe(true)
    }
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  for (const [url] of vi.mocked(api.get).mock.calls) {
    if (!url.startsWith('/api/log?') && !url.startsWith('/api/log/stat?')) {
      continue
    }
    const params = new URL(url, 'http://localhost').searchParams
    if (params.get('request_id') !== 'current-request') continue
    expect(params.get('model_name')).toBe('current-model')
    expect(params.get('user_scope')).toBe('all')
  }
})

test('keeps an ordinary user self-only despite a forged URL scope and scope controls', async () => {
  const user = userEvent.setup()
  const client = await renderLogs({
    role: ROLE.USER,
    enabledPlans: [],
    activeSubscription: false,
    initialEntry: '/usage-logs/common?user_scope=others&username=bob&channel=9',
  })
  const headers = screen
    .getAllByRole('columnheader')
    .map((header) => header.textContent)
  expect(headers).not.toContain('Channel')
  expect(headers).not.toContain('User')
  await user.click(screen.getByRole('button', { name: 'Scope all' }))
  await user.click(screen.getByRole('button', { name: 'Scope others' }))
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const urls = vi.mocked(api.get).mock.calls.map(([url]) => String(url))
  const logUrls = urls.filter((url) => url.startsWith('/api/log'))
  expect(logUrls.length).toBeGreaterThan(0)
  for (const url of logUrls) {
    expect(url).toMatch(/^\/api\/log\/self(?:\/stat)?\?/)
    const params = new URL(url, 'http://localhost').searchParams
    expect(params.has('user_scope')).toBe(false)
    expect(params.has('username')).toBe(false)
    expect(params.has('channel')).toBe(false)
  }
  expect(urls).not.toContain('/api/subscription/admin/plans')
})
