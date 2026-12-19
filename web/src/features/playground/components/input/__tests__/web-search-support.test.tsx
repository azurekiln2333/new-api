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
import type { ComponentProps } from 'react'
import { expect, test, vi } from 'vitest'

import { DEFAULT_CONFIG, DEFAULT_PARAMETER_ENABLED } from '../../../constants'
import { PlaygroundInput } from '../playground-input'

type PlaygroundInputProps = ComponentProps<typeof PlaygroundInput>

function createInputProps(
  model: string,
  webSearch: boolean,
  onConfigChange: PlaygroundInputProps['onConfigChange'],
  onSubmit: PlaygroundInputProps['onSubmit']
) {
  return {
    config: { ...DEFAULT_CONFIG, model, web_search: webSearch },
    onSubmit,
    models: model ? [{ label: model, value: model }] : [],
    modelValue: model,
    onModelChange: vi.fn(),
    groups: [{ label: 'default', value: 'default', ratio: 1 }],
    groupValue: 'default',
    onGroupChange: vi.fn(),
    onConfigChange,
    onParameterEnabledChange: vi.fn(),
    parameterEnabled: DEFAULT_PARAMETER_ENABLED,
  }
}

test('warns before send when native Web Search support for the selected model is unverified', async () => {
  const user = userEvent.setup()
  const onConfigChange: PlaygroundInputProps['onConfigChange'] = vi.fn()
  const onSubmit: PlaygroundInputProps['onSubmit'] = vi
    .fn()
    .mockResolvedValue(false)
  const initialProps = createInputProps(
    'unverified-search-model',
    false,
    onConfigChange,
    onSubmit
  )
  const view = render(<PlaygroundInput {...initialProps} />)

  expect(screen.queryByRole('status')).not.toBeInTheDocument()
  const composerForm = screen
    .getByPlaceholderText('Ask anything')
    .closest('form')
  if (!composerForm) throw new Error('Expected the Playground composer form')
  const searchToggle = within(composerForm).getByRole('button', {
    name: 'Search',
  })
  expect(searchToggle).toHaveAttribute('aria-pressed', 'false')
  await user.click(searchToggle)
  expect(onConfigChange).toHaveBeenLastCalledWith('web_search', true)

  const enabledProps = createInputProps(
    'unverified-search-model',
    true,
    onConfigChange,
    onSubmit
  )
  view.rerender(<PlaygroundInput {...enabledProps} />)
  const notice = screen.getByRole('status')
  expect(notice).toHaveTextContent(
    'Native Web Search support has not been verified for unverified-search-model.'
  )
  expect(notice).toHaveTextContent(
    'The upstream may reject a request with Web Search enabled.'
  )
  expect(searchToggle).toHaveAttribute('aria-pressed', 'true')

  await user.type(
    screen.getByPlaceholderText('Ask anything'),
    'Keep this draft'
  )
  const sendButtons = within(composerForm).getAllByRole('button', {
    name: 'SendSend',
  })
  expect(
    sendButtons.some(
      (button) => (button as HTMLButtonElement).disabled === false
    )
  ).toBe(true)
  expect(onSubmit).not.toHaveBeenCalled()

  await user.click(screen.getByRole('button', { name: 'Turn off Web Search' }))
  expect(onConfigChange).toHaveBeenLastCalledWith('web_search', false)
  expect(onSubmit).not.toHaveBeenCalled()
  view.rerender(
    <PlaygroundInput
      {...createInputProps(
        'unverified-search-model',
        false,
        onConfigChange,
        onSubmit
      )}
    />
  )
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
  expect(screen.getByPlaceholderText('Ask anything')).toHaveValue(
    'Keep this draft'
  )
})

test('disables the Web Search toggle and notice action while a response is generating', () => {
  const props = createInputProps(
    'unverified-search-model',
    true,
    vi.fn(),
    vi.fn().mockResolvedValue(false)
  )
  render(<PlaygroundInput {...props} isGenerating />)

  expect(screen.getByRole('button', { name: 'Search' })).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Turn off Web Search' })
  ).toBeDisabled()
})

test('updates the pre-send notice when the selected model changes and omits it without a model', () => {
  const onConfigChange: PlaygroundInputProps['onConfigChange'] = vi.fn()
  const onSubmit: PlaygroundInputProps['onSubmit'] = vi
    .fn()
    .mockResolvedValue(false)
  const props = createInputProps('first-model', true, onConfigChange, onSubmit)
  const view = render(<PlaygroundInput {...props} />)
  expect(screen.getByRole('status')).toHaveTextContent(
    'Native Web Search support has not been verified for first-model.'
  )

  view.rerender(
    <PlaygroundInput
      {...props}
      config={{ ...props.config, model: 'second-model' }}
      models={[{ label: 'second-model', value: 'second-model' }]}
      modelValue='second-model'
    />
  )
  expect(screen.getByRole('status')).toHaveTextContent(
    'Native Web Search support has not been verified for second-model.'
  )

  view.rerender(
    <PlaygroundInput
      {...props}
      config={{ ...props.config, model: '' }}
      models={[]}
      modelValue=''
    />
  )
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
})
