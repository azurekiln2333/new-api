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
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { RequestPluginInstance } from '@/features/task-plugins/types'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  AuditRiskControlTab,
  type RiskControlRuntime,
} from '../components/audit-risk-control-tab'

const INSTANCE_PATH = '/api/request_plugin/instances'
const RUNTIME_PATH = '/api/security-audit/risk-control'
const clients: QueryClient[] = []

function instance(
  patch: Partial<RequestPluginInstance> = {}
): RequestPluginInstance {
  return {
    id: 'rp_filter_1',
    name: 'Blocked words',
    plugin: 'request-filter',
    enabled: true,
    global: true,
    groups: [],
    models: [],
    config: {},
    ...patch,
  }
}

// Runtime fixtures exist only at the external HTTP boundary in tests.
function runtime(patch: Partial<RiskControlRuntime> = {}): RiskControlRuntime {
  return {
    queue: { depth: 7, capacity: 32, workers_active: 1, workers_total: 2 },
    cpu_paused: false,
    cpu_usage: 15,
    cpu_threshold: 60,
    auto_ban: { enabled: false, threshold: 3, window_seconds: 604800 },
    prehash: { min_length: 24 },
    suspicion: { window_seconds: 604800, accounts: [] },
    banned: [],
    record_retention: {
      record_non_hits: false,
      hit_retention_days: 0,
      non_hit_retention_days: 0,
    },
    ...patch,
  }
}

const envelope = (data: unknown) => ({ data: { success: true, data } })

function mockApi(
  status: unknown = runtime(),
  instances: RequestPluginInstance[] = [instance()]
) {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === INSTANCE_PATH) return envelope({ instances })
    if (url !== RUNTIME_PATH) throw new Error(`Unexpected GET ${url}`)
    if (status instanceof Error) throw status
    return envelope(status)
  })
}

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <AuditRiskControlTab />
    </QueryClientProvider>
  )
  return client
}

function unsupported(status: number) {
  return Object.assign(new Error('Unsupported endpoint'), {
    response: { status },
  })
}

beforeEach(async () => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  await act(() => i18next.changeLanguage('en'))
})

afterEach(async () => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  await act(() => i18next.changeLanguage('en'))
})

describe('risk control data sources', () => {
  it('reads live runtime and the existing instances while keeping the one rule editor link', async () => {
    const get = mockApi()
    renderTab()
    expect(await screen.findByText('Blocked words')).toBeVisible()
    expect(await screen.findByText('7 of 32')).toBeVisible()
    expect(get).toHaveBeenCalledWith(INSTANCE_PATH)
    expect(get).toHaveBeenCalledWith(
      RUNTIME_PATH,
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
    expect(
      screen.getByRole('link', { name: /Open request processing/ })
    ).toHaveAttribute('href', '/request-processing')
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    // The only switch on this tab is the auto-ban policy control; rule and
    // reviewer instances never render one here.
    expect(
      screen.queryByRole('switch', { name: 'Record client IP address' })
    ).not.toBeInTheDocument()
  })

  it('keeps runtime loading observable without claiming an idle queue or empty bans', async () => {
    let complete: ((value: ReturnType<typeof envelope>) => void) | undefined
    const pending = new Promise<ReturnType<typeof envelope>>((resolve) => {
      complete = resolve
    })
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
      if (url === RUNTIME_PATH) return pending
      throw new Error(`Unexpected GET ${url}`)
    })
    renderTab()
    expect(await screen.findByText('Blocked words')).toBeVisible()
    expect(
      screen.getByRole('status', { name: 'Background review runtime' })
    ).toHaveAttribute('aria-busy', 'true')
    expect(screen.queryByText('Running')).not.toBeInTheDocument()
    expect(screen.queryByText('0 of 0')).not.toBeInTheDocument()
    expect(
      screen.queryByText('No account is banned by automatic review.')
    ).not.toBeInTheDocument()

    await act(async () => complete?.(envelope(runtime())))
    expect(await screen.findByText('7 of 32')).toBeVisible()
    expect(
      screen.queryByRole('status', { name: 'Background review runtime' })
    ).not.toBeInTheDocument()
  })

  it('retries failed instance reads without hiding a successful runtime', async () => {
    let failed = true
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === RUNTIME_PATH) return envelope(runtime())
      if (url !== INSTANCE_PATH) throw new Error(`Unexpected GET ${url}`)
      if (failed) throw new Error('Instance read failed')
      return envelope({ instances: [instance()] })
    })
    renderTab()
    expect(
      await screen.findByText('Failed to load request processing instances')
    ).toBeVisible()
    expect(await screen.findByText('7 of 32')).toBeVisible()
    expect(
      screen.queryByText(/No request processing instance for/)
    ).not.toBeInTheDocument()
    failed = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('Blocked words')).toBeVisible()
    expect(
      screen.queryByText('Failed to load request processing instances')
    ).not.toBeInTheDocument()
  })

  it('marks disabled instances and lists missing plugins from the saved configuration', async () => {
    mockApi(runtime(), [
      instance(),
      instance({
        id: 'rp_moderation_1',
        name: 'Moderation',
        plugin: 'content-moderation',
        enabled: false,
      }),
    ])
    renderTab()
    expect(await screen.findByText('1 of 2 instances enabled')).toBeVisible()
    const row = screen.getByText('Moderation').closest('li')
    expect(within(row as HTMLElement).getByText('Disabled')).toBeVisible()
    expect(screen.getByText('Not configured: request-redact')).toBeVisible()
  })

  it('shows an empty plugin list only after a successful read', async () => {
    mockApi(runtime(), [instance({ plugin: 'unrelated-plugin' })])
    renderTab()
    expect(
      await screen.findByText(
        'No request processing instance for blocking, moderation or redaction is configured'
      )
    ).toBeVisible()
    expect(
      screen.getByText(
        'Not configured: request-filter, content-moderation, request-redact'
      )
    ).toBeVisible()
    expect(screen.queryByText('Blocked words')).not.toBeInTheDocument()
  })
})

describe('runtime availability', () => {
  it.each([404, 501])(
    'shows unsupported HTTP %s as unavailable and can retry after a server upgrade',
    async (status) => {
      let supported = false
      vi.spyOn(api, 'get').mockImplementation(async (url) => {
        if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
        if (url !== RUNTIME_PATH) throw new Error(`Unexpected GET ${url}`)
        if (!supported) throw unsupported(status)
        return envelope(runtime())
      })
      renderTab()
      expect(
        await screen.findByText(
          'Runtime interface is not supported by this server.'
        )
      ).toBeVisible()
      expect(screen.getByText('Blocked words')).toBeVisible()
      for (const name of [
        'Background review runtime',
        'Automatic ban',
        'Suspicion scores',
        'Review record retention',
        'Banned accounts',
      ]) {
        expect(
          within(screen.getByRole('region', { name })).getByText(
            'Not available'
          )
        ).toBeVisible()
      }
      for (const value of [
        'Running',
        '0 of 0',
        'Off',
        'Audit retention',
        'No account is banned by automatic review.',
        'No account has accumulated suspicion in this window.',
        'Save risk control settings',
      ]) {
        expect(screen.queryByText(value)).not.toBeInTheDocument()
      }
      supported = true
      await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
      expect(await screen.findByText('7 of 32')).toBeVisible()
      expect(
        screen.queryByText('Runtime interface is not supported by this server.')
      ).not.toBeInTheDocument()
    }
  )

  it.each(['transport', 'business'])(
    'keeps a %s failure visible until an explicit retry succeeds',
    async (failure) => {
      let failed = true
      vi.spyOn(api, 'get').mockImplementation(async (url) => {
        if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
        if (url !== RUNTIME_PATH) throw new Error(`Unexpected GET ${url}`)
        if (!failed) return envelope(runtime())
        if (failure === 'transport') throw new Error('Network unavailable')
        return { data: { success: false, message: 'Runtime read failed' } }
      })
      renderTab()
      expect(
        await screen.findByText('Failed to load risk control status')
      ).toBeVisible()
      expect(screen.getByText('Blocked words')).toBeVisible()
      expect(
        screen.queryByText('No account is banned by automatic review.')
      ).not.toBeInTheDocument()
      expect(
        screen.queryByText('Runtime interface is not supported by this server.')
      ).not.toBeInTheDocument()
      failed = false
      await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
      expect(await screen.findByText('7 of 32')).toBeVisible()
      expect(
        screen.queryByText('Failed to load risk control status')
      ).not.toBeInTheDocument()
    }
  )

  it.each([
    { name: 'empty body', data: {} },
    {
      name: 'missing enable flag',
      data: {
        ...runtime(),
        auto_ban: { threshold: 3, window_seconds: 604800 },
      },
    },
    {
      name: 'missing retention cutoff',
      data: {
        ...runtime(),
        record_retention: { record_non_hits: false, hit_retention_days: 30 },
      },
    },
  ])(
    'rejects a successful $name payload instead of filling missing values with zero',
    async ({ data }) => {
      mockApi(data)
      renderTab()
      expect(
        await screen.findByText('Failed to load risk control status')
      ).toBeVisible()
      expect(screen.queryByText('Running')).not.toBeInTheDocument()
      expect(screen.queryByText('0 of 0')).not.toBeInTheDocument()
      expect(screen.queryByText('Off')).not.toBeInTheDocument()
    }
  )

  it('shows CPU pause, queue and worker values returned by the server', async () => {
    mockApi(
      runtime({
        cpu_paused: true,
        cpu_usage: 88,
        queue: {
          depth: 1200,
          capacity: 2400,
          workers_active: 2,
          workers_total: 4,
        },
      })
    )
    renderTab()
    const panel = await screen.findByRole('region', {
      name: 'Background review runtime',
    })
    expect(
      await within(panel).findByText('Paused: CPU above threshold')
    ).toBeVisible()
    expect(within(panel).getByText('CPU 88% of 60%')).toBeVisible()
    expect(within(panel).getByText('1,200 of 2,400')).toBeVisible()
    expect(within(panel).getByText('2 of 4')).toBeVisible()
  })
})

describe('C3 suspicion and confirmed violations', () => {
  it('keeps an explicitly disabled automatic ban off without presenting its threshold as active', async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
    mockApi()
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    expect(await within(panel).findByText('Off')).toBeVisible()
    expect(
      within(panel).queryByText(/confirmed violations within/)
    ).not.toBeInTheDocument()
  })

  it('shows a configured ban threshold separately from a high suspicion score with zero confirmations', async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
    mockApi(
      runtime({
        auto_ban: { enabled: true, threshold: 3, window_seconds: 604800 },
        suspicion: {
          window_seconds: 604800,
          accounts: [
            {
              user_id: 42,
              username: 'needs-review',
              score: 900,
              confirmed_violations: 0,
              last_seen: 1788600600,
            },
          ],
        },
      })
    )
    renderTab()
    expect(
      await screen.findByText('3 confirmed violations within 7 days')
    ).toBeVisible()
    const panel = screen.getByRole('region', { name: 'Suspicion scores' })
    expect(within(panel).getByText('needs-review')).toBeVisible()
    expect(within(panel).getByText('Score 900')).toBeVisible()
    expect(within(panel).getByText('0 confirmed')).toBeVisible()
    expect(
      screen.getByText('No account is banned by automatic review.')
    ).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Unban' })
    ).not.toBeInTheDocument()
  })

  it('preserves a non-day automatic ban window instead of rounding it to a day', async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
    mockApi(
      runtime({
        auto_ban: { enabled: true, threshold: 3, window_seconds: 43200 },
      })
    )
    renderTab()
    expect(
      await screen.findByText('3 confirmed violations within 12 hours')
    ).toBeVisible()
    expect(
      screen.queryByText('3 confirmed violations within 1 days')
    ).not.toBeInTheDocument()
  })

  it('shows empty findings only when the successful response explicitly contains empty lists', async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
    mockApi()
    renderTab()
    expect(
      await screen.findByText('No account is banned by automatic review.')
    ).toBeVisible()
    expect(
      screen.getByText('No account has accumulated suspicion in this window.')
    ).toBeVisible()
  })

  it.each([
    { role: 100, user: 'root', canUnban: true },
    { role: 10, user: 'admin', canUnban: false },
  ])(
    'offers the audited unban action only for $user when a real ban exists',
    async ({ role, user, canUnban }) => {
      useAuthStore.getState().auth.setUser({ id: 1, username: user, role })
      mockApi(
        runtime({
          banned: [
            {
              user_id: 42,
              username: 'banned-user',
              banned_at: 1788600600,
              violations: 4,
            },
          ],
        })
      )
      const post = vi.spyOn(api, 'post')
      renderTab()
      expect(await screen.findByText('banned-user')).toBeVisible()
      expect(screen.getByText('4 confirmed violations')).toBeVisible()
      const entry = screen.queryByRole('button', { name: /^Unban$/ })
      if (canUnban) {
        expect(entry).toBeEnabled()
        expect(entry).not.toHaveAttribute('title')
      } else {
        expect(entry).not.toBeInTheDocument()
      }
      expect(post).not.toHaveBeenCalled()
    }
  )

  it('runs the secure verification bound to the account id before sending the unban', async () => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
    const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
      if (url === RUNTIME_PATH) {
        return envelope(
          runtime({
            banned: [
              {
                user_id: 42,
                username: 'banned-user',
                banned_at: 1788600600,
                violations: 4,
              },
            ],
          })
        )
      }
      if (url === '/api/verify/methods') {
        expect(config?.params).toEqual({ scope: 'audit.unban' })
        return envelope({
          scope: 'audit.unban',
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
          proof_token: 'single-use-unban-proof',
          scope: 'audit.unban',
          method: 'password',
          expires_at: Math.floor(Date.now() / 1000) + 60,
        })
      }
      if (url === '/api/security-audit/unban') {
        return envelope({ user_id: 42, username: 'banned-user', status: 1 })
      }
      throw new Error(`Unexpected POST ${url}`)
    })
    renderTab()

    await userEvent.click(
      await screen.findByRole('button', { name: /^Unban$/ })
    )
    const dialog = await screen.findByRole('dialog', { name: 'Unban account' })
    expect(post).not.toHaveBeenCalled()
    expect(get).toHaveBeenCalledWith(
      '/api/verify/methods',
      expect.objectContaining({ params: { scope: 'audit.unban' } })
    )
    const passwordPanel = within(dialog).getByRole('tabpanel', {
      name: 'Password',
    })
    await userEvent.type(
      within(passwordPanel).getByLabelText('Password', { selector: 'input' }),
      'root-password'
    )
    await userEvent.click(
      within(dialog).getByRole('button', { name: 'Verify' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/security-audit/unban',
        { user_id: 42 },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'single-use-unban-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        method: 'password',
        scope: 'audit.unban',
        context: { user_id: 42 },
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  })
})

describe('C6 review retention', () => {
  it('uses audit retention for explicit zero cutoffs and reports the saved non-hit switch', async () => {
    mockApi()
    renderTab()
    const panel = await screen.findByRole('region', {
      name: 'Review record retention',
    })
    expect(await within(panel).findByText('Off')).toBeVisible()
    expect(within(panel).getAllByText('Audit retention')).toHaveLength(2)
  })

  it('keeps a positive hit cutoff separate from the non-hit audit fallback', async () => {
    mockApi(
      runtime({
        record_retention: {
          record_non_hits: true,
          hit_retention_days: 30,
          non_hit_retention_days: 0,
        },
      })
    )
    renderTab()
    const panel = await screen.findByRole('region', {
      name: 'Review record retention',
    })
    expect(await within(panel).findByText('On')).toBeVisible()
    expect(within(panel).getByText('30 days')).toBeVisible()
    expect(within(panel).getAllByText('Audit retention')).toHaveLength(1)
  })
})

describe('risk control settings form', () => {
  it('renders the saved policy as the default draft and only enables save after an edit', async () => {
    mockApi()
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    const toggle = await within(panel).findByRole('switch', {
      name: 'Enable automatic ban',
    })
    expect(toggle).not.toBeChecked()
    expect(
      within(panel).getByRole('spinbutton', {
        name: 'Confirmed violations before a ban',
      })
    ).toHaveValue(3)
    expect(
      within(panel).getByRole('spinbutton', { name: 'Violation window' })
    ).toHaveValue(7)
    expect(
      within(panel).getByRole('combobox', { name: 'Violation window unit' })
    ).toHaveValue('day')
    expect(
      within(panel).getByRole('spinbutton', {
        name: 'Minimum flagged message length',
      })
    ).toHaveValue(24)
    expect(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    ).toBeDisabled()
    await userEvent.click(toggle)
    expect(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    ).toBeEnabled()
  })

  it('blocks save with an inline reason for an out-of-range value', async () => {
    mockApi()
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    const threshold = await within(panel).findByRole('spinbutton', {
      name: 'Confirmed violations before a ban',
    })
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '0')
    expect(
      within(panel).getByText('Enter a whole number between 1 and 1,000.')
    ).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    ).toBeDisabled()
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '5')
    expect(
      within(panel).queryByText(/Enter a whole number between/)
    ).not.toBeInTheDocument()
    expect(threshold).not.toHaveAttribute('aria-invalid')
  })

  it('marks the invalid input and points it at the localized reason with grouped numbers', async () => {
    mockApi()
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    const threshold = await within(panel).findByRole('spinbutton', {
      name: 'Confirmed violations before a ban',
    })
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '0')
    const reason = within(panel).getByText(
      'Enter a whole number between 1 and 1,000.'
    )
    expect(reason).toBeVisible()
    expect(threshold).toHaveAttribute('aria-invalid', 'true')
    expect(threshold).toHaveAttribute('aria-describedby', reason.id)
    // The minute-unit message groups the upper bound with a thousands separator.
    const windowInput = within(panel).getByRole('spinbutton', {
      name: 'Violation window',
    })
    const windowUnit = within(panel).getByRole('combobox', {
      name: 'Violation window unit',
    })
    await userEvent.selectOptions(windowUnit, 'minute')
    await userEvent.clear(windowInput)
    await userEvent.type(windowInput, '999999')
    expect(
      within(panel).getByText(
        'Enter a whole number between 1 and 43,200 minutes.'
      )
    ).toBeVisible()
    expect(windowInput).toHaveAttribute('aria-invalid', 'true')
  })

  it('keeps the form read-only with the reason for an audit reader', async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
    mockApi()
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    expect(
      await within(panel).findByRole('switch', {
        name: 'Enable automatic ban',
      })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(
      within(panel).getByRole('spinbutton', {
        name: 'Confirmed violations before a ban',
      })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('spinbutton', {
        name: 'Minimum flagged message length',
      })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    ).toBeDisabled()
    expect(
      within(panel).getByText(
        'Only a root administrator can change risk control settings.'
      )
    ).toBeVisible()
  })

  it('asks for the enable confirmation with the exact policy before any request', async () => {
    mockApi()
    const put = vi.spyOn(api, 'put').mockImplementation(async (url) => {
      if (url === '/api/option/batch') return { data: { success: true } }
      throw new Error(`Unexpected PUT ${url}`)
    })
    const post = vi.spyOn(api, 'post')
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    await userEvent.click(
      await within(panel).findByRole('switch', { name: 'Enable automatic ban' })
    )
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    const confirm = await screen.findByRole('alertdialog')
    expect(
      within(confirm).getByText(
        'An account with 3 confirmed violations within 7 days is banned automatically and can no longer sign in or use its keys. A root administrator can unban it from the banned accounts list. Enabling writes an audit record and applies on every node.'
      )
    ).toBeVisible()
    expect(put).not.toHaveBeenCalled()
    expect(post).not.toHaveBeenCalled()
    await userEvent.click(
      within(confirm).getByRole('button', { name: 'Cancel' })
    )
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(put).not.toHaveBeenCalled()
    expect(post).not.toHaveBeenCalled()
  })

  it('saves only the changed option keys through the ordinary batch and skips the confirmation for a disable', async () => {
    mockApi(
      runtime({
        auto_ban: { enabled: true, threshold: 3, window_seconds: 604800 },
      })
    )
    const put = vi.spyOn(api, 'put').mockImplementation(async (url) => {
      if (url === '/api/option/batch') return { data: { success: true } }
      throw new Error(`Unexpected PUT ${url}`)
    })
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    await userEvent.click(
      await within(panel).findByRole('switch', { name: 'Enable automatic ban' })
    )
    const threshold = within(panel).getByRole('spinbutton', {
      name: 'Confirmed violations before a ban',
    })
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '5')
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/option/batch', {
        options: [
          { key: 'security_audit.auto_ban_enabled', value: false },
          { key: 'security_audit.auto_ban_threshold', value: 5 },
        ],
      })
    )
  })

  it('never writes back a value someone else saved after the operator edited the toggle', async () => {
    let current = runtime()
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
      if (url !== RUNTIME_PATH) throw new Error(`Unexpected GET ${url}`)
      return envelope(current)
    })
    const put = vi.spyOn(api, 'put').mockImplementation(async (url) => {
      if (url === '/api/option/batch') return { data: { success: true } }
      throw new Error(`Unexpected PUT ${url}`)
    })
    const client = renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    // The operator flips the toggle but has not saved yet.
    await userEvent.click(
      await within(panel).findByRole('switch', { name: 'Enable automatic ban' })
    )
    // Someone else lowers the threshold and the tab refetches with it.
    current = runtime({
      auto_ban: { enabled: false, threshold: 5, window_seconds: 604800 },
    })
    await act(() =>
      client.invalidateQueries({ queryKey: ['security-audit-risk-control'] })
    )
    await within(panel).findByText(
      'Automatic ban is off until an operator enables it. Only confirmed violations count toward the threshold; suspicion alone never bans an account.'
    )
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    // Enabling is stricter, so the policy confirmation opens first; accepting
    // it sends only the toggle, never the threshold someone else saved.
    const confirm = await screen.findByRole('alertdialog')
    await userEvent.click(
      within(confirm).getByRole('button', { name: 'Enable automatic ban' })
    )
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/option/batch', {
        options: [{ key: 'security_audit.auto_ban_enabled', value: true }],
      })
    )
  })

  it('shows a non-minute window in seconds in the badge and the confirmation instead of rounding', async () => {
    mockApi(
      runtime({
        auto_ban: { enabled: true, threshold: 3, window_seconds: 90 },
      })
    )
    const put = vi.spyOn(api, 'put').mockImplementation(async (url) => {
      if (url === '/api/option/batch') return { data: { success: true } }
      throw new Error(`Unexpected PUT ${url}`)
    })
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    expect(
      await within(panel).findByText('3 confirmed violations within 90 seconds')
    ).toBeVisible()
    expect(
      within(panel).queryByText(/within 2 minutes/)
    ).not.toBeInTheDocument()
    // Lowering the threshold tightens the enabled policy; the confirmation
    // repeats the real 90-second window, not a rounded minute value.
    const threshold = within(panel).getByRole('spinbutton', {
      name: 'Confirmed violations before a ban',
    })
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '2')
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    const confirm = await screen.findByRole('alertdialog')
    expect(within(confirm).getAllByText(/within 90 seconds/)[0]).toBeVisible()
    expect(
      within(confirm).queryByText(/within 2 minutes/)
    ).not.toBeInTheDocument()
    await userEvent.click(
      within(confirm).getByRole('button', { name: 'Cancel' })
    )
    expect(put).not.toHaveBeenCalled()
  })

  it('tightening an enabled policy still passes the confirmation', async () => {
    mockApi(
      runtime({
        auto_ban: { enabled: true, threshold: 5, window_seconds: 604800 },
      })
    )
    const put = vi.spyOn(api, 'put').mockImplementation(async (url) => {
      if (url === '/api/option/batch') return { data: { success: true } }
      throw new Error(`Unexpected PUT ${url}`)
    })
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    const threshold = await within(panel).findByRole('spinbutton', {
      name: 'Confirmed violations before a ban',
    })
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '2')
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    const confirm = await screen.findByRole('alertdialog')
    expect(
      within(confirm).getAllByText('Save risk control settings')[0]
    ).toBeVisible()
    expect(
      within(confirm).queryByText('Enable automatic ban')
    ).not.toBeInTheDocument()
    expect(
      within(confirm).getByText(
        'An account with 2 confirmed violations within 7 days is banned automatically and can no longer sign in or use its keys. A root administrator can unban it from the banned accounts list. Enabling writes an audit record and applies on every node.'
      )
    ).toBeVisible()
    expect(put).not.toHaveBeenCalled()
    await userEvent.click(
      within(confirm).getByRole('button', {
        name: 'Save risk control settings',
      })
    )
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/option/batch', {
        options: [{ key: 'security_audit.auto_ban_threshold', value: 2 }],
      })
    )
  })

  it('keeps the operator window edit as a pair when the saved policy refreshes to another unit', async () => {
    let current = runtime({
      auto_ban: { enabled: true, threshold: 3, window_seconds: 3600 },
    })
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === INSTANCE_PATH) return envelope({ instances: [instance()] })
      if (url !== RUNTIME_PATH) throw new Error(`Unexpected GET ${url}`)
      return envelope(current)
    })
    const client = renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    const windowInput = await within(panel).findByRole('spinbutton', {
      name: 'Violation window',
    })
    const windowUnit = within(panel).getByRole('combobox', {
      name: 'Violation window unit',
    })
    expect(windowInput).toHaveValue(1)
    expect(windowUnit).toHaveValue('hour')
    // The operator edits the value only; the pair stays together in the patch.
    await userEvent.clear(windowInput)
    await userEvent.type(windowInput, '2')
    // Someone else saves a 3-day window and the tab refetches with it.
    current = runtime({
      auto_ban: { enabled: true, threshold: 3, window_seconds: 259200 },
    })
    await act(() =>
      client.invalidateQueries({ queryKey: ['security-audit-risk-control'] })
    )
    await within(panel).findByText('3 confirmed violations within 3 days')
    // The operator's edit must not be re-interpreted as 2 days: the form
    // still shows the edited value with its own unit.
    expect(windowInput).toHaveValue(2)
    expect(windowUnit).toHaveValue('hour')
  })

  it('does not confirm a threshold-only widening when the saved window is not a whole minute', async () => {
    mockApi(
      runtime({
        auto_ban: { enabled: true, threshold: 3, window_seconds: 90 },
      })
    )
    const put = vi.spyOn(api, 'put').mockImplementation(async (url) => {
      if (url === '/api/option/batch') return { data: { success: true } }
      throw new Error(`Unexpected PUT ${url}`)
    })
    renderTab()
    const panel = await screen.findByRole('region', { name: 'Automatic ban' })
    expect(
      await within(panel).findByText('3 confirmed violations within 90 seconds')
    ).toBeVisible()
    const threshold = within(panel).getByRole('spinbutton', {
      name: 'Confirmed violations before a ban',
    })
    await userEvent.clear(threshold)
    await userEvent.type(threshold, '5')
    await userEvent.click(
      within(panel).getByRole('button', { name: 'Save risk control settings' })
    )
    // Widening the threshold loosens the policy, so no confirmation opens and
    // the exact 90-second window is never rewritten from the rounded display.
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/option/batch', {
        options: [{ key: 'security_audit.auto_ban_threshold', value: 5 }],
      })
    )
  })
})

describe('runtime number formatting', () => {
  it('formats nonzero counters for all interface languages and responds to language changes', async () => {
    mockApi(
      runtime({
        queue: {
          depth: 1234567,
          capacity: 2000000,
          workers_active: 1,
          workers_total: 2,
        },
        auto_ban: { enabled: true, threshold: 3, window_seconds: 43200 },
      })
    )
    renderTab()
    await screen.findByText('Blocked words')
    for (const [language, expected] of [
      ['en', '1,234,567'],
      ['zhCN', '1,234,567'],
      ['zhTW', '1,234,567'],
      ['fr', '1\u202f234\u202f567'],
      ['ru', '1\u00a0234\u00a0567'],
      ['ja', '1,234,567'],
      ['vi', '1.234.567'],
      [
        'invalid_locale',
        new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(
          1234567
        ),
      ],
    ]) {
      if (!i18next.hasResourceBundle(language, 'translation')) {
        i18next.addResourceBundle(language, 'translation', {
          riskTestLanguage: language,
        })
      }
      await act(() => i18next.changeLanguage(language))
      await waitFor(() =>
        expect(
          screen.getByRole('region', { name: 'Background review runtime' })
            .textContent
        ).toContain(expected)
      )
    }
    await act(() => i18next.changeLanguage('en'))
    expect(screen.getByText('1,234,567 of 2,000,000')).toBeVisible()
    expect(
      screen.getByText('3 confirmed violations within 12 hours')
    ).toBeVisible()
  })
})
