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
import { createHash } from 'node:crypto'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { SecurityAuditPage } from '..'
import type { AuditRow } from '../types'

const clients: QueryClient[] = []

const auditRow = {
  event_id: 'evt-91',
  created_at: 1788600600,
  user_id: 1,
  username: 'root',
  actor_role: 100,
  actor_email: 'root@example.com',
  auth_method: 'password',
  token_ref: '',
  credential_masked: 'sk-…abcd',
  category: 'operation',
  action: 'option.update',
  method: 'PUT',
  route: '/api/option/',
  request_id: 'req-91',
  ip: '198.51.100.7',
  client_ip: '198.51.100.7',
  user_agent: 'Playwright',
  status: 200,
  success: true,
  latency_ms: 42,
  content: 'Updated option',
  other: null,
} satisfies AuditRow

const authenticationEvent = {
  event_id: 'evt-auth-91',
  user_id: 1,
  username: 'root',
  actor_role: 100,
  created_at: 1788600600,
  category: 'login',
  action: 'auth.login',
  auth_method: 'password',
  ip: '198.51.100.7',
  status: 401,
  success: false,
  outcome: 'failure',
  request_id: 'req-auth-91',
  content: 'Sign-in failed',
  other: {},
}

const chainVerified = {
  supported: true,
  verifiable: true,
  partial: false,
  verified_rows: 10,
  total_rows: 10,
  generation: 2,
}

const envelope = <T,>(data: T) => ({ data: { success: true, data } })

const payloads: Record<string, unknown> = {
  '/api/security-audit/logs': {
    items: [auditRow],
    total: 1,
    page: 1,
    page_size: 20,
  },
  '/api/security-audit/summary': {
    total: 1,
    last_24h: 1,
    retention_days: 30,
    chain: chainVerified,
  },
  '/api/security-audit/settings': {
    retention_days: 30,
    retention_min_days: 0,
    retention_max_days: 36500,
    chain: chainVerified,
  },
  '/api/verify/methods': {
    methods: [{ method: 'password', available: true }],
    oauth_providers: [],
    password_encryption_enabled: false,
  },
  '/api/security-audit/overview': {
    range: '24h',
    generated_at: 1788600600,
    total: 12,
    last_24h: { total: 3, success: 2, failure: 1 },
    high_risk: 1,
    chain_ok: true,
    chain_status: 'verified',
    categories: [
      { category: 'operation', count: 12, success_count: 11, failure_count: 1 },
    ],
    failed_logins: 1,
    top_ips: [
      { ip: '198.51.100.7', count: 4, success_count: 3, failure_count: 1 },
    ],
    recent_high_risk: [authenticationEvent],
    coverage: {
      audit_window_start: 1788000000,
      audit_window_end: 1788600600,
      failed_logins_source: 'audit_logs',
      blocked_burst_source: 'request_error_logs',
      country_source: '',
      coverage_started_at: 1788000000,
    },
  },
  '/api/security-audit/authentication': {
    events: [authenticationEvent],
    total: 1,
    page: 1,
    page_size: 20,
    bursts: [
      {
        actor_user_id: 1,
        username: 'root',
        ip: '198.51.100.7',
        count: 5,
        window_start: 1788600000,
        window_end: 1788600600,
        event_ids: ['evt-auth-91'],
      },
    ],
  },
  '/api/security-audit/sensitive-changes': {
    total: 1,
    page: 1,
    page_size: 20,
    changes: [
      {
        event_id: 'evt-91',
        created_at: 1788600600,
        username: 'root',
        actor_role: 100,
        category: 'operation',
        action: 'option.update',
        kind: 'retention',
        summary: 'Updated audit retention',
        request_id: 'req-91',
        changed_settings: [
          { key: 'log_setting.audit_retention_days', before: '7', after: '30' },
          { key: 'secret.key', before: null, after: null, secret: true },
        ],
      },
    ],
  },
  '/api/security-audit/anomalies': {
    generated_at: 1788600600,
    items: [
      {
        id: 'new_ip_login:evt-auth-91',
        kind: 'new_ip_login',
        severity: 'high',
        first_seen: 1788600000,
        last_seen: 1788600600,
        username: 'root',
        ip: '198.51.100.7',
        count: 3,
        subject: 'root',
        summary: 'Sign-in from an unseen IP address',
        status: 'open',
        evidence_event_ids: ['evt-auth-91'],
        request_ids: ['req-auth-91'],
      },
    ],
  },
}

function mockApi(overrides: Record<string, unknown> = {}) {
  return vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    const value = Object.hasOwn(overrides, url) ? overrides[url] : payloads[url]
    if (value === undefined) throw new Error(`Unexpected GET ${url}`)
    if (value instanceof Error) throw value
    if (url === '/api/verify/methods') {
      const params = config?.params
      const scope =
        typeof params === 'object' && params !== null && 'scope' in params
          ? params.scope
          : undefined
      return envelope({
        ...(value as Record<string, unknown>),
        scope,
      })
    }
    return envelope(value)
  })
}

function setRootSession() {
  useAuthStore.getState().auth.setBundle({
    access_token: 'root-session-access-token',
    token_type: 'Bearer',
    access_expires_at: 2_000_000_000,
    user: { id: 1, username: 'root', role: 100, permissions: { admin_permissions: { audit: { read: true } } } },
    session: {
      sid: 'root-evidence-session',
      current: true,
      login_method: 'password',
      ip: '127.0.0.1',
      user_agent: 'test',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2_000_000_000,
    },
  })
}

function renderPage(props: Parameters<typeof SecurityAuditPage>[0] = {}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <SecurityAuditPage {...props} />
    </QueryClientProvider>
  )
  return client
}

beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'root',
    role: 100,
    permissions: { admin_permissions: { audit: { read: true } } },
  })
})

afterEach(() => {
  cleanup()
  for (const client of clients.splice(0)) client.clear()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('security audit center', () => {
  it('hides every view from an operator without the audit grant', () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'alice', role: 10 })
    const get = mockApi()
    renderPage()
    expect(screen.getByText('Audit access required')).toBeVisible()
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument()
    expect(get).not.toHaveBeenCalled()
  })

  it('opens on the audit log and lists the server rows with the chain badge', async () => {
    const get = mockApi()
    renderPage()
    for (const name of [
      'Overview',
      'Audit log',
      'Authentication',
      'Sensitive changes',
      'Anomalies',
      'Interception log',
      'Risk control',
      'Settings',
    ]) {
      expect(screen.getByRole('tab', { name })).toBeVisible()
    }
    expect(screen.getByRole('tab', { name: 'Audit log' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/security-audit/logs',
        expect.objectContaining({ params: { p: 1, page_size: 20 } })
      )
    )
    expect(await screen.findByText('option.update')).toBeVisible()
    expect(screen.getByText('Verified')).toBeVisible()
  })

  it('resets to the first page when a filter is searched', async () => {
    const get = mockApi()
    vi.mocked(api.get).mockImplementation(async (url: string) => {
      if (url === '/api/security-audit/logs') {
        return envelope({ items: [], total: 80, page: 1, page_size: 20 })
      }
      const value = payloads[url]
      if (value === undefined) throw new Error(`Unexpected GET ${url}`)
      return envelope(value)
    })
    renderPage()
    const user = userEvent.setup()
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Go to next page' })
      ).toBeEnabled()
    )
    await user.click(screen.getByRole('button', { name: 'Go to next page' }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/security-audit/logs',
        expect.objectContaining({ params: expect.objectContaining({ p: 2 }) })
      )
    )
    await user.type(screen.getByLabelText('Request ID'), 'req-91')
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/security-audit/logs',
        expect.objectContaining({
          params: expect.objectContaining({ p: 1, request_id: 'req-91' }),
        })
      )
    )
  })

  it('sends a preset window and clears it on reset', async () => {
    const get = mockApi()
    renderPage()
    const user = userEvent.setup()
    await user.click(screen.getByRole('combobox', { name: 'Time range' }))
    await user.click(
      await screen.findByRole('option', { name: 'Last 24 hours' })
    )
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/security-audit/logs',
        expect.objectContaining({
          params: expect.objectContaining({
            start_timestamp: expect.any(Number),
            end_timestamp: expect.any(Number),
          }),
        })
      )
    )
    await user.click(screen.getByRole('button', { name: 'Reset' }))
    await waitFor(() => {
      const last = get.mock.calls
        .filter(([url]) => url === '/api/security-audit/logs')
        .at(-1)
      expect(last?.[1]?.params).toEqual({ p: 1, page_size: 20 })
    })
  })

  it('mounts the linked session beside the page slots and keeps the audit detail callback connected', async () => {
    const get = mockApi({
      '/api/security-audit/logs/evt-91': {
        ...auditRow,
        raw_request: {
          ref: 'raw-session-91',
          status: 'recorded',
          captured_bytes: 32,
          truncated: false,
        },
      },
      '/api/log/request/raw-session-91': {
        ref: 'raw-session-91',
        request_id: 'req-91',
        status: 'recorded',
        session_id: 'server-session-91',
        payload: {
          messages: [{ role: 'user', content: 'audit session evidence' }],
        },
      },
      '/api/log/session/server-session-91': {
        turns: [],
        context: { turns: [] },
        has_more: false,
        next_cursor: '',
      },
    })
    renderPage()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Details' }))
    const detail = await screen.findByRole('dialog', { name: 'Audit event' })
    await user.click(
      await within(detail).findByRole('button', { name: /^Original Request/ })
    )
    expect(
      await within(detail).findByText('audit session evidence')
    ).toBeVisible()
    await user.click(within(detail).getByRole('button', { name: /^Session$/ }))
    const session = await screen.findByRole('dialog', { name: /^Session$/ })
    expect(within(session).getByText('No session turns')).toBeVisible()
    expect(get.mock.calls.some(([url]) => url.includes('/request-id/'))).toBe(
      false
    )
  })

  it('mounts a bookmarked session without treating its session id as a request id', async () => {
    const get = mockApi({
      '/api/log/session/bookmarked-session': {
        turns: [],
        context: { turns: [] },
        has_more: false,
        next_cursor: '',
      },
    })
    renderPage({ search: { session_id: 'bookmarked-session' } })
    expect(
      await screen.findByRole('dialog', { name: /^Session$/ })
    ).toBeVisible()
    expect(await screen.findByText('No session turns')).toBeVisible()
    expect(get.mock.calls.some(([url]) => url.startsWith('/api/log?'))).toBe(
      false
    )
  })

  it('shows root-only independent evidence, verifies bytes, exports it, and deletes through step-up', async () => {
    setRootSession()
    const bodyText = '{"messages":[{"role":"user","content":"retained evidence body"}],"n":1.00}'
    const bodyBytes = new TextEncoder().encode(bodyText)
    const evidence = {
      request_id: 'req-91',
      user_id: 1,
      username: 'root',
      token_id: 9,
      token_name: 'token-name',
      ip: '203.0.113.20',
      model_name: 'gpt-4o-mini',
      channel_id: 3,
      created_at: 1788600600,
      method: 'POST',
      route: '/v1/chat/completions',
      headers: { 'content-type': 'application/json' },
      reason: 'confirmed violation',
      sha256: createHash('sha256').update(bodyBytes).digest('hex'),
      body_base64: Buffer.from(bodyBytes).toString('base64'),
      body_available: true,
    }
    let deleted = false
    const get = mockApi({
      '/api/security-audit/logs/evt-91': { ...auditRow, request_id: 'req-91' },
      '/api/security-audit/evidence/req-91': () => deleted ? null : evidence,
      '/api/verify/methods': {
        scope: 'audit.evidence.delete',
        methods: [{ method: 'session', available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      },
    })
    const post = vi.spyOn(api, 'post').mockResolvedValue(envelope({
      proof_token: 'single-use-evidence-proof',
      expires_at: 2_000_000_000,
      method: 'session',
      scope: 'audit.evidence.delete',
    }))
    const remove = vi.spyOn(api, 'delete').mockImplementation(async () => {
      deleted = true
      return envelope({ deleted: true })
    })
    const createObjectUrl = vi.fn<(object: Blob) => string>(() => 'blob:evidence')
    const revokeObjectUrl = vi.fn()
    const anchorClick = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    vi.stubGlobal('URL', { ...URL, createObjectURL: createObjectUrl, revokeObjectURL: revokeObjectUrl })

    renderPage()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Details' }))
    const detail = await screen.findByRole('dialog', { name: 'Audit event' })
    const evidenceButton = await within(detail).findByRole('button', { name: 'Open retained evidence' })
    await user.click(evidenceButton)
    const evidenceDialog = await screen.findByRole('dialog', { name: 'Retained audit evidence' })
    expect(await within(evidenceDialog).findByText('retained evidence body')).toBeVisible()
    expect(within(evidenceDialog).getByText('token-name')).toBeVisible()
    expect(within(evidenceDialog).getByText(evidence.sha256)).toBeVisible()
    await user.click(within(evidenceDialog).getByRole('button', { name: 'Download evidence' }))
    expect(createObjectUrl).toHaveBeenCalledOnce()
    const downloaded = createObjectUrl.mock.calls[0]?.[0]
    expect(downloaded).toBeInstanceOf(Blob)
    if (!downloaded) throw new Error('Evidence download blob was not created')
    expect([...new Uint8Array(await downloaded.arrayBuffer())]).toEqual([...bodyBytes])
    expect(anchorClick).toHaveBeenCalledOnce()

    await user.click(within(evidenceDialog).getByRole('button', { name: 'Delete evidence' }))
    const confirm = await screen.findByRole('alertdialog')
    await user.click(within(confirm).getByRole('button', { name: 'Delete evidence' }))
    await waitFor(() => expect(remove).toHaveBeenCalledOnce())
    expect(remove).toHaveBeenCalledWith(
      '/api/security-audit/evidence/req-91',
      expect.objectContaining({
        headers: expect.objectContaining({ 'X-Security-Proof': 'single-use-evidence-proof' }),
        singleUseAuthorization: true,
      })
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'audit.evidence.delete',
        context: { request_id: 'req-91' },
      }),
      expect.anything()
    )
    expect(await within(evidenceDialog).findByText('No retained evidence')).toBeVisible()
    expect(get.mock.calls.some(([url]) => url === '/api/security-audit/evidence/req-91')).toBe(true)
  })

  it('does not request retained evidence for a regular administrator or a root without a session', async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10, permissions: { admin_permissions: { audit: { read: true } } } })
    const get = mockApi({ '/api/security-audit/logs/evt-91': { ...auditRow, request_id: 'req-91' } })
    renderPage()
    await userEvent.click(await screen.findByRole('button', { name: 'Details' }))
    const detail = await screen.findByRole('dialog', { name: 'Audit event' })
    expect(within(detail).queryByRole('button', { name: 'Open retained evidence' })).not.toBeInTheDocument()
    expect(get.mock.calls.some(([url]) => String(url).includes('/evidence/'))).toBe(false)

    cleanup()
    for (const client of clients.splice(0)) client.clear()
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100, permissions: { admin_permissions: { audit: { read: true } } } })
    renderPage()
    await userEvent.click(await screen.findByRole('button', { name: 'Details' }))
    const rootDetail = await screen.findByRole('dialog', { name: 'Audit event' })
    expect(within(rootDetail).queryByRole('button', { name: 'Open retained evidence' })).not.toBeInTheDocument()
    expect(get.mock.calls.some(([url]) => String(url).includes('/evidence/'))).toBe(false)
  })

  it('shows retained evidence from the independent audit store to root only', async () => {
    const bytes = new TextEncoder().encode('{"messages":[{"role":"user","content":"retained only evidence"}]}')
    const evidence = {
      request_id: 'req-91',
      user_id: 1,
      username: 'root',
      token_id: 17,
      token_name: 'site-token',
      ip: '203.0.113.17',
      model_name: 'gpt-4o-mini',
      channel_id: 22,
      created_at: 1788600600,
      method: 'POST',
      route: '/v1/chat/completions',
      headers: { 'content-type': 'application/json' },
      reason: 'confirmed violation',
      sha256: createHash('sha256').update(bytes).digest('hex'),
      body_base64: Buffer.from(bytes).toString('base64'),
      body_available: true,
    }
    setRootSession()
    const get = mockApi({
      '/api/security-audit/logs/evt-91': { ...auditRow, request_id: 'req-91' },
      '/api/security-audit/evidence/req-91': evidence,
    })
    renderPage()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Details' }))
    const detail = await screen.findByRole('dialog', { name: 'Audit event' })
    await user.click(await within(detail).findByRole('button', { name: 'Open retained evidence' }))
    const evidenceDialog = await screen.findByRole('dialog', { name: 'Retained audit evidence' })
    expect(await within(evidenceDialog).findByText('retained only evidence')).toBeVisible()
    expect(within(evidenceDialog).getByText('confirmed violation')).toBeVisible()
    expect(within(evidenceDialog).getByText(evidence.sha256)).toBeVisible()
    expect(get).toHaveBeenCalledWith(
      '/api/security-audit/evidence/req-91',
      expect.objectContaining({ headers: { 'Cache-Control': 'no-store' } })
    )
  })

  it('hides retained evidence from an administrator without a root session', async () => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100, permissions: { admin_permissions: { audit: { read: true } } } })
    mockApi({ '/api/security-audit/logs/evt-91': { ...auditRow, request_id: 'req-91' } })
    renderPage()
    await userEvent.click(await screen.findByRole('button', { name: 'Details' }))
    const detail = await screen.findByRole('dialog', { name: 'Audit event' })
    expect(within(detail).queryByRole('button', { name: 'Open retained evidence' })).not.toBeInTheDocument()
  })

  it('opens the detail by event id and reuses the shared raw request viewer', async () => {
    mockApi({
      '/api/security-audit/logs/evt-91': {
        ...auditRow,
        changed_settings: [
          { key: 'log_setting.audit_retention_days', before: '7', after: '30' },
          { key: 'secret.key', before: null, after: null, secret: true },
        ],
        raw_request: {
          ref: 'raw-91',
          status: 'recorded',
          captured_bytes: 512,
          truncated: false,
          created_at: 1788600600,
        },
      },
      '/api/log/request/raw-91': {
        ref: 'raw-91',
        request_id: 'req-91',
        status: 'recorded',
        captured_bytes: 512,
        truncated: false,
        payload: { messages: [{ role: 'user', content: 'hello' }] },
      },
    })
    renderPage()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Details' }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('evt-91')).toBeVisible()
    expect(within(dialog).getByText('req-91')).toBeVisible()
    expect(
      await within(dialog).findByText('log_setting.audit_retention_days')
    ).toBeVisible()
    expect(
      within(dialog).getByText(
        'Secret value changed; the value is not recorded'
      )
    ).toBeVisible()
    // The raw body comes from the one shared viewer, not a second copy.
    await user.click(within(dialog).getByText('Original Request'))
    expect(await within(dialog).findByText(/hello/)).toBeVisible()
    expect(api.get).toHaveBeenCalledWith(
      '/api/log/request/raw-91',
      expect.objectContaining({ signal: expect.anything() })
    )
  })

  it('keeps the detail usable when no raw request survived', async () => {
    mockApi({
      '/api/security-audit/logs/evt-91': {
        ...auditRow,
        changed_settings: [],
        raw_request: null,
      },
    })
    renderPage()
    await userEvent.click(
      await screen.findByRole('button', { name: 'Details' })
    )
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByText(
        'No original request content was retained for this record'
      )
    ).toBeVisible()
    expect(
      within(dialog).queryByText('Failed to load audit record')
    ).not.toBeInTheDocument()
  })

  it('shows a broken chain instead of a verified one on the overview', async () => {
    mockApi({
      '/api/security-audit/summary': {
        ...(payloads['/api/security-audit/summary'] as Record<string, unknown>),
        chain: { ...chainVerified, verifiable: false, first_broken_seq: 7 },
      },
      '/api/security-audit/overview': {
        ...(payloads['/api/security-audit/overview'] as Record<
          string,
          unknown
        >),
        chain_ok: false,
        chain_status: 'broken',
        recent_high_risk: [],
        categories: [],
        top_ips: [],
      },
    })
    renderPage()
    await userEvent.click(screen.getByRole('tab', { name: 'Overview' }))
    expect((await screen.findAllByText('Broken')).length).toBeGreaterThan(0)
    expect(screen.queryByText('Verified')).not.toBeInTheDocument()
    expect(screen.getByText(/Totals start from/)).toBeVisible()
    expect(screen.getByText('No audit records in this period')).toBeVisible()
  })

  it.each([
    [
      'unstable_secret',
      'Audit chain secret changed; the chain cannot be verified',
      'Not verified',
    ],
    [
      'secret_changed',
      'Audit chain secret changed; the chain cannot be verified',
      'Not verified',
    ],
    [
      'partial',
      'The verification scan stopped before the full retained range',
      'Partially verified',
    ],
  ])('never renders %s as verified', async (reason, message, badge) => {
    const chain = {
      ...chainVerified,
      verifiable: false,
      partial: reason === 'partial',
      reason,
    }
    mockApi({
      '/api/security-audit/summary': {
        ...(payloads['/api/security-audit/summary'] as Record<string, unknown>),
        chain,
      },
      '/api/security-audit/settings': {
        retention_days: 30,
        retention_min_days: 0,
        retention_max_days: 36500,
        chain,
      },
    })
    renderPage()
    await userEvent.click(screen.getByRole('tab', { name: 'Settings' }))
    expect(await screen.findByText(message)).toBeVisible()
    expect(screen.getAllByText(badge).length).toBeGreaterThan(0)
    expect(screen.queryByText('Verified')).not.toBeInTheDocument()
  })

  it('cancels clear verification without submitting a clear request', async () => {
    mockApi()
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue(
        envelope({ deleted: 6, tombstone_event_id: 'evt-tomb' })
      )
    renderPage()
    const user = userEvent.setup()
    await user.click(screen.getByRole('tab', { name: 'Settings' }))
    await user.click(
      await screen.findByRole('button', { name: 'Clear audit records' })
    )
    const confirm = await screen.findByRole('alertdialog')
    expect(
      within(confirm).getByText(
        'Every audit record is deleted and a clear marker is kept. This cannot be undone.'
      )
    ).toBeVisible()
    await user.click(
      within(confirm).getByRole('button', { name: 'Clear audit records' })
    )
    // The single shared verification dialog proves the operator's identity.
    const verification = await screen.findByRole('dialog', {
      name: /Clear audit records/,
    })
    expect(
      await within(verification).findByLabelText('Password', {
        selector: 'input',
      })
    ).toBeVisible()
    expect(post).not.toHaveBeenCalled()
    await user.click(
      within(verification).getByRole('button', { name: 'Cancel' })
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: /Clear audit records/ })
      ).not.toBeInTheDocument()
    )
    expect(post).not.toHaveBeenCalled()
  })

  it('requires verification before submitting a retention change', async () => {
    mockApi()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(envelope({ retention_days: 14, applied: true }))
    renderPage()
    const user = userEvent.setup()
    await user.click(screen.getByRole('tab', { name: 'Settings' }))
    const input = await screen.findByRole('spinbutton', {
      name: 'Retention days',
    })
    await user.clear(input)
    await user.type(input, '14')
    await user.click(screen.getByRole('button', { name: 'Save retention' }))
    const verification = await screen.findByRole('dialog', {
      name: /Change audit retention/,
    })
    expect(verification).toBeVisible()
    expect(put).not.toHaveBeenCalled()
  })

  it('requires verification before sending an export request', async () => {
    mockApi()
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    renderPage()
    const user = userEvent.setup()
    await user.type(screen.getByLabelText('Request ID'), 'req-91')
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await user.click(screen.getByRole('button', { name: 'Export' }))
    await user.click(await screen.findByRole('menuitem', { name: 'CSV' }))
    expect(
      await screen.findByRole('dialog', { name: /Export audit records/ })
    ).toBeVisible()
    expect(fetchMock).not.toHaveBeenCalled()
  })
})
