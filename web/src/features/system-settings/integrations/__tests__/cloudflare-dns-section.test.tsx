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
import { webcrypto } from 'node:crypto'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import { SettingsPageProvider } from '@/features/system-settings/components/settings-page-context'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { CloudflareDNSSection } from '../cloudflare-dns-section'

const currentTime = Math.floor(Date.now() / 1000)
const settings = {
  enabled: true,
  zone_id: '0123456789abcdef0123456789abcdef',
  record_name: 'api.example.com',
  trace_url: 'https://1.1.1.1/cdn-cgi/trace',
  probe_mode: 'origin_ca' as const,
  port: 443,
  token_configured: false,
  revision: 'revision-1',
}

function authBundle() {
  return {
    access_token: 'test-access-token',
    token_type: 'Bearer' as const,
    access_expires_at: currentTime + 3600,
    user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    session: {
      sid: 'test-session',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: 'vitest',
      created_at: currentTime,
      last_active_at: currentTime,
      expires_at: currentTime + 3600,
    },
  }
}

function Harness() {
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      })
  )
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <QueryClientProvider client={client}>
      <div ref={setActions} />
      <SettingsPageProvider actionsContainer={actions}>
        <CloudflareDNSSection />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function mockVerificationAndSettings(scope = 'instance_dns.update') {
  useAuthStore.getState().auth.setBundle(authBundle())
  vi.stubGlobal('crypto', webcrypto)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-info/cloudflare') {
      return { data: { success: true, message: '', data: settings } }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope,
            methods: [{ method: 'session', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            proof_token: 'one-use-proof',
            scope,
            method: 'session',
            expires_at: currentTime + 300,
          },
        },
      }
    }
    if (url === '/api/system-info/cloudflare/test') {
      return { data: { success: true, message: '', data: true } }
    }
    throw new Error(`Unexpected POST ${url}`)
  })
}

test('summarizes the online instances when every one has a public IPv4', async () => {
  useAuthStore.getState().auth.setBundle(authBundle())
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-info/cloudflare') {
      return { data: { success: true, message: '', data: settings } }
    }
    if (url === '/api/system-info/instances') {
      return {
        data: {
          success: true,
          message: '',
          data: [
            {
              node_name: 'worker-1',
              status: 'online',
              info: {
                role: { is_master: false },
                host: { public_ip: '203.0.113.8', ip_source: 'trace' },
              },
            },
            {
              node_name: 'master-1',
              status: 'online',
              info: {
                role: { is_master: true },
                host: { public_ip: '203.0.113.7', ip_source: 'env' },
              },
            },
          ],
        },
      }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  render(<Harness />)

  expect(
    await screen.findByText('All 2 online instances have a public IPv4.')
  ).toBeVisible()
  // Working instances are summarized in one line, not listed per node.
  expect(screen.queryByText('203.0.113.7')).not.toBeInTheDocument()
  expect(screen.queryByText('master-1')).not.toBeInTheDocument()
})

test.each([
  // The test i18n uses an empty English table, so t(key) returns the key:
  // the source badge is the raw enum, the hint is the #260 English source.
  {
    source: 'unavailable',
    hint: 'Not detected: set INSTANCE_PUBLIC_IP or check the public IPv4 discovery URL',
  },
  {
    source: 'invalid_override',
    hint: 'INSTANCE_PUBLIC_IP is not a public IPv4 address',
  },
])(
  'lists the problem instances with a fix hint when the source is $source',
  async ({ source, hint }) => {
    useAuthStore.getState().auth.setBundle(authBundle())
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/system-info/cloudflare') {
        return { data: { success: true, message: '', data: settings } }
      }
      if (url === '/api/system-info/instances') {
        return {
          data: {
            success: true,
            message: '',
            data: [
              {
                node_name: 'worker-1',
                status: 'online',
                info: {
                  role: { is_master: false },
                  host: { public_ip: '203.0.113.8', ip_source: 'trace' },
                },
              },
              {
                node_name: 'master-1',
                status: 'online',
                info: {
                  role: { is_master: true },
                  node: { name: 'master-1' },
                  host: { public_ip: '', ip_source: source },
                },
              },
            ],
          },
        }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    render(<Harness />)

    // The problem node is named with its source and fix; the working node is not listed.
    expect(await screen.findByText('master-1')).toBeVisible()
    expect(screen.getByText(source)).toBeVisible()
    expect(screen.getByText(hint)).toBeVisible()
    expect(screen.queryByText('worker-1')).not.toBeInTheDocument()
  }
)

test.each([
  {
    enabled: false,
    note: 'The public IPv4 is only discovered after DNS rotation is enabled and saved.',
  },
])(
  'groups unreported instances into one line when rotation enabled is $enabled',
  async ({ enabled, note }) => {
    useAuthStore.getState().auth.setBundle(authBundle())
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/system-info/cloudflare') {
        return {
          data: { success: true, message: '', data: { ...settings, enabled } },
        }
      }
      if (url === '/api/system-info/instances') {
        return {
          data: {
            success: true,
            message: '',
            data: [
              {
                node_name: 'master-1',
                status: 'online',
                info: { role: { is_master: true }, host: {} },
              },
              {
                node_name: 'worker-1',
                status: 'online',
                info: { role: { is_master: false }, host: {} },
              },
              {
                node_name: 'worker-2',
                status: 'online',
                info: { role: { is_master: false }, host: {} },
              },
            ],
          },
        }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    render(<Harness />)

    // Empty source and address collapse into one note, not a per-node list,
    // and are never summarized as discovered.
    expect(await screen.findByText(note)).toBeVisible()
    expect(
      screen.queryByText(/online instances have a public IPv4/)
    ).not.toBeInTheDocument()
  }
)

test('names only the unreported instances when rotation is on and some have not reported', async () => {
  useAuthStore.getState().auth.setBundle(authBundle())
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-info/cloudflare') {
      return { data: { success: true, message: '', data: settings } }
    }
    if (url === '/api/system-info/instances') {
      return {
        data: {
          success: true,
          message: '',
          data: [
            {
              node_name: 'master-1',
              status: 'online',
              info: {
                role: { is_master: true },
                host: { public_ip: '203.0.113.7', ip_source: 'env' },
              },
            },
            {
              node_name: 'worker-1',
              status: 'online',
              info: {
                role: { is_master: false },
                host: { public_ip: '203.0.113.8', ip_source: 'trace' },
              },
            },
            {
              node_name: 'worker-2',
              status: 'online',
              info: { role: { is_master: false }, host: {} },
            },
            {
              node_name: 'worker-3',
              status: 'online',
              info: { role: { is_master: false }, host: {} },
            },
          ],
        },
      }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  render(<Harness />)

  // Only the two silent nodes are named; the two that reported are not.
  expect(
    await screen.findByText(
      'No public IPv4 reported yet: worker-2, worker-3. Check back later.'
    )
  ).toBeVisible()
  expect(screen.queryByText('master-1')).not.toBeInTheDocument()
  expect(screen.queryByText('worker-1')).not.toBeInTheDocument()
})

test('saving includes a replacement token only in the exact proved PUT body', async () => {
  mockVerificationAndSettings()
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      message: '',
      data: { ...settings, token_configured: true },
    },
  })
  const user = userEvent.setup()
  render(<Harness />)

  const token = await screen.findByLabelText('Cloudflare API token')
  expect(token).toHaveAttribute('type', 'password')
  await user.type(token, 'test-only-placeholder')
  await user.click(
    screen.getByRole('button', { name: 'Save Cloudflare settings' })
  )

  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const bodyText = put.mock.calls[0][1] as string
  const proofRequest = vi
    .mocked(api.post)
    .mock.calls.find(([url]) => url === '/api/verify')?.[1]
  expect(bodyText).toBe(
    JSON.stringify({
      enabled: true,
      zone_id: settings.zone_id,
      record_name: settings.record_name,
      trace_url: settings.trace_url,
      probe_mode: settings.probe_mode,
      port: settings.port,
      token_configured: false,
      revision: settings.revision,
      token: 'test-only-placeholder',
    })
  )
  expect(put.mock.calls[0][2]).toMatchObject({
    headers: {
      'Content-Type': 'application/json',
      'X-Security-Proof': 'one-use-proof',
    },
    singleUseAuthorization: true,
  })
  expect(bodyText).not.toContain('one-use-proof')
  expect(bodyText).toContain('test-only-placeholder')
  expect(proofRequest).toMatchObject({
    context: {
      digest:
        '14c52afe8540ebf5425d01bb0b9b1969513f93229fd376f25e7b7728f872ac1b',
    },
    scope: 'instance_dns.update',
  })
  expect(JSON.stringify(proofRequest)).not.toContain('test-only-placeholder')
})

test('testing uses the same settings input and excludes the token from verification context', async () => {
  mockVerificationAndSettings('instance_dns.test')
  const post = vi.mocked(api.post)
  const user = userEvent.setup()
  render(<Harness />)

  const token = await screen.findByLabelText('Cloudflare API token')
  await user.type(token, 'test-only-placeholder')
  await user.click(screen.getByRole('button', { name: 'Test connection' }))

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/system-info/cloudflare/test',
      expect.any(String),
      expect.objectContaining({
        headers: expect.objectContaining({
          'X-Security-Proof': 'one-use-proof',
        }),
        singleUseAuthorization: true,
      })
    )
  )
  const testBody = post.mock.calls.find(
    ([url]) => url === '/api/system-info/cloudflare/test'
  )?.[1]
  expect(testBody).toBe(
    JSON.stringify({
      enabled: true,
      zone_id: settings.zone_id,
      record_name: settings.record_name,
      trace_url: settings.trace_url,
      probe_mode: settings.probe_mode,
      port: settings.port,
      token_configured: false,
      revision: settings.revision,
      token: 'test-only-placeholder',
    })
  )
  const proofRequest = post.mock.calls.find(
    ([url]) => url === '/api/verify'
  )?.[1]
  expect(JSON.stringify(proofRequest)).not.toContain('test-only-placeholder')
})

test('failed settings reads show the shared settings error and allow retry', async () => {
  useAuthStore.getState().auth.setBundle(authBundle())
  let failed = true
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-info/cloudflare') {
      if (failed) {
        return { data: { success: false, message: 'Failed to load settings' } }
      }
      return { data: { success: true, message: '', data: settings } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  render(<Harness />)

  expect(await screen.findByText('Failed to load settings')).toBeVisible()
  failed = false
  await userEvent.click(
    screen.getByRole('button', { name: /retry|try again/i })
  )
  expect(await screen.findByLabelText('Cloudflare API token')).toBeVisible()
})
