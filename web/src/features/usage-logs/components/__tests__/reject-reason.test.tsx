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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { UsageLog } from '../../data/schema'
import type {
  GatewayErrorInfo,
  LogOtherData,
  UpstreamErrorInfo,
} from '../../types'
import { DetailsDialog } from '../dialogs/details-dialog'

const queryClients: QueryClient[] = []

function makeLog(other: LogOtherData, type = 5): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type,
    content: 'request rejected',
    username: 'user',
    token_name: 'token',
    model_name: 'gpt-test',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: 'channel',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: 'req-1',
    upstream_request_id: '',
  }
}

function renderDetails(
  isAdmin: boolean,
  other: LogOtherData = {
    admin_info: { reject_reason: 'blocked by channel policy' },
  },
  type = 5,
  open = true
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(['status'], {}, { updatedAt: freshAt })
  queryClients.push(queryClient)

  return render(
    <DetailsDialog
      log={makeLog(other, type)}
      isAdmin={isAdmin}
      isRoot={false}
      open={open}
      onOpenChange={() => undefined}
    />,
    {
      wrapper: ({ children }) => (
        <QueryClientProvider client={queryClient}>
          {children}
        </QueryClientProvider>
      ),
    }
  )
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
})

afterEach(() => {
  useAuthStore.getState().auth.reset()
  for (const queryClient of queryClients) {
    queryClient.clear()
  }
  queryClients.length = 0
})

function originalRequestResponse(ref: string, content: string) {
  return {
    data: {
      success: true,
      data: {
        ref,
        request_id: 'req-1',
        status: 'truncated',
        captured_bytes: 120,
        truncated: true,
        submit_node_name: 'submit-hk',
        payload: {
          messages: [
            { role: 'system', content: 'policy' },
            { role: 'user', content },
          ],
        },
      },
    },
  }
}

test.each([2, 5])(
  'original request stays last, collapsed, and expands to the captured request for log type %s',
  async (type) => {
    const content = '<script>window.untrusted = true</script>'
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue(
        originalRequestResponse('opaque-ref', content) as never
      )
    const metadata = {
      admin_info: {
        node_name: 'processor-us',
        submit_node_name: 'submit-hk',
        request_content: {
          ref: 'opaque-ref',
          status: 'truncated',
          truncated: true,
          captured_bytes: 120,
        },
      },
    }
    const closed = renderDetails(true, metadata, type, false)
    expect(get).not.toHaveBeenCalled()
    closed.unmount()
    const ordinary = renderDetails(false, metadata, type)
    expect(get).not.toHaveBeenCalled()
    expect(screen.queryByText('Original Request')).not.toBeInTheDocument()
    ordinary.unmount()
    const opened = renderDetails(true, metadata, type)
    const dialog = within(await screen.findByRole('dialog'))
    expect(screen.getByText('processor-us')).toBeVisible()
    expect(screen.getByText('submit-hk')).toBeVisible()
    const toggle = dialog.getByRole('button', { name: /Original Request/ })
    expect(toggle).toHaveTextContent('Captured (truncated)')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(dialog.queryByText(content)).not.toBeInTheDocument()
    // The shared viewer fetches only after explicit expansion.
    expect(get).not.toHaveBeenCalled()
    await userEvent.setup().click(toggle)
    expect(get).toHaveBeenCalledWith(
      '/api/log/request/opaque-ref',
      expect.objectContaining({
        signal: expect.any(AbortSignal),
        disableDuplicate: true,
      })
    )
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(await screen.findByText(content)).toBeVisible()
    expect(screen.getByText('system')).toBeVisible()
    expect(screen.getByText('user', { exact: true })).toBeVisible()
    expect(screen.getByText('Truncated to the configured limit')).toBeVisible()
    expect(document.querySelector('script')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Copy whole request' })
    ).toBeEnabled()
    // The captured request is the last section, after the log's own content.
    const labels = [...dialog.getAllByText(/^(Content|Original Request)$/)].map(
      (node) => node.textContent
    )
    expect(labels).toEqual(['Content', 'Original Request'])
    const client = queryClients.at(-1)
    opened.unmount()
    await waitFor(() =>
      expect(
        client?.getQueryState(['log-request-content', 'opaque-ref'])
      ).toBeUndefined()
    )
  }
)

test('a replaced log record shows the new original request collapsed again', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(
      originalRequestResponse('opaque-ref', 'first prompt') as never
    )
    .mockResolvedValueOnce(
      originalRequestResponse('other-ref', 'second prompt') as never
    )
  const opened = renderDetails(true, {
    admin_info: { request_content: { ref: 'opaque-ref', status: 'recorded' } },
  })
  const user = userEvent.setup()
  const toggle = await screen.findByRole('button', { name: /Original Request/ })
  toggle.focus()
  await user.keyboard('{Enter}')
  expect(await screen.findByText('first prompt')).toBeVisible()
  expect(toggle).toHaveAttribute('aria-expanded', 'true')

  opened.rerender(
    <DetailsDialog
      log={makeLog({
        admin_info: {
          request_content: { ref: 'other-ref', status: 'recorded' },
        },
      })}
      isAdmin
      isRoot={false}
      open
      onOpenChange={() => undefined}
    />
  )
  const dialog = within(screen.getByRole('dialog'))
  const nextToggle = dialog.getByRole('button', {
    name: /Original Request/,
  })
  expect(nextToggle).toHaveAttribute('aria-expanded', 'false')
  expect(dialog.queryByText('first prompt')).not.toBeInTheDocument()
  expect(dialog.queryByText('second prompt')).not.toBeInTheDocument()
  await user.click(nextToggle)
  expect(await dialog.findByText('second prompt')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(2)
})

test('unavailable captured body offers retry and legacy metadata never invents a processing node', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockRejectedValueOnce({ response: { status: 404 } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ref: 'missing-ref',
          request_id: 'req-1',
          payload: { prompt: 'recovered prompt' },
        },
      },
    })
  renderDetails(true, {
    root_info: { node_name: 'historical-submit' },
    admin_info: { request_content: { ref: 'missing-ref', status: 'recorded' } },
  })
  await userEvent
    .setup()
    .click(await screen.findByRole('button', { name: /Original Request/ }))
  expect(
    await screen.findByText('Original request content is no longer available')
  ).toBeVisible()
  expect(screen.queryByText('historical-submit')).not.toBeInTheDocument()
  await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('recovered prompt')).toBeVisible()
  await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
})

describe('usage log reject reason', () => {
  test('shows the nested admin reject reason to admins', () => {
    renderDetails(true)

    expect(screen.getByText('Reject Reason')).toBeInTheDocument()
    expect(screen.getByText('blocked by channel policy')).toBeInTheDocument()
  })

  test('hides the nested admin reject reason from non-admin users', () => {
    renderDetails(false)

    expect(screen.queryByText('Reject Reason')).toBeNull()
    expect(screen.queryByText('blocked by channel policy')).toBeNull()
  })
})

describe('usage log gateway response', () => {
  test('compares received upstream status with the delivered gateway status', async () => {
    renderDetails(true, {
      upstream_status: 200,
      admin_info: {
        gateway_error: {
          message: 'Configured failure (request id: req-1)',
          status: 502,
        },
      },
    })
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: /Gateway response/ })
    )
    expect(screen.getByText('Upstream HTTP status')).toBeVisible()
    expect(screen.getByText('HTTP 200')).toBeVisible()
    expect(
      screen.getByText('Configured failure (request id: req-1)')
    ).toBeVisible()
    expect(screen.getAllByText('HTTP 502')).toHaveLength(2)
  })

  test('does not turn a WebSocket protocol status into a gateway HTTP status', async () => {
    renderDetails(true, {
      upstream_status: 403,
      admin_info: {
        gateway_error: { message: 'Configured WebSocket failure' },
      },
    })
    const user = userEvent.setup()
    const toggle = await screen.findByRole('button', {
      name: /Gateway response/,
    })
    expect(toggle).toHaveTextContent('No status')
    await user.click(toggle)
    expect(screen.getByText('HTTP 403')).toBeVisible()
    expect(screen.getByText('Configured WebSocket failure')).toBeVisible()
  })

  test('expands the gateway message beside the admin reject reason', async () => {
    renderDetails(true, {
      admin_info: {
        reject_reason: 'claude_stop_reason=refusal',
        gateway_error: {
          message:
            'Upstream service is temporarily unavailable (request id: req-1)',
          status: 502,
        },
      },
    })
    const user = userEvent.setup()
    const toggle = await screen.findByRole('button', {
      name: /Gateway response/,
    })

    expect(toggle).toHaveTextContent('HTTP 502')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByText('claude_stop_reason=refusal')).toBeVisible()
    expect(
      screen.queryByText(
        'Upstream service is temporarily unavailable (request id: req-1)'
      )
    ).not.toBeInTheDocument()

    await user.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(
      screen.getByText(
        'Upstream service is temporarily unavailable (request id: req-1)'
      )
    ).toBeVisible()
    expect(screen.getByText('claude_stop_reason=refusal')).toBeVisible()

    await user.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(
      screen.queryByText(
        'Upstream service is temporarily unavailable (request id: req-1)'
      )
    ).not.toBeInTheDocument()
  })

  test('keeps the gateway message admin only', () => {
    renderDetails(false, {
      admin_info: {
        reject_reason: 'claude_stop_reason=refusal',
        gateway_error: {
          message: 'Upstream service is unavailable',
          status: 502,
        },
      },
    })

    expect(
      screen.queryByRole('button', { name: /Gateway response/ })
    ).toBeNull()
    expect(screen.queryByText('Upstream service is unavailable')).toBeNull()
  })

  test('hides gateway metadata that a historical log did not record', () => {
    renderDetails(true)

    expect(
      screen.queryByRole('button', { name: /Gateway response/ })
    ).toBeNull()
    expect(screen.queryByText('Gateway status')).toBeNull()
  })

  test('reports a gateway message without a status without inventing one', async () => {
    renderDetails(true, {
      admin_info: {
        gateway_error: { message: 'Request rejected before upstream' },
      },
    })
    const user = userEvent.setup()
    const toggle = await screen.findByRole('button', {
      name: /Gateway response/,
    })

    expect(toggle).toHaveTextContent('No status')
    await user.click(toggle)
    expect(screen.getByText('Request rejected before upstream')).toBeVisible()
  })
})

describe('usage log upstream error', () => {
  const upstreamError = {
    status: 429,
    code: 'rate_limit_exceeded',
    type: 'rate_limit_error',
    message: 'Too many requests from this key',
    body: '{"error":{"code":"rate_limit_exceeded"}}',
  }

  test('shows the provider refusal beside the safe gateway status for admins', async () => {
    renderDetails(true, {
      admin_info: {
        gateway_error: { message: 'Too many requests', status: 429 },
        upstream_error: upstreamError,
      },
    })
    const user = userEvent.setup()
    const toggle = await screen.findByRole('button', {
      name: /Upstream response/,
    })

    // The trigger names the received status; the delivered gateway status sits
    // beside it only when the two differ, so an unchanged 429 stays quiet.
    expect(toggle).toHaveTextContent('HTTP 429')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Too many requests from this key')).toBeNull()

    await user.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('rate_limit_exceeded')).toBeVisible()
    expect(screen.getByText('rate_limit_error')).toBeVisible()
    expect(screen.getByText('Too many requests from this key')).toBeVisible()
    expect(
      screen.getByText('{"error":{"code":"rate_limit_exceeded"}}')
    ).toBeVisible()
    expect(screen.queryByText('Gateway status')).toBeNull()
  })

  test('compares a changed gateway status without replacing the provider status', async () => {
    renderDetails(true, {
      admin_info: {
        gateway_error: { message: 'Group saturated', status: 503 },
        upstream_error: { ...upstreamError, status: 400 },
      },
    })
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: /Upstream response/ })
    )
    // Assert the label/value pairs rather than counting repeated text: the
    // trigger of each section also names its status, so a bare text count would
    // pass even if the rows themselves went missing.
    const rowValue = (label: string) =>
      screen.getByText(label).nextElementSibling?.textContent
    expect(rowValue('Upstream HTTP status')).toBe('HTTP 400')
    expect(rowValue('Gateway status')).toBe('HTTP 503')
  })

  test('keeps the provider refusal admin only', () => {
    renderDetails(false, {
      admin_info: { upstream_error: upstreamError },
    })

    expect(
      screen.queryByRole('button', { name: /Upstream response/ })
    ).toBeNull()
    expect(screen.queryByText('Too many requests from this key')).toBeNull()
    expect(screen.queryByText('rate_limit_exceeded')).toBeNull()
  })

  test('does not invent a refusal for a log that recorded none', () => {
    renderDetails(true, { admin_info: { reject_reason: 'policy blocked' } })

    expect(
      screen.queryByRole('button', { name: /Upstream response/ })
    ).toBeNull()
  })

  test('ignores a malformed recorded value instead of throwing', () => {
    // `other` is an unvalidated JSON string, so an older or hand-edited log can
    // carry anything under this key. Only a record with a numeric status is a
    // refusal; everything else must render as absent rather than crash.
    renderDetails(true, {
      admin_info: {
        upstream_error: 'not-a-record' as unknown as UpstreamErrorInfo,
      },
    })

    expect(
      screen.queryByRole('button', { name: /Upstream response/ })
    ).toBeNull()
  })

  test('ignores malformed admin error fields while preserving valid recorded strings', async () => {
    const user = userEvent.setup()
    for (const field of ['code', 'type', 'message', 'body'] as const) {
      const opened = renderDetails(true, {
        admin_info: {
          gateway_error: {
            message: { legacy: 'invalid gateway message' },
          } as unknown as GatewayErrorInfo,
          upstream_error: {
            ...upstreamError,
            [field]: { legacy: 'invalid provider field' },
          } as unknown as UpstreamErrorInfo,
        },
      })

      expect(
        screen.queryByRole('button', { name: /Gateway response/ })
      ).toBeNull()
      const toggle = await screen.findByRole('button', {
        name: /Upstream response/,
      })
      expect(toggle).toHaveTextContent('HTTP 429')
      await user.click(toggle)

      for (const validField of ['code', 'type', 'message', 'body'] as const) {
        if (validField !== field) {
          expect(screen.getByText(upstreamError[validField])).toBeVisible()
        }
      }
      if (field === 'code' || field === 'type') {
        const label = field === 'code' ? 'Error code' : 'Type'
        expect(screen.getByText(label).nextElementSibling?.textContent).toBe(
          'Not recorded'
        )
      } else {
        const label = field === 'message' ? 'Error Message' : 'Raw response'
        expect(screen.queryByText(label)).toBeNull()
      }
      opened.unmount()
    }
  })

  test('reports an unparseable status as unknown instead of a false HTTP code', async () => {
    renderDetails(true, {
      admin_info: { upstream_error: { ...upstreamError, status: 0 } },
    })
    const user = userEvent.setup()
    const toggle = await screen.findByRole('button', {
      name: /Upstream response/,
    })

    expect(toggle).toHaveTextContent('No status')
    await user.click(toggle)
    // No gateway error is recorded here, so the unknown status appears once in
    // the trigger and once as this section's own status row.
    const statusValue = screen.getByText('Upstream HTTP status')
      .nextElementSibling?.textContent
    expect(statusValue).toBe('No status')
    expect(screen.getByText('rate_limit_exceeded')).toBeVisible()
  })

  test('renders a bounded 4 KiB body without breaking the dialog layout', async () => {
    // The backend caps the excerpt at 4096 UTF-8 bytes. Use a body that fills
    // that budget with characters that would normally force a very wide line,
    // so the regression is layout (scroll containment), not truncation.
    const atLimit = '{"error":{"message":"' + 'x'.repeat(4096 - 30) + '"}}'
    expect(new TextEncoder().encode(atLimit).length).toBeLessThanOrEqual(4096)
    renderDetails(true, {
      admin_info: {
        upstream_error: { ...upstreamError, body: atLimit },
      },
    })
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: /Upstream response/ })
    )

    const body = screen.getByText(atLimit)
    expect(body.tagName).toBe('PRE')
    expect(body).toBeVisible()
    // The excerpt scrolls inside its own bounded box and wraps long lines
    // instead of widening the dialog.
    expect(body).toHaveClass('max-h-64', 'overflow-auto', 'whitespace-pre-wrap')
    expect(body).not.toHaveClass('truncate')
    // It is a labelled, focusable scroll region, so a keyboard user can reach
    // and scroll the record instead of only seeing the first screenful.
    expect(body).toHaveAttribute('tabindex', '0')
    expect(body.getAttribute('aria-labelledby')).toBeTruthy()
  })

  test('keeps a log recorded without code, type or body readable', async () => {
    renderDetails(true, {
      admin_info: { upstream_error: { status: 500 } },
    })
    const user = userEvent.setup()
    const toggle = await screen.findByRole('button', {
      name: /Upstream response/,
    })
    expect(toggle).toHaveTextContent('HTTP 500')
    await user.click(toggle)

    // Absent provider fields are stated as not recorded rather than omitted,
    // so an empty envelope is distinguishable from a rendering gap. Both
    // values are read beside their own label to avoid counting unrelated rows.
    const valueOf = (label: string) =>
      screen.getByText(label).nextElementSibling?.textContent
    expect(valueOf('Error code')).toBe('Not recorded')
    expect(valueOf('Type')).toBe('Not recorded')
    expect(screen.queryByText('Error Message')).toBeNull()
    expect(screen.queryByText('Raw response')).toBeNull()
  })

  test('opens from the keyboard and keeps the expanded body in the document', async () => {
    renderDetails(true, {
      admin_info: { upstream_error: upstreamError },
    })
    const user = userEvent.setup()
    const toggle = await screen.findByRole('button', {
      name: /Upstream response/,
    })

    // A collapsible trigger is focusable by default (native button), so the
    // dialog's tab order reaches it without a positive tabindex.
    toggle.focus()
    expect(toggle).toHaveFocus()
    expect(toggle).toHaveAttribute('aria-expanded', 'false')

    await user.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('Too many requests from this key')).toBeVisible()

    await user.keyboard(' ')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Too many requests from this key')).toBeNull()
    expect(toggle).toHaveFocus()
  })
})

describe.each([2, 5])('request conversion for log type %s', (type) => {
  test.each([
    { name: 'absent metadata', chain: undefined, label: 'Unknown' },
    { name: 'empty metadata', chain: [], label: 'Unknown' },
    {
      name: 'native request',
      chain: ['Claude Messages'],
      label: 'Native format',
    },
    {
      name: 'converted request',
      chain: ['Claude Messages', 'OpenAI Compatible', 'OpenAI Responses'],
      label: 'Claude Messages -> OpenAI Compatible -> OpenAI Responses',
    },
  ])('shows $name accurately', ({ chain, label }) => {
    renderDetails(
      true,
      { request_path: '/v1/messages', request_conversion: chain },
      type
    )

    expect(screen.getByText('Request Conversion')).toBeVisible()
    expect(screen.getByText(label)).toBeVisible()
    if (chain?.length !== 1) {
      expect(screen.queryByText('Native format')).toBeNull()
    }
  })

  test('keeps conversion details admin only', () => {
    renderDetails(
      false,
      {
        request_path: '/v1/messages',
        request_conversion: ['Claude Messages', 'OpenAI Responses'],
      },
      type
    )
    expect(screen.queryByText('Request Conversion')).toBeNull()
  })
})
