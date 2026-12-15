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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { usageLogSchema } from '@/features/usage-logs/data/schema'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { AuditInterceptionTab } from '../components/audit-interception-tab'
import type {
  InterceptionEntry,
  InterceptionKind,
  InterceptionsData,
} from '../types'

const clients: QueryClient[] = []

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <AuditInterceptionTab />
    </QueryClientProvider>
  )
  return client
}

function entry(patch: Partial<InterceptionEntry> = {}): InterceptionEntry {
  return {
    request_id: 'req-blocked',
    judgment: 'unreviewed',
    released: false,
    review_truncated: false,
    kind: 'keyword_blocked',
    outcome: 'blocked',
    instance: 'rp_blocked_words_preset_v1',
    name: 'Blocked words',
    plugin: 'request-filter',
    stage: 'ingress',
    username: 'alice',
    model_name: 'gpt-x',
    created_at: 1806451200,
    match_count: 1,
    categories: ['banned-word'],
    ...patch,
  }
}

function pagePayload(patch: Partial<InterceptionsData> = {}) {
  return {
    success: true,
    data: {
      items: [entry()],
      counts: { keyword_blocked: 1 },
      total: 1,
      page: 1,
      page_size: 50,
      scanned_logs: 1,
      truncated: false,
      ...patch,
    },
  }
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(api, 'get').mockResolvedValue({ data: pagePayload() })
})

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

describe('interception log source', () => {
  it('reads the server interception endpoint instead of the error log list', async () => {
    renderTab()
    await screen.findByText('req-blocked')

    const urls = vi.mocked(api.get).mock.calls.map(([url]) => url)
    expect(urls).toEqual(['/api/security-audit/interceptions'])
    // The error-log list cannot see an observe hit on a successful request, so
    // it must not be the source of this tab.
    expect(urls).not.toContain('/api/log')
    expect(urls.some((url) => url.startsWith('/api/log?'))).toBe(false)
  })

  it('sends source and exact-category filters and renders only the server-matched entries', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url !== '/api/security-audit/interceptions') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as Record<string, unknown> | undefined
      const matchesSource =
        typeof params?.source === 'string' &&
        'request-filter'.includes(params.source.toLowerCase())
      const matchesCategory = params?.category === 'watch-word'
      let items = [
        entry({
          request_id: params?.p === 2 ? 'req-page-2' : 'req-page-1',
        }),
      ]
      if (params?.kind === 'keyword_observed') {
        items = [
          entry({
            request_id: 'req-kind-filtered',
            kind: 'keyword_observed',
            outcome: 'observed',
            categories: ['watch-word'],
          }),
        ]
      } else if (matchesSource && matchesCategory) {
        items = [
          entry({
            request_id: 'req-observed',
            kind: 'keyword_observed',
            outcome: 'observed',
            categories: ['watch-word'],
          }),
        ]
      } else if (matchesSource && params?.category) {
        items = []
      } else if (matchesSource) {
        items = [entry({ request_id: 'req-source-filtered' })]
      }
      const count = matchesSource ? items.length : 120
      let counts: Partial<Record<InterceptionKind, number>> = {}
      if (count > 0) {
        const kind =
          matchesCategory || params?.kind === 'keyword_observed'
            ? 'keyword_observed'
            : 'keyword_blocked'
        counts = { [kind]: count }
      }
      return {
        data: pagePayload({
          items,
          counts,
          total: count,
          page: params?.p === 2 && !matchesSource ? 2 : 1,
          scanned_logs: matchesSource ? 1 : 118,
        }),
      }
    })
    renderTab()
    await screen.findByText('req-page-1')
    expect(screen.getByText('1 / 3')).toBeVisible()
    const source = screen.getByLabelText('Rule instance or plugin')
    const matchedCategory = screen.getByLabelText('Matched category')

    await user.click(screen.getByRole('button', { name: 'Next' }))
    expect(await screen.findByText('req-page-2')).toBeVisible()
    expect(screen.getByText('2 / 3')).toBeVisible()

    await user.type(source, 'REQUEST-FILTER')
    expect(await screen.findByText('req-source-filtered')).toBeVisible()
    expect(screen.queryByText('req-page-2')).not.toBeInTheDocument()
    await user.type(matchedCategory, 'watch-word')

    const row = (await screen.findByText('req-observed')).closest('li')
    expect(within(row as HTMLElement).getByText('watch-word')).toBeVisible()
    expect(screen.queryByText('req-source-filtered')).not.toBeInTheDocument()
    expect(screen.getByText('1 cases')).toBeVisible()
    expect(screen.getByText('Observed keyword · 1')).toBeVisible()
    expect(vi.mocked(api.get).mock.calls.at(-1)?.[1]).toMatchObject({
      params: {
        p: 1,
        page_size: 50,
        source: 'REQUEST-FILTER',
        category: 'watch-word',
      },
    })

    await user.clear(matchedCategory)
    await user.type(matchedCategory, 'watch-WORD')
    expect(
      await screen.findByText('No interception records in this period')
    ).toBeVisible()
    expect(screen.getByText('0 cases')).toBeVisible()
    expect(screen.queryByText('req-observed')).not.toBeInTheDocument()
    expect(vi.mocked(api.get).mock.calls.at(-1)?.[1]).toMatchObject({
      params: {
        p: 1,
        page_size: 50,
        source: 'REQUEST-FILTER',
        category: 'watch-WORD',
      },
    })
  })

  it('keeps filters focused during a pending read without relabelling old rows or counts', async () => {
    const user = userEvent.setup()
    let resolvePending!: (response: {
      data: ReturnType<typeof pagePayload>
    }) => void
    const pending = new Promise<{ data: ReturnType<typeof pagePayload> }>(
      (resolve) => {
        resolvePending = resolve
      }
    )
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url !== '/api/security-audit/interceptions') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as Record<string, unknown> | undefined
      if (params?.source) return pending
      return {
        data: pagePayload({
          total: 120,
          counts: { keyword_blocked: 120 },
          truncated: true,
        }),
      }
    })
    renderTab()
    expect(await screen.findByText('req-blocked')).toBeVisible()
    expect(screen.getByText('120 cases')).toBeVisible()
    const source = screen.getByLabelText('Rule instance or plugin')

    await user.type(source, 'REQUEST-FILTER')

    expect(source).toHaveValue('REQUEST-FILTER')
    expect(source).toHaveFocus()
    expect(screen.getByRole('status', { name: 'Loading...' })).toBeVisible()
    expect(screen.queryByText('req-blocked')).not.toBeInTheDocument()
    expect(screen.queryByText('120 cases')).not.toBeInTheDocument()
    expect(screen.queryByText('Blocked keyword · 120')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('navigation', { name: 'Page' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(
        'The scan stopped at its limit, so the counts cover the newest records only.'
      )
    ).not.toBeInTheDocument()

    await act(async () => {
      resolvePending({
        data: pagePayload({
          items: [entry({ request_id: 'req-current-filter' })],
        }),
      })
    })
    expect(await screen.findByText('req-current-filter')).toBeVisible()
    expect(screen.getByText('1 cases')).toBeVisible()
    expect(
      screen.queryByRole('status', { name: 'Loading...' })
    ).not.toBeInTheDocument()
  })

  it('keeps the filters available when an interception read fails and retries the current query', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockRejectedValueOnce(
      new Error('Interception read failed')
    )
    renderTab()
    expect(
      await screen.findByText('Failed to load interception records')
    ).toBeVisible()
    expect(screen.getByLabelText('Rule instance or plugin')).toBeVisible()
    expect(screen.getByLabelText('Matched category')).toBeVisible()

    await user.click(screen.getByRole('button', { name: 'Retry' }))

    expect(await screen.findByText('req-blocked')).toBeVisible()
    expect(screen.getByText('1 cases')).toBeVisible()
    expect(
      screen.queryByText('Failed to load interception records')
    ).not.toBeInTheDocument()
  })

  it('sends the shared review filters to the server and marks review outcomes', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({
        items: [
          entry({
            request_id: 'req-reviewed-passed',
            kind: 'review_passed',
            outcome: 'passed',
            judgment: 'review_passed', released: false, review_truncated: false,
          }),
          entry({
            request_id: 'req-reviewed-flagged',
            kind: 'review_rejected',
            outcome: 'blocked',
            judgment: 'confirmed', released: false, review_truncated: false,
          }),
          entry({
            request_id: 'req-reviewed-failed',
            kind: 'review_error',
            outcome: 'error',
            judgment: 'review_failed', released: false, review_truncated: false,
          }),
        ],
        total: 3,
      }),
    })
    renderTab()

    expect(await screen.findByText('req-reviewed-passed')).toBeVisible()
    expect(screen.getAllByText('Model reviewed')).toHaveLength(3)
    expect(screen.getByText('Passed')).toBeVisible()
    expect(screen.getByText('Flagged')).toBeVisible()
    expect(screen.getAllByText('Review failed').length).toBeGreaterThan(0)

    await user.click(screen.getByRole('combobox', { name: 'Review status' }))
    await user.click(await screen.findByRole('option', { name: 'Review flagged' }))

    await waitFor(() =>
      expect(vi.mocked(api.get).mock.calls.at(-1)?.[1]).toMatchObject({
        params: { p: 1, page_size: 50, review: 'flagged' },
      })
    )
  })

  it('sends judgment and released filters and renders a released suspected violation', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({
        items: [
          entry({
            request_id: 'req-released-timeout',
            kind: 'review_failed_allowed',
            outcome: 'passed',
            judgment: 'review_failed',
            released: true,
            review_failure: 'timeout',
            review_truncated: true,
          }),
        ],
        counts: { review_failed_allowed: 1 },
        total: 1,
      }),
    })
    renderTab()
    expect(await screen.findByText('req-released-timeout')).toBeVisible()
    expect(screen.getByText('Released · suspected violation')).toBeVisible()
    expect(screen.getByText('Review input truncated')).toBeVisible()
    expect(screen.getByText('timeout')).toBeVisible()

    await user.click(screen.getByRole('combobox', { name: 'Review judgment' }))
    await user.click(await screen.findByRole('option', { name: 'Suspected · review failed' }))
    await user.click(screen.getByRole('combobox', { name: 'Released status' }))
    await user.click(await screen.findByRole('option', { name: 'Released' }))
    await waitFor(() =>
      expect(vi.mocked(api.get).mock.calls.at(-1)?.[1]).toMatchObject({
        params: {
          judgment: 'review_failed',
          released: true,
          p: 1,
          page_size: 50,
        },
      })
    )
  })

  it('sends paging and the selected kind to the server and renders that kind', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url !== '/api/security-audit/interceptions') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as Record<string, unknown> | undefined
      const item =
        params?.kind === 'keyword_observed'
          ? entry({
              request_id: 'req-observed',
              kind: 'keyword_observed',
              outcome: 'observed',
              categories: ['watch-word'],
            })
          : entry()
      return {
        data: pagePayload({
          items: [item],
          counts: { [item.kind]: 1 },
        }),
      }
    })
    renderTab()
    expect(await screen.findByText('req-blocked')).toBeVisible()

    // The shared Combobox is a search input with a trigger, not a native
    // listbox, so drive it the way an operator does.
    await user.click(
      screen.getByRole('button', { name: 'Interception category' })
    )
    await user.click(
      await screen.findByRole('option', { name: 'Observed keyword' })
    )

    expect(
      await screen.findByRole('button', {
        name: 'Original Request: req-observed',
      })
    ).toBeVisible()
    expect(screen.queryByText('req-blocked')).not.toBeInTheDocument()
    expect(vi.mocked(api.get).mock.calls.at(-1)?.[1]).toMatchObject({
      params: { p: 1, page_size: 50, kind: 'keyword_observed' },
    })
  })
})

describe('interception rendering', () => {
  it('keeps a blocked hit and an observe hit visually distinct', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({
        items: [
          entry(),
          entry({
            request_id: 'req-observed',
            kind: 'keyword_observed',
            outcome: 'observed',
            match_count: 2,
            categories: ['watch-word'],
          }),
        ],
        counts: { keyword_blocked: 1, keyword_observed: 1 },
        total: 2,
        scanned_logs: 2,
      }),
    })
    renderTab()

    const blocked = (await screen.findByText('req-blocked')).closest('li')
    const observed = screen.getByText('req-observed').closest('li')
    expect(blocked).not.toBeNull()
    expect(observed).not.toBeNull()
    expect(within(blocked as HTMLElement).getByText('Blocked')).toBeVisible()
    expect(within(observed as HTMLElement).getByText('Observed')).toBeVisible()
    expect(
      within(observed as HTMLElement).getByText('watch-word')
    ).toBeVisible()
  })

  it('opens the selected request in the shared original request viewer without preloading bodies', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/security-audit/interceptions') {
        return {
          data: pagePayload({
            items: [
              entry(),
              entry({
                request_id: 'req-observed',
                kind: 'keyword_observed',
                outcome: 'observed',
              }),
            ],
            counts: { keyword_blocked: 1, keyword_observed: 1 },
            total: 2,
          }),
        }
      }
      if (url.startsWith('/api/log?')) {
        return {
          data: {
            success: true,
            data: {
              items: [
                usageLogSchema.parse({
                  id: 72,
                  user_id: 3,
                  created_at: 1806451200,
                  type: 2,
                  content: '',
                  request_id: 'req-observed',
                  other: JSON.stringify({
                    admin_info: {
                      request_content: {
                        ref: 'raw-observed',
                        status: 'recorded',
                      },
                    },
                  }),
                }),
              ],
              total: 1,
              page: 1,
              page_size: 1,
            },
          },
        }
      }
      if (url === '/api/log/request/raw-observed') {
        return {
          data: {
            success: true,
            data: {
              ref: 'raw-observed',
              request_id: 'req-observed',
              status: 'recorded',
              captured_bytes: 80,
              truncated: false,
              payload: {
                messages: [
                  { role: 'user', content: 'selected observe request' },
                ],
              },
            },
          },
        }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    renderTab()
    const request = await screen.findByRole('button', {
      name: 'Original Request: req-observed',
    })
    const row = request.closest('li')
    expect(request).toHaveAttribute('aria-haspopup', 'dialog')
    expect(
      within(row as HTMLElement).getByRole('button', {
        name: 'Copy request ID',
      })
    ).toBeVisible()
    expect(vi.mocked(api.get).mock.calls.map(([url]) => url)).toEqual([
      '/api/security-audit/interceptions',
    ])

    await user.click(request)
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveAccessibleDescription('req-observed')
    const originalRequest = await within(dialog).findByRole('button', {
      name: /^Original Request/,
    })
    expect(originalRequest).toHaveAttribute('aria-expanded', 'false')
    expect(
      vi
        .mocked(api.get)
        .mock.calls.some(([url]) => url.startsWith('/api/log/request/'))
    ).toBe(false)
    await user.click(originalRequest)
    expect(
      await within(dialog).findByText('selected observe request', {
        exact: true,
      })
    ).toBeVisible()
    const lookup = vi
      .mocked(api.get)
      .mock.calls.find(([url]) => url.startsWith('/api/log?'))
    const params = new URL(lookup?.[0] ?? '', 'http://localhost').searchParams
    expect(params.get('request_id')).toBe('req-observed')
    expect(params.get('match_mode')).toBe('exact')
    expect(api.get).toHaveBeenCalledWith(
      '/api/log/request/raw-observed',
      expect.objectContaining({ signal: expect.anything() })
    )
    expect(
      within(dialog).queryByText('req-blocked', { exact: true })
    ).not.toBeInTheDocument()
  })

  it('does not query log bodies for an audit reader without log-read permission', async () => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'auditor',
      role: 10,
      permissions: { admin_permissions: { audit: { read: true } } },
    })
    renderTab()
    await userEvent.click(
      await screen.findByRole('button', {
        name: 'Original Request: req-blocked',
      })
    )
    const dialog = await screen.findByRole('dialog')

    expect(
      within(dialog).getByText(
        'Reading the original request needs log read permission.'
      )
    ).toBeVisible()
    expect(
      vi.mocked(api.get).mock.calls.some(([url]) => url.startsWith('/api/log'))
    ).toBe(false)
  })

  it('keeps records without a request ID visible without an invented viewer link', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({ items: [entry({ request_id: '' })] }),
    })
    renderTab()

    expect(await screen.findByText('Blocked')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Copy request ID' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /^Original Request: req-/ })
    ).not.toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('shows a review error with its error class rather than counting it as a block', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({
        items: [
          entry({
            request_id: 'req-error',
            kind: 'review_error',
            outcome: 'error',
            error_class: 'timeout',
            categories: [],
            match_count: 0,
          }),
        ],
        counts: { review_error: 1 },
        total: 1,
      }),
    })
    renderTab()

    const row = (await screen.findByText('req-error')).closest('li')
    expect(within(row as HTMLElement).getByTitle('Review failed')).toBeVisible()
    expect(within(row as HTMLElement).getByText(/timeout/)).toBeVisible()
    expect(
      within(row as HTMLElement).queryByText('Blocked')
    ).not.toBeInTheDocument()
    expect(screen.getByText('Review failed · 1')).toBeVisible()
  })

  it('reports the server total and per-kind counts, not the length of one page', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({
        items: [entry()],
        counts: { keyword_blocked: 120 },
        total: 120,
        scanned_logs: 118,
      }),
    })
    renderTab()
    await screen.findByText('req-blocked')

    expect(screen.getByText('120 cases')).toBeVisible()
    expect(screen.getByText('118 usage logs were scanned')).toBeVisible()
    expect(screen.getByText('Blocked keyword · 120')).toBeVisible()
  })

  it('pages through the full filtered set with a server total', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url !== '/api/security-audit/interceptions') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as Record<string, unknown> | undefined
      const page = params?.p === 2 ? 2 : 1
      return {
        data: pagePayload({
          items: [
            entry({ request_id: page === 2 ? 'req-page-2' : 'req-page-1' }),
          ],
          total: 120,
          page,
          scanned_logs: 118,
        }),
      }
    })
    renderTab()
    await screen.findByText('req-page-1')
    expect(screen.getByText('1 / 3')).toBeVisible()

    await user.click(screen.getByRole('button', { name: 'Next' }))
    expect(await screen.findByText('req-page-2')).toBeVisible()
    expect(screen.queryByText('req-page-1')).not.toBeInTheDocument()
    await waitFor(() =>
      expect(vi.mocked(api.get).mock.calls.at(-1)?.[1]).toMatchObject({
        params: { p: 2, page_size: 50 },
      })
    )
  })

  it('states that counts cover only the scanned prefix when the server truncated', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({ truncated: true }),
    })
    renderTab()
    expect(
      await screen.findByText(
        'The scan stopped at its limit, so the counts cover the newest records only.'
      )
    ).toBeVisible()
  })

  it('shows an empty panel when the filtered set has no interception', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: pagePayload({ items: [], counts: {}, total: 0, scanned_logs: 0 }),
    })
    renderTab()
    expect(
      await screen.findByText('No interception records in this period')
    ).toBeVisible()
  })
})
