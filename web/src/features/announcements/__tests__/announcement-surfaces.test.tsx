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
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { StrictMode } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { AnnouncementsPanel } from '@/features/dashboard/components/overview/announcements-panel'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

const item = {
  id: 17,
  content: 'Release announcement',
  extra: 'Release detail remains available',
  publishDate: '2026-12-07T10:00:00Z',
  type: 'success',
}
const stats = { reads: 12, likes: 3, liked_by_me: false }
let client: QueryClient

beforeEach(() => {
  localStorage.clear()
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    announcements_enabled: true,
    announcements: [item],
  })
  useAuthStore.getState().auth.setUser({ id: 7, username: 'reader', role: 1 })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  vi.restoreAllMocks()
})

function renderPanel() {
  return render(
    <StrictMode>
      <QueryClientProvider client={client}>
        <AnnouncementsPanel />
      </QueryClientProvider>
    </StrictMode>
  )
}

test('a delayed batch snapshot never renders invented zero counts and keyboard details remain usable', async () => {
  const user = userEvent.setup()
  let finishStats!: (response: {
    data: { success: boolean; data: { 17: typeof stats } }
  }) => void
  vi.spyOn(api, 'get').mockImplementation(
    () =>
      new Promise((resolve) => {
        finishStats = resolve
      })
  )
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { ...stats, reads: 13 } },
  })
  renderPanel()
  const open = screen.getByRole('button', { name: /Release announcement/ })
  expect(open).toHaveAttribute('aria-haspopup', 'dialog')
  expect(screen.queryByRole('img', { name: /^Reads:/ })).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Like announcement' })
  ).not.toBeInTheDocument()
  open.focus()
  await user.keyboard('{Enter}')
  const dialog = await screen.findByRole('dialog', {
    name: 'Announcement Details',
  })
  expect(within(dialog).getByText(item.extra)).toBeVisible()
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  await act(async () =>
    finishStats({ data: { success: true, data: { 17: stats } } })
  )
  await user.keyboard('{Escape}')
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  expect(
    screen.getByRole('button', { name: /Release announcement/ })
  ).toBeEnabled()
})

test('Space opens timeline details but Enter on a sibling Like control never opens or reads them', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { 17: stats } },
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: String(url).endsWith('/like')
        ? { ...stats, likes: 4, liked_by_me: true }
        : { ...stats, reads: 13 },
    },
  }))
  renderPanel()
  const like = await screen.findByRole('button', { name: 'Like announcement' })
  like.focus()
  await user.keyboard('{Enter}')
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post).toHaveBeenCalledWith('/api/announcements/17/like')
  const open = screen.getByRole('button', { name: /Release announcement/ })
  open.focus()
  await user.keyboard(' ')
  expect(
    await screen.findByRole('dialog', { name: 'Announcement Details' })
  ).toBeVisible()
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/announcements/17/read')
  )
})
