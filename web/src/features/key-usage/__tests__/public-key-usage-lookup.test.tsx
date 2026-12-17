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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { Turnstile } from '@/components/turnstile'
import { formatLogQuota } from '@/lib/format'

import { PublicKeyUsageLookup } from '../components/public-key-usage-lookup'
import type { PublicKeyUsage } from '../types'

vi.mock('@/components/layout', () => ({
  PublicLayout: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}))

const statusState = vi.hoisted(() => ({
  value: { turnstile_check: false, turnstile_site_key: '' } as {
    turnstile_check?: boolean
    turnstile_site_key?: string
  },
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: statusState.value }),
}))

const turnstileMock = vi.hoisted(() => ({
  render: vi.fn((_element: HTMLElement, _options: Record<string, unknown>) =>
    'widget-1'
  ),
  reset: vi.fn(),
  remove: vi.fn(),
}))

function useTurnstileMock() {
  ;(window as { turnstile?: unknown }).turnstile = turnstileMock
}

function enableTurnstile() {
  statusState.value = {
    turnstile_check: true,
    turnstile_site_key: 'site-key',
  }
  useTurnstileMock()
}

function baseUsage(overrides: Partial<PublicKeyUsage> = {}): PublicKeyUsage {
  return {
    remaining_quota: 500000,
    used_quota: 1000,
    unlimited: false,
    expires_at: 4102444800,
    status: 'enabled',
    quota_source: 'database',
    as_of: 1765000000,
    usage: {
      '24h': {
        consume_count: 1234,
        quota: 300,
        refund_quota: 0,
        prompt_tokens: 120,
        completion_tokens: 40,
        coverage: {
          complete: true,
          coverage: 'complete',
          historical_coverage: 'complete',
          live_coverage: 'complete',
          legacy_baseline_included: false,
          start_timestamp: 1764913601,
          end_timestamp: 1765000000,
        },
      },
    },
    recent_logs: [
      {
        created_at: 1765000000,
        type: 2,
        quota: 150,
        prompt_tokens: 60,
        completion_tokens: 20,
        use_time: 1.5,
        is_stream: true,
      },
    ],
    ...overrides,
  }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((r) => {
    resolve = r
  })
  return { promise, resolve }
}

afterEach(() => {
  vi.restoreAllMocks()
  statusState.value = { turnstile_check: false, turnstile_site_key: '' }
  turnstileMock.render.mockReset()
  turnstileMock.reset.mockReset()
  turnstileMock.remove.mockReset()
  delete (window as { turnstile?: unknown }).turnstile
})

describe('PublicKeyUsageLookup', () => {
  it('sends the key only in the POST JSON body and shows the returned quota', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(jsonResponse({ success: true, data: baseUsage() }))
    const user = userEvent.setup()
    render(<PublicKeyUsageLookup />)
    await user.type(screen.getByLabelText('API Key'), 'sk-abcdef0123456789')
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/key-usage/lookup')
    expect(String(url)).not.toContain('abcdef0123456789')
    expect(init?.method).toBe('POST')
    expect(JSON.parse(String(init?.body))).toEqual({
      api_key: 'sk-abcdef0123456789',
    })
    expect(init?.cache).toBe('no-store')
    expect(init?.credentials).toBe('omit')
    expect(await screen.findByText('Quota (database)')).toBeTruthy()
    expect(screen.getByText('Last 24 hours')).toBeTruthy()
    expect(screen.getByText('Consume')).toBeTruthy()
  })

  it('shows the uniform generic message for a rejected key and a rate limit message', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(new Response('', { status: 401 }))
      .mockResolvedValueOnce(new Response('', { status: 429 }))
    const user = userEvent.setup()
    render(<PublicKeyUsageLookup />)
    await user.type(screen.getByLabelText('API Key'), 'sk-invalid0000000000')
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText('The key is invalid, expired, or unavailable.')
    ).toBeTruthy()
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText(
        'Too many lookup attempts. Please wait a minute and try again.'
      )
    ).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('requires a fresh Turnstile token with the key_usage action for every lookup', async () => {
    enableTurnstile()
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        jsonResponse({
          success: true,
          data: baseUsage({ quota_source: 'database' }),
        })
      )
      .mockResolvedValueOnce(
        jsonResponse({
          success: true,
          data: baseUsage({ quota_source: 'redis', as_of: 1765000060 }),
        })
      )
    const user = userEvent.setup()
    const view = render(<PublicKeyUsageLookup />)
    expect(turnstileMock.render).toHaveBeenCalledTimes(1)
    const options = turnstileMock.render.mock.calls[0][1] as {
      action?: string
      callback: (token: string) => void
    }
    expect(options.action).toBe('key_usage')

    await user.type(screen.getByLabelText('API Key'), 'sk-abcdef0123456789')
    // Without a completed verification nothing is sent and the hint is shown.
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText('Please complete the human verification first.')
    ).toBeTruthy()
    expect(fetchMock).not.toHaveBeenCalled()

    act(() => options.callback('token-1'))
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual({
      api_key: 'sk-abcdef0123456789',
      turnstile_token: 'token-1',
    })
    expect(await screen.findByText('Quota (database)')).toBeTruthy()
    // The submitted token is dropped and the widget is reset for a new one.
    expect(turnstileMock.reset).toHaveBeenCalledTimes(1)
    expect(turnstileMock.reset).toHaveBeenCalledWith('widget-1')
    expect(turnstileMock.render).toHaveBeenCalledTimes(1)

    // Submitting again before the widget issues a new token sends nothing.
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText('Please complete the human verification first.')
    ).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // A new token clears the verification hint immediately.
    act(() => options.callback('token-2'))
    expect(
      screen.queryByText('Please complete the human verification first.')
    ).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body))).toEqual({
      api_key: 'sk-abcdef0123456789',
      turnstile_token: 'token-2',
    })
    // The second lookup succeeds with its own response, and also resets.
    expect(await screen.findByText('Live quota (cache)')).toBeTruthy()
    expect(screen.queryByText('Quota (database)')).toBeNull()
    expect(turnstileMock.reset).toHaveBeenCalledTimes(2)
    expect(turnstileMock.reset).toHaveBeenLastCalledWith('widget-1')
    expect(turnstileMock.render).toHaveBeenCalledTimes(1)
    expect(turnstileMock.remove).not.toHaveBeenCalled()

    // Unmounting removes only the current widget instance.
    view.unmount()
    expect(turnstileMock.remove).toHaveBeenCalledTimes(1)
    expect(turnstileMock.remove).toHaveBeenCalledWith('widget-1')
  })

  it('does not rebuild the widget when the parent re-renders with inline callbacks', async () => {
    enableTurnstile()
    const seen: string[] = []
    function Host({ label }: { label: string }) {
      return (
        <div>
          <span>{label}</span>
          <Turnstile
            key='public-key-usage-test'
            siteKey='site-key'
            action='key_usage'
            onVerify={(token) => seen.push(`verify:${token}`)}
            onExpire={() => seen.push('expire')}
          />
        </div>
      )
    }
    const view = render(<Host label='first' />)
    expect(turnstileMock.render).toHaveBeenCalledTimes(1)
    const options = turnstileMock.render.mock.calls[0][1] as {
      callback: (token: string) => void
      'expired-callback': () => void
    }
    // A parent state change (e.g. storing the token or toggling loading)
    // gives the widget fresh inline callbacks but keeps the same instance.
    view.rerender(<Host label='second' />)
    expect(turnstileMock.render).toHaveBeenCalledTimes(1)
    expect(turnstileMock.remove).not.toHaveBeenCalled()
    act(() => {
      options.callback('tok')
      options['expired-callback']()
    })
    expect(seen).toEqual(['verify:tok', 'expire'])
    view.unmount()
    expect(turnstileMock.remove).toHaveBeenCalledTimes(1)
    expect(turnstileMock.remove).toHaveBeenCalledWith('widget-1')
  })

  it('clears the previous result when the input is cleared or changed', async () => {
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue(jsonResponse({ success: true, data: baseUsage() }))
    const user = userEvent.setup()
    render(<PublicKeyUsageLookup />)
    const input = screen.getByLabelText('API Key')
    await user.type(input, 'sk-abcdef0123456789')
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(await screen.findByText('Quota (database)')).toBeTruthy()

    // Clearing the input removes the old result before an empty submit.
    await user.clear(input)
    expect(screen.queryByText('Quota (database)')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText('The key is invalid, expired, or unavailable.')
    ).toBeTruthy()
    expect(screen.queryByText('Quota (database)')).toBeNull()
    expect(screen.queryByText('Consume')).toBeNull()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // Typing a new value clears the old message as well.
    await user.type(input, 'sk-other000000000000')
    expect(
      screen.queryByText('The key is invalid, expired, or unavailable.')
    ).toBeNull()
  })

  it('ignores a late response for an input that has since changed', async () => {
    const first = deferred<Response>()
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockReturnValueOnce(first.promise)
      .mockResolvedValueOnce(
        jsonResponse({
          success: true,
          data: baseUsage({ quota_source: 'redis' }),
        })
      )
    const user = userEvent.setup()
    render(<PublicKeyUsageLookup />)
    const input = screen.getByLabelText('API Key')
    await user.type(input, 'sk-first000000000000')
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(screen.getByRole('button', { name: 'Looking up...' })).toBeTruthy()
    const signal = fetchMock.mock.calls[0][1]?.signal
    expect(signal?.aborted).toBe(false)

    await user.clear(input)
    await user.type(input, 'sk-second00000000000')
    // Changing the input aborts the in-flight lookup and re-enables submit.
    expect(signal?.aborted).toBe(true)
    expect(screen.getByRole('button', { name: 'Look up' })).toBeTruthy()

    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(await screen.findByText('Live quota (cache)')).toBeTruthy()

    // The first response arrives late and must not overwrite the second.
    await act(async () => {
      first.resolve(
        jsonResponse({
          success: true,
          data: baseUsage({ quota_source: 'database' }),
        })
      )
      await first.promise
    })
    expect(screen.getByText('Live quota (cache)')).toBeTruthy()
    expect(screen.queryByText('Quota (database)')).toBeNull()
  })

  it('consumes the token before sending and keeps the next verification when an old lookup finishes late', async () => {
    enableTurnstile()
    const first = deferred<Response>()
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockReturnValueOnce(first.promise)
      .mockResolvedValueOnce(
        jsonResponse({
          success: true,
          data: baseUsage({ quota_source: 'redis' }),
        })
      )
    const user = userEvent.setup()
    render(<PublicKeyUsageLookup />)
    const input = screen.getByLabelText('API Key')
    const options = turnstileMock.render.mock.calls[0][1] as {
      callback: (token: string) => void
    }
    await user.type(input, 'sk-first000000000000')
    act(() => options.callback('token-A'))
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual({
      api_key: 'sk-first000000000000',
      turnstile_token: 'token-A',
    })
    // The token was consumed at submit time, while the request is pending.
    expect(turnstileMock.reset).toHaveBeenCalledTimes(1)
    expect(turnstileMock.reset).toHaveBeenCalledWith('widget-1')

    // Switching to key B aborts A but does not return A's token to the page.
    await user.clear(input)
    await user.type(input, 'sk-second00000000000')
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText('Please complete the human verification first.')
    ).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    // The widget issues a new token for B.
    act(() => options.callback('token-B'))
    expect(
      screen.queryByText('Please complete the human verification first.')
    ).toBeNull()

    // A finishes late: it must not clear token-B or reset the widget again.
    await act(async () => {
      first.resolve(
        jsonResponse({
          success: true,
          data: baseUsage({ quota_source: 'database' }),
        })
      )
      await first.promise
    })
    expect(turnstileMock.reset).toHaveBeenCalledTimes(1)
    expect(screen.queryByText('Quota (database)')).toBeNull()

    // B still submits with its own token and succeeds.
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
    expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body))).toEqual({
      api_key: 'sk-second00000000000',
      turnstile_token: 'token-B',
    })
    expect(await screen.findByText('Live quota (cache)')).toBeTruthy()
    expect(turnstileMock.reset).toHaveBeenCalledTimes(2)
    expect(turnstileMock.remove).not.toHaveBeenCalled()
  })

  it('clears only the verification hint when a token arrives, keeping other errors', async () => {
    enableTurnstile()
    const fetchMock = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(new Response('', { status: 429 }))
      .mockResolvedValueOnce(new Response('', { status: 404 }))
    const user = userEvent.setup()
    render(<PublicKeyUsageLookup />)
    const options = turnstileMock.render.mock.calls[0][1] as {
      callback: (token: string) => void
    }
    await user.type(screen.getByLabelText('API Key'), 'sk-abcdef0123456789')

    // A rate-limit error is shown after a verified lookup.
    act(() => options.callback('token-1'))
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText(
        'Too many lookup attempts. Please wait a minute and try again.'
      )
    ).toBeTruthy()
    expect(
      screen.queryByText('Please complete the human verification first.')
    ).toBeNull()

    // A disabled feature message is shown by the second verified lookup,
    // and a new token that is not submitted yet keeps it.
    act(() => options.callback('token-2'))
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText(
        'The public key usage lookup page is not enabled.'
      )
    ).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledTimes(2)

    // A new token clears only the verification hint, keeping the disabled error.
    act(() => options.callback('token-3'))
    expect(
      screen.queryByText('Please complete the human verification first.')
    ).toBeNull()
    expect(
      screen.getByText('The public key usage lookup page is not enabled.')
    ).toBeTruthy()
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('keeps the summary and says details are unavailable when only the logs were cleared', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      jsonResponse({
        success: true,
        data: baseUsage({
          recent_logs: [],
          usage: {
            '7d': {
              consume_count: 3,
              quota: 42,
              refund_quota: 0,
              prompt_tokens: 10,
              completion_tokens: 5,
              coverage: {
                complete: true,
                coverage: 'complete',
                historical_coverage: 'complete',
                live_coverage: 'complete',
                legacy_baseline_included: false,
                start_timestamp: 1764400000,
                end_timestamp: 1765000000,
              },
            },
          },
        }),
      })
    )
    const user = userEvent.setup()
    render(<PublicKeyUsageLookup />)
    await user.type(screen.getByLabelText('API Key'), 'sk-abcdef0123456789')
    await user.click(screen.getByRole('button', { name: 'Look up' }))
    expect(
      await screen.findByText('No recent usage details')
    ).toBeTruthy()
    expect(
      screen.getByText(
        'Usage logs for the last 7 days are not available for display. The summaries above still count recorded usage.'
      )
    ).toBeTruthy()
    // The 7-day summary still shows the recorded usage (3 requests, quota 42).
    const sevenDayCard = screen
      .getByText('Last 7 days')
      .closest('[data-slot=card]')
    expect(sevenDayCard).not.toBeNull()
    expect(within(sevenDayCard as HTMLElement).getByText('3')).toBeTruthy()
    expect(
      within(sevenDayCard as HTMLElement).getByText(formatLogQuota(42))
    ).toBeTruthy()
    expect(
      screen.queryByText(
        'This key has no recorded usage in the last 7 days.'
      )
    ).toBeNull()
  })
})
