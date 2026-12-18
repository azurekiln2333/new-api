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
import { createHash, webcrypto } from 'node:crypto'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { getLogRequestRaw } from '../../api'
import { usageLogSchema } from '../../data/schema'
import { DetailsDialog } from '../dialogs/details-dialog'
import { RequestContentDialog } from '../dialogs/request-content-dialog'
import { RequestContentSection } from '../dialogs/request-content-section'
import { RequestContentViewer } from '../dialogs/request-content-viewer'

beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto)
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  for (const queryClient of queryClients) queryClient.clear()
  queryClients.length = 0
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const queryClients: QueryClient[] = []

function rawResponse(text: string) {
  const bytes = new TextEncoder().encode(text)
  return {
    data: bytes.buffer,
    headers: {
      'content-type': 'application/octet-stream',
      'content-length': String(bytes.byteLength),
      'cache-control': 'no-store',
      'x-content-sha256': createHash('sha256').update(bytes).digest('hex'),
    },
  }
}

/** Each section test owns a client, so no cached body leaks between cases. */
function renderSection(children: ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClients.push(queryClient)
  queryClient.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  const result = render(
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )
  return { ...result, queryClient }
}

describe('raw request byte contract', () => {
  it('retains the exact ArrayBuffer and SHA alongside display text without sending target ids', async () => {
    const body = ' {"messages": [],"n":1.00}\n'
    const response = rawResponse(body)
    const get = vi.spyOn(api, 'get').mockResolvedValue(response)
    const raw = await getLogRequestRaw('returned/ref', undefined, 'self')
    expect(Buffer.from(raw.bytes).equals(Buffer.from(body, 'utf8'))).toBe(true)
    expect(raw.text).toBe(body)
    expect(raw.sha256).toBe(response.headers['x-content-sha256'])
    expect(get).toHaveBeenCalledWith(
      '/api/log/request/returned%2Fref/raw',
      expect.objectContaining({
        responseType: 'arraybuffer',
        params: { user_scope: 'self' },
      })
    )
  })

  it('accepts gzip or chunked transport while verifying the original decoded bytes', async () => {
    const body = '{"prompt":"compressed evidence"}'
    const response = rawResponse(body)
    const headers: Record<string, string> = {
      ...response.headers,
      'content-encoding': 'gzip',
      'content-length': '12',
    }
    const get = vi.spyOn(api, 'get').mockResolvedValue({ ...response, headers })
    expect((await getLogRequestRaw('gzip-ref')).text).toBe(body)
    delete headers['content-encoding']
    delete headers['content-length']
    get.mockResolvedValue({ ...response, headers })
    expect((await getLogRequestRaw('chunked-ref')).text).toBe(body)
  })

  it('verifies byte digests without SubtleCrypto using the existing HTTP-compatible dependency', async () => {
    vi.stubGlobal('crypto', {})
    vi.spyOn(api, 'get').mockResolvedValue(
      rawResponse('{"prompt":"HTTP-compatible evidence"}')
    )
    expect((await getLogRequestRaw('http-ref')).text).toBe(
      '{"prompt":"HTTP-compatible evidence"}'
    )
  })

  it.each(['digest', 'length'] as const)(
    'refuses an incomplete or corrupt raw body with a mismatched %s',
    async (field) => {
      const response = rawResponse('{"prompt":"evidence"}')
      if (field === 'digest') {
        response.headers['x-content-sha256'] = '0'.repeat(64)
      } else response.headers['content-length'] = '999'
      vi.spyOn(api, 'get').mockResolvedValue(response)
      await expect(getLogRequestRaw('corrupt-ref')).rejects.toThrow(
        'Failed to load original request content'
      )
    }
  )
})

describe('RequestContentViewer', () => {
  it('lists messages by role with per-message copy and collapses long items', async () => {
    const long = 'x'.repeat(1500)
    render(
      <RequestContentViewer
        payload={{
          model: 'gpt-x',
          messages: [
            { role: 'system', content: 'rules' },
            { role: 'user', content: long },
          ],
        }}
        query=''
        onQueryChange={() => undefined}
      />
    )
    expect(screen.getByText('system')).toBeVisible()
    expect(screen.getByText('user')).toBeVisible()
    expect(screen.getByText('Model:')).toBeVisible()
    expect(screen.getByText('gpt-x')).toBeVisible()
    // A long message starts collapsed and can be opened.
    expect(screen.queryByText(long)).not.toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Expand' }))
    expect(screen.getByText(long)).toBeVisible()
    expect(
      screen.getAllByRole('button', { name: 'Copy message' })
    ).toHaveLength(2)
    expect(
      screen.getByRole('button', { name: 'Copy whole request' })
    ).toBeVisible()
  })

  it('filters messages by the in-view search and reports the match count', async () => {
    const onQueryChange = vi.fn()
    const { rerender } = render(
      <RequestContentViewer
        payload={{
          messages: [
            { role: 'user', content: 'alpha' },
            { role: 'assistant', content: 'beta' },
          ],
        }}
        query=''
        onQueryChange={onQueryChange}
      />
    )
    const input = screen.getByLabelText('Search in request')
    await userEvent.type(input, 'alpha')
    expect(onQueryChange).toHaveBeenCalled()
    rerender(
      <RequestContentViewer
        payload={{
          messages: [
            { role: 'user', content: 'alpha' },
            { role: 'assistant', content: 'beta' },
          ],
        }}
        query='alpha'
        onQueryChange={onQueryChange}
      />
    )
    expect(screen.getByText('1 of 2 messages match')).toBeVisible()
    expect(screen.getByText('alpha')).toBeVisible()
    expect(screen.queryByText('beta')).not.toBeInTheDocument()
  })

  it('falls back to the JSON tree for a payload without messages', async () => {
    render(
      <RequestContentViewer
        payload={{ prompt: 'write a poem', temperature: 0.2 }}
        query=''
        onQueryChange={() => undefined}
      />
    )
    expect(screen.getByRole('heading', { name: 'Prompt' })).toBeVisible()
    await userEvent.click(screen.getByRole('button', { name: /^Raw$/ }))
    expect(screen.getByText(/"temperature": 0.2/)).toBeVisible()
  })

  it('opens nested ancestors and highlights a value beyond its scalar preview', async () => {
    const { rerender } = render(
      <RequestContentViewer
        payload={{
          nested: { child: { text: `${'x'.repeat(300)} hidden-needle` } },
        }}
        query=''
        onQueryChange={() => undefined}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: 'JSON tree' }))
    expect(
      screen.getByRole('button', { name: 'Expand child' })
    ).toHaveAttribute('aria-expanded', 'false')
    rerender(
      <RequestContentViewer
        payload={{
          nested: { child: { text: `${'x'.repeat(300)} hidden-needle` } },
        }}
        query='hidden-needle'
        onQueryChange={() => undefined}
      />
    )
    expect(
      screen.getByRole('button', { name: 'Collapse child' })
    ).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('hidden-needle').tagName).toBe('MARK')
    rerender(
      <RequestContentViewer
        payload={{ nested: { child: { text: 'nothing here' } } }}
        query='absent'
        onQueryChange={() => undefined}
      />
    )
    expect(screen.getByText('No field matches the search')).toBeVisible()
  })

  it('keeps structured, tree and raw views independently selectable', async () => {
    render(
      <RequestContentViewer
        payload={{ messages: [{ role: 'user', content: 'alpha' }] }}
        query=''
        onQueryChange={() => undefined}
      />
    )
    expect(screen.getByRole('button', { name: 'Messages' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    await userEvent.click(screen.getByRole('button', { name: 'JSON tree' }))
    expect(screen.getByRole('button', { name: 'JSON tree' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    expect(
      screen.getByRole('button', { name: 'Collapse messages' })
    ).toBeVisible()
    await userEvent.click(screen.getByRole('button', { name: 'Raw' }))
    expect(screen.getByLabelText('Raw request')).toHaveTextContent(
      '"content": "alpha"'
    )
    await userEvent.click(screen.getByRole('button', { name: 'Messages' }))
    expect(screen.getByText('alpha')).toBeVisible()
  })

  it('summarises the payload fields next to its size', () => {
    render(
      <RequestContentViewer
        payload={{ model: 'gpt-x', stream: true, temperature: 0.2 }}
        query=''
        onQueryChange={() => undefined}
      />
    )
    const summary = screen.getByText('Model:').closest('p')
    expect(summary).not.toBeNull()
    expect(summary).toHaveTextContent('Model:gpt-x')
    expect(summary).toHaveTextContent('Stream:true')
    expect(summary).toHaveTextContent('Temperature:0.2')
    expect(summary).toHaveTextContent('Payload size:')
  })

  it('highlights a search hit inside the raw view', async () => {
    render(
      <RequestContentViewer
        payload={{
          messages: [{ role: 'user', content: 'alpha' }],
          note: 'needle',
        }}
        query='needle'
        onQueryChange={() => undefined}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: /^Raw$/ }))
    expect(screen.getByText('1 matches in the raw request')).toBeVisible()
    // The raw view marks the hit instead of only printing plain text.
    expect(screen.getByText('needle').tagName).toBe('MARK')
  })

  it('counts hits inside a virtualized raw body instead of rendering every line', async () => {
    const long = 'z'.repeat(1_500_000)
    render(
      <RequestContentViewer
        payload={{
          messages: [{ role: 'user', content: long }],
          note: 'needle',
        }}
        query='needle'
        onQueryChange={() => undefined}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: /^Raw$/ }))
    expect(screen.getByText('1 matches in the raw request')).toBeVisible()
    expect(screen.queryByText(long)).not.toBeInTheDocument()
  })

  it('reports a raw view without a hit instead of an empty list', async () => {
    render(
      <RequestContentViewer
        payload={{ note: 'nothing here' }}
        query='needle'
        onQueryChange={() => undefined}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: /^Raw$/ }))
    expect(screen.getByText('No match in the raw request')).toBeVisible()
  })

  it('virtualizes a multi-megabyte request instead of rendering every line', () => {
    const huge = 'y'.repeat(2_500_000)
    render(
      <RequestContentViewer
        payload={{ messages: [{ role: 'user', content: huge }] }}
        query=''
        onQueryChange={() => undefined}
      />
    )
    expect(screen.getByText('1 messages')).toBeVisible()
    // The huge body is not in the DOM as one node when virtualized.
    expect(screen.queryByText(huge)).not.toBeInTheDocument()
  })
})

describe('RequestContentDialog', () => {
  it('shows and retries a failed single-request lookup instead of leaving an empty dialog', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('read failed'))
    renderSection(
      <RequestContentDialog
        requestId='req-failed'
        open
        onOpenChange={() => undefined}
      />
    )
    expect(
      await screen.findByText('Failed to load original request content')
    ).toBeVisible()
    get.mockResolvedValueOnce({
      data: { success: true, message: '', data: { items: [], total: 0 } },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(
      await screen.findByText('Original request content is no longer available')
    ).toBeVisible()
  })

  it('orders and reconciles cursor pages by turn_seq while retaining the latest returned ref', async () => {
    const body = '{"prompt":"retried evidence"}'
    const turn = (seq: number, ref: string, createdAt: number) => ({
      turn: 1,
      turn_seq: seq,
      request_id: `req-${seq}`,
      ref,
      created_at: createdAt,
      status: 'recorded',
      total_bytes: new TextEncoder().encode(body).byteLength,
      body_sha256: createHash('sha256').update(body).digest('hex'),
      messages: [],
      findings: [],
    })
    const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url === '/api/log/request/retry-ref/raw') return rawResponse(body)
      if (url !== '/api/log/session/ordered-session') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as { cursor?: string } | undefined
      const next = Boolean(params?.cursor)
      return {
        data: {
          success: true,
          message: '',
          data: {
            turns: next
              ? [turn(7, 'retry-ref', 3), turn(9, 'last-ref', 4)]
              : [turn(7, 'old-ref', 2), turn(2, 'first-ref', 1)],
            context: { turns: [] },
            has_more: !next,
            next_cursor: next
              ? 'final-cursor-is-not-another-page'
              : 'opaque-next',
          },
        },
      }
    })
    renderSection(
      <RequestContentDialog
        sessionId='ordered-session'
        userScope='others'
        open
        onOpenChange={() => undefined}
      />
    )
    await screen.findByRole('button', { name: /Turn 7/ })
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByRole('button', { name: /Turn 9/ })
    expect(
      screen
        .getAllByRole('button', { name: /^Turn / })
        .map((button) => button.textContent?.match(/Turn \d+/)?.[0])
    ).toEqual(['Turn 2', 'Turn 7', 'Turn 9'])
    expect(
      screen.queryByRole('button', { name: 'Load more' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Turn 7/ }))
    await user.click(screen.getByRole('button', { name: /^Original Request/ }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/log/request/retry-ref/raw',
        expect.objectContaining({
          params: { user_scope: 'others' },
          responseType: 'arraybuffer',
        })
      )
    )
    expect(await screen.findByText('retried evidence')).toBeVisible()
    expect(
      screen.queryByText('Failed to load original request content')
    ).not.toBeInTheDocument()
    expect(get.mock.calls.some(([url]) => url.includes('old-ref'))).toBe(false)
  })

  it('rejects equal-length raw bytes whose response digest disagrees with the session metadata', async () => {
    const expected = '{"prompt":"original"}'
    const replaced = '{"prompt":"replaced"}'
    expect(Buffer.byteLength(replaced)).toBe(Buffer.byteLength(expected))
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/log/session/hash-session') {
        return {
          data: {
            success: true,
            message: '',
            data: {
              turns: [
                {
                  turn: 1,
                  turn_seq: 8,
                  request_id: 'hash-request',
                  ref: 'hash-ref',
                  created_at: 1,
                  status: 'recorded',
                  total_bytes: Buffer.byteLength(expected),
                  body_sha256: createHash('sha256')
                    .update(expected)
                    .digest('hex'),
                  messages: [],
                  findings: [],
                },
              ],
              context: { turns: [] },
              has_more: false,
              next_cursor: '',
            },
          },
        }
      }
      if (url === '/api/log/request/hash-ref/raw') return rawResponse(replaced)
      throw new Error(`Unexpected GET ${url}`)
    })
    renderSection(
      <RequestContentDialog
        sessionId='hash-session'
        open
        onOpenChange={() => undefined}
      />
    )
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Turn 8/ }))
    await user.click(screen.getByRole('button', { name: /^Original Request/ }))
    expect(
      await screen.findByText('Failed to load original request content')
    ).toBeVisible()
    expect(screen.queryByText('replaced')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Download' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Copy whole request' })
    ).not.toBeInTheDocument()
  })

  it('does not read raw bytes for a dropped turn or describe empty findings as reviewed', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        message: '',
        data: {
          turns: [
            {
              turn: 1,
              turn_seq: 4,
              request_id: 'dropped-request',
              ref: 'dropped-ref',
              created_at: 1,
              status: 'dropped',
              total_bytes: 0,
              body_sha256: '',
              messages: [],
              findings: [],
            },
          ],
          context: { turns: [] },
          has_more: false,
          next_cursor: '',
        },
      },
    })
    renderSection(
      <RequestContentDialog
        sessionId='dropped-session'
        open
        onOpenChange={() => undefined}
      />
    )
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Turn 4/ }))
    await user.click(screen.getByRole('button', { name: /^Original Request/ }))
    expect(
      screen.getByText('Original request content is no longer available')
    ).toBeVisible()
    expect(
      screen.queryByText(/reviewed|clean|no violations/i)
    ).not.toBeInTheDocument()
    expect(get).toHaveBeenCalledTimes(1)
  })

  it('shows an unavailable state when the request has no surviving log link', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: { items: [], total: 0 },
      },
    })
    renderSection(
      <RequestContentDialog
        requestId='req-cleared'
        open
        onOpenChange={() => undefined}
      />
    )
    const dialog = await screen.findByRole('dialog', {
      name: /^Original Request$/,
    })
    expect(
      await within(dialog).findByText(
        'Original request content is no longer available'
      )
    ).toBeVisible()
    expect(get).toHaveBeenCalledTimes(1)
  })

  it('opens the whole session only when an authorized request detail returns its session identity', async () => {
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url.startsWith('/api/log?')) {
        return {
          data: {
            success: true,
            data: {
              items: [
                {
                  id: 1,
                  request_id: 'req-linked',
                  model_name: 'gpt-x',
                  created_at: 1806451200,
                  other: JSON.stringify({
                    admin_info: {
                      request_content: {
                        ref: 'linked-ref',
                        status: 'recorded',
                      },
                    },
                  }),
                },
              ],
              total: 1,
            },
          },
        }
      }
      if (url === '/api/log/request/linked-ref') {
        return {
          data: {
            success: true,
            data: {
              ref: 'linked-ref',
              request_id: 'req-linked',
              session_id: 'server-session',
              status: 'recorded',
              payload: {
                messages: [{ role: 'user', content: 'linked evidence' }],
              },
            },
          },
        }
      }
      if (url === '/api/log/session/server-session') {
        return {
          data: {
            success: true,
            message: '',
            data: {
              turns: [],
              context: { turns: [] },
              has_more: false,
              next_cursor: '',
            },
          },
        }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    renderSection(
      <RequestContentDialog
        requestId='req-linked'
        open
        onOpenChange={() => undefined}
      />
    )
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: /^Original Request/ })
    )
    await screen.findByText('linked evidence')
    await user.click(screen.getByRole('button', { name: /^Session$/ }))
    expect(await screen.findByText('No session turns')).toBeVisible()
    const sessionRead = get.mock.calls.find(
      ([url]) => url === '/api/log/session/server-session'
    )
    expect(sessionRead?.[1]?.params).toEqual({
      direction: 'forward',
      limit: 50,
      context: 0,
      user_scope: 'all',
    })
    expect(JSON.stringify(sessionRead?.[1]?.params)).not.toMatch(
      /user_id|token_id|scope_user_id/
    )
  })

  it('retains prior session turns when a later cursor page fails and retries the opaque cursor', async () => {
    let failed = true
    const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url !== '/api/log/session/paged-session') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as Record<string, unknown>
      if (params.cursor && failed) throw new Error('page read unavailable')
      return {
        data: {
          success: true,
          message: '',
          data: {
            turns: [
              {
                turn_seq: params.cursor ? 2 : 1,
                request_id: params.cursor ? 'req-next' : 'req-first',
                ref: params.cursor ? 'next-ref' : 'first-ref',
                status: 'recorded',
                created_at: 1806451200,
                total_bytes: 0,
                body_sha256: '',
                messages: [],
                findings: [],
              },
            ],
            next_cursor: params.cursor ? '' : 'opaque-next-cursor',
            has_more: !params.cursor,
            context: { turns: [] },
          },
        },
      }
    })
    renderSection(
      <RequestContentDialog
        sessionId='paged-session'
        open
        onOpenChange={() => undefined}
      />
    )
    const user = userEvent.setup()
    expect(await screen.findByRole('button', { name: /Turn 1/ })).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Load more' }))
    expect(
      await screen.findByText('Failed to load original request content')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: /Turn 1/ })).toBeVisible()
    expect(screen.queryByText('Rules')).not.toBeInTheDocument()
    failed = false
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('button', { name: /Turn 2/ })).toBeVisible()
    expect(get.mock.calls.at(-1)?.[1]?.params).toEqual({
      direction: 'forward',
      limit: 50,
      context: 0,
      user_scope: 'all',
      cursor: 'opaque-next-cursor',
    })
  })

  it('uses the ordered turn sequence and keeps valid session JSON structured with raw copy', async () => {
    const raw = '{"messages":[{"role":"user","content":"session evidence"}]}'
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/log/session/session-fixture') {
        return {
          data: {
            success: true,
            data: {
              turns: [
                {
                  turn: 1,
                  turn_seq: 7,
                  ref: 'turn-ref',
                  request_id: 'req-turn-7',
                  created_at: 1806451200,
                  status: 'recorded',
                  total_bytes: raw.length,
                  body_sha256: createHash('sha256').update(raw).digest('hex'),
                  messages: [
                    {
                      index: 0,
                      role: 'user',
                      raw_sha256: 'raw-hash',
                      canon_sha256: 'canon-hash',
                      bytes: 16,
                      reused: false,
                    },
                  ],
                  findings: [],
                },
              ],
              next_cursor: '',
              has_more: false,
            },
          },
        }
      }
      if (url === '/api/log/request/turn-ref/raw') return rawResponse(raw)
      throw new Error(`Unexpected GET ${url}`)
    })
    renderSection(
      <RequestContentDialog
        sessionId='session-fixture'
        open
        onOpenChange={() => undefined}
      />
    )
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Turn 7/ }))
    expect(get).toHaveBeenCalledTimes(1)
    await user.click(screen.getByRole('button', { name: /^Original Request/ }))
    expect(
      await screen.findByText('session evidence', { exact: true })
    ).toBeVisible()
    expect(screen.getByRole('button', { name: /^Messages$/ })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    await user.click(screen.getByRole('button', { name: /^JSON tree$/ }))
    expect(
      screen.getByRole('button', { name: 'Collapse messages' })
    ).toBeVisible()
    await user.click(screen.getByRole('button', { name: /^Raw$/ }))
    expect(screen.getByLabelText('Raw request')).toHaveTextContent(raw)
    expect(get).toHaveBeenCalledTimes(2)
  })
})

describe('RequestContentSection', () => {
  it('hides the stored-size badge for a failed storage state with captured bytes', async () => {
    const get = vi.spyOn(api, 'get')
    renderSection(
      <RequestContentSection
        metadata={{ status: 'storage_failed', captured_bytes: 262144 }}
      />
    )
    const trigger = screen.getByRole('button', { name: /^Original Request/ })
    await userEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')

    expect(
      await screen.findAllByText('Prompt content could not be stored')
    ).toHaveLength(2)
    expect(
      screen.queryByText('262.1 KB stored', { exact: true })
    ).not.toBeInTheDocument()
    expect(get).not.toHaveBeenCalled()
  })

  it.each(['recorded', 'truncated'] as const)(
    'shows the stored-size badge for %s content',
    async (status) => {
      vi.spyOn(api, 'get').mockResolvedValue({
        data: {
          success: true,
          data: {
            ref: `size-${status}`,
            status,
            captured_bytes: 128,
            truncated: status === 'truncated',
            payload: { prompt: `${status} content` },
          },
        },
      })
      renderSection(
        <RequestContentSection metadata={{ ref: `size-${status}`, status }} />
      )

      await userEvent.click(screen.getByText('Original Request'))

      expect(await screen.findByText(`${status} content`)).toBeVisible()
      expect(
        await screen.findByText('128 B stored', { exact: true })
      ).toBeVisible()
    }
  )

  it('keeps a versioned single request byte-exact while using parsed JSON only for Messages and Tree', async () => {
    const body =
      ' {"messages":[{"role":"user","content":"single raw evidence"}],"n":1.00}\n'
    const raw = rawResponse(body)
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/log/request/single-ref') {
        return {
          data: {
            success: true,
            message: '',
            data: {
              ref: 'single-ref',
              request_id: 'single-request',
              status: 'recorded',
              body_sha256: raw.headers['x-content-sha256'],
              payload: {
                messages: [
                  { role: 'user', content: 'legacy projection is not raw' },
                ],
              },
            },
          },
        }
      }
      if (url === '/api/log/request/single-ref/raw') return raw
      throw new Error(`Unexpected GET ${url}`)
    })
    renderSection(
      <RequestContentSection
        metadata={{ ref: 'single-ref', status: 'recorded' }}
      />
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Original Request/ }))
    expect(await screen.findByText('single raw evidence')).toBeVisible()
    expect(
      screen.queryByText('legacy projection is not raw')
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /^Raw$/ }))
    expect(screen.getByLabelText('Raw request').textContent).toBe(body)
    expect(screen.getByRole('button', { name: 'Download' })).toBeVisible()
    expect(get.mock.calls.some(([url]) => url.includes('/request-id/'))).toBe(
      false
    )
    expect(
      screen.queryByRole('button', { name: /^Session$/ })
    ).not.toBeInTheDocument()
  })

  it('uses an authorized invalid capture session reference without calling the JSON detail endpoint', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue(rawResponse('not-json\n'))
    const onOpenSession = vi.fn()
    renderSection(
      <RequestContentSection
        metadata={{
          ref: 'invalid-ref',
          status: 'invalid',
          session_id: 'server-invalid-session',
        }}
        rawOnly
        onOpenSession={onOpenSession}
      />
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Original Request/ }))
    expect(await screen.findByLabelText('Raw request')).toBeVisible()
    await user.click(screen.getByRole('button', { name: /^Session$/ }))
    expect(onOpenSession).toHaveBeenCalledWith('server-invalid-session')
    expect(get).toHaveBeenCalledTimes(1)
    expect(get.mock.calls[0][0]).toBe('/api/log/request/invalid-ref/raw')
  })

  it('opens a server-linked session from the existing log details without a UsageLogs provider', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/log/request/detail-ref') {
        return {
          data: {
            success: true,
            message: '',
            data: {
              ref: 'detail-ref',
              request_id: 'detail-request',
              session_id: 'actual-session',
              status: 'recorded',
              payload: {
                messages: [{ role: 'user', content: 'request still works' }],
              },
            },
          },
        }
      }
      if (url === '/api/log/session/actual-session') {
        return {
          data: {
            success: true,
            message: '',
            data: {
              turns: [],
              context: { turns: [] },
              has_more: false,
              next_cursor: '',
            },
          },
        }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    const rendered = renderSection(
      <DetailsDialog
        log={usageLogSchema.parse({
          id: 1,
          user_id: 1,
          created_at: 1,
          content: '',
          type: 5,
          request_id: 'detail-request',
          other: JSON.stringify({
            admin_info: {
              request_content: { ref: 'detail-ref', status: 'recorded' },
            },
          }),
        })}
        isAdmin
        isRoot
        open
        onOpenChange={() => undefined}
      />
    )
    rendered.queryClient.setQueryData(['status'], {})
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Original Request/ }))
    expect(await screen.findByText('request still works')).toBeVisible()
    await user.click(screen.getByRole('button', { name: /^Session$/ }))
    expect(await screen.findByText('No session turns')).toBeVisible()
  })

  it('retains admin rule evidence in the existing request lookup but never fetches it for ordinary users', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [
            {
              request_id: 'rule-request',
              model_name: 'gpt-test',
              created_at: 1,
              other: JSON.stringify({
                admin_info: {
                  request_content: { ref: 'rule-ref', status: 'recorded' },
                  request_plugins: [
                    {
                      instance: 'private-instance',
                      plugin: 'request-filter',
                      stage: 'ingress',
                      hit_action: 'observe',
                      findings: [
                        {
                          rule: 'private-rule',
                          category: 'private-word',
                          count: 2,
                        },
                      ],
                    },
                  ],
                },
              }),
            },
          ],
          total: 1,
        },
      },
    })
    renderSection(
      <RequestContentDialog
        requestId='rule-request'
        open
        onOpenChange={() => undefined}
      />
    )
    expect(await screen.findByText('private-rule')).toBeVisible()
    expect(screen.getByText('private-word × 2')).toBeVisible()
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'ordinary', role: 1 })
    await waitFor(() =>
      expect(screen.queryByText('private-rule')).not.toBeInTheDocument()
    )
    expect(screen.queryByText('private-word × 2')).not.toBeInTheDocument()
    expect(get).toHaveBeenCalledTimes(1)
  })

  it('fetches the body once the section is opened and shows the viewer', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          ref: 'raw-1',
          request_id: 'req-1',
          status: 'recorded',
          captured_bytes: 128,
          truncated: false,
          payload: { messages: [{ role: 'user', content: 'hello there' }] },
        },
      },
    })
    renderSection(
      <RequestContentSection metadata={{ ref: 'raw-1', status: 'recorded' }} />
    )
    // A collapsed section never asks the server for the body.
    expect(get).not.toHaveBeenCalled()
    await userEvent.click(screen.getByText('Original Request'))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/log/request/raw-1',
        expect.objectContaining({ signal: expect.anything() })
      )
    )
    expect(await screen.findByText('hello there')).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Copy whole request' })
    ).toBeVisible()
  })

  it('keeps the collapsed section closed when nothing was retained', () => {
    const get = vi.spyOn(api, 'get')
    renderSection(
      <RequestContentSection metadata={{ status: 'not_recorded' }} />
    )
    expect(screen.getByText('Not recorded')).toBeVisible()
    expect(get).not.toHaveBeenCalled()
  })

  it('shows the retry state when the stored body has no payload', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ref: 'raw-2',
          status: 'recorded',
          captured_bytes: 0,
          truncated: false,
        },
      },
    })
    renderSection(
      <RequestContentSection metadata={{ ref: 'raw-2', status: 'recorded' }} />
    )
    await userEvent.click(screen.getByText('Original Request'))
    expect(
      await screen.findByText('Failed to load original request content')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
    get.mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ref: 'raw-2',
          status: 'recorded',
          payload: { prompt: 'restored' },
        },
      },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('restored')).toBeVisible()
  })
})
