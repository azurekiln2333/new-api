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
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { CCSwitchDialog } from '../cc-switch-dialog'

const IMPORT_TARGETS: {
  app: string
  label: string
  apiFormat: string
  path: string
  required?: boolean
}[] = [
  { app: 'claude', label: 'Claude Code', apiFormat: 'anthropic', path: '' },
  {
    app: 'codex',
    label: 'Codex',
    apiFormat: 'openai_responses',
    path: '/v1',
  },
  { app: 'gemini', label: 'Gemini CLI', apiFormat: 'gemini_native', path: '' },
  {
    app: 'claude-desktop',
    label: 'Claude Desktop',
    apiFormat: 'anthropic',
    path: '',
  },
  {
    app: 'agy',
    label: 'Antigravity CLI',
    apiFormat: 'gemini_native',
    path: '',
  },
  {
    app: 'grokbuild',
    label: 'Grok Build',
    apiFormat: 'openai_responses',
    path: '/v1',
  },
  {
    app: 'opencode',
    label: 'OpenCode',
    apiFormat: 'openai_chat',
    path: '/v1',
    required: true,
  },
  {
    app: 'openclaw',
    label: 'OpenClaw',
    apiFormat: 'openai_chat',
    path: '/v1',
  },
  {
    app: 'hermes',
    label: 'Hermes',
    apiFormat: 'openai_chat',
    path: '/v1',
  },
  {
    app: 'pi',
    label: 'Pi',
    apiFormat: 'openai_chat',
    path: '/v1',
    required: true,
  },
  {
    app: 'mcode',
    label: 'MiniMax Code',
    apiFormat: 'openai_chat',
    path: '/v1',
    required: true,
  },
  {
    app: 'kimi',
    label: 'Kimi',
    apiFormat: 'openai_chat',
    path: '/v1',
    required: true,
  },
  {
    app: 'dsh',
    label: 'DeepSeek Harness',
    apiFormat: 'openai_chat',
    path: '/v1',
    required: true,
  },
  {
    app: 'omp',
    label: 'OMP',
    apiFormat: 'openai_chat',
    path: '/v1',
    required: true,
  },
]

const CHAT_PRESETS = [
  { CherryStudio: 'cherrystudio://providers/import?config={cherryConfig}' },
  { 'Web chat': 'https://chat.example.test/?base={address}&key={key}' },
  { FluentRead: 'fluent://config' },
]

let queryClient: QueryClient

beforeEach(() => {
  localStorage.clear()
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  })
  queryClient.setQueryData(['status'], {})
  queryClient.setQueryData(['user-models-ccswitch'], {
    success: true,
    data: [],
  })
})

afterEach(() => {
  cleanup()
  queryClient.clear()
  localStorage.clear()
  vi.restoreAllMocks()
})

function renderDialog(models = ['gpt-5.4', 'claude-sonnet-4-6']) {
  queryClient.setQueryData(['user-models-ccswitch'], {
    success: true,
    data: models,
  })
  queryClient.setQueryData(['status'], {
    chats: CHAT_PRESETS,
    server_address: 'https://api.example.test/gateway',
  })
  render(
    <QueryClientProvider client={queryClient}>
      <CCSwitchDialog
        open
        onOpenChange={vi.fn()}
        tokenKey='test-only'
        {...{ apiKeyName: 'production key', siteName: 'New API' }}
      />
    </QueryClientProvider>
  )
}

describe('unified Key import targets', () => {
  it.each(IMPORT_TARGETS)(
    'builds the provider deeplink for $label with its native format and endpoint',
    async ({ app, label, apiFormat, path, required }) => {
      renderDialog()
      const user = userEvent.setup()
      const launch = vi.spyOn(window, 'open').mockReturnValue(null)
      const appPicker = screen.getByRole('combobox', {
        name: 'Target application',
      })
      await user.click(appPicker)
      await user.click(await screen.findByRole('option', { name: label }))

      const primaryModel = screen.getByRole('combobox', {
        name: 'Primary Model',
      })
      if (required) {
        await user.click(primaryModel)
        await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
      }
      expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue(
        'New API_production key'
      )
      await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
      expect(launch).toHaveBeenCalledOnce()
      const url = new URL(String(launch.mock.calls[0]?.[0]))
      expect(url.protocol).toBe('ccswitch:')
      expect(url.pathname).toBe('/import')
      expect(url.searchParams.get('resource')).toBe('provider')
      expect(url.searchParams.get('app')).toBe(app)
      expect(url.searchParams.get('name')).toBe('New API_production key')
      expect(url.searchParams.get('apiKey')).toBe('sk-test-only')
      expect(url.searchParams.get('apiFormat')).toBe(apiFormat)
      expect(url.searchParams.get('endpoint')).toBe(
        `https://api.example.test/gateway${path}`
      )
      expect(url.searchParams.get('homepage')).toBe(
        'https://api.example.test/gateway'
      )
      expect(url.searchParams.get('model')).toBe(required ? 'gpt-5.4' : null)
    }
  )

  it.each([
    {
      app: 'Claude Code',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
        'Gemini Native',
      ],
    },
    {
      app: 'Codex',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
      ],
    },
    { app: 'Gemini CLI', formats: ['Gemini Native'] },
    {
      app: 'Claude Desktop',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
        'Gemini Native',
      ],
    },
    { app: 'Antigravity CLI', formats: ['Gemini Native'] },
    {
      app: 'Grok Build',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
      ],
    },
    {
      app: 'OpenCode',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
        'Gemini Native',
      ],
    },
    {
      app: 'OpenClaw',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
        'Gemini Native',
      ],
    },
    {
      app: 'Hermes',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
      ],
    },
    {
      app: 'Pi',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
        'Gemini Native',
      ],
    },
    {
      app: 'MiniMax Code',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
      ],
    },
    {
      app: 'Kimi',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
        'Gemini Native',
      ],
    },
    {
      app: 'DeepSeek Harness',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
      ],
    },
    {
      app: 'OMP',
      formats: [
        'Anthropic Messages',
        'OpenAI Chat Completions',
        'OpenAI Responses',
        'Gemini Native',
      ],
    },
  ])(
    'offers exactly the supported API formats for $app',
    async ({ app, formats }) => {
      renderDialog()
      const user = userEvent.setup()
      await user.click(
        screen.getByRole('combobox', { name: 'Target application' })
      )
      await user.click(await screen.findByRole('option', { name: app }))
      await user.click(screen.getByRole('combobox', { name: 'API format' }))
      expect(
        screen.getAllByRole('option').map((option) => option.textContent)
      ).toEqual(formats)
    }
  )

  it.each([
    { format: 'OpenAI Chat Completions', value: 'openai_chat', suffix: '/v1' },
    { format: 'OpenAI Responses', value: 'openai_responses', suffix: '/v1' },
    { format: 'Gemini Native', value: 'gemini_native', suffix: '' },
  ])(
    'requires a model for Claude Desktop $format and sends that exact format/base after selection',
    async ({ format, value, suffix }) => {
      renderDialog()
      const user = userEvent.setup()
      const launch = vi.spyOn(window, 'open').mockReturnValue(null)
      await user.click(
        screen.getByRole('combobox', { name: 'Target application' })
      )
      await user.click(
        await screen.findByRole('option', { name: 'Claude Desktop' })
      )
      await user.click(screen.getByRole('combobox', { name: 'API format' }))
      await user.click(await screen.findByRole('option', { name: format }))
      await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
      expect(launch).not.toHaveBeenCalled()
      await user.click(screen.getByRole('combobox', { name: 'Primary Model' }))
      await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
      await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
      expect(launch).toHaveBeenCalledOnce()
      const url = new URL(String(launch.mock.calls[0]?.[0]))
      expect(url.searchParams.get('apiFormat')).toBe(value)
      expect(url.searchParams.get('endpoint')).toBe(
        `https://api.example.test/gateway${suffix}`
      )
      expect(url.searchParams.get('model')).toBe('gpt-5.4')
    }
  )

  it.each(IMPORT_TARGETS.filter((target) => target.required))(
    'keeps the dialog open and prevents $label import until its model is selected',
    async ({ label }) => {
      renderDialog()
      const user = userEvent.setup()
      const launch = vi.spyOn(window, 'open').mockReturnValue(null)
      await user.click(
        screen.getByRole('combobox', { name: 'Target application' })
      )
      await user.click(await screen.findByRole('option', { name: label }))
      await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
      expect(launch).not.toHaveBeenCalled()
      expect(screen.getByRole('dialog')).toBeVisible()
      await user.click(screen.getByRole('combobox', { name: 'Primary Model' }))
      await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
      await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
      expect(launch).toHaveBeenCalledOnce()
      expect(
        new URL(String(launch.mock.calls[0]?.[0])).searchParams.get('model')
      ).toBe('gpt-5.4')
    }
  )

  it.each([
    [
      'https://api.example.test/gateway/',
      'https://api.example.test/gateway/v1',
    ],
    [
      'https://api.example.test/gateway/v1/',
      'https://api.example.test/gateway/v1',
    ],
  ])(
    'normalizes %s to a single versioned endpoint',
    async (serverAddress, endpoint) => {
      renderDialog()
      await act(async () =>
        queryClient.setQueryData(['status'], { server_address: serverAddress })
      )
      const user = userEvent.setup()
      const launch = vi.spyOn(window, 'open').mockReturnValue(null)
      await user.click(
        screen.getByRole('combobox', { name: 'Target application' })
      )
      await user.click(await screen.findByRole('option', { name: 'Codex' }))
      await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
      expect(
        new URL(String(launch.mock.calls[0]?.[0])).searchParams.get('endpoint')
      ).toBe(endpoint)
    }
  )

  it('preserves an edited name across application changes and sends Claude family models only to Claude targets', async () => {
    renderDialog()
    const user = userEvent.setup()
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    const name = screen.getByRole('textbox', { name: 'Name' })
    await user.clear(name)
    await user.type(name, 'My & Claude gateway')
    await user.click(screen.getByRole('combobox', { name: 'Haiku Model' }))
    await user.click(
      await screen.findByRole('option', { name: 'claude-sonnet-4-6' })
    )
    await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
    expect(
      new URL(String(launch.mock.calls[0]?.[0])).searchParams.get('haikuModel')
    ).toBe('claude-sonnet-4-6')
    await user.click(
      screen.getByRole('combobox', { name: 'Target application' })
    )
    await user.click(await screen.findByRole('option', { name: 'Codex' }))
    expect(name).toHaveValue('My & Claude gateway')
    await user.click(screen.getByRole('button', { name: 'Open CC Switch' }))
    const codex = new URL(String(launch.mock.calls[1]?.[0]))
    expect(codex.searchParams.get('name')).toBe('My & Claude gateway')
    expect(codex.searchParams.has('haikuModel')).toBe(false)
    expect(codex.searchParams.has('sonnetModel')).toBe(false)
    expect(codex.searchParams.has('opusModel')).toBe(false)
  })

  it('opens a configured web client with the selected Key and keeps credentials out of the document', async () => {
    renderDialog()
    const user = userEvent.setup()
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    await user.click(screen.getByRole('combobox', { name: 'Import target' }))
    await user.click(await screen.findByRole('option', { name: 'Web chat' }))
    expect(document.body.innerHTML).not.toContain('sk-test-only')
    await user.click(screen.getByRole('button', { name: 'Import' }))
    expect(launch).toHaveBeenCalledWith(
      'https://chat.example.test/?base=https%3A%2F%2Fapi.example.test%2Fgateway&key=sk-test-only',
      '_blank',
      'noopener,noreferrer'
    )
  })

  it.each([
    'javascript:alert(1)',
    'data:text/html,unsafe',
    'file:///tmp/unsafe',
  ])(
    'rejects executable preset %s without launching or displaying a credential',
    async (url) => {
      renderDialog()
      await act(async () =>
        queryClient.setQueryData(['status'], { chats: [{ Unsafe: url }] })
      )
      const user = userEvent.setup()
      const launch = vi.spyOn(window, 'open').mockReturnValue(null)
      await user.click(screen.getByRole('combobox', { name: 'Import target' }))
      await user.click(await screen.findByRole('option', { name: 'Unsafe' }))
      await user.click(screen.getByRole('button', { name: 'Import' }))
      expect(launch).not.toHaveBeenCalled()
      expect(screen.getByRole('dialog')).toBeVisible()
      expect(document.body.innerHTML).not.toContain('sk-test-only')
    }
  )

  it.each([
    ['site missing', '', 'Key only', 'Key only'],
    ['Key name missing', 'Site only', '', 'Site only'],
    ['both names missing', '', '', 'New API'],
  ])(
    'uses a clean provider name when the %s',
    async (_case, siteName, apiKeyName, expected) => {
      render(
        <QueryClientProvider client={queryClient}>
          <CCSwitchDialog
            open
            onOpenChange={vi.fn()}
            tokenKey='test-only'
            {...{ apiKeyName, siteName }}
          />
        </QueryClientProvider>
      )
      expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue(
        expected
      )
    }
  )

  it('keeps the same Key draft when changing import target and resets it when the dialog is reopened', async () => {
    const user = userEvent.setup()
    queryClient.setQueryData(['status'], { chats: CHAT_PRESETS })
    queryClient.setQueryData(['user-models-ccswitch'], {
      success: true,
      data: ['gpt-5.4'],
    })
    const view = render(
      <QueryClientProvider client={queryClient}>
        <CCSwitchDialog
          open
          onOpenChange={vi.fn()}
          tokenKey='test-only'
          {...{ apiKeyName: 'Key A', siteName: 'Site' }}
        />
      </QueryClientProvider>
    )
    await user.clear(screen.getByRole('textbox', { name: 'Name' }))
    await user.type(
      screen.getByRole('textbox', { name: 'Name' }),
      'Edited provider'
    )
    await user.click(screen.getByRole('combobox', { name: 'Import target' }))
    await user.click(
      await screen.findByRole('option', { name: 'CherryStudio' })
    )
    await user.click(screen.getByRole('combobox', { name: 'Import target' }))
    await user.click(await screen.findByRole('option', { name: 'CC Switch' }))
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue(
      'Edited provider'
    )
    view.rerender(
      <QueryClientProvider client={queryClient}>
        <CCSwitchDialog
          open={false}
          onOpenChange={vi.fn()}
          tokenKey='test-only'
          {...{ apiKeyName: 'Key A', siteName: 'Site' }}
        />
      </QueryClientProvider>
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    view.rerender(
      <QueryClientProvider client={queryClient}>
        <CCSwitchDialog
          open
          onOpenChange={vi.fn()}
          tokenKey='test-only'
          {...{ apiKeyName: 'Key A', siteName: 'Site' }}
        />
      </QueryClientProvider>
    )
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue(
      'Site_Key A'
    )
  })

  it('shows configured chat clients in the import target selector and imports only after activation', async () => {
    renderDialog()
    const user = userEvent.setup()
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    const target = screen.getByRole('combobox', { name: 'Import target' })
    await user.click(target)
    await user.click(
      await screen.findByRole('option', { name: 'CherryStudio' })
    )

    expect(
      screen.queryByRole('combobox', { name: 'Target application' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('combobox', { name: 'Primary Model' })
    ).not.toBeInTheDocument()
    expect(screen.getAllByRole('combobox')).toHaveLength(1)
    expect(launch).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Import' }))
    expect(launch).toHaveBeenCalledOnce()
    expect(String(launch.mock.calls[0]?.[0])).toMatch(
      /^cherrystudio:\/\/providers\/import\?config=/
    )
    const imported = new URL(String(launch.mock.calls[0]?.[0]))
    const payload = JSON.parse(atob(imported.searchParams.get('config') ?? ''))
    expect(payload).toEqual({
      id: 'new-api',
      baseUrl: 'https://api.example.test/gateway',
      apiKey: 'sk-test-only',
    })
  })

  it('uses only the import-target selector for FluentRead and sends the normalized key on activation', async () => {
    renderDialog()
    const user = userEvent.setup()
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    const fluent = document.createElement('div')
    fluent.id = 'fluent-new-api-container'
    document.body.appendChild(fluent)
    const receive = vi.fn()
    fluent.addEventListener('fluent:prefill', receive)

    const target = screen.getByRole('combobox', { name: 'Import target' })
    await user.click(target)
    await user.click(await screen.findByRole('option', { name: 'FluentRead' }))
    expect(
      screen.queryByRole('combobox', { name: 'Target application' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Import' }))

    expect(receive).toHaveBeenCalledOnce()
    const event = receive.mock.calls[0]?.[0] as CustomEvent | undefined
    expect(event?.detail).toEqual({
      id: 'new-api',
      baseUrl: 'https://api.example.test/gateway',
      apiKey: 'sk-test-only',
    })
    expect(launch).not.toHaveBeenCalled()
    fluent.remove()
  })
})

describe('CC Switch model selection', () => {
  it.each(['Claude Code', 'Codex', 'Gemini CLI'])(
    'sorts %s model choices without changing the selected model or cached source order',
    async (app) => {
      const models = ['model-10', 'model-2', 'Alpha']
      Object.freeze(models)
      renderDialog(models)
      const user = userEvent.setup()
      await user.click(
        screen.getByRole('combobox', { name: 'Target application' })
      )
      await user.click(await screen.findByRole('option', { name: app }))
      const primary = screen.getByRole('combobox', { name: 'Primary Model' })
      await user.click(primary)
      expect(
        screen.getAllByRole('option').map((option) => option.textContent)
      ).toEqual(['Alpha', 'model-2', 'model-10'])
      await user.click(screen.getByRole('option', { name: 'model-10' }))
      expect(primary).toHaveValue('model-10')
      if (app === 'Claude Code') {
        for (const name of ['Haiku Model', 'Sonnet Model', 'Opus Model']) {
          const field = screen.getByRole('combobox', { name })
          await user.click(field)
          expect(
            screen.getAllByRole('option').map((option) => option.textContent)
          ).toEqual(['Alpha', 'model-2', 'model-10'])
          await user.keyboard('{Escape}')
        }
      }
      expect(models).toEqual(['model-10', 'model-2', 'Alpha'])
      expect(queryClient.getQueryData(['user-models-ccswitch'])).toEqual({
        success: true,
        data: models,
      })
      await act(async () => {
        queryClient.setQueryData(['user-models-ccswitch'], {
          success: true,
          data: ['zeta', 'model-10', 'model-2', 'alpha'],
        })
      })
      expect(primary).toHaveValue('model-10')
      await user.click(primary)
      await waitFor(() =>
        expect(
          screen.getAllByRole('option').map((option) => option.textContent)
        ).toEqual(['alpha', 'model-2', 'model-10', 'zeta'])
      )
    }
  )

  it.each(['Claude Code', 'Codex', 'Gemini CLI'])(
    'opens %s models outside the clipping dialog and keeps the dialog open after selection',
    async (app) => {
      renderDialog()
      const user = userEvent.setup()
      await user.click(
        screen.getByRole('combobox', { name: 'Target application' })
      )
      await user.click(await screen.findByRole('option', { name: app }))
      const input = screen.getByRole('combobox', { name: 'Primary Model' })

      await user.click(input)

      expect(input).toHaveAttribute('aria-expanded', 'true')
      const list = await screen.findByRole('listbox')
      const dialog = screen.getByRole('dialog', {
        name: 'Import configuration',
      })
      // The dialog is translated and clips overflow. Its popup must escape
      // that containing block to remain aligned and fully visible.
      expect(dialog).not.toContainElement(list)
      await user.click(screen.getByRole('option', { name: 'gpt-5.4' }))
      await waitFor(() => expect(input).toHaveValue('gpt-5.4'))
      expect(input).toHaveAttribute('aria-expanded', 'false')
      expect(dialog).toBeVisible()
    }
  )

  it('filters model names and supports keyboard selection and Escape without closing the dialog', async () => {
    renderDialog()
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('combobox', { name: 'Target application' })
    )
    await user.click(await screen.findByRole('option', { name: 'Codex' }))
    const input = screen.getByRole('combobox', { name: 'Primary Model' })
    await user.click(input)
    await user.type(input, 'sonnet')

    expect(
      screen.queryByRole('option', { name: 'gpt-5.4' })
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('option', { name: 'claude-sonnet-4-6' })
    ).toBeVisible()
    await user.keyboard('{ArrowDown}{Enter}')
    await waitFor(() => expect(input).toHaveValue('claude-sonnet-4-6'))
    await user.click(input)
    await user.keyboard('{Escape}')

    expect(input).toHaveValue('claude-sonnet-4-6')
    expect(input).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('dialog')).toBeVisible()
  })

  it('shows an empty result when no models are available and updates an open dropdown when models arrive', async () => {
    renderDialog([])
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('combobox', { name: 'Target application' })
    )
    await user.click(await screen.findByRole('option', { name: 'Codex' }))
    const input = screen.getByRole('combobox', { name: 'Primary Model' })
    await user.click(screen.getByRole('button', { name: 'Primary Model' }))

    expect(await screen.findByText('No models found')).toBeVisible()
    await act(async () => {
      queryClient.setQueryData(['user-models-ccswitch'], {
        success: true,
        data: ['gpt-5.4'],
      })
    })
    await user.click(await screen.findByRole('option', { name: 'gpt-5.4' }))
    await waitFor(() => expect(input).toHaveValue('gpt-5.4'))
  })

  it('lets users edit the provider name without opening a model dropdown', async () => {
    renderDialog()
    const user = userEvent.setup()
    const input = screen.getByRole('textbox', { name: 'Name' })

    await user.clear(input)
    await user.type(input, 'Development')

    expect(input).toHaveValue('Development')
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
  })
})
