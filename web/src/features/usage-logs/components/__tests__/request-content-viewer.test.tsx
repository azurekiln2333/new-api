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

import { RequestContentDialog } from '../dialogs/request-content-dialog'
import { RequestContentSection } from '../dialogs/request-content-section'
import { RequestContentViewer } from '../dialogs/request-content-viewer'

beforeEach(() => {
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

/** Each section test owns a client, so no cached body leaks between cases. */
function renderSection(children: ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClients.push(queryClient)
  const result = render(
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )
  return { ...result, queryClient }
}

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

  it('uses the ordered turn sequence and keeps valid session JSON structured with raw copy', async () => {
    const raw = '{"messages":[{"role":"user","content":"session evidence"}]}'
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/log/session/session-fixture')
        return {
          data: {
            success: true,
            data: {
              turns: [
                {
                  turn_seq: 7,
                  ref: 'turn-ref',
                  request_id: 'req-turn-7',
                  created_at: 1806451200,
                  status: 'recorded',
                  total_bytes: raw.length,
                  body_sha256: 'body-hash',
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
                },
              ],
              next_cursor: '',
              has_more: false,
            },
          },
        }
      if (url === '/api/log/request/turn-ref/raw')
        return {
          data: new TextEncoder().encode(raw).buffer,
          headers: { 'x-content-sha256': 'body-hash' },
        }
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
