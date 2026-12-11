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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { RequestContentViewer } from '../dialogs/request-content-viewer'
import { RequestContentSection } from '../dialogs/request-content-section'

beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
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
    expect(screen.getAllByRole('button', { name: 'Copy message' })).toHaveLength(2)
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
    expect(screen.getByText('prompt')).toBeVisible()
    expect(screen.getByText('temperature')).toBeVisible()
    await userEvent.click(screen.getByRole('button', { name: 'JSON' }))
    expect(screen.getByText(/"temperature": 0.2/)).toBeVisible()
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
    render(<RequestContentSection metadata={{ ref: 'raw-1', status: 'recorded' }} />)
    expect(get).not.toHaveBeenCalled()
    await userEvent.click(screen.getByText('Original Request'))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/log/request/raw-1',
        expect.objectContaining({ signal: expect.anything() })
      )
    )
    expect(await screen.findByText('hello there')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Copy whole request' })).toBeVisible()
  })

  it('keeps the collapsed section closed when nothing was retained', () => {
    const get = vi.spyOn(api, 'get')
    render(<RequestContentSection metadata={{ status: 'not_recorded' }} />)
    expect(screen.getByText('Not recorded')).toBeVisible()
    expect(get).not.toHaveBeenCalled()
  })

  it('shows the retry state when the stored body has no payload', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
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
    render(<RequestContentSection metadata={{ ref: 'raw-2', status: 'recorded' }} />)
    await userEvent.click(screen.getByText('Original Request'))
    expect(
      await screen.findByText('Failed to load original request content')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
  })
})
