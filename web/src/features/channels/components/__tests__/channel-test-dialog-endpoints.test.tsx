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
  fireEvent,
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

import type { TaskPluginOption } from '../../api'
import { handleTestChannel } from '../../lib/channel-actions'
import {
  channelSchema,
  type Channel,
  type ChannelTestResponse,
  type KeyStatus,
} from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelTestDialog } from '../dialogs/channel-test-dialog'

const originalAuth = useAuthStore.getState().auth
let queryClient: QueryClient
let testResponse: ChannelTestResponse
let keyStatuses: KeyStatus[]
const pluginOptions: TaskPluginOption[] = [
  {
    key: 'relay-x',
    name: 'Relay X',
    models: ['model-a'],
    provider: true,
    relayPaths: ['/v1/responses', '/v1/messages'],
  },
]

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

function channel(
  type: number,
  setting = '',
  id = 9,
  keyEntryRevision = 0,
  multiKey = false
) {
  return channelSchema.parse({
    id,
    name: `Test channel ${id}`,
    type,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'model-a',
    setting,
    channel_info: {
      key_entry_revision: keyEntryRevision,
      is_multi_key: multiKey,
      multi_key_size: multiKey ? 1 : 0,
    },
  })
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
      return { data: { success: true, data: pluginOptions } }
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

async function endpointOptions() {
  const user = userEvent.setup()
  if (!screen.queryByRole('combobox', { name: 'Endpoint Type' })) {
    await user.click(await screen.findByRole('button', { name: 'Settings' }))
  }
  await user.click(
    await screen.findByRole('combobox', { name: 'Endpoint Type' })
  )
  return within(await screen.findByRole('listbox'))
    .getAllByRole('option')
    .map((option) => option.textContent)
}

async function probeDefaultModel(user: ReturnType<typeof userEvent.setup>) {
  // Single-Key diagnostics wait for the allocation snapshot before dispatch.
  const testAll = await screen.findByRole('button', {
    name: 'Test all 1 models',
  })
  await waitFor(() => expect(testAll).toBeEnabled())
  await user.click(screen.getByRole('button', { name: 'Test Connection' }))
}

test('channel-test success shows the captured upstream status and sanitized response details', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
    upstream_status: 200,
    response_body: '{"result":"safe"}',
    response_body_truncated: false,
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  expect(await screen.findByText('HTTP 200')).toBeVisible()
  expect(screen.getByLabelText('Upstream HTTP status: 200')).toBeVisible()
  // The result cell itself carries the response text and opens the details.
  const resultCell = await screen.findByTestId('channel-test-result-model-a')
  expect(resultCell).toHaveTextContent('{"result":"safe"}')
  expect(screen.queryByRole('button', { name: 'Details' })).toBeNull()
  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(within(details).getByText('Model')).toBeVisible()
  expect(within(details).getByText('Result')).toBeVisible()
  expect(within(details).getByText('Upstream HTTP status')).toBeVisible()
  expect(within(details).getByText('Sanitized response body')).toBeVisible()
  expect(within(details).getByRole('button', { name: 'Copy' })).toBeVisible()
  expect(await within(details).findByText('{"result":"safe"}')).toBeVisible()
})

test('channel-test callback normalizes omitted diagnostic response fields', async () => {
  const onTestComplete = vi.fn()

  await handleTestChannel(
    9,
    { testModel: 'model-a', silent: true },
    onTestComplete
  )

  expect(onTestComplete).toHaveBeenCalledWith(true, 12, undefined, undefined, {
    upstreamStatus: null,
    responseBody: '',
    responseBodyTruncated: false,
    upstreamError: null,
    keyIndex: null,
    keyName: null,
    keyFailureReasons: [],
  })
  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/test/9',
    expect.objectContaining({ params: { model: 'model-a' } })
  )
})

test('channel-test callback keeps the R64 upstream error without re-deriving it', async () => {
  const onTestComplete = vi.fn()
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    time: 0.012,
    upstream_status: 400,
    response_body: '',
    response_body_truncated: false,
    upstream_error: {
      status: 400,
      code: 'invalid_request_error',
      type: 'invalid_request_error',
      message: 'model is not supported',
      body: '{"error":{"message":"model is not supported"}}',
    },
  }

  await handleTestChannel(
    9,
    { testModel: 'model-a', silent: true },
    onTestComplete
  )

  expect(onTestComplete).toHaveBeenCalledWith(
    false,
    12,
    'Request failed',
    'bad_response_status_code',
    {
      upstreamStatus: 400,
      responseBody: '',
      responseBodyTruncated: false,
      upstreamError: {
        status: 400,
        code: 'invalid_request_error',
        type: 'invalid_request_error',
        message: 'model is not supported',
        body: '{"error":{"message":"model is not supported"}}',
      },
      keyIndex: null,
      keyName: null,
      keyFailureReasons: [],
    }
  )
})

test('channel-test callback drops an unusable upstream error instead of inventing a status', async () => {
  const onTestComplete = vi.fn()
  testResponse = {
    success: false,
    message: 'Request failed',
    time: 0.012,
    upstream_error: { status: 999, code: 42 as unknown as string },
  }

  await handleTestChannel(
    9,
    { testModel: 'model-a', silent: true },
    onTestComplete
  )

  expect(onTestComplete).toHaveBeenCalledWith(
    false,
    12,
    'Request failed',
    undefined,
    {
      upstreamStatus: null,
      responseBody: '',
      responseBodyTruncated: false,
      upstreamError: null,
      keyIndex: null,
      keyName: null,
      keyFailureReasons: [],
    }
  )
})

test('channel-test callback mirrors the R64 4 KiB body bound instead of rendering an unbounded block', async () => {
  const onTestComplete = vi.fn()
  testResponse = {
    success: false,
    message: 'Request failed',
    time: 0.012,
    upstream_error: {
      status: 502,
      code: 'upstream_invalid_response',
      body: `${'x'.repeat(4096)}overflow`,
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
  expect(new TextEncoder().encode(diagnostic?.upstreamError?.body).length).toBe(
    4096
  )
})

test('channel-test failure shows upstream status and a bounded truncated response', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    upstream_status: 429,
    response_body: 'safe-response-'.repeat(1500),
    response_body_truncated: true,
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  expect(await screen.findByText('HTTP 429')).toBeVisible()
  expect(screen.getByLabelText('Upstream HTTP status: 429')).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  const responseText = details.querySelector('pre code')?.textContent ?? ''
  expect(responseText.length).toBeLessThanOrEqual(16 * 1024)
  expect(within(details).getByRole('status')).toHaveTextContent(
    'Response details were truncated'
  )
})

test('channel-test result stays a single line and opens details from the cell', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    upstream_status: 400,
    response_body: 'first line of the upstream body\nsecond line',
    response_body_truncated: false,
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  const resultCell = await screen.findByTestId('channel-test-result-model-a')
  // One printed line only: the newline-joined body must not wrap the row.
  expect(resultCell).toHaveTextContent(/^first line of the upstream body$/)
  expect(resultCell).toHaveClass('truncate')
  expect(screen.queryByRole('button', { name: 'Details' })).toBeNull()

  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  expect(
    await screen.findByRole('dialog', { name: 'Response details' })
  ).toBeVisible()
})

test('channel-test result cell is keyboard reachable and Enter opens the details', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
    upstream_status: 200,
    response_body: 'keyboard response body',
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  await screen.findByTestId('channel-test-result-model-a')
  const openDetails = screen.getByRole('button', {
    name: 'Response details: model-a',
  })
  openDetails.focus()
  expect(openDetails).toHaveFocus()
  await user.keyboard('{Enter}')
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(details).toBeVisible()
  expect(
    within(details).getByText('keyboard response body', { selector: 'code' })
  ).toBeVisible()
})

test('channel-test result cell is reachable by Tab and activates with Enter and Space', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
    upstream_status: 200,
    response_body: 'tab response body',
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  const openDetails = await screen.findByRole('button', {
    name: 'Response details: model-a',
  })
  // jsdom's tab simulation skips an absolutely positioned overlay, so the
  // traversal itself is proved in the real browser
  // (e2e channel-test-result-cell). Here the cell must still expose the native
  // contract Tab depends on: a real enabled button that is focusable, enabled,
  // and not hidden from the accessibility tree.
  expect(openDetails.tagName).toBe('BUTTON')
  expect(openDetails).toHaveAttribute('type', 'button')
  expect(openDetails.tabIndex).toBe(0)
  expect(openDetails).toBeEnabled()
  expect(openDetails).toHaveAttribute('aria-haspopup', 'dialog')
  expect(openDetails.closest('[inert]')).toBeNull()
  expect(openDetails.closest('[aria-hidden="true"]')).toBeNull()
  const row = screen.getByRole('row', { name: /model-a/ })
  expect(
    within(row).getAllByRole('button', { name: 'Response details: model-a' })
  ).toHaveLength(1)

  openDetails.focus()
  expect(openDetails).toHaveFocus()
  await user.keyboard('{Enter}')
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(
    within(details).getByText('tab response body', { selector: 'code' })
  ).toBeVisible()

  // Space is the other native activation key. Escape is not used here: in this
  // nesting it also closes the parent test dialog. The sheet close re-renders
  // the row, so the overlay button is re-queried instead of reusing a stale
  // node reference.
  await user.click(within(details).getByRole('button', { name: 'Close' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Response details' })
    ).toBeNull()
  )
  const reopenedCell = await screen.findByRole('button', {
    name: 'Response details: model-a',
  })
  reopenedCell.focus()
  expect(reopenedCell).toHaveFocus()
  await user.keyboard(' ')
  expect(
    await screen.findByRole('dialog', { name: 'Response details' })
  ).toBeVisible()
})

test('channel-test failures print the upstream error text in the result column', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    // R64 evidence alone: no legacy `upstream_status`/`response_body` fields.
    upstream_error: {
      status: 400,
      code: 'model_not_found',
      type: 'invalid_request_error',
      message: 'model is not supported',
      body: '{"error":{"message":"model is not supported"}}',
    },
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  expect(await screen.findByText('HTTP 400')).toBeVisible()
  expect(screen.getByLabelText('Upstream HTTP status: 400')).toBeVisible()
  const resultCell = await screen.findByTestId('channel-test-result-model-a')
  expect(resultCell).toHaveTextContent('model is not supported')

  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(within(details).getByText('Upstream error')).toBeVisible()
  expect(within(details).getByText('Error code')).toBeVisible()
  expect(within(details).getByText('model_not_found')).toBeVisible()
  expect(within(details).getByText('invalid_request_error')).toBeVisible()
  expect(within(details).getByText('model is not supported')).toBeVisible()
  // The 4 KiB R64 body excerpt is the response body when no capture exists.
  expect(
    within(details).getByText('{"error":{"message":"model is not supported"}}')
  ).toBeVisible()
  // With no legacy capture the excerpt is the primary body, so the separate
  // upstream-error-body block must not repeat it.
  expect(
    details.querySelector('[data-testid="channel-test-upstream-error-body"]')
  ).toBeNull()
})

test('channel-test details keep both sanitized bodies when the capture and the R64 excerpt differ', async () => {
  const user = userEvent.setup()
  // Real path: the 16 KiB capture sanitizes provider JSON by credential key and
  // keeps its own 16 KiB bound, while the R64 capture re-sanitizes the full body
  // with a different sanitizer and a 4 KiB bound, so the same failure can carry
  // two non-empty, different excerpts. Neither may be swallowed.
  const capturedBody = '{"error":{"message":"capture body"}}'
  const upstreamErrorBody =
    '{"error":{"message":"r64 body","code":"model_not_found"}}'
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    upstream_status: 400,
    response_body: capturedBody,
    response_body_truncated: false,
    upstream_error: {
      status: 400,
      code: 'model_not_found',
      message: 'r64 body',
      body: upstreamErrorBody,
    },
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  await user.click(
    await screen.findByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  const captured = within(details).getByTestId('channel-test-response-body')
  const excerpt = within(details).getByTestId(
    'channel-test-upstream-error-body'
  )
  expect(captured).toHaveTextContent(capturedBody)
  expect(captured).not.toHaveTextContent('r64 body')
  expect(excerpt).toHaveTextContent(upstreamErrorBody)
  expect(within(details).getByText('Upstream error body')).toBeVisible()
  expect(
    within(details).getByRole('button', { name: 'Copy upstream error body' })
  ).toBeVisible()
  expect(within(details).getByRole('button', { name: 'Copy' })).toBeVisible()
})

test('channel-test details never repeat an identical capture and R64 excerpt', async () => {
  const user = userEvent.setup()
  const sameBody = '{"error":{"message":"identical body"}}'
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    upstream_status: 400,
    response_body: sameBody,
    response_body_truncated: false,
    upstream_error: {
      status: 400,
      code: 'model_not_found',
      message: 'identical body',
      body: sameBody,
    },
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  await user.click(
    await screen.findByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(
    within(details).getByTestId('channel-test-response-body')
  ).toHaveTextContent(sameBody)
  expect(
    details.querySelector('[data-testid="channel-test-upstream-error-body"]')
  ).toBeNull()
  expect(within(details).getAllByText(sameBody)).toHaveLength(1)
})

test('channel-test details keep the legacy 16 KiB capture before the R64 excerpt', async () => {
  const user = userEvent.setup()
  // A 16 KiB capture is still the primary body: the R64 excerpt must not
  // replace it or shorten it back to 4 KiB.
  const longBody = 'capture-'.repeat(2048)
  testResponse = {
    success: false,
    message: 'Request failed',
    error_code: 'bad_response_status_code',
    upstream_status: 502,
    response_body: longBody,
    response_body_truncated: true,
    upstream_error: {
      status: 502,
      code: 'upstream_invalid_response',
      message: 'bad gateway',
      body: '{"error":{"message":"short r64 excerpt"}}',
    },
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  await user.click(
    await screen.findByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  const captured = within(details).getByTestId('channel-test-response-body')
  expect(new TextEncoder().encode(captured.textContent ?? '').length).toBe(
    new TextEncoder().encode(longBody).length
  )
  expect(captured).not.toHaveTextContent('short r64 excerpt')
  expect(
    within(details).getByTestId('channel-test-upstream-error-body')
  ).toHaveTextContent('short r64 excerpt')
  expect(within(details).getByRole('status')).toHaveTextContent(
    'Response details were truncated'
  )
})

test('channel-test legacy failures keep their full explanation in response details', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message:
      'Provider rejected the request\nThe selected model is unavailable on this allocation',
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  expect(await screen.findByText('Provider rejected the request')).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(
    within(details).getByText(
      /The selected model is unavailable on this allocation/
    )
  ).toHaveTextContent(
    'Provider rejected the request The selected model is unavailable on this allocation'
  )
})

test('channel-test local failures show no invented upstream status or response body', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: false,
    message: 'Local admission failed',
    error_code: 'channel_capacity_unavailable',
  }
  render(<DialogHarness channel={channel(1)} />)

  await probeDefaultModel(user)
  expect(await screen.findByText('No upstream response')).toBeVisible()
  expect(screen.queryByText(/^HTTP \d{3}$/)).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(within(details).getByText('Response body is empty')).toBeVisible()
  expect(within(details).queryByRole('button', { name: 'Copy' })).toBeNull()
})

test('channel and Key identity changes clear earlier diagnostic details', async () => {
  const user = userEvent.setup()
  testResponse = {
    success: true,
    message: '',
    time: 0.012,
    upstream_status: 200,
    response_body: 'old-channel-detail',
    response_body_truncated: false,
  }
  const view = render(<DialogHarness channel={channel(1, '', 9, 1)} />)

  await probeDefaultModel(user)
  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const firstDetails = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(
    within(firstDetails).getByText('old-channel-detail', { selector: 'code' })
  ).toBeVisible()

  view.rerender(<DialogHarness channel={channel(1, '', 10, 1)} />)
  await waitFor(() =>
    expect(screen.queryAllByText('old-channel-detail')).toHaveLength(0)
  )
  testResponse = {
    ...testResponse,
    response_body: 'old-key-detail',
  }
  await probeDefaultModel(user)
  await user.click(
    screen.getByRole('button', { name: 'Response details: model-a' })
  )
  const secondDetails = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(
    within(secondDetails).getByText('old-key-detail', { selector: 'code' })
  ).toBeVisible()

  view.rerender(<DialogHarness channel={channel(1, '', 10, 2)} />)
  await waitFor(() =>
    expect(screen.queryAllByText('old-key-detail')).toHaveLength(0)
  )
})

test('selecting a stable Key sends only its optional diagnostic parameters', async () => {
  const user = userEvent.setup()
  render(<DialogHarness channel={channel(1, '', 9, 1, true)} />)

  const testedKey = await screen.findByRole('combobox', { name: 'Tested key' })
  await user.click(testedKey)
  await user.click(
    await screen.findByRole('option', { name: '1 · - · Enabled' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Test Connection' })
  )

  await vi.waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/channel/test/9',
      expect.objectContaining({
        params: {
          model: 'model-a',
          stream: true,
          key_index: 0,
          key_entry_id: '101',
          expected_rev: 1,
        },
      })
    )
  )
})

test('users without channel test permission do not receive the diagnostic dialog', async () => {
  const auth = useAuthStore.getState().auth
  useAuthStore.setState({
    auth: {
      ...auth,
      user: { id: 2, username: 'viewer', role: ROLE.USER },
    },
  })
  render(<DialogHarness channel={channel(1)} />)

  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(api.get).not.toHaveBeenCalledWith(
    '/api/channel/test/9',
    expect.anything()
  )
})

test('a plugin channel offers only the endpoints its plugin relays', async () => {
  render(
    <DialogHarness channel={channel(61, '{"task_plugin_key":"relay-x"}')} />
  )

  await vi.waitFor(() =>
    expect(api.get).toHaveBeenCalledWith('/api/task_plugin_options')
  )
  expect(await endpointOptions()).toEqual([
    'Auto detect (default)',
    'OpenAI Responses (/v1/responses)',
    'Anthropic (/v1/messages)',
  ])
})

test.each(['', '{}', '{"supported_endpoints":[]}'])(
  'a built-in channel without declared upstreams offers every legacy endpoint (%s)',
  async (setting) => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channel(1, setting)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )

    const options = await endpointOptions()
    expect(options).toEqual([
      'Auto detect (default)',
      'OpenAI (/v1/chat/completions)',
      'OpenAI Responses (/v1/responses)',
      'OpenAI Response Compaction (/v1/responses/compact)',
      'Anthropic (/v1/messages)',
      'Gemini (/v1beta/models/{model}:generateContent)',
      'Jina Rerank (/v1/rerank)',
      'Image Generation (/v1/images/generations)',
      'Embeddings (/v1/embeddings)',
    ])
    expect(api.get).not.toHaveBeenCalledWith('/api/task_plugin_options')
  }
)

test('Auto on a Responses-only channel leaves endpoint resolution to the server', async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channel(1, '{"supported_endpoints":["responses"]}')}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'Settings' }))
  const endpoint = await screen.findByRole('combobox', {
    name: 'Endpoint Type',
  })
  expect(endpoint).toHaveValue('Auto detect (default)')
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Test Connection' }))
  await vi.waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/channel/test/9',
      expect.objectContaining({ params: { model: 'model-a', stream: true } })
    )
  )
  const options = await endpointOptions()
  expect(options).toContain('OpenAI Responses (/v1/responses)')
  expect(options).toContain('Gemini (/v1beta/models/{model}:generateContent)')
})

test('a Chat-only channel converts Responses but cannot serve compaction', async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1, '{"supported_endpoints":["chat"]}')} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const options = await endpointOptions()
  expect(options).toContain('Auto detect (default)')
  expect(options).toContain('OpenAI (/v1/chat/completions)')
  expect(options).toContain('Embeddings (/v1/embeddings)')
  expect(options).toContain('OpenAI Responses (/v1/responses)')
  expect(options).not.toContain(
    'OpenAI Response Compaction (/v1/responses/compact)'
  )
})

test.each([
  { endpoints: ['gemini'], responses: true, compact: false, gemini: true },
  { endpoints: ['messages'], responses: true, compact: false, gemini: true },
  {
    endpoints: ['chat', 'messages'],
    responses: true,
    compact: false,
    gemini: true,
  },
  {
    endpoints: ['responses', 'messages'],
    responses: true,
    compact: true,
    gemini: true,
  },
  {
    endpoints: ['chat', 'responses', 'messages'],
    responses: true,
    compact: true,
    gemini: true,
  },
])(
  'Messages capabilities $endpoints offer only supported diagnostic client protocols',
  async ({ endpoints, responses, compact, gemini }) => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channel(
              1,
              JSON.stringify({ supported_endpoints: endpoints })
            )}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )

    const options = await endpointOptions()
    expect(options).toContain('OpenAI (/v1/chat/completions)')
    expect(options).toContain('Anthropic (/v1/messages)')
    expect(options.includes('OpenAI Responses (/v1/responses)')).toBe(responses)
    expect(
      options.includes('OpenAI Response Compaction (/v1/responses/compact)')
    ).toBe(compact)
    expect(
      options.includes('Gemini (/v1beta/models/{model}:generateContent)')
    ).toBe(gemini)
  }
)

test.each([
  [
    'OpenAI Response Compaction (/v1/responses/compact)',
    'openai-response-compact',
  ],
  ['Embeddings (/v1/embeddings)', 'embeddings'],
  ['Image Generation (/v1/images/generations)', 'image-generation'],
  ['Jina Rerank (/v1/rerank)', 'jina-rerank'],
])(
  'the %s endpoint forbids streaming even when it defaults on',
  async (label, endpoint) => {
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channel(1)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await user.click(await screen.findByRole('button', { name: 'Settings' }))
    const stream = await screen.findByRole('switch', { name: 'Stream Mode' })
    expect(stream).toBeChecked()

    await user.click(screen.getByRole('combobox', { name: 'Endpoint Type' }))
    await user.click(await screen.findByRole('option', { name: label }))

    expect(stream).not.toBeChecked()
    expect(stream).toHaveAttribute('aria-disabled', 'true')
    await user.click(stream)
    expect(stream).not.toBeChecked()
    fireEvent.keyDown(stream, { key: ' ' })
    fireEvent.keyUp(stream, { key: ' ' })
    expect(stream).not.toBeChecked()
    fireEvent.keyDown(stream, { key: 'Enter' })
    fireEvent.keyUp(stream, { key: 'Enter' })
    expect(stream).not.toBeChecked()
    expect(api.get).not.toHaveBeenCalled()
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'Test Connection' }))
    await vi.waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        '/api/channel/test/9',
        expect.objectContaining({
          params: { model: 'model-a', endpoint_type: endpoint },
        })
      )
    )
  }
)

test('only the model list scrolls while test controls and the footer stay outside it', async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const dialog = await screen.findByRole('dialog')
  const region = within(dialog).getByRole('region', { name: 'Channel models' })
  const scroller = region.querySelector('.overflow-auto') as HTMLElement
  const footer = dialog.querySelector(
    '[data-slot="dialog-footer"]'
  ) as HTMLElement

  expect(dialog).toHaveClass(
    'overflow-hidden',
    '[&>div.overscroll-contain]:overflow-hidden'
  )
  expect(scroller).toHaveClass('min-h-0', 'flex-1')
  expect(dialog.querySelectorAll('.overflow-auto')).toHaveLength(1)
  expect(scroller).toContainElement(within(region).getByRole('table'))
  expect(region.querySelector('[data-slot="table-container"]')).toBeNull()
  expect(dialog).toHaveClass('[&>div.overscroll-contain]:flex-1')
  expect(scroller).not.toContainElement(
    within(dialog).getByRole('button', { name: 'Settings' })
  )
  expect(
    screen.queryByRole('combobox', { name: 'Endpoint Type' })
  ).not.toBeInTheDocument()
  expect(footer).toHaveClass('flex-shrink-0')
  expect(within(footer).getByRole('button', { name: 'Close' })).toBeVisible()
})

test('the split header keeps pinned actions above the scrolling cells on the dialog surface', async () => {
  render(<DialogHarness channel={channel(1)} />)

  const region = await screen.findByRole('region', { name: 'Channel models' })
  // Model rows re-render once the allocation snapshot loads; query the cell
  // after that so the assertion never holds a replaced, detached button.
  const testAll = await screen.findByRole('button', {
    name: 'Test all 1 models',
  })
  await waitFor(() => expect(testAll).toBeEnabled())
  await waitFor(() =>
    expect(
      within(region)
        .getByRole('button', { name: 'Test Connection' })
        .closest('td')
    ).toHaveClass('sticky', 'right-0', 'z-10', 'bg-popover')
  )
  const actionsHeader = within(region).getByRole('columnheader', {
    name: 'Actions',
  })
  const header = actionsHeader.closest('thead')

  expect(header).toHaveClass(
    'sticky',
    'top-0',
    'z-20',
    'bg-(--table-header-bg)',
    '[--table-header-bg:var(--popover)]',
    '[--table-header-hover:var(--popover)]'
  )
  for (const name of ['Model', 'Status', 'Result']) {
    expect(header).toContainElement(
      within(region).getByRole('columnheader', { name })
    )
  }
  expect(actionsHeader).toHaveClass(
    'sticky',
    'right-0',
    '[background-color:var(--table-header-bg,var(--table-header))]'
  )
  expect(actionsHeader.closest('tr')).toHaveClass(
    'hover:[background-color:var(--table-header-hover)]'
  )
})

test('a short viewport keeps secondary settings out of the model list and footer', async () => {
  vi.stubGlobal('innerWidth', 360)
  vi.stubGlobal('innerHeight', 400)
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const dialog = await screen.findByRole('dialog')
  const region = within(dialog).getByRole('region', { name: 'Channel models' })
  const footer = dialog.querySelector(
    '[data-slot="dialog-footer"]'
  ) as HTMLElement
  // jsdom covers the compact interaction/layout contract, not pixel geometry.
  expect(dialog).toHaveClass('h-[min(90dvh,var(--dialog-available-height))]')
  expect(within(dialog).getByPlaceholderText('Filter models...')).toBeVisible()
  expect(region.querySelector('table')).not.toBeNull()
  await user.click(within(dialog).getByRole('button', { name: 'Settings' }))
  const endpoint = await screen.findByRole('combobox', {
    name: 'Endpoint Type',
  })
  expect(dialog).not.toContainElement(endpoint)
  expect(screen.getByRole('switch', { name: 'Stream Mode' })).toBeChecked()
  await user.keyboard('{Escape}')
  await user.click(within(footer).getByRole('button', { name: 'Close' }))
  expect(within(footer).getByRole('button', { name: 'Close' })).toBeVisible()
  expect(api.get).not.toHaveBeenCalled()
})

test.each([false, true])(
  'a Messages-only channel submits HTTP Responses with streaming=%s',
  async (stream) => {
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channel(1, '{"supported_endpoints":["messages"]}')}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )

    await user.click(await screen.findByRole('button', { name: 'Settings' }))
    await user.click(
      await screen.findByRole('combobox', { name: 'Endpoint Type' })
    )
    await user.click(
      await screen.findByRole('option', {
        name: 'OpenAI Responses (/v1/responses)',
      })
    )
    const streamSwitch = screen.getByRole('switch', { name: 'Stream Mode' })
    expect(streamSwitch).toBeEnabled()
    expect(streamSwitch).toBeChecked()
    if (!stream) {
      await user.click(streamSwitch)
      expect(streamSwitch).not.toBeChecked()
    }
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'Test Connection' }))
    await vi.waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        '/api/channel/test/9',
        expect.objectContaining({
          params: {
            model: 'model-a',
            endpoint_type: 'openai-response',
            ...(stream ? { stream: true } : {}),
          },
        })
      )
    )
  }
)
