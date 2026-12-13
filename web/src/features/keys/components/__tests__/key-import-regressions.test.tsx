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
import type { Row } from '@tanstack/react-table'
import {
  act,
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { PropsWithChildren } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore, type AuthBundle } from '@/stores/auth-store'

import { buildCCSwitchURL } from '../../lib/key-import'
import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeysDialogs } from '../api-keys-dialogs'
import { ApiKeysProvider, useApiKeys } from '../api-keys-provider'
import { ApiKeysTable } from '../api-keys-table'
import { DataTableRowActions } from '../data-table-row-actions'
import { CCSwitchDialog } from '../dialogs/cc-switch-dialog'

let client: QueryClient

function authBundle(sid: string, id = 7): AuthBundle {
  return {
    access_token: `test-session-${sid}`,
    token_type: 'Bearer',
    access_expires_at: 4_102_444_800,
    user: { id, username: `user-${id}`, role: 1 },
    session: {
      sid,
      current: true,
      login_method: 'password',
      ip: '192.0.2.1',
      user_agent: 'Key import regression fixture',
      created_at: 1,
      last_active_at: 1,
      expires_at: 4_102_444_800,
    },
  }
}

function keyProvider(props: PropsWithChildren) {
  return <ApiKeysProvider>{props.children}</ApiKeysProvider>
}

beforeEach(() => {
  localStorage.clear()
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  useAuthStore.getState().auth.setBundle(authBundle('first'))
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  })
  client.setQueryData(['status'], {
    server_address: 'https://api.example.test/gateway/v1/',
  })
  client.setQueryData(['user-models-ccswitch', 7, 'first'], {
    success: true,
    data: ['gpt-5.4', 'claude-sonnet-4-6'],
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
})

function renderImport(chats: Record<string, string>[] = []) {
  client.setQueryData(['status'], {
    chats,
    server_address: 'https://api.example.test/gateway/v1/',
  })
  const launch = vi.spyOn(window, 'open').mockReturnValue(null)
  render(
    <QueryClientProvider client={client}>
      <CCSwitchDialog
        open
        onOpenChange={vi.fn()}
        tokenKey='sk-import-fixture'
        apiKeyId={7}
        apiKeyName='production'
        siteName='Site'
      />
    </QueryClientProvider>
  )
  return launch
}

it.each([
  { app: 'claude', apiFormat: 'anthropic', path: '' },
  { app: 'gemini', apiFormat: 'gemini_native', path: '' },
  { app: 'opencode', apiFormat: 'anthropic', path: '/v1' },
  { app: 'opencode', apiFormat: 'openai_chat', path: '/v1' },
  { app: 'opencode', apiFormat: 'gemini_native', path: '/v1beta' },
  { app: 'openclaw', apiFormat: 'gemini_native', path: '/v1beta' },
  { app: 'pi', apiFormat: 'gemini_native', path: '/v1beta' },
  { app: 'omp', apiFormat: 'gemini_native', path: '/v1beta' },
  { app: 'pi', apiFormat: 'anthropic', path: '' },
  { app: 'codex', apiFormat: 'openai_responses', path: '/v1' },
] as const)(
  'uses the $app $apiFormat SDK base for a versioned gateway address',
  ({ app, apiFormat, path }) => {
    const url = new URL(
      buildCCSwitchURL({
        app,
        apiFormat,
        name: 'Site_production',
        models: { model: 'gpt-5.4' },
        apiKey: 'sk-import-fixture',
        serverAddress: 'https://api.example.test/gateway/v1/',
      })
    )
    expect(url.searchParams.get('endpoint')).toBe(
      `https://api.example.test/gateway${path}`
    )
    expect(url.searchParams.get('homepage')).toBe(
      'https://api.example.test/gateway'
    )
    expect(url.searchParams.get('apiKey')).toBe('sk-import-fixture')
  }
)

it('requires a model before activating a newly imported OpenCode provider', async () => {
  const launch = renderImport()
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Target application' }))
  await user.click(await screen.findByRole('option', { name: 'OpenCode' }))
  await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
  expect(launch).not.toHaveBeenCalled()
  expect(screen.getByRole('dialog')).toBeVisible()
  await user.click(screen.getByRole('combobox', { name: 'Primary Model' }))
  await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
  await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
  expect(launch).toHaveBeenCalledOnce()
  const url = new URL(String(launch.mock.calls[0]?.[0]))
  expect(url.searchParams.get('model')).toBe('gpt-5.4')
})

it('accepts a Claude Desktop family model without inventing a primary model', async () => {
  const launch = renderImport()
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Target application' }))
  await user.click(
    await screen.findByRole('option', { name: 'Claude Desktop' })
  )
  await user.click(screen.getByRole('combobox', { name: 'API format' }))
  await user.click(
    await screen.findByRole('option', { name: 'OpenAI Chat Completions' })
  )
  await user.click(screen.getByRole('combobox', { name: 'Sonnet Model' }))
  await user.click(
    await screen.findByRole('option', { name: 'claude-sonnet-4-6' })
  )
  await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
  expect(launch).toHaveBeenCalledOnce()
  const url = new URL(String(launch.mock.calls[0]?.[0]))
  expect(url.searchParams.get('model')).toBeNull()
  expect(url.searchParams.get('sonnetModel')).toBe('claude-sonnet-4-6')
})

it('preserves configured relative client links and the existing key substitution', async () => {
  const launch = renderImport([{ NextChat: '/nextchat/?key={key}' }])
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Import target' }))
  await user.click(await screen.findByRole('option', { name: 'NextChat' }))
  await user.click(screen.getByRole('button', { name: 'Import' }))
  expect(launch).toHaveBeenCalledExactlyOnceWith(
    '/nextchat/?key=sk-import-fixture',
    '_blank',
    'noopener,noreferrer'
  )
})

it('keeps the selected recipient across reordering and disables a removed recipient', async () => {
  const first = { First: 'https://first.example.test/?key={key}' }
  const second = { Second: 'https://second.example.test/?key={key}' }
  const launch = renderImport([first, second])
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Import target' }))
  await user.click(await screen.findByRole('option', { name: 'First' }))
  await act(async () => {
    client.setQueryData(['status'], { chats: [second, first] })
  })
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Import target' })
    ).toHaveTextContent('First')
  )
  await user.click(screen.getByRole('button', { name: 'Import' }))
  expect(launch).toHaveBeenCalledExactlyOnceWith(
    'https://first.example.test/?key=sk-import-fixture',
    '_blank',
    'noopener,noreferrer'
  )
  await act(async () => {
    client.setQueryData(['status'], { chats: [second] })
  })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Import' })).toBeDisabled()
  )
  await user.click(screen.getByRole('button', { name: 'Import' }))
  expect(launch).toHaveBeenCalledOnce()
})

it('uses one canonical CC Switch target for the default Chats sentinel', async () => {
  renderImport([{ 'CC Switch': 'ccswitch' }])
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Import target' }))
  expect(screen.getAllByRole('option', { name: 'CC Switch' })).toHaveLength(1)
})

it('rejects cached single and batch reveals from the previous session before unmount', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'first-session-key' } },
  })
  const { result } = renderHook(useApiKeys, { wrapper: keyProvider })
  await act(async () => {
    expect(await result.current.resolveRealKey(7)).toBe('sk-first-session-key')
  })
  const previous = result.current
  await act(async () => {
    useAuthStore.getState().auth.setBundle(authBundle('second'))
    expect(await previous.resolveRealKey(7)).toBeNull()
    expect(await previous.resolveRealKeysBatch([7])).toEqual({})
  })
  expect(post).toHaveBeenCalledOnce()
  expect(result.current.resolvedKeys).toEqual({})
  expect(result.current.resolvedKey).toBe('')
})

it.each(['single', 'batch'] as const)(
  'discards a late %s reveal when the session changes inside the same async batch',
  async (kind) => {
    type Reply = {
      data: {
        success: boolean
        data: { key?: string; keys?: Record<number, string> }
      }
    }
    let complete!: (reply: Reply) => void
    const response = new Promise<Reply>((resolve) => {
      complete = resolve
    })
    vi.spyOn(api, 'post').mockReturnValueOnce(response)
    const { result } = renderHook(useApiKeys, { wrapper: keyProvider })
    let pending!: Promise<string | null | Record<number, string>>
    act(() => {
      result.current.setOpen('cc-switch')
      pending =
        kind === 'single'
          ? result.current.resolveRealKey(7)
          : result.current.resolveRealKeysBatch([7])
    })
    await act(async () => {
      useAuthStore.getState().auth.setBundle(authBundle('second'))
      complete({
        data: {
          success: true,
          data: { key: 'previous-session', keys: { 7: 'previous-session' } },
        },
      })
      expect(await pending).toEqual(kind === 'single' ? null : {})
    })
    expect(result.current.open).toBeNull()
    expect(result.current.resolvedKeys).toEqual({})
    expect(result.current.loadingKeys).toEqual({})
  }
)

it.each(['copy', 'connection', 'import'] as const)(
  'does not perform the previous session %s action after key preparation finishes',
  async (action) => {
    const token = apiKeySchema.parse({
      id: 7,
      name: 'production',
      key: 'masked********key',
      status: 1,
      remain_quota: 0,
      used_quota: 0,
      unlimited_quota: true,
      expired_time: -1,
      created_time: 0,
      accessed_time: 0,
      model_limits_enabled: false,
    })
    // The row action's observable contract uses only row.original. No table or
    // router state participates in this credential preparation regression.
    const row = { original: token } as Row<ApiKey>
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    vi.spyOn(api, 'post').mockImplementation(async () => {
      useAuthStore.getState().auth.setBundle(authBundle('second'))
      return { data: { success: true, data: { key: 'previous-session' } } }
    })
    render(
      <QueryClientProvider client={client}>
        <ApiKeysProvider>
          <DataTableRowActions row={row} />
          <ApiKeysDialogs />
        </ApiKeysProvider>
      </QueryClientProvider>
    )
    if (action === 'import') {
      await user.click(
        screen.getByRole('button', { name: 'Import configuration' })
      )
    } else {
      await user.click(screen.getByRole('button', { name: 'Open menu' }))
      await user.click(
        screen.getByRole('menuitem', {
          name: action === 'copy' ? 'Copy Key' : 'Copy Connection Info',
        })
      )
    }
    expect(copy).not.toHaveBeenCalled()
    expect(launch).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(document.body.innerHTML).not.toContain('previous-session')
  }
)

it('hides the previous session model catalog until the new session catalog arrives', async () => {
  renderImport()
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Primary Model' }))
  expect(await screen.findByRole('option', { name: 'gpt-5.4' })).toBeVisible()
  await user.keyboard('{Escape}')
  let complete!: (reply: { data: { success: boolean; data: string[] } }) => void
  const response = new Promise<{ data: { success: boolean; data: string[] } }>(
    (resolve) => {
      complete = resolve
    }
  )
  vi.spyOn(api, 'get').mockReturnValueOnce(response)
  await act(async () => {
    useAuthStore.getState().auth.setBundle(authBundle('second'))
  })
  await user.click(screen.getByRole('combobox', { name: 'Primary Model' }))
  expect(
    screen.queryByRole('option', { name: 'gpt-5.4' })
  ).not.toBeInTheDocument()
  await act(async () => {
    complete({ data: { success: true, data: ['new-session-model'] } })
    await response
  })
  expect(
    await screen.findByRole('option', { name: 'new-session-model' })
  ).toBeVisible()
})

it('does not reuse the previous session Key list during a pending replacement read', async () => {
  const token = apiKeySchema.parse({
    id: 7,
    name: 'first-session-token',
    key: 'masked********key',
    status: 1,
    remain_quota: 0,
    used_quota: 0,
    unlimited_quota: true,
    expired_time: -1,
    created_time: 0,
    accessed_time: 0,
    model_limits_enabled: false,
  })
  type Reply = {
    data: {
      success: boolean
      data: { items: (typeof token)[]; total: number }
    }
  }
  let complete!: (reply: Reply) => void
  const response = new Promise<Reply>((resolve) => {
    complete = resolve
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.startsWith('/api/token/')) {
      if (useAuthStore.getState().auth.session?.sid === 'second') {
        return response
      }
      return { data: { success: true, data: { items: [token], total: 1 } } }
    }
    return { data: { success: true, data: {} } }
  })
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const keys = createRoute({
    getParentRoute: () => authenticated,
    path: 'keys/',
    component: () => (
      <ApiKeysProvider>
        <ApiKeysTable />
      </ApiKeysProvider>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren([keys])]),
    history: createMemoryHistory({ initialEntries: ['/keys/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  expect(await screen.findByText('first-session-token')).toBeVisible()
  await act(async () => {
    useAuthStore.getState().auth.setBundle(authBundle('second'))
  })
  expect(screen.queryByText('first-session-token')).not.toBeInTheDocument()
  await act(async () => {
    complete({
      data: {
        success: true,
        data: {
          items: [{ ...token, name: 'second-session-token' }],
          total: 1,
        },
      },
    })
    await response
  })
  expect(await screen.findByText('second-session-token')).toBeVisible()
})
