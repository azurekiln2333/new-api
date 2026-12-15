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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { beforeEach, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { TokenLimitSection } from '../token-limit-section'

const i18n = createInstance()

const defaults = {
  'token_setting.max_user_tokens': 1000,
  'token_setting.public_usage_enabled': false,
}

function Fixture(props: {
  values?: Partial<typeof defaults>
}) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  )
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <div ref={setContainer} />
        <SettingsPageProvider actionsContainer={container}>
          <TokenLimitSection
            defaultValues={{ ...defaults, ...props.values }}
          />
        </SettingsPageProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

beforeEach(async () => {
  await i18n.init({
    lng: 'en',
    fallbackLng: false,
    nsSeparator: false,
    resources: { en },
    interpolation: { escapeValue: false },
  })
})

it('saves the public lookup opt-in as an exact "true" string and leaves the token cap alone', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, message: '' } })
  render(<Fixture />)

  const toggle = screen.getByRole('switch', {
    name: 'Public API Key usage lookup',
  })
  expect(toggle).toHaveAttribute('data-unchecked')
  await userEvent.setup().click(toggle)
  await userEvent.setup().click(
    screen.getByRole('button', { name: 'Save token limits' })
  )

  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const [url, body] = put.mock.calls[0] as [
    string,
    { options?: Array<{ key: string; value: unknown }> },
  ]
  expect(url).toBe('/api/option/batch')
  expect(body.options).toEqual([
    { key: 'token_setting.public_usage_enabled', value: 'true' },
  ])
})

it('keeps a disabled opt-in unchanged when only the token cap is edited', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, message: '' } })
  render(<Fixture />)

  const cap = screen.getByRole('spinbutton', {
    name: 'Maximum tokens per user',
  })
  await userEvent.setup().clear(cap)
  await userEvent.setup().type(cap, '2500')
  await userEvent.setup().click(
    screen.getByRole('button', { name: 'Save token limits' })
  )

  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const [, body] = put.mock.calls[0] as [
    string,
    { options?: Array<{ key: string; value: unknown }> },
  ]
  expect(body.options).toEqual([
    { key: 'token_setting.max_user_tokens', value: 2500 },
  ])
  expect(screen.queryByText(/public_usage_enabled/)).toBeNull()
})

it('shows an enabled opt-in from stored settings without writing it back on save', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, message: '' } })
  render(<Fixture values={{ 'token_setting.public_usage_enabled': true }} />)

  const toggle = screen.getByRole('switch', {
    name: 'Public API Key usage lookup',
  })
  expect(toggle).toHaveAttribute('data-checked')
  await userEvent.setup().click(
    screen.getByRole('button', { name: 'Save token limits' })
  )
  expect(put).not.toHaveBeenCalled()
})
