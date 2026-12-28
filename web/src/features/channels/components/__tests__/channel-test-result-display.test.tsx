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
import { useEffect } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { handleTestChannel } from '../../lib/channel-actions'
import {
  channelSchema,
  type Channel,
  type ChannelTestResponse,
  type KeyStatus,
} from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelTestDialog } from '../dialogs/channel-test-dialog'

// R65 result-column contract, added as an independent file so the delivered
// channel-test suites stay byte-identical. R65 moved the response text into the
// single-line result cell and turned the whole cell into the details trigger;
// these cases pin what that rewrite must keep: the status badge still pairs with
// the printed result, the measured time, the model-price recovery action, the
// legacy status precedence, the provider message inside the R64 body, and the
// 4 KiB bound the client mirror claims to enforce.

const originalAuth = useAuthStore.getState().auth
let queryClient: QueryClient
let testResponse: ChannelTestResponse
let keyStatuses: KeyStatus[]

function OpenDialog(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return <ChannelTestDialog open onOpenChange={() => {}} />
}

function DialogHarness(props: { channel: Channel }) {
  return (
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <OpenDialog channel={props.channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
}

function channel() {
  return channelSchema.parse({
    id: 9,
    name: 'Test channel 9',
    type: 1,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'model-a',
    setting: '',
    channel_info: {
      key_entry_revision: 0,
      is_multi_key: false,
      multi_key_size: 0,
    },
  })
}

async function probeDefaultModel(user: ReturnType<typeof userEvent.setup>) {
  // Single-Key diagnostics wait for the allocation snapshot before dispatch.
  const testAll = await screen.findByRole('button', {
    name: 'Test all 1 models',
  })
  await waitFor(() => expect(testAll).toBeEnabled())
  await user.click(screen.getByRole('button', { name: 'Test Connection' }))
}

async function resultRow() {
  return screen.getByRole('row', { name: /model-a/ })
}

beforeEach(() => {
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
  }
  keyStatuses = [
    {
      id: '101',
      rev: 1,
      index: 0,
      status: 1,
      scope_mode: 'all',
      upstream_protocol: 'inherit',
    },
  ]
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'post').mockImplementation(async () => ({
    data: {
      success: true,
      data: {
        keys: keyStatuses,
        total: keyStatuses.length,
      },
    },
  }))
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/task_plugin_options') {
      return { data: { success: true, data: [] } }
    }
    if (url.startsWith('/api/channel/test/')) {
      return { data: testResponse }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  cleanup()
  queryClient.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('a successful model keeps the Success badge beside the printed result', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
    upstream_status: 200,
    response_body: '{"result":"ok"}',
    response_body_truncated: false,
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  await screen.findByTestId('channel-test-result-model-a')
  const row = await resultRow()
  expect(within(row).getByText('Success')).toBeVisible()
  expect(screen.getByTestId('channel-test-result-model-a')).toHaveTextContent(
    '{"result":"ok"}'
  )
})

test('a successful formatted JSON response shows its contents on one line and keeps the original details', async () => {
  const user = userEvent.setup()
  const body = JSON.stringify(
    { choices: [{ message: { content: 'Hello' } }] },
    null,
    2
  )
  testResponse = {
    success: true,
    upstream_status: 200,
    response_body: body,
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  const result = await screen.findByTestId('channel-test-result-model-a')
  expect(result.textContent).toBe(
    '{ "choices": [ { "message": { "content": "Hello" } } ] }'
  )
  expect(result).toHaveClass('truncate')

  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(
    within(details).getByTestId('channel-test-response-body').textContent
  ).toBe(body)
})

test.each([
  {
    name: 'R64 code-only error',
    body: '{"error":{"code":"model_not_found"}}',
    summary: '{"error":{"code":"model_not_found"}}',
    r64: true,
  },
  {
    name: 'R64 formatted JSON without a message',
    body: JSON.stringify({ detail: 'model is not supported' }, null, 2),
    summary: '{ "detail": "model is not supported" }',
    r64: true,
  },
  {
    name: 'legacy JSON without a message',
    body: '{"reason":"model is not supported"}',
    summary: '{"reason":"model is not supported"}',
    r64: false,
  },
])(
  '$name keeps the sanitized response instead of a gateway fallback',
  async ({ body, summary, r64 }) => {
    const user = userEvent.setup()
    testResponse = {
      success: false,
      message: 'Request failed',
      upstream_status: 400,
      ...(r64
        ? { upstream_error: { status: 400, body } }
        : { response_body: body }),
    }
    render(<DialogHarness channel={channel()} />)

    await probeDefaultModel(user)
    const result = await screen.findByTestId('channel-test-result-model-a')
    expect(result.textContent).toBe(summary)
    expect(result).toHaveClass('truncate')

    await user.click(
      screen.getByRole('button', { name: 'Response details: model-a' })
    )
    const details = await screen.findByRole('dialog', {
      name: 'Response details',
    })
    expect(
      within(details).getByTestId('channel-test-response-body').textContent
    ).toBe(body)
  }
)

test('a failed model keeps the Failed badge while the result prints the upstream text', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    upstream_error: {
      status: 400,
      code: 'model_not_found',
      type: 'invalid_request_error',
      message: 'model is not supported',
    },
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  await screen.findByTestId('channel-test-result-model-a')
  const row = await resultRow()
  expect(within(row).getByText('Failed')).toBeVisible()
  expect(screen.getByTestId('channel-test-result-model-a')).toHaveTextContent(
    'model is not supported'
  )
})

test.each([true, false])(
  'hovering a completed result keeps its overlay transparent and clickable (success: %s)',
  async (success) => {
    const user = userEvent.setup()
    const response = success ? 'response body' : 'upstream failure'
    testResponse = {
      success,
      message: success ? '' : 'Request failed',
      time: 0.012,
      upstream_status: success ? 200 : 400,
      response_body: response,
    }
    render(<DialogHarness channel={channel()} />)

    await probeDefaultModel(user)
    const result = await screen.findByTestId('channel-test-result-model-a')
    const openDetails = screen.getByRole('button', {
      name: 'Response details: model-a',
    })

    await user.hover(openDetails)
    // jsdom cannot paint Tailwind hover states; pin transparency in both themes.
    expect(openDetails).toHaveClass(
      'hover:bg-transparent',
      'dark:hover:bg-transparent'
    )
    expect(result).toBeVisible()
    expect(result).toHaveTextContent(response)

    await user.click(openDetails)
    const details = await screen.findByRole('dialog', {
      name: 'Response details',
    })
    expect(
      within(details).getByText(response, { selector: 'code' })
    ).toBeVisible()
  }
)

test('the single-line result keeps the measured response time beside it', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
    upstream_status: 200,
    response_body: '{"result":"ok"}',
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  await screen.findByTestId('channel-test-result-model-a')
  const row = await resultRow()
  // 0.012 s is normalized to 12 ms by the channel actions.
  expect(within(row).getByText('12ms')).toBeVisible()
})

test('the model-price recovery action stays clickable and never opens the details', async () => {
  const user = userEvent.setup()
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  testResponse = {
    success: false,
    message: 'Model price is not configured.',
    error_code: 'model_price_error',
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  await screen.findByTestId('channel-test-result-model-a')
  const recovery = within(await resultRow()).getByRole('button', {
    name: 'Go to Settings',
  })
  await user.click(recovery)
  expect(open).toHaveBeenCalledWith(
    '/system-settings/billing/model-pricing',
    '_blank'
  )
  expect(
    screen.queryByRole('dialog', { name: 'Response details' })
  ).not.toBeInTheDocument()
})

test('the legacy upstream status wins over a different R64 evidence status', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    upstream_status: 400,
    response_body: '{"error":{"message":"captured body message"}}',
    response_body_truncated: false,
    upstream_error: {
      status: 502,
      code: 'upstream_invalid_response',
      message: 'gateway re-wrap message',
      body: '{"error":{"message":"gateway re-wrap message"}}',
    },
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  await screen.findByTestId('channel-test-result-model-a')
  const row = await resultRow()
  expect(within(row).getByLabelText('Upstream HTTP status: 400')).toBeVisible()
  expect(
    within(row).queryByLabelText('Upstream HTTP status: 502')
  ).not.toBeInTheDocument()
})

test('an R64 excerpt without a message prints the provider message it carries', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message: 'Request failed',
    upstream_error: {
      status: 502,
      // No code, type or message: only the bounded provider body is recorded.
      body: '{"error":{"message":"provider says no"}}',
    },
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  expect(
    await screen.findByTestId('channel-test-result-model-a')
  ).toHaveTextContent('provider says no')
})

test('the client 4 KiB excerpt bound stays byte-exact and never splits a rune', async () => {
  const onTestComplete = vi.fn()
  // 4095 ASCII bytes plus a 2-byte character: a plain byte slice cuts the
  // character in half, and re-encoding the decoded head either emits U+FFFD or
  // grows past the bound. The R64 server capture drops the split rune instead
  // (boundUpstreamDiagnostic), so the client mirror must not be looser.
  testResponse = {
    success: false,
    message: 'Request failed',
    upstream_error: {
      status: 502,
      body: `${'x'.repeat(4095)}\u00e9`,
    },
  }

  await handleTestChannel(
    9,
    { testModel: 'model-a', silent: true },
    onTestComplete
  )

  const diagnostic = onTestComplete.mock.calls[0]?.[4] as
    | { upstreamError: { body: string } | null }
    | undefined
  const body = diagnostic?.upstreamError?.body ?? ''
  expect(new TextEncoder().encode(body).length).toBeLessThanOrEqual(4096)
  expect(body).not.toContain('\uFFFD')
})

// R65 keyboard contract: the result cell itself opens the details sheet, so a
// keyboard user must reach the same dialog with Tab focus and Enter, with no
// separate Details button anywhere in the row.
test('the result cell opens the details sheet from the keyboard without a separate details button', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
    upstream_status: 200,
    response_body: '{"result":"ok"}',
  }
  render(<DialogHarness channel={channel()} />)

  await probeDefaultModel(user)
  await screen.findByTestId('channel-test-result-model-a')
  const row = await resultRow()

  // No standalone details action exists in the row.
  expect(
    within(row).queryByRole('button', { name: /^Details$/ })
  ).not.toBeInTheDocument()
  expect(
    within(row).queryByRole('button', { name: 'View details' })
  ).not.toBeInTheDocument()

  // The cell trigger is focusable and Enter opens the existing details sheet.
  const trigger = screen.getByRole('button', {
    name: 'Response details: model-a',
  })
  trigger.focus()
  expect(trigger).toHaveFocus()
  await user.keyboard('{Enter}')
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(
    within(details).getByTestId('channel-test-response-body')
  ).toHaveTextContent('{"result":"ok"}')
})
