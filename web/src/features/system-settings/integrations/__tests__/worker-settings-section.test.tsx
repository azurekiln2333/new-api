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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState, type ComponentProps } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { WorkerSettingsSection } from '../worker-settings-section'

type WorkerDefaults = ComponentProps<
  typeof WorkerSettingsSection
>['defaultValues']

const defaultValues: WorkerDefaults = {
  WorkerUrl: 'https://worker.example.workers.dev',
  WorkerValidKey: '',
  WorkerAllowHttpImageRequestEnabled: false,
}

const clients: QueryClient[] = []

function Fixture(props: { defaultValues?: Partial<WorkerDefaults> }) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  return (
    <>
      <div ref={setContainer} />
      <SettingsPageProvider actionsContainer={container}>
        <WorkerSettingsSection
          defaultValues={{ ...defaultValues, ...props.defaultValues }}
        />
      </SettingsPageProvider>
    </>
  )
}

async function renderSection(defaults?: Partial<WorkerDefaults>) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <Fixture defaultValues={defaults} />
    </QueryClientProvider>
  )
  return screen.findByRole('button', { name: 'Test connection' })
}

beforeEach(() => {
  useAuthStore.getState().auth.reset()
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

test('a successful test shows the latency inline without a dialog', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      message: '',
      data: { status: 'success', latency_ms: 123 },
    },
  })
  const user = userEvent.setup()
  const button = await renderSection()
  expect(button).toBeEnabled()

  await user.click(button)

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/option/worker/test')
  )
  expect(
    await screen.findByText('Connection successful (123 ms)')
  ).toBeVisible()
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})

test.each([
  { message: 'Worker URL is not configured' },
  { message: 'Cannot connect to the worker' },
  { message: 'Worker connection test timed out' },
  { message: 'Worker rejected the access key' },
  { message: 'Worker is reachable but failed to fetch the target URL' },
  { message: 'The address is reachable but it is not a worker' },
  { message: 'Worker connection test failed' },
])('a failed test shows the reason inline: $message', async ({ message }) => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message },
  })
  const user = userEvent.setup()
  await renderSection()

  await user.click(screen.getByRole('button', { name: 'Test connection' }))

  expect(await screen.findByRole('alert')).toHaveTextContent(message)
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})

test('unsaved changes disable the test button and explain why', async () => {
  const post = vi.spyOn(api, 'post')
  const user = userEvent.setup()
  const button = await renderSection()
  expect(button).toBeEnabled()
  expect(
    screen.queryByText('Save changes to test the connection')
  ).not.toBeInTheDocument()

  await user.type(screen.getByLabelText('Worker Access Key'), 'new-key')

  expect(button).toBeDisabled()
  expect(screen.getByText('Save changes to test the connection')).toBeVisible()
  await user.click(button)
  expect(post).not.toHaveBeenCalled()
})
