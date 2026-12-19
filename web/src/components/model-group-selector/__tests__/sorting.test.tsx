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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import {
  ModelGroupSelector,
  ModelSelector,
} from '@/components/model-group-selector'
import { compareModelNames } from '@/lib/model-options'

// JSDOM does not implement the pointer-capture API used by the drawer.
const pointerCapture = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'setPointerCapture'
)

beforeEach(() => {
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: () => undefined,
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  if (pointerCapture) {
    Object.defineProperty(
      HTMLElement.prototype,
      'setPointerCapture',
      pointerCapture
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture')
  }
})

describe.each([
  { viewport: 'desktop', width: 1024 },
  { viewport: 'mobile', width: 390 },
])('model ordering on $viewport', ({ width }) => {
  test('switches between groups and channels and clears the explicit channel when returning', async () => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    const onChannelChange = vi.fn()
    const props = {
      models: [{ label: 'gpt-2', value: 'gpt-2' }],
      selectedModel: 'gpt-2',
      onModelChange: vi.fn(),
      groups: [{ label: 'Default', value: 'default' }],
      selectedGroup: 'default',
      onGroupChange: vi.fn(),
      channels: [{ label: 'Channel A', value: 12 }],
      onChannelChange,
    }
    const view = render(<ModelGroupSelector {...props} />)
    await user.click(screen.getByRole('combobox'))
    await user.click(screen.getByRole('button', { name: 'Channels' }))
    await user.click(screen.getByRole('button', { name: 'Channel A' }))
    expect(onChannelChange).toHaveBeenCalledWith(12)

    view.rerender(<ModelGroupSelector {...props} selectedChannel={12} />)
    await user.click(screen.getByRole('button', { name: 'Groups' }))
    expect(onChannelChange).toHaveBeenLastCalledWith(undefined)
    expect(screen.getByRole('button', { name: 'Default' })).toBeVisible()
    expect(props.onModelChange).not.toHaveBeenCalled()
  })

  test('does not expose channels when the caller has no channel navigation permission', async () => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    render(
      <ModelGroupSelector
        models={[]}
        selectedModel=''
        onModelChange={vi.fn()}
        groups={[]}
        selectedGroup=''
        onGroupChange={vi.fn()}
      />
    )
    await user.click(screen.getByRole('combobox'))
    expect(
      screen.queryByRole('button', { name: 'Channels' })
    ).not.toBeInTheDocument()
  })

  test('sorts names naturally with raw model ID ties without changing the input or saved selection', async () => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    const onModelChange = vi.fn()
    const models = [
      { label: 'gpt-10', value: 'gpt-10' },
      { label: 'gpt-2', value: 'model-2' },
      { label: 'GPT-2', value: 'model-10' },
      { label: 'claude-1', value: 'claude-1' },
    ]
    Object.freeze(models)
    render(
      <ModelGroupSelector
        models={models}
        selectedModel='gpt-10'
        onModelChange={onModelChange}
        groups={[{ label: 'Default', value: 'default' }]}
        selectedGroup='default'
        onGroupChange={vi.fn()}
      />
    )
    const trigger = screen.getByRole('combobox')

    await user.click(trigger)

    expect(
      screen.getAllByRole('option').map((item) => item.textContent)
    ).toEqual(['claude-1', 'GPT-2', 'gpt-2', 'gpt-10'])
    expect(models.map((model) => model.value)).toEqual([
      'gpt-10',
      'model-2',
      'model-10',
      'claude-1',
    ])
    expect(trigger).toHaveTextContent('gpt-10')
    expect(onModelChange).not.toHaveBeenCalled()
  })

  test('keeps filtered models in natural order and selects the requested model ID', async () => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    const onModelChange = vi.fn()
    render(
      <ModelGroupSelector
        models={[
          { label: 'gpt-10', value: 'gpt-10' },
          { label: 'claude-1', value: 'claude-1' },
          { label: 'gpt-2', value: 'gpt-2' },
        ]}
        selectedModel='gpt-10'
        onModelChange={onModelChange}
        groups={[]}
        selectedGroup=''
        onGroupChange={vi.fn()}
      />
    )
    await user.click(screen.getByRole('combobox'))

    await user.type(screen.getByPlaceholderText('Search models...'), 'gpt')

    expect(
      screen.getAllByRole('option').map((item) => item.textContent)
    ).toEqual(['gpt-2', 'gpt-10'])
    expect(onModelChange).not.toHaveBeenCalled()
    await user.click(screen.getByRole('option', { name: 'gpt-2' }))
    expect(onModelChange).toHaveBeenCalledExactlyOnceWith('gpt-2')
  })

  test('sorts options within the existing category order without changing selection or the source list', async () => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    const onModelChange = vi.fn()
    const models = [
      { label: 'gpt-10', value: 'gpt-10', category: 'Beta' },
      { label: 'gpt-2', value: 'gpt-2', category: 'Beta' },
      { label: 'claude-10', value: 'claude-10', category: 'Alpha' },
      { label: 'claude-2', value: 'claude-2', category: 'Alpha' },
    ]
    Object.freeze(models)
    render(
      <ModelSelector
        models={models}
        selectedModel='gpt-10'
        onModelChange={onModelChange}
      />
    )

    const trigger = screen.getByRole('combobox')
    await user.click(trigger)

    expect(
      screen.getAllByRole('option').map((item) => item.textContent)
    ).toEqual(['gpt-2', 'gpt-10', 'claude-2', 'claude-10'])
    expect(models.map((model) => model.value)).toEqual([
      'gpt-10',
      'gpt-2',
      'claude-10',
      'claude-2',
    ])
    expect(trigger).toHaveTextContent('gpt-10')
    expect(onModelChange).not.toHaveBeenCalled()
  })
})

test.each([
  { viewport: 'desktop', width: 1024 },
  { viewport: 'mobile', width: 375 },
])(
  'lazy channel navigation on $viewport reports only interactions and keeps independent selected labels out of candidates',
  async ({ width }) => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    const onOpen = vi.fn()
    const onClose = vi.fn()
    const onSearch = vi.fn()
    const onLoadMore = vi.fn()
    const onChannelChange = vi.fn()
    const channelOptions = {
      channels: [],
      isPending: false,
      onRetry: vi.fn(),
      onOpen,
      onClose,
      search: '',
      onSearch,
      hasNextPage: true,
      isFetchingNextPage: false,
      onLoadMore,
      selectedChannelLabel: 'Selected outside search',
    }
    const props = {
      models: [{ label: 'model-2', value: 'model-2' }],
      selectedModel: 'model-2',
      onModelChange: vi.fn(),
      groups: [{ label: 'Default', value: 'default' }],
      selectedGroup: 'default',
      onGroupChange: vi.fn(),
      selectedChannel: 12,
      onChannelChange,
      channelOptions,
    }
    const view = render(<ModelGroupSelector {...props} />)
    expect(onOpen).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
    const trigger = screen.getByRole('combobox')
    expect(trigger).toHaveTextContent('Selected outside search')
    await user.click(trigger)
    expect(onOpen).toHaveBeenCalledTimes(1)
    expect(
      screen.queryByRole('button', { name: 'Selected outside search' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('No channels available')).not.toBeInTheDocument()
    await user.type(
      screen.getByRole('textbox', { name: 'Search channels' }),
      'b'
    )
    expect(onSearch).toHaveBeenCalledWith('b')
    await user.click(screen.getByRole('button', { name: 'Load more' }))
    expect(onLoadMore).toHaveBeenCalledTimes(1)
    const emptyOptions = { ...channelOptions, hasNextPage: false }
    view.rerender(
      <ModelGroupSelector {...props} channelOptions={emptyOptions} />
    )
    expect(await screen.findByText('No channels available')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Groups' }))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onChannelChange).toHaveBeenLastCalledWith(undefined)
    expect(props.onModelChange).not.toHaveBeenCalled()
  }
)

test.each([
  { label: 'Chinese', name: '渠'.repeat(255) },
  { label: 'Latin', name: 'Long channel name '.repeat(15).slice(0, 255) },
  { label: 'unbroken', name: 'C'.repeat(255) },
])(
  'selected $label channel labels stay truncatable and expose their full value without widening the trigger',
  async ({ name }) => {
    const user = userEvent.setup()
    render(
      <ModelGroupSelector
        models={[{ label: 'model-2', value: 'model-2' }]}
        selectedModel='model-2'
        onModelChange={vi.fn()}
        groups={[{ label: 'Default', value: 'default' }]}
        selectedGroup='default'
        onGroupChange={vi.fn()}
        channels={[{ label: name, value: 12 }]}
        selectedChannel={12}
        onChannelChange={vi.fn()}
      />
    )
    const trigger = screen.getByRole('combobox')
    const label = within(trigger).getByText(name)
    expect(trigger).toHaveClass('min-w-0', 'max-w-[15rem]')
    expect(label).toHaveClass('truncate')
    expect(label).toHaveAttribute('title', name)
    await user.click(trigger)
    expect(screen.getByRole('button', { name })).toHaveAttribute('title', name)
  }
)

test('string model choices use the same natural ordering and raw-ID ties without mutating the catalog', () => {
  const models = ['model-10', 'model-2', 'Model-2', 'alpha']
  Object.freeze(models)
  expect([...models].sort(compareModelNames)).toEqual([
    'alpha',
    'Model-2',
    'model-2',
    'model-10',
  ])
  expect(models).toEqual(['model-10', 'model-2', 'Model-2', 'alpha'])
})

describe.each([
  { viewport: 'desktop', width: 1024 },
  { viewport: 'mobile', width: 390 },
])('model catalog loading on $viewport', ({ width }) => {
  test('opens the picker and reports the loading catalog before models arrive', async () => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    render(
      <ModelGroupSelector
        models={[]}
        selectedModel=''
        onModelChange={vi.fn()}
        groups={[{ label: 'Default', value: 'default' }]}
        selectedGroup='default'
        onGroupChange={vi.fn()}
        isLoadingModels
      />
    )

    await user.click(screen.getByRole('combobox'))

    expect(screen.getByText('Loading...')).toBeVisible()
    expect(screen.queryByText('No model found.')).not.toBeInTheDocument()
  })

  test('shows and selects the full catalog after loading without changing the saved model', async () => {
    vi.stubGlobal('innerWidth', width)
    const user = userEvent.setup()
    const onModelChange = vi.fn()
    const models = Array.from({ length: 80 }, (_, index) => {
      const value = `gpt-${String(index).padStart(3, '0')}`
      return { label: value, value }
    })
    const props = {
      models: [] as typeof models,
      selectedModel: 'gpt-079',
      onModelChange,
      groups: [{ label: 'Default', value: 'default' }],
      selectedGroup: 'default',
      onGroupChange: vi.fn(),
      isLoadingModels: true,
    }
    const view = render(<ModelGroupSelector {...props} />)
    const trigger = screen.getByRole('combobox')

    await user.click(trigger)
    expect(screen.getByRole('status')).toHaveTextContent('Loading...')

    view.rerender(
      <ModelGroupSelector {...props} models={models} isLoadingModels={false} />
    )

    expect(await screen.findAllByRole('option')).toHaveLength(models.length)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(trigger).toHaveTextContent('gpt-079')
    expect(onModelChange).not.toHaveBeenCalled()

    await user.type(screen.getByPlaceholderText('Search models...'), 'gpt-079')
    const lastModel = await screen.findByRole('option', { name: 'gpt-079' })
    expect(lastModel).toBeVisible()
    await user.click(lastModel)
    expect(onModelChange).toHaveBeenCalledExactlyOnceWith('gpt-079')
  })
})
