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
import { useEffect, useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { Button } from '@/components/ui/button'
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

function OpenDialog(props: { channel: Channel; reopen?: boolean }) {
  const { setCurrentRow } = useChannels()
  const [open, setOpen] = useState(true)
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return (
    <>
      {props.reopen && !open && (
        <Button onClick={() => setOpen(true)}>Reopen test dialog</Button>
      )}
      <ChannelTestDialog
        open={open}
        onOpenChange={(nextOpen) => {
          if (props.reopen) setOpen(nextOpen)
        }}
      />
    </>
  )
}

function DialogHarness(props: { channel: Channel; reopen?: boolean }) {
  return (
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <OpenDialog channel={props.channel} reopen={props.reopen} />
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

test.each([
  { name: 'prefilled', value: undefined, count: 2 },
  { name: 'empty', value: '', count: 0 },
  { name: 'whitespace-only', value: ' \n\t ', count: 4 },
  { name: 'unchanged after trimming', value: ' \n hi \t ', count: 8 },
])(
  'a $name test prompt preserves the default diagnostic query',
  async ({ value, count }) => {
    const user = userEvent.setup()
    render(<DialogHarness channel={channel(1)} />)
    const prompt = await screen.findByRole('textbox', { name: 'Test prompt' })
    expect(prompt).toHaveValue('hi')
    if (value !== undefined) fireEvent.change(prompt, { target: { value } })
    expect(
      screen.getByText(`${count}/4000 characters`, { exact: false })
    ).toBeVisible()

    await probeDefaultModel(user)

    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        '/api/channel/test/9',
        expect.objectContaining({ params: { model: 'model-a', stream: true } })
      )
    )
  }
)

test('an edited test prompt is trimmed in the diagnostic query', async () => {
  const user = userEvent.setup()
  render(<DialogHarness channel={channel(1)} />)
  fireEvent.change(
    await screen.findByRole('textbox', { name: 'Test prompt' }),
    {
      target: { value: ' \n Reply with "OK"\n测试 👋 + & = # ? \t ' },
    }
  )

  await probeDefaultModel(user)

  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/channel/test/9',
      expect.objectContaining({
        params: {
          model: 'model-a',
          stream: true,
          prompt: 'Reply with "OK"\n测试 👋 + & = # ?',
        },
      })
    )
  )
})

test.each([
  { name: 'at the limit', overflow: '' },
  { name: 'over the limit', overflow: '🚀' },
])(
  'test prompts $name keep 4000 Unicode code points without splitting astral characters',
  async ({ overflow }) => {
    const user = userEvent.setup()
    const boundary = `${'a'.repeat(3999)}😀`
    render(<DialogHarness channel={channel(1)} />)
    const prompt = await screen.findByRole('textbox', { name: 'Test prompt' })
    fireEvent.change(prompt, { target: { value: boundary + overflow } })
    expect(prompt).toHaveValue(boundary)
    expect(
      screen.getByText('4000/4000 characters', { exact: false })
    ).toBeVisible()

    await probeDefaultModel(user)

    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        '/api/channel/test/9',
        expect.objectContaining({
          params: { model: 'model-a', stream: true, prompt: boundary },
        })
      )
    )
  }
)

test('batch model tests send the trimmed custom prompt for every model', async () => {
  const user = userEvent.setup()
  render(
    <DialogHarness channel={{ ...channel(1), models: 'model-a,model-b' }} />
  )
  fireEvent.change(
    await screen.findByRole('textbox', { name: 'Test prompt' }),
    {
      target: { value: ' \n Batch instruction \t ' },
    }
  )
  const testAll = await screen.findByRole('button', {
    name: 'Test all 2 models',
  })
  await waitFor(() => expect(testAll).toBeEnabled())
  await user.click(testAll)

  await waitFor(() => {
    for (const model of ['model-a', 'model-b']) {
      expect(api.get).toHaveBeenCalledWith(
        '/api/channel/test/9',
        expect.objectContaining({
          params: { model, stream: true, prompt: 'Batch instruction' },
        })
      )
    }
  })
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Test all 2 models' })
    ).toBeEnabled()
  )
  expect(api.get).toHaveBeenCalledTimes(2)
})

test('reopening or changing the channel resets the test prompt to hi', async () => {
  const user = userEvent.setup()
  const firstChannel = channel(1)
  const view = render(<DialogHarness channel={firstChannel} reopen />)
  fireEvent.change(
    await screen.findByRole('textbox', { name: 'Test prompt' }),
    {
      target: { value: 'Previous prompt' },
    }
  )
  const footer = screen
    .getByRole('dialog')
    .querySelector('[data-slot="dialog-footer"]')
  if (!(footer instanceof HTMLElement)) throw new Error('Missing dialog footer')
  await user.click(within(footer).getByRole('button', { name: 'Close' }))
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Reopen test dialog' }))
  expect(
    await screen.findByRole('textbox', { name: 'Test prompt' })
  ).toHaveValue('hi')
  await probeDefaultModel(user)
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/channel/test/9',
      expect.objectContaining({ params: { model: 'model-a', stream: true } })
    )
  )

  fireEvent.change(screen.getByRole('textbox', { name: 'Test prompt' }), {
    target: { value: 'Another channel prompt' },
  })
  view.rerender(<DialogHarness channel={channel(1, '', 10)} reopen />)
  await waitFor(() =>
    expect(screen.getByRole('textbox', { name: 'Test prompt' })).toHaveValue(
      'hi'
    )
  )
  await probeDefaultModel(user)
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/channel/test/10',
      expect.objectContaining({ params: { model: 'model-a', stream: true } })
    )
  )
})

test('effective prompt changes clear diagnostics without clearing equivalent defaults', async () => {
  const user = userEvent.setup()
  testResponse = { ...testResponse, upstream_status: 200 }
  render(<DialogHarness channel={channel(1)} />)
  await probeDefaultModel(user)
  expect(await screen.findByText('HTTP 200')).toBeVisible()
  const prompt = screen.getByRole('textbox', { name: 'Test prompt' })

  for (const value of [' \n hi ', ' \n ']) {
    fireEvent.change(prompt, { target: { value } })
    expect(screen.getByText('HTTP 200')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Details' })).toBeVisible()
  }
  fireEvent.change(prompt, { target: { value: 'New instruction' } })
  expect(screen.queryByText('HTTP 200')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Details' })
  ).not.toBeInTheDocument()
  expect(screen.getByText('Not tested')).toBeVisible()

  fireEvent.change(prompt, { target: { value: 'hi' } })
  expect(screen.queryByText('HTTP 200')).not.toBeInTheDocument()
  expect(screen.getByText('Not tested')).toBeVisible()
  expect(api.get).toHaveBeenCalledTimes(1)
})

test.each(['Test Connection', 'Test all 1 models'])(
  'the prompt stays disabled while %s has an unresolved API request',
  async (buttonName) => {
    const user = userEvent.setup()
    let finish!: (response: { data: ChannelTestResponse }) => void
    const pending = new Promise<{ data: ChannelTestResponse }>((resolve) => {
      finish = resolve
    })
    vi.mocked(api.get).mockReturnValueOnce(pending)
    render(<DialogHarness channel={channel(1)} />)
    const prompt = await screen.findByRole('textbox', { name: 'Test prompt' })
    fireEvent.change(prompt, { target: { value: 'In-flight instruction' } })
    const testAll = await screen.findByRole('button', {
      name: 'Test all 1 models',
    })
    await waitFor(() => expect(testAll).toBeEnabled())
    await user.click(screen.getByRole('button', { name: buttonName }))
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        '/api/channel/test/9',
        expect.objectContaining({
          params: {
            model: 'model-a',
            stream: true,
            prompt: 'In-flight instruction',
          },
        })
      )
    )
    expect(prompt).toBeDisabled()
    await user.type(prompt, 'ignored')
    expect(prompt).toHaveValue('In-flight instruction')

    await act(async () => {
      finish({ data: testResponse })
      await pending
    })
    await waitFor(() => expect(prompt).toBeEnabled())
    expect(screen.getByText('Success')).toBeVisible()
  }
)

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
  await user.click(await screen.findByRole('button', { name: 'Details' }))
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
  })
  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/test/9',
    expect.objectContaining({ params: { model: 'model-a' } })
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
  await user.click(await screen.findByRole('button', { name: 'Details' }))
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  const responseText = details.querySelector('pre code')?.textContent ?? ''
  expect(responseText.length).toBeLessThanOrEqual(16 * 1024)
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
  await user.click(await screen.findByRole('button', { name: 'Details' }))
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
  await user.click(await screen.findByRole('button', { name: 'Details' }))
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
  await user.click(await screen.findByRole('button', { name: 'Details' }))
  expect(await screen.findByText('old-channel-detail')).toBeVisible()

  view.rerender(<DialogHarness channel={channel(1, '', 10, 1)} />)
  await waitFor(() =>
    expect(screen.queryByText('old-channel-detail')).not.toBeInTheDocument()
  )
  testResponse = {
    ...testResponse,
    response_body: 'old-key-detail',
  }
  await probeDefaultModel(user)
  await user.click(await screen.findByRole('button', { name: 'Details' }))
  expect(await screen.findByText('old-key-detail')).toBeVisible()

  view.rerender(<DialogHarness channel={channel(1, '', 10, 2)} />)
  await waitFor(() =>
    expect(screen.queryByText('old-key-detail')).not.toBeInTheDocument()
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
  expect(options).not.toContain(
    'Gemini (/v1beta/models/{model}:generateContent)'
  )
})

test('a Chat-only channel does not offer explicit Responses overrides', async () => {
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
  expect(options).not.toContain('OpenAI Responses (/v1/responses)')
  expect(options).not.toContain(
    'OpenAI Response Compaction (/v1/responses/compact)'
  )
})

test.each([
  { endpoints: ['messages'], responses: true, compact: false, gemini: false },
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
    gemini: false,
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
  const prompt = within(dialog).getByRole('textbox', { name: 'Test prompt' })
  expect(prompt).toHaveClass(
    'field-sizing-fixed',
    'resize-none',
    'overflow-y-auto'
  )
  expect(scroller).not.toContainElement(prompt)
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
