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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Profiler } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api, type ApiRequestConfig } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ErrorMonitor } from '..'
import { CompactDateTimeRangePicker } from '../../components/compact-date-time-range-picker'
import { DetailsDialog } from '../../components/dialogs/details-dialog'
import type {
  ErrorMonitorGroup,
  ErrorMonitorMetadata,
  ErrorMonitorSample,
} from '../api'

const metadata: ErrorMonitorMetadata = {
  capture_enabled: true,
  retention_seconds: 604800,
  capacity: 50000,
  window_truncated: false,
  incomplete: true,
  capture_continuity_verified: false,
  discarded_total: 0,
  discarded_total_saturated: false,
  truncated_until: 0,
  observed_at: 1796097600,
  coverage_started_at: 1796097500,
}
const group: ErrorMonitorGroup = {
  fingerprint: 'a'.repeat(64),
  category: 'transport',
  status_code: 502,
  code: 'upstream_transport_error',
  protocol: 'openai',
  phase: 'attempt',
  count: 2,
  first_seen: 1796097500,
  latest_seen: 1796097600,
  channel_ids: [38],
  channel_ids_truncated: false,
  model_names: ['private-model'],
  model_names_truncated: false,
}
const sample: ErrorMonitorSample = {
  occurred_at: 1796097600,
  request_id: 'req-exact-123',
  channel_id: 38,
  model_name: 'private-model',
  retry_index: 1,
  attempt_sequence: 2,
  phase: 'attempt',
  category: 'transport',
  status_code: 502,
  code: 'upstream_transport_error',
  protocol: 'openai',
}
const retainedLog = {
  id: 901,
  user_id: 22,
  created_at: 1796097600,
  type: 5,
  content: 'Retained transport failure',
  model_name: 'retained-model',
  request_id: sample.request_id,
  channel: 38,
}

function monitorPage<T>(
  items: T[],
  total = items.length,
  page = 1,
  extra: Partial<ErrorMonitorMetadata> = {}
) {
  return {
    data: {
      success: true,
      data: { ...metadata, ...extra, items, total, page, page_size: 20 },
    },
  }
}

function authenticate(
  id = 1,
  sid = 'session-one',
  role: number = ROLE.ADMIN,
  read = true
) {
  useAuthStore.getState().auth.setBundle({
    access_token: 'test-access',
    token_type: 'Bearer',
    access_expires_at: 9999999999,
    user: {
      id,
      username: `admin-${id}`,
      role,
      permissions: { admin_permissions: { log: { read } } },
    },
    session: {
      sid,
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 9999999999,
    },
  })
}

function renderMonitor(onCommit?: () => void) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <Profiler id='error-monitor' onRender={() => onCommit?.()}>
        <ErrorMonitor />
      </Profiler>
    </QueryClientProvider>
  )
  return client
}

beforeEach(() => {
  localStorage.clear()
  authenticate()
})
afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

it('keeps pending distinct from empty and offers Retry after a business failure', async () => {
  let complete: ((value: { data: unknown }) => void) | undefined
  const get = vi.spyOn(api, 'get').mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        complete = resolve
      })
  )
  renderMonitor()
  expect(screen.getByRole('region', { name: 'Error Monitor' })).toHaveAttribute(
    'aria-busy',
    'true'
  )
  expect(
    screen.queryByText('No request errors in this window')
  ).not.toBeInTheDocument()
  await waitFor(() => expect(complete).toBeDefined())
  await act(async () => {
    complete?.({ data: { success: false } })
  })
  expect(await screen.findByRole('button', { name: 'Retry' })).toBeVisible()
  expect(
    screen.queryByText('No request errors in this window')
  ).not.toBeInTheDocument()
  get.mockResolvedValueOnce(monitorPage([]))
  await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByText('No request errors in this window')
  ).toBeVisible()
})

it('keeps retained groups without a coverage card and defaults to 24 hours', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(
    monitorPage(
      [
        {
          ...group,
          channel_ids_truncated: true,
          model_names_truncated: true,
        },
      ],
      1,
      1,
      {
        capture_enabled: false,
        window_truncated: true,
        discarded_total: Number.MAX_SAFE_INTEGER,
        discarded_total_saturated: true,
        truncated_until: 1796200000,
      }
    )
  )
  const before = Math.floor(Date.now() / 1000)
  renderMonitor()
  expect(
    await screen.findByText('private-model', { exact: false })
  ).toBeVisible()
  expect(screen.getAllByText('List truncated', { exact: false })).toHaveLength(
    2
  )
  for (const coverage of [
    'These are retained operational error occurrences, not billing totals or a complete request history.',
    'Error capture is disabled. Previously retained occurrences may still be shown.',
    'Error-monitor coverage is incomplete.',
    'Continuous capture has not been verified.',
    'The rolling window was truncated by capacity limits.',
    'Counter limit reached',
    'Observed at',
    'Coverage started at',
    'Capacity truncation affects the window until',
  ]) {
    expect(
      screen.queryByText(coverage, { exact: false })
    ).not.toBeInTheDocument()
  }
  expect(screen.queryByText(/Retention:/)).not.toBeInTheDocument()
  expect(screen.queryByText(/Discarded occurrences:/)).not.toBeInTheDocument()
  const config: ApiRequestConfig | undefined = get.mock.calls[0]?.[1]
  const params: unknown = config?.params
  if (
    typeof params !== 'object' ||
    params === null ||
    !('start_timestamp' in params) ||
    typeof params.start_timestamp !== 'number' ||
    !('end_timestamp' in params) ||
    typeof params.end_timestamp !== 'number'
  ) {
    throw new Error('Expected the first monitor read to bound its window')
  }
  expect(params.end_timestamp - params.start_timestamp).toBe(24 * 60 * 60)
  expect(params.end_timestamp).toBeGreaterThanOrEqual(before)
  expect(params.end_timestamp).toBeLessThanOrEqual(
    Math.floor(Date.now() / 1000)
  )
})

it('resets to a fresh 24-hour window on page one and clears active filters', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(monitorPage([group], 45))
  const initialNow = 1796097600
  const nowSpy = vi.spyOn(Date, 'now').mockReturnValue(initialNow * 1000)
  renderMonitor()
  const user = userEvent.setup()
  await screen.findByRole('button', { name: 'View evidence' })
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/log/errors',
      expect.objectContaining({
        params: expect.objectContaining({ page: 2, page_size: 20 }),
      })
    )
  )
  fireEvent.change(screen.getByRole('spinbutton', { name: 'HTTP status' }), {
    target: { value: '502' },
  })
  await user.type(
    screen.getByRole('textbox', { name: 'Model name' }),
    'filtered-model'
  )
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/log/errors',
      expect.objectContaining({
        params: expect.objectContaining({ status_code: 502 }),
      })
    )
  )

  const resetNow = initialNow + 3600
  nowSpy.mockReturnValue(resetNow * 1000)
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/log/errors',
      expect.objectContaining({ params: expect.anything() })
    )
  )
  const config: ApiRequestConfig | undefined = get.mock.calls.at(-1)?.[1]
  const params: unknown = config?.params
  if (typeof params !== 'object' || params === null) {
    throw new Error('Expected the reset read to dispatch its window')
  }
  expect(params).toMatchObject({ page: 1, page_size: 20 })
  expect(params).toHaveProperty('start_timestamp', resetNow - 24 * 60 * 60)
  expect(params).toHaveProperty('end_timestamp', resetNow)
  expect(params).not.toHaveProperty('status_code')
  expect(params).not.toHaveProperty('model_name')
  expect(params).not.toHaveProperty('channel_id')
  expect(params).not.toHaveProperty('category')
})

it('applies filters with monitor page pagination and resets the page when searching', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(monitorPage([group], 45))
  renderMonitor()
  const user = userEvent.setup()
  await screen.findByRole('button', { name: 'View evidence' })
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/log/errors',
      expect.objectContaining({
        params: expect.objectContaining({ page: 2, page_size: 20 }),
        signal: expect.any(AbortSignal),
      })
    )
  )
  await waitFor(() =>
    expect(
      screen.getByRole('region', { name: 'Error Monitor' })
    ).toHaveAttribute('aria-busy', 'false')
  )
  fireEvent.change(screen.getByRole('spinbutton', { name: 'HTTP status' }), {
    target: { value: '502' },
  })
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Channel ID' }), {
    target: { value: '38' },
  })
  await user.type(
    screen.getByRole('textbox', { name: 'Model name' }),
    'exact-model'
  )
  await user.click(screen.getByRole('combobox', { name: 'Category' }))
  await user.click(await screen.findByRole('option', { name: 'Transport' }))
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/log/errors',
      expect.objectContaining({
        params: expect.objectContaining({
          page: 1,
          page_size: 20,
          status_code: 502,
          channel_id: 38,
          model_name: 'exact-model',
          category: 'transport',
          start_timestamp: expect.any(Number),
          end_timestamp: expect.any(Number),
        }),
      })
    )
  )
})

it('rejects invalid numeric filters without dispatching a monitor read', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(monitorPage([]))
  renderMonitor()
  await screen.findByText('No request errors in this window')
  const calls = get.mock.calls.length
  fireEvent.change(screen.getByRole('spinbutton', { name: 'HTTP status' }), {
    target: { value: '99' },
  })
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  expect(
    screen.getByText(
      'Choose a time range within the last seven days ending no later than now, a valid HTTP status, and a positive channel ID.'
    )
  ).toBeVisible()
  expect(get).toHaveBeenCalledTimes(calls)
})

it.each(['account', 'session', 'role', 'permission', 'logout'] as const)(
  'masks old groups and aborts evidence when %s changes',
  async (change) => {
    let evidenceSignal: AbortSignal | undefined
    let resolveEvidence:
      | ((value: ReturnType<typeof monitorPage>) => void)
      | undefined
    const get = vi.spyOn(api, 'get').mockImplementation((url, config) => {
      if (url === '/api/log/errors') {
        return Promise.resolve(monitorPage([group]))
      }
      evidenceSignal = config?.signal as AbortSignal
      return new Promise((resolve) => {
        resolveEvidence = resolve
      })
    })
    let observe = false
    const staleCommits: string[] = []
    renderMonitor(() => {
      const content = document.body.textContent ?? ''
      if (observe && content.includes('private-model')) {
        staleCommits.push(content)
      }
    })
    await userEvent.click(
      await screen.findByRole('button', { name: 'View evidence' })
    )
    await waitFor(() => expect(evidenceSignal).toBeDefined())
    get.mockImplementation(() => new Promise(() => {}))
    observe = true
    act(() => {
      if (change === 'account') authenticate(2)
      if (change === 'session') authenticate(1, 'session-two')
      if (change === 'role') authenticate(1, 'session-one', ROLE.USER)
      if (change === 'permission') {
        authenticate(1, 'session-one', ROLE.ADMIN, false)
      }
      if (change === 'logout') useAuthStore.getState().auth.reset()
    })
    expect(evidenceSignal?.aborted).toBe(true)
    expect(screen.queryByText('private-model')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('dialog', { name: 'Error evidence' })
    ).not.toBeInTheDocument()
    await act(async () => {
      resolveEvidence?.(monitorPage([sample]))
    })
    expect(screen.queryByText(sample.request_id)).not.toBeInTheDocument()
    expect(staleCommits).toEqual([])
  }
)

it('aborts a pending group read and rejects a late result after permission revocation', async () => {
  let signal: AbortSignal | undefined
  let complete: ((value: ReturnType<typeof monitorPage>) => void) | undefined
  vi.spyOn(api, 'get').mockImplementation((_url, config) => {
    signal = config?.signal as AbortSignal
    return new Promise((resolve) => {
      complete = resolve
    })
  })
  renderMonitor()
  await waitFor(() => expect(signal).toBeDefined())
  act(() => authenticate(1, 'session-one', ROLE.ADMIN, false))
  expect(signal?.aborted).toBe(true)
  await act(async () => {
    complete?.(monitorPage([group]))
  })
  expect(screen.queryByText('private-model')).not.toBeInTheDocument()
  expect(
    screen.getByText('You do not have permission to view error monitoring')
  ).toBeVisible()
})

it('loads safe evidence explicitly and opens real retained rows using exact error filters', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation((url) => {
    if (url === '/api/log/errors') return Promise.resolve(monitorPage([group]))
    if (url === `/api/log/errors/${group.fingerprint}`) {
      return Promise.resolve(monitorPage([sample]))
    }
    return Promise.resolve({
      data: {
        success: true,
        data: {
          items: [retainedLog, { ...retainedLog, id: 902 }],
          total: 21,
          page: 1,
          page_size: 20,
        },
      },
    })
  })
  renderMonitor()
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'View evidence' }))
  const dialog = await screen.findByRole('dialog', { name: 'Error evidence' })
  await within(dialog).findByRole('button', { name: 'Find retained logs' })
  expect(within(dialog).queryByText(/Retention:/)).not.toBeInTheDocument()
  expect(
    within(dialog).queryByText(/The rolling window was truncated/)
  ).not.toBeInTheDocument()
  expect(
    within(dialog).queryByText(/Retained operational error occurrences/)
  ).not.toBeInTheDocument()
  expect(
    get.mock.calls.filter(([url]) => url.startsWith('/api/log?'))
  ).toHaveLength(0)
  await user.click(
    within(dialog).getByRole('button', { name: 'Find retained logs' })
  )
  const matches = await within(dialog).findByRole('region', {
    name: 'Matching retained logs',
  })
  await within(matches).findByRole('cell', { name: '901' })
  const logRead = get.mock.calls.find(([url]) => url.startsWith('/api/log?'))
  expect(logRead).toBeDefined()
  if (!logRead) {
    throw new Error('Expected a retained-log request')
  }
  const params = new URL(logRead[0], 'https://example.test').searchParams
  expect(Object.fromEntries(params)).toEqual({
    p: '1',
    page_size: '20',
    request_id: sample.request_id,
    channel: '38',
    type: '5',
    match_mode: 'exact',
  })
  expect(logRead[1]?.signal).toBeInstanceOf(AbortSignal)
  await user.click(
    within(matches).getAllByRole('button', { name: 'Details' })[0]
  )
  const detail = await screen.findByRole('dialog', { name: /Log Details/ })
  expect(within(detail).getByText('Retained transport failure')).toBeVisible()
  expect(within(detail).getByText(sample.request_id)).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: /Log Details/ })
    ).not.toBeInTheDocument()
  )
  await user.click(within(matches).getByRole('button', { name: 'Load more' }))
  await waitFor(() =>
    expect(
      get.mock.calls.some(
        ([url]) =>
          url.startsWith('/api/log?') &&
          new URL(url, 'https://example.test').searchParams.get('p') === '2'
      )
    ).toBe(true)
  )
})

it('shows the administrator upstream refusal on a retained log opened from the monitor', async () => {
  const upstreamOther = JSON.stringify({
    error_type: 'upstream_error',
    admin_info: {
      upstream_error: {
        status: 429,
        code: 'rate_limited',
        type: 'rate_limit_error',
        message: 'Too many requests from this key',
        body: '{"error":{"code":"rate_limited"}}',
      },
      gateway_error: {
        message: 'Upstream service is temporarily unavailable',
        status: 429,
      },
    },
  })
  vi.spyOn(api, 'get').mockImplementation((url) => {
    if (url === '/api/log/errors') return Promise.resolve(monitorPage([group]))
    if (url === `/api/log/errors/${group.fingerprint}`) {
      return Promise.resolve(monitorPage([sample]))
    }
    if (url.startsWith('/api/log?')) {
      return Promise.resolve({
        data: {
          success: true,
          data: {
            items: [{ ...retainedLog, other: upstreamOther }],
            total: 1,
            page: 1,
            page_size: 20,
          },
        },
      })
    }
    throw new Error(`Unexpected request: ${url}`)
  })
  renderMonitor()
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'View evidence' }))
  const dialog = await screen.findByRole('dialog', { name: 'Error evidence' })
  await user.click(
    await within(dialog).findByRole('button', { name: 'Find retained logs' })
  )
  const matches = await within(dialog).findByRole('region', {
    name: 'Matching retained logs',
  })
  await user.click(
    await within(matches).findByRole('button', { name: 'Details' })
  )
  const detail = await screen.findByRole('dialog', { name: /Log Details/ })

  // The monitor is administrator-only, so the retained-log viewer keeps the
  // provider's own refusal beside the safe gateway text.
  const toggle = await within(detail).findByRole('button', {
    name: /Upstream response/,
  })
  expect(toggle).toHaveTextContent('HTTP 429')
  await user.click(toggle)
  expect(within(detail).getByText('rate_limited')).toBeVisible()
  expect(within(detail).getByText('rate_limit_error')).toBeVisible()
  expect(
    within(detail).getByText('Too many requests from this key')
  ).toBeVisible()
  expect(
    within(detail).getByText('{"error":{"code":"rate_limited"}}')
  ).toBeVisible()
  // The gateway's own projected message keeps its separate section, so the
  // two copies stay distinguishable instead of one replacing the other.
  expect(
    within(detail).getByRole('button', { name: /Gateway response/ })
  ).toBeVisible()
  expect(
    within(detail).getByText('Upstream service is temporarily unavailable')
  ).toBeVisible()
})

it('keeps the refusal out of an ordinary viewer that still opens the same retained log', async () => {
  const upstreamOther = JSON.stringify({
    admin_info: {
      upstream_error: {
        status: 429,
        code: 'rate_limited',
        type: 'rate_limit_error',
        message: 'Too many requests from this key',
        body: '{"error":{"code":"rate_limited"}}',
      },
    },
  })
  // The server already strips admin_info from an ordinary projection; this
  // guards the rendering side by mounting the detail dialog as a non-admin.
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  // Same fresh pricing snapshot the other detail-dialog fixtures seed, so the
  // dialog does not issue an unmocked status request.
  queryClient.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  render(
    <QueryClientProvider client={queryClient}>
      <DetailsDialog
        log={{
          ...retainedLog,
          username: 'ordinary-user',
          token_name: 'ordinary-token',
          quota: 0,
          prompt_tokens: 0,
          completion_tokens: 0,
          use_time: 0,
          is_stream: false,
          channel_name: 'retained-channel',
          token_id: 1,
          group: 'default',
          ip: '',
          upstream_request_id: '',
          other: upstreamOther,
        }}
        isAdmin={false}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    </QueryClientProvider>
  )

  const detail = await screen.findByRole('dialog', { name: /Log Details/ })
  expect(
    within(detail).queryByRole('button', { name: /Upstream response/ })
  ).toBeNull()
  expect(
    within(detail).queryByText('Too many requests from this key')
  ).toBeNull()
  expect(within(detail).queryByText('rate_limited')).toBeNull()
})

it('offers evidence Retry and keeps an expired sample empty without fabricating logs', async () => {
  let sampleFailure = true
  vi.spyOn(api, 'get').mockImplementation((url) => {
    if (url === '/api/log/errors') return Promise.resolve(monitorPage([group]))
    if (url === `/api/log/errors/${group.fingerprint}`) {
      return sampleFailure
        ? Promise.resolve({ data: { success: false } })
        : Promise.resolve(monitorPage([]))
    }
    throw new Error('Unexpected retained-log request')
  })
  renderMonitor()
  await userEvent.click(
    await screen.findByRole('button', { name: 'View evidence' })
  )
  const dialog = await screen.findByRole('dialog', { name: 'Error evidence' })
  await within(dialog).findByText('Failed to load error evidence')
  sampleFailure = false
  await userEvent.click(within(dialog).getByRole('button', { name: 'Retry' }))
  expect(
    await within(dialog).findByText('No retained evidence in this window')
  ).toBeVisible()
  expect(
    within(dialog).queryByRole('button', { name: 'Find retained logs' })
  ).not.toBeInTheDocument()
})

it('narrows channel-zero candidates and keeps later candidate pages reachable', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation((url) => {
    if (url === '/api/log/errors') return Promise.resolve(monitorPage([group]))
    if (url === `/api/log/errors/${group.fingerprint}`) {
      return Promise.resolve(monitorPage([{ ...sample, channel_id: 0 }]))
    }
    const page = new URL(url, 'https://example.test').searchParams.get('p')
    return Promise.resolve({
      data: {
        success: true,
        data: {
          items:
            page === '1'
              ? [retainedLog]
              : [{ ...retainedLog, id: 903, channel: 0 }],
          total: 21,
          page: Number(page),
          page_size: 20,
        },
      },
    })
  })
  renderMonitor()
  await userEvent.click(
    await screen.findByRole('button', { name: 'View evidence' })
  )
  await userEvent.click(
    await screen.findByRole('button', { name: 'Find retained logs' })
  )
  const matches = await screen.findByRole('region', {
    name: 'Matching retained logs',
  })
  expect(
    await within(matches).findByText('No matching retained logs on this page')
  ).toBeVisible()
  expect(
    within(matches).queryByRole('cell', { name: '901' })
  ).not.toBeInTheDocument()
  const logRead = get.mock.calls.find(([url]) => url.startsWith('/api/log?'))
  if (!logRead) {
    throw new Error('Expected a retained-log request')
  }
  expect(
    new URL(logRead[0], 'https://example.test').searchParams.has('channel')
  ).toBe(false)
  await userEvent.click(
    within(matches).getByRole('button', { name: 'Load more' })
  )
  expect(
    await within(matches).findByRole('cell', { name: '903' })
  ).toBeVisible()
  expect(
    within(matches).getByRole('button', { name: 'Load more' })
  ).toBeDisabled()
})

it('does not query retained logs for synthetic monitor correlation', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockImplementation((url) =>
      Promise.resolve(
        url === '/api/log/errors'
          ? monitorPage([group])
          : monitorPage([{ ...sample, request_id: `mon-${'b'.repeat(32)}` }])
      )
    )
  renderMonitor()
  await userEvent.click(
    await screen.findByRole('button', { name: 'View evidence' })
  )
  expect(
    await screen.findByText('No retained-log correlation is available')
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Find retained logs' })
  ).not.toBeInTheDocument()
  expect(
    get.mock.calls.filter(([url]) => url.startsWith('/api/log?'))
  ).toHaveLength(0)
})

it('keeps retained-log failure explicit and retries to an honest empty page', async () => {
  let retainedFailure = true
  vi.spyOn(api, 'get').mockImplementation((url) => {
    if (url === '/api/log/errors') return Promise.resolve(monitorPage([group]))
    if (url === `/api/log/errors/${group.fingerprint}`) {
      return Promise.resolve(monitorPage([sample]))
    }
    return Promise.resolve(
      retainedFailure
        ? { data: { success: false } }
        : {
            data: {
              success: true,
              data: { items: [], total: 0, page: 1, page_size: 20 },
            },
          }
    )
  })
  renderMonitor()
  await userEvent.click(
    await screen.findByRole('button', { name: 'View evidence' })
  )
  await userEvent.click(
    await screen.findByRole('button', { name: 'Find retained logs' })
  )
  const matches = await screen.findByRole('region', {
    name: 'Matching retained logs',
  })
  expect(
    await within(matches).findByText('Failed to load retained logs')
  ).toBeVisible()
  expect(
    within(matches).queryByText('No matching retained logs on this page')
  ).not.toBeInTheDocument()
  retainedFailure = false
  await userEvent.click(within(matches).getByRole('button', { name: 'Retry' }))
  expect(
    await within(matches).findByText('No matching retained logs on this page')
  ).toBeVisible()
  expect(
    within(matches).getByRole('button', { name: 'Load more' })
  ).toBeDisabled()
  expect(
    within(matches).queryByRole('button', { name: 'Details' })
  ).not.toBeInTheDocument()
})

it('aborts a pending retained-log lookup and masks its late rows when permission changes', async () => {
  let retainedSignal: AbortSignal | undefined
  let complete: ((value: { data: unknown }) => void) | undefined
  vi.spyOn(api, 'get').mockImplementation((url, config) => {
    if (url === '/api/log/errors') return Promise.resolve(monitorPage([group]))
    if (url === `/api/log/errors/${group.fingerprint}`) {
      return Promise.resolve(monitorPage([sample]))
    }
    retainedSignal = config?.signal as AbortSignal
    return new Promise((resolve) => {
      complete = resolve
    })
  })
  renderMonitor()
  await userEvent.click(
    await screen.findByRole('button', { name: 'View evidence' })
  )
  await userEvent.click(
    await screen.findByRole('button', { name: 'Find retained logs' })
  )
  const matches = await screen.findByRole('region', {
    name: 'Matching retained logs',
  })
  expect(within(matches).getByText('Loading...')).toBeVisible()
  expect(
    within(matches).queryByText('No matching retained logs on this page')
  ).not.toBeInTheDocument()
  await waitFor(() => expect(retainedSignal).toBeDefined())
  act(() => authenticate(1, 'session-one', ROLE.ADMIN, false))
  expect(retainedSignal?.aborted).toBe(true)
  await act(async () => {
    complete?.({
      data: {
        success: true,
        data: { items: [retainedLog], total: 1, page: 1, page_size: 20 },
      },
    })
  })
  expect(
    screen.queryByRole('region', { name: 'Matching retained logs' })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('retained-model')).not.toBeInTheDocument()
})

it('pages safe evidence in batches of twenty and aborts it when the dialog closes', async () => {
  let secondPageSignal: AbortSignal | undefined
  const get = vi
    .spyOn(api, 'get')
    .mockImplementation((url: string, config?: ApiRequestConfig) => {
      if (url === '/api/log/errors') {
        return Promise.resolve(monitorPage([group]))
      }
      const params: unknown = config?.params
      if (
        typeof params === 'object' &&
        params !== null &&
        'page' in params &&
        params.page === 2
      ) {
        if (!(config?.signal instanceof AbortSignal)) {
          throw new Error('Expected an abortable evidence pagination request')
        }
        secondPageSignal = config.signal
        return new Promise(() => {})
      }
      return Promise.resolve(monitorPage([sample], 21))
    })
  renderMonitor()
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'View evidence' }))
  const dialog = await screen.findByRole('dialog', { name: 'Error evidence' })
  await within(dialog).findByRole('button', { name: 'Find retained logs' })
  await user.click(
    within(dialog).getByRole('button', { name: 'Go to next page' })
  )
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      `/api/log/errors/${group.fingerprint}`,
      expect.objectContaining({
        params: expect.objectContaining({ page: 2, page_size: 20 }),
        signal: expect.any(AbortSignal),
      })
    )
  )
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Error evidence' })
    ).not.toBeInTheDocument()
  )
  expect(secondPageSignal?.aborted).toBe(true)
})

it.each(['Today', '7 Days', 'This week'])(
  'applies the monitor %s preset within the rolling window ending now',
  async (label) => {
    const get = vi.spyOn(api, 'get').mockResolvedValue(monitorPage([]))
    renderMonitor()
    await screen.findByText('No request errors in this window')
    const user = userEvent.setup()
    const before = Math.floor(Date.now() / 1000)
    await user.click(screen.getByRole('button', { name: / ~ / }))
    expect(
      screen.queryByRole('button', { name: '30 Days' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Current month' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: label }))
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith(
        '/api/log/errors',
        expect.objectContaining({
          params: expect.objectContaining({
            start_timestamp: expect.any(Number),
            end_timestamp: expect.any(Number),
          }),
        })
      )
    )
    const config: ApiRequestConfig | undefined = get.mock.calls.at(-1)?.[1]
    const params: unknown = config?.params
    if (
      typeof params !== 'object' ||
      params === null ||
      !('start_timestamp' in params) ||
      typeof params.start_timestamp !== 'number' ||
      !('end_timestamp' in params) ||
      typeof params.end_timestamp !== 'number'
    ) {
      throw new Error('Expected numeric monitor preset time bounds')
    }
    expect(params.end_timestamp).toBeGreaterThanOrEqual(before)
    expect(params.end_timestamp).toBeLessThanOrEqual(
      Math.floor(Date.now() / 1000)
    )
    expect(
      params.end_timestamp - params.start_timestamp
    ).toBeGreaterThanOrEqual(0)
    expect(params.end_timestamp - params.start_timestamp).toBeLessThanOrEqual(
      604800
    )
  }
)

it('preserves the ordinary log picker thirty-day preset and end-of-day behavior', async () => {
  const onChange = vi.fn()
  render(<CompactDateTimeRangePicker onChange={onChange} />)
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Date Range' }))
  expect(screen.getByRole('button', { name: 'Current month' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: '30 Days' }))
  expect(onChange).toHaveBeenCalledTimes(1)
  const range = onChange.mock.calls[0][0] as { start: Date; end: Date }
  expect(range.start.getHours()).toBe(0)
  expect(range.start.getMinutes()).toBe(0)
  expect(range.end.getHours()).toBe(23)
  expect(range.end.getMinutes()).toBe(59)
  expect(range.end.getSeconds()).toBe(59)
})

it('keeps the original seven-day fallback when a search starts from cleared dates', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(monitorPage([]))
  renderMonitor()
  await screen.findByText('No request errors in this window')
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: / ~ / }))
  fireEvent.change(screen.getByLabelText('Start Time'), {
    target: { value: '' },
  })
  fireEvent.change(screen.getByLabelText('End Time'), {
    target: { value: '' },
  })
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await user.click(screen.getByRole('button', { name: 'Search' }))
  // The cleared range stays omitted on the wire; the seven-day bound is only
  // the local validation fallback, never a substituted request value.
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/log/errors',
      expect.objectContaining({
        params: expect.objectContaining({ page: 1, page_size: 20 }),
      })
    )
  )
  expect(
    screen.queryByText(
      'Choose a time range within the last seven days ending no later than now, a valid HTTP status, and a positive channel ID.'
    )
  ).not.toBeInTheDocument()
  const config: ApiRequestConfig | undefined = get.mock.calls.at(-1)?.[1]
  const params: unknown = config?.params
  if (typeof params !== 'object' || params === null) {
    throw new Error('Expected the cleared-range search to still dispatch')
  }
  expect(params).toHaveProperty('start_timestamp', undefined)
  expect(params).toHaveProperty('end_timestamp', undefined)
})

it('rejects manually entered future monitor bounds without silently clamping them', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(monitorPage([]))
  renderMonitor()
  await screen.findByText('No request errors in this window')
  const user = userEvent.setup()
  const calls = get.mock.calls.length
  await user.click(screen.getByRole('button', { name: / ~ / }))
  fireEvent.change(screen.getByLabelText('Start Time'), {
    target: { value: '2999-12-01T00:00' },
  })
  fireEvent.change(screen.getByLabelText('End Time'), {
    target: { value: '2999-12-02T00:00' },
  })
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await user.click(screen.getByRole('button', { name: 'Search' }))
  expect(
    screen.getByText(
      'Choose a time range within the last seven days ending no later than now, a valid HTTP status, and a positive channel ID.'
    )
  ).toBeVisible()
  expect(get).toHaveBeenCalledTimes(calls)
  await user.click(screen.getByRole('button', { name: /2999-12-01/ }))
  expect(screen.getByLabelText('End Time')).toHaveValue('2999-12-02T00:00')
})
