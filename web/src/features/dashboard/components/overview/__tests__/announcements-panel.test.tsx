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
import i18next from 'i18next'
import { StrictMode, useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { NotificationPopover } from '@/components/notification-popover'
import { api } from '@/lib/api'
import type { AnnouncementStats } from '@/lib/announcement-stats'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import type { AnnouncementItem } from '../../../types'
import { AnnouncementDetailModal } from '../announcement-detail-dialog'
import { AnnouncementsPanel } from '../announcements-panel'

const announcement: AnnouncementItem = {
  id: 17,
  content: 'Release announcement',
  extra: 'More release details',
  publishDate: '2026-12-07T10:00:00Z',
  type: 'success',
}
const initialStats: AnnouncementStats = {
  reads: 12,
  likes: 3,
  liked_by_me: false,
}
type StatsResponse = {
  data: { success: boolean; data: AnnouncementStats }
}
let client: QueryClient

beforeEach(() => {
  localStorage.clear()
  client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    announcements_enabled: true,
    announcements: [announcement],
  })
  useAuthStore.getState().auth.setUser({ id: 7, username: 'reader', role: 1 })
})

afterEach(async () => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  vi.restoreAllMocks()
  await i18next.changeLanguage('en')
  for (const language of ['zhCN', 'zhTW', 'fr', 'ru', 'ja', 'vi']) {
    i18next.removeResourceBundle(language, 'translation')
  }
})

function renderAnnouncements(children = <AnnouncementsPanel />) {
  return render(
    <StrictMode>
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    </StrictMode>
  )
}

function mockStats(stats: AnnouncementStats = initialStats) {
  let serverStats = stats
  const get = vi.spyOn(api, 'get').mockImplementation(async () => ({
    data: { success: true, data: { 17: serverStats } },
  }))
  const post = vi.spyOn(api, 'post').mockImplementation(async () => {
    serverStats = { ...serverStats, reads: stats.reads + 1 }
    return { data: { success: true, data: serverStats } }
  })
  return { get, post }
}

function NotificationHarness() {
  const [open, setOpen] = useState(true)
  return (
    <NotificationPopover
      open={open}
      onOpenChange={setOpen}
      unreadCount={1}
      activeTab='announcements'
      onTabChange={() => undefined}
      notice='Service notice'
      announcements={[announcement]}
      loading={false}
    />
  )
}

function DetailHarness() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type='button' onClick={() => setOpen(true)}>
        Open detail
      </button>
      <AnnouncementDetailModal
        open={open}
        onOpenChange={setOpen}
        announcement={announcement}
      />
    </>
  )
}

test('the panel records one read per detail opening, not per render', async () => {
  const user = userEvent.setup()
  const { get, post } = mockStats()
  renderAnnouncements()
  expect(await screen.findByLabelText('Reads: 12')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Like announcement' })
  ).toHaveTextContent('3')
  expect(post).not.toHaveBeenCalled()
  // StrictMode can restart the first GET; every call still uses one batch API.
  expect(get.mock.calls.every(([url]) => url === '/api/announcements/stats'))
    .toBe(true)
  await user.click(
    screen.getByRole('button', { name: /Release announcement/ })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Announcement Details',
  })
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post).toHaveBeenCalledWith('/api/announcements/17/read')
  expect(within(dialog).getByText('More release details')).toBeVisible()
  expect(await within(dialog).findByLabelText('Reads: 13')).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  await user.click(
    screen.getByRole('button', { name: /Release announcement/ })
  )
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
})

test('optimistic likes share panel and dialog state, roll back, and can unlike', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  let finishLike: ((value: StatsResponse) => void) | undefined
  const likeResponse = new Promise<StatsResponse>((resolve) => {
    finishLike = resolve
  })
  post.mockImplementation((url) => {
    if (String(url).endsWith('/like')) return likeResponse
    return Promise.resolve({
      data: { success: true, data: { ...initialStats, reads: 13 } },
    })
  })
  const remove = vi.spyOn(api, 'delete').mockResolvedValue({
    data: { success: false, message: 'Like update rejected' },
  })
  renderAnnouncements()
  const panelLike = await screen.findByRole('button', {
    name: 'Like announcement',
  })
  await user.click(
    screen.getByRole('button', { name: /Release announcement/ })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Announcement Details',
  })
  await waitFor(() =>
    expect(
      within(dialog).getByRole('button', { name: 'Like announcement' })
    ).toBeEnabled()
  )
  await user.click(
    within(dialog).getByRole('button', { name: 'Like announcement' })
  )
  const dialogLike = await within(dialog).findByRole('button', {
    name: 'Unlike announcement',
  })
  for (const button of [panelLike, dialogLike]) {
    expect(button).toHaveTextContent('4')
    expect(button).toHaveAttribute('aria-pressed', 'true')
    expect(button).toBeDisabled()
  }
  await act(async () =>
    finishLike?.({
      data: {
        success: true,
        data: { ...initialStats, reads: 13, likes: 4, liked_by_me: true },
      },
    })
  )
  const unlike = within(dialog).getByRole('button', {
    name: 'Unlike announcement',
  })
  await waitFor(() => expect(unlike).toBeEnabled())
  await user.click(unlike)
  await waitFor(() =>
    expect(remove).toHaveBeenCalledWith('/api/announcements/17/like')
  )
  await waitFor(() =>
    expect(
      within(dialog).getByRole('button', { name: 'Unlike announcement' })
    ).toBeEnabled()
  )
  expect(
    within(dialog).getByRole('button', { name: 'Unlike announcement' })
  ).toHaveTextContent('4')
  remove.mockResolvedValue({
    data: { success: true, data: { ...initialStats, reads: 13 } },
  })
  await user.click(
    within(dialog).getByRole('button', { name: 'Unlike announcement' })
  )
  await waitFor(() =>
    expect(
      within(dialog).getByRole('button', { name: 'Like announcement' })
    ).toBeEnabled()
  )
  expect(panelLike).toHaveAttribute('aria-pressed', 'false')
  expect(panelLike).toHaveTextContent('3')
  expect(
    within(dialog).getByRole('button', { name: 'Like announcement' })
  ).toHaveTextContent('3')
  expect(
    post.mock.calls.filter(([url]) => String(url).endsWith('/like'))
  ).toHaveLength(1)
})

test('a failed like rolls back without opening the detail dialog', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  let rejectLike: ((error: Error) => void) | undefined
  const response = new Promise<StatsResponse>((_, reject) => {
    rejectLike = reject
  })
  post.mockImplementation(() => response)
  renderAnnouncements()
  await user.click(
    await screen.findByRole('button', { name: 'Like announcement' })
  )
  expect(
    await screen.findByRole('button', { name: 'Unlike announcement' })
  ).toHaveTextContent('4')
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  await act(async () => rejectLike?.(new Error('Like unavailable')))
  expect(
    await screen.findByRole('button', { name: 'Like announcement' })
  ).toHaveTextContent('3')
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})

test('notification rows keep likes independent and open the existing detail dialog', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  post.mockImplementation((url) =>
    Promise.resolve({
      data: {
        success: true,
        data: String(url).endsWith('/like')
          ? { ...initialStats, likes: 4, liked_by_me: true }
          : { ...initialStats, reads: 13, likes: 4, liked_by_me: true },
      },
    })
  )
  renderAnnouncements(<NotificationHarness />)
  expect(await screen.findByLabelText('Reads: 12')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Like announcement' }))
  const like = await screen.findByRole('button', {
    name: 'Unlike announcement',
  })
  await waitFor(() => expect(like).toBeEnabled())
  expect(like).toHaveTextContent('4')
  expect(
    post.mock.calls.some(([url]) => String(url).endsWith('/read'))
  ).toBe(false)
  expect(
    screen.queryByRole('dialog', { name: 'Announcement Details' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Click for details' }))
  const dialog = await screen.findByRole('dialog', {
    name: 'Announcement Details',
  })
  expect(await within(dialog).findByLabelText('Reads: 13')).toBeVisible()
  expect(
    within(dialog).getByRole('button', { name: 'Unlike announcement' })
  ).toHaveTextContent('4')
  expect(
    post.mock.calls.filter(([url]) => String(url).endsWith('/read'))
  ).toHaveLength(1)
})

test.each(['anonymous', 'failure', 'pending'])(
  '%s stats hide counters while detail content stays usable',
  async (state) => {
    const user = userEvent.setup()
    const { get, post } = mockStats()
    if (state === 'anonymous') useAuthStore.getState().auth.reset()
    if (state === 'failure') {
      get.mockRejectedValue(new Error('Stats unavailable'))
    }
    if (state === 'pending') {
      get.mockImplementation(() => new Promise(() => {}))
    }
    renderAnnouncements()
    await user.click(
      await screen.findByRole('button', { name: /Release announcement/ })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Announcement Details',
    })
    expect(within(dialog).getByText('More release details')).toBeVisible()
    if (state === 'failure') {
      await waitFor(() => expect(client.isFetching()).toBe(0))
    }
    expect(screen.queryByLabelText(/^Reads:/)).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', {
        name: /Like announcement|Unlike announcement/,
      })
    ).not.toBeInTheDocument()
    if (state === 'anonymous') {
      expect(get).not.toHaveBeenCalled()
      expect(post).not.toHaveBeenCalled()
    }
  }
)

test('a failed background refresh hides cached counts instead of showing zero', async () => {
  const { get } = mockStats()
  renderAnnouncements()
  expect(await screen.findByLabelText('Reads: 12')).toBeVisible()
  get.mockRejectedValue(new Error('Stats unavailable'))
  await act(async () => {
    await client.invalidateQueries({ queryKey: ['announcements', 'stats'] })
  })
  await waitFor(() => {
    expect(screen.queryByLabelText(/^Reads:/)).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Like announcement' })
    ).not.toBeInTheDocument()
  })
  expect(
    screen.getByRole('button', { name: /Release announcement/ })
  ).toBeEnabled()
})

test('legacy announcements keep details without inventing an interaction ID', async () => {
  const user = userEvent.setup()
  const { get, post } = mockStats()
  client.setQueryData(STATUS_QUERY_KEY, {
    announcements_enabled: true,
    announcements: [{ ...announcement, id: undefined }],
  })
  renderAnnouncements()
  await user.click(
    screen.getByRole('button', { name: /Release announcement/ })
  )
  expect(
    await screen.findByRole('dialog', { name: 'Announcement Details' })
  ).toBeVisible()
  expect(get).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
})

test('late writes from the previous viewer cannot change a new viewer snapshot', async () => {
  const user = userEvent.setup()
  const { get, post } = mockStats()
  let release: ((value: StatsResponse) => void) | undefined
  post.mockImplementation(
    () =>
      new Promise<StatsResponse>((resolve) => {
        release = resolve
      })
  )
  renderAnnouncements()
  await user.click(
    await screen.findByRole('button', { name: 'Like announcement' })
  )
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  get.mockResolvedValue({
    data: {
      success: true,
      data: { 17: { reads: 21, likes: 8, liked_by_me: false } },
    },
  })
  act(() =>
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'another-reader',
      role: 1,
    })
  )
  expect(await screen.findByLabelText('Reads: 21')).toBeVisible()
  await act(async () =>
    release?.({
      data: {
        success: true,
        data: { ...initialStats, likes: 4, liked_by_me: true },
      },
    })
  )
  expect(
    screen.getByRole('button', { name: 'Like announcement' })
  ).toHaveTextContent('8')
  expect(
    screen.queryByRole('button', { name: 'Unlike announcement' })
  ).not.toBeInTheDocument()
  act(() => useAuthStore.getState().auth.reset())
  expect(screen.queryByLabelText(/^Reads:/)).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Like announcement' })
  ).not.toBeInTheDocument()
})

test.each([
  ['en', '1,234', '2,345'],
  ['zhCN', '1,234', '2,345'],
  ['zhTW', '1,234', '2,345'],
  ['fr', '1\u202f234', '2\u202f345'],
  ['ru', '1\u00a0234', '2\u00a0345'],
  ['ja', '1,234', '2,345'],
  ['vi', '1.234', '2.345'],
  ['invalid_locale', '1,234', '2,345'],
])(
  'announcement counts follow a language change to %s',
  async (language, reads, likes) => {
    if (language !== 'en' && language !== 'invalid_locale') {
      // The shared fixture only has English resources. Register this locale
      // so resolvedLanguage follows the change instead of falling back to en.
      i18next.addResourceBundle(language, 'translation', {
        'Reads: {{value}}': 'Reads: {{value}}',
      })
    }
    mockStats({ reads: 1234, likes: 2345, liked_by_me: false })
    renderAnnouncements()
    await screen.findByLabelText('Reads: 1,234')
    await act(async () => {
      await i18next.changeLanguage(language)
    })
    const counter = screen.getByRole('img', { name: /^Reads:/ })
    // Query/text normalizers collapse French/Russian grouping spaces; the
    // attribute and raw text preserve the exact Intl formatting contract.
    expect(counter).toHaveAttribute('aria-label', `Reads: ${reads}`)
    expect(counter.textContent).toBe(reads)
    expect(
      screen.getByRole('button', { name: 'Like announcement' }).textContent
    ).toBe(likes)
  }
)

test('a standalone controlled detail records a read only after it opens', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  renderAnnouncements(<DetailHarness />)
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Open detail' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/announcements/17/read')
  )
  expect(post).toHaveBeenCalledTimes(1)
})
