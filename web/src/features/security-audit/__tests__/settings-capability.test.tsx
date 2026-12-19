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
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type InternalAxiosRequestConfig } from 'axios'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { AuditSettingsTab } from '../components/audit-settings-tab'

const clients: QueryClient[] = []
const settings = {
  retention_days: 30,
  retention_min_days: 0,
  retention_max_days: 36500,
  record_ip_enabled: true,
  chain: {
    supported: true,
    verifiable: true,
    partial: false,
    verified_rows: 10,
    total_rows: 10,
    generation: 2,
    anchor_seq: 10,
    previous_key_rows: undefined as number | undefined,
    reason: undefined as string | undefined,
    first_broken_seq: undefined as number | undefined,
  },
}
const envelope = (data: unknown) => ({ data: { success: true, data } })

function mockSettings(patch: Partial<typeof settings> = {}) {
  return vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/verify/methods') {
      return envelope({
        scope:
          typeof config?.params === 'object' &&
          config.params !== null &&
          'scope' in config.params
            ? config.params.scope
            : 'audit.segment.start',
        methods: [{ method: 'password', available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      })
    }
    if (url !== '/api/security-audit/settings') {
      throw new Error(`Unexpected GET ${url}`)
    }
    return envelope({ ...settings, ...patch })
  })
}

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <AuditSettingsTab />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  useAuthStore.getState().auth.setUser({ id: 2, username: 'auditor', role: 10 })
})

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('settings permissions on the existing controls', () => {
  it('preserves root retention, clear and shared IP controls without adding a permissions panel', async () => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
    const get = mockSettings()
    renderTab()
    expect(
      await screen.findByRole('button', { name: 'Save retention' })
    ).toBeEnabled()
    expect(
      screen.getByRole('button', { name: 'Clear audit records' })
    ).toBeEnabled()
    expect(
      screen.getByRole('spinbutton', { name: 'Retention days' })
    ).toBeEnabled()
    expect(
      await screen.findByRole('switch', { name: 'Record client IP address' })
    ).toBeChecked()
    expect(
      await screen.findByRole('button', { name: 'Save log settings' })
    ).toBeEnabled()
    expect(
      screen.queryByRole('heading', { name: 'Your permissions' })
    ).not.toBeInTheDocument()
    expect(get.mock.calls.map(([url]) => url)).toEqual([
      '/api/security-audit/settings',
    ])
  })

  it('keeps chain and policy readable while disabling root writes for an audit reader', async () => {
    mockSettings({ record_ip_enabled: false })
    const put = vi.spyOn(api, 'put')
    const post = vi.spyOn(api, 'post')
    renderTab()
    expect(
      await screen.findByRole('spinbutton', { name: 'Retention days' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Save retention' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Clear audit records' })
    ).toBeDisabled()
    expect(screen.getByText('10 / 10')).toBeVisible()
    expect(
      screen.getByText(
        'Logs do not keep the caller IP. This is a site policy, not a user preference.'
      )
    ).toBeVisible()
    expect(screen.queryByRole('switch')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('heading', { name: 'Your permissions' })
    ).not.toBeInTheDocument()
    await userEvent.click(
      screen.getByRole('button', { name: 'Save retention' })
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Clear audit records' })
    )
    expect(put).not.toHaveBeenCalled()
    expect(post).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})

describe('settings read states', () => {
  it('holds the controls behind an observable loading state until settings arrive', async () => {
    let complete: ((value: ReturnType<typeof envelope>) => void) | undefined
    vi.spyOn(api, 'get').mockImplementation(
      () =>
        new Promise<ReturnType<typeof envelope>>((resolve) => {
          complete = resolve
        })
    )
    renderTab()
    expect(screen.getByRole('status', { name: 'Settings' })).toHaveAttribute(
      'aria-busy',
      'true'
    )
    expect(
      screen.queryByRole('button', { name: 'Save retention' })
    ).not.toBeInTheDocument()
    await act(async () => complete?.(envelope(settings)))
    expect(await screen.findByText('10 / 10')).toBeVisible()
  })

  it.each([
    ['missing chain', { ...settings, chain: undefined }],
    [
      'missing chain counts',
      { ...settings, chain: { ...settings.chain, verified_rows: undefined } },
    ],
    [
      'invalid retention range',
      { ...settings, retention_days: 40, retention_max_days: 30 },
    ],
  ])(
    'rejects a successful response with %s instead of crashing or showing defaults',
    async (_name, data) => {
      vi.spyOn(api, 'get').mockResolvedValue(envelope(data))
      renderTab()
      expect(
        await screen.findByText('Failed to load audit settings')
      ).toBeVisible()
      expect(
        screen.queryByRole('spinbutton', { name: 'Retention days' })
      ).not.toBeInTheDocument()
      expect(screen.queryByText(/Verified/)).not.toBeInTheDocument()
    }
  )

  it('retries a failed read instead of substituting default settings', async () => {
    vi.spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('Settings unavailable'))
      .mockResolvedValue(envelope(settings))
    renderTab()
    expect(
      await screen.findByText('Failed to load audit settings')
    ).toBeVisible()
    expect(screen.queryByRole('spinbutton')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(
      await screen.findByRole('spinbutton', { name: 'Retention days' })
    ).toHaveValue(30)
    expect(
      screen.queryByText('Failed to load audit settings')
    ).not.toBeInTheDocument()
  })
})

describe('audit chain recovery', () => {
  it('lets only root step up for a secret-changed chain and refreshes retained history after starting a segment', async () => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
    let chain: typeof settings.chain & {
      previous_key_rows?: number
      reason?: string
      first_broken_seq?: number
    } = {
      ...settings.chain,
      verifiable: false,
      reason: 'secret_changed',
      total_rows: 12,
      generation: 7,
      anchor_seq: 12,
    }
    const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url === '/api/security-audit/settings') {
        return envelope({ ...settings, chain })
      }
      if (url === '/api/verify/methods') {
        expect(config?.params).toEqual({ scope: 'audit.segment.start' })
        return envelope({
          scope: 'audit.segment.start',
          methods: [{ method: 'password', available: true }],
          oauth_providers: [],
          password_encryption_enabled: false,
        })
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        return envelope({
          proof_token: 'single-use-segment-proof',
          scope: 'audit.segment.start',
          method: 'password',
          expires_at: Math.floor(Date.now() / 1000) + 60,
        })
      }
      if (url === '/api/security-audit/chain/segment') {
        chain = {
          ...settings.chain,
          verified_rows: 1,
          total_rows: 13,
          previous_key_rows: 12,
          generation: 8,
          anchor_seq: 1,
        }
        return envelope({ generation: 8, event_id: 'evt-segment-started' })
      }
      throw new Error(`Unexpected POST ${url}`)
    })
    renderTab()

    expect(
      await screen.findByText(
        'The signing key changed. The audit chain cannot be verified.'
      )
    ).toBeVisible()
    const start = await screen.findByRole('button', {
      name: 'Start a new audit segment',
    })
    await userEvent.click(start)
    const dialog = await screen.findByRole('dialog', {
      name: 'Start a new audit segment',
    })
    expect(
      within(dialog).getByText(
        'Confirm your identity before starting a new audit segment.'
      )
    ).toBeVisible()
    expect(get).toHaveBeenCalledWith(
      '/api/verify/methods',
      expect.objectContaining({ params: { scope: 'audit.segment.start' } })
    )
    expect(post).not.toHaveBeenCalled()

    const passwordPanel = within(dialog).getByRole('tabpanel', {
      name: 'Password',
    })
    await userEvent.type(
      within(passwordPanel).getByLabelText('Password', { selector: 'input' }),
      'fresh-root-password'
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: 'Verify' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/security-audit/chain/segment',
        { generation: 7 },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'single-use-segment-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(
      post.mock.calls.filter(([url]) => url === '/api/verify')
    ).toHaveLength(1)
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        method: 'password',
        scope: 'audit.segment.start',
        context: { generation: 7 },
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
    await waitFor(() =>
      expect(
        get.mock.calls.filter(([url]) => url === '/api/security-audit/settings')
      ).toHaveLength(2)
    )
    expect(await screen.findByText('12')).toBeVisible()
    expect(
      await screen.findByText(
        'Only the current segment is verified. 12 earlier rows remain stored but cannot be verified without the previous key.'
      )
    ).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Start a new audit segment' })
    ).not.toBeInTheDocument()
  })

  it('refreshes audit settings and shows a refresh prompt when the chain changed before confirmation', async () => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
    const get = mockSettings({
      chain: {
        ...settings.chain,
        verifiable: false,
        reason: 'secret_changed',
        generation: 7,
        anchor_seq: 12,
      },
    })
    vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        return envelope({
          proof_token: 'single-use-segment-proof',
          scope: 'audit.segment.start',
          method: 'password',
          expires_at: Math.floor(Date.now() / 1000) + 60,
        })
      }
      if (url === '/api/security-audit/chain/segment') {
        throw new AxiosError(
          'Request failed with status code 409',
          'ERR_BAD_REQUEST',
          undefined,
          undefined,
          {
            status: 409,
            statusText: 'Conflict',
            headers: {},
            config: {} as InternalAxiosRequestConfig,
            data: {
              success: false,
              code: 'AUDIT_SEGMENT_UNAVAILABLE',
              message: 'Please try again later.',
            },
          }
        )
      }
      throw new Error(`Unexpected POST ${url}`)
    })
    const errorToast = vi.spyOn(toast, 'error')
    renderTab()

    await userEvent.click(
      await screen.findByRole('button', { name: 'Start a new audit segment' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Start a new audit segment',
    })
    const passwordPanel = within(dialog).getByRole('tabpanel', {
      name: 'Password',
    })
    await userEvent.type(
      within(passwordPanel).getByLabelText('Password', { selector: 'input' }),
      'fresh-root-password'
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: 'Verify' })
    )

    expect(errorToast).toHaveBeenCalledWith(
      'Audit chain state changed. Refresh and try again.'
    )
    await waitFor(() =>
      expect(
        get.mock.calls.filter(([url]) => url === '/api/security-audit/settings')
      ).toHaveLength(2)
    )
  })

  it.each([
    [
      'reader',
      { id: 2, username: 'auditor', role: 10 },
      { reason: 'secret_changed' },
    ],
    [
      'checkpoint with no signed rows',
      { id: 1, username: 'root', role: 100 },
      { reason: 'secret_changed', anchor_seq: 0, verified_rows: 0 },
    ],
    [
      'broken chain',
      { id: 1, username: 'root', role: 100 },
      { reason: 'secret_changed', first_broken_seq: 3 },
    ],
    [
      'partial scan',
      { id: 1, username: 'root', role: 100 },
      { reason: 'secret_changed', partial: true },
    ],
    [
      'unstable key',
      { id: 1, username: 'root', role: 100 },
      { reason: 'unstable_secret' },
    ],
  ])(
    'does not offer segment recovery to a %s',
    async (_name, user, chainPatch) => {
      useAuthStore.getState().auth.setUser(user)
      mockSettings({
        chain: {
          ...settings.chain,
          verifiable: false,
          ...chainPatch,
        },
      })
      renderTab()
      await screen.findByText('Clear audit records', { selector: 'h3' })
      expect(
        screen.queryByRole('button', { name: 'Start a new audit segment' })
      ).not.toBeInTheDocument()
    }
  )
})

describe('canonical IP policy composition', () => {
  it('saves only the canonical IP option through the shared log settings form', async () => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
    let recordIpEnabled = false
    const get = vi
      .spyOn(api, 'get')
      .mockImplementation(async () =>
        envelope({ ...settings, record_ip_enabled: recordIpEnabled })
      )
    const put = vi.spyOn(api, 'put').mockImplementation(async () => {
      recordIpEnabled = true
      return envelope(null)
    })
    renderTab()
    const toggle = await screen.findByRole('switch', {
      name: 'Record client IP address',
    })
    expect(toggle).not.toBeChecked()
    await userEvent.click(toggle)
    await userEvent.click(
      screen.getByRole('button', { name: 'Save log settings' })
    )
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith('/api/option/batch', {
        options: [{ key: 'log_setting.record_ip_enabled', value: true }],
      })
    )
    await waitFor(() => expect(get.mock.calls).toHaveLength(2))
    expect(
      await screen.findByText(
        'Logs keep the caller IP of each request. This is a site policy, not a user preference.'
      )
    ).toBeVisible()
  })

  it('keeps an older response without the IP projection default-on without fetching the root option store', async () => {
    const older: Record<string, unknown> = { ...settings }
    delete older.record_ip_enabled
    const get = vi.spyOn(api, 'get').mockResolvedValue(envelope(older))
    renderTab()
    expect(
      await screen.findByText(
        'Logs keep the caller IP of each request. This is a site policy, not a user preference.'
      )
    ).toBeVisible()
    expect(get.mock.calls.map(([url]) => url)).toEqual([
      '/api/security-audit/settings',
    ])
  })
})
