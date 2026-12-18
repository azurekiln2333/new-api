import { createHash, webcrypto } from 'node:crypto'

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
import i18next from 'i18next'
import { StrictMode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { NotificationPopover } from '@/components/notification-popover'
import { useNotifications } from '@/hooks/use-notifications'
import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zhCN from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { getFreshAuthHeaders } from '@/lib/auth-session'
import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

import { NoticePanel } from '../notice-panel'
import { hashNotice } from '../notice-stats'

vi.mock('@/lib/auth-session', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/auth-session')>()
  return { ...actual, getFreshAuthHeaders: vi.fn(actual.getFreshAuthHeaders) }
})

const revision = 'a'.repeat(64)
const nextRevision = 'b'.repeat(64)
const initialStats = {
  notice_hash: revision,
  reads: 12,
  likes: 3,
  read_by_me: false,
  liked_by_me: false,
}

type Stats = typeof initialStats
type Reply = { data: { success: boolean; data: Stats } }
let client: QueryClient
let digest: ReturnType<typeof vi.fn>

function signIn(id = 7, sid = 'reader-session') {
  useAuthStore.getState().auth.setBundle({
    access_token: `test-access-${id}`,
    token_type: 'Bearer',
    access_expires_at: 4_000_000_000,
    user: { id, username: 'notice-reader', role: 1 },
    session: {
      sid,
      current: true,
      login_method: 'password',
      ip: '192.0.2.1',
      user_agent: 'unit-test',
      created_at: 1,
      last_active_at: 1,
      expires_at: 4_000_000_000,
    },
  })
}

function mockStats(stats = initialStats) {
  let saved = { ...stats }
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url !== '/api/notice/stats') throw new Error('Unexpected notice query')
    return { data: { success: true, data: saved } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/notice/read') {
      saved = { ...saved, reads: saved.reads + 1, read_by_me: true }
    } else if (url === '/api/notice/like') {
      saved = { ...saved, likes: saved.likes + 1, liked_by_me: true }
    } else {
      throw new Error('Unexpected notice write')
    }
    return { data: { success: true, data: saved } }
  })
  const remove = vi.spyOn(api, 'delete').mockImplementation(async () => {
    saved = { ...saved, likes: saved.likes - 1, liked_by_me: false }
    return { data: { success: true, data: saved } }
  })
  return { get, post, remove }
}

function renderNotice(notice = 'Service notice', active = true) {
  return render(
    <StrictMode>
      <QueryClientProvider client={client}>
        <NoticePanel notice={notice} active={active} />
      </QueryClientProvider>
    </StrictMode>
  )
}

function NotificationCenter() {
  const notifications = useNotifications()
  return (
    <NotificationPopover
      open={notifications.popoverOpen}
      onOpenChange={notifications.setPopoverOpen}
      unreadCount={notifications.unreadCount}
      activeTab={notifications.activeTab}
      onTabChange={notifications.setActiveTab}
      notice={notifications.notice}
      announcements={notifications.announcements}
      loading={notifications.loading}
    />
  )
}

function scrollNotice(scrollTop: number) {
  const viewport = screen.getByRole('region', { name: 'Notice content' })
  if (!(viewport instanceof HTMLElement)) {
    throw new Error('Missing notice viewport')
  }
  Object.defineProperties(viewport, {
    clientHeight: { configurable: true, value: 200 },
    scrollHeight: { configurable: true, value: 1000 },
    scrollTop: { configurable: true, writable: true, value: scrollTop },
  })
  fireEvent.scroll(viewport)
  return viewport
}

beforeEach(() => {
  localStorage.clear()
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  digest = vi
    .fn()
    .mockResolvedValue(Uint8Array.from({ length: 32 }, () => 170).buffer)
  vi.stubGlobal('crypto', { subtle: { digest } })
  signIn()
  useNotificationStore.setState({
    lastReadNotice: 'Previously acknowledged notice',
    readAnnouncementKeys: ['id:17'],
    closedUntilDate: null,
  })
})

afterEach(async () => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  useNotificationStore.setState({
    lastReadNotice: '',
    readAnnouncementKeys: [],
    closedUntilDate: null,
  })
  localStorage.clear()
  vi.restoreAllMocks()
  vi.mocked(getFreshAuthHeaders).mockClear()
  vi.unstubAllGlobals()
  await i18next.changeLanguage('en')
  for (const language of ['zhCN', 'zhTW', 'fr', 'ru', 'ja', 'vi']) {
    i18next.removeResourceBundle(language, 'translation')
  }
})

test('only reaching the notice bottom records one revision-bound read without changing local unread state', async () => {
  const { post } = mockStats()
  renderNotice()
  expect(await screen.findByRole('img', { name: 'Reads: 12' })).toBeVisible()
  scrollNotice(100)
  expect(post).not.toHaveBeenCalled()
  scrollNotice(784)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post).toHaveBeenCalledWith(
    '/api/notice/read',
    { notice_hash: revision },
    { signal: expect.any(AbortSignal), skipAuthRefresh: true }
  )
  expect(await screen.findByRole('img', { name: 'Reads: 13' })).toBeVisible()
  expect(screen.getByText('Notice read')).toBeVisible()
  scrollNotice(800)
  expect(post).toHaveBeenCalledTimes(1)
  expect(useNotificationStore.getState().lastReadNotice).toBe(
    'Previously acknowledged notice'
  )
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
    'id:17',
  ])
  const region = screen.getByRole('region', { name: 'Notice content' })
  const activity = screen.getByRole('group', { name: 'Notice activity' })
  expect(region).not.toContainElement(activity)
})

test('a fully visible short notice records a read once even in StrictMode', async () => {
  const { post } = mockStats()
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(200)
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(120)
  renderNotice()
  expect(await screen.findByRole('img', { name: 'Reads: 13' })).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
})

test('reopening the same notice in StrictMode preserves its read badge and counters without another read', async () => {
  const { post } = mockStats()
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(200)
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(120)
  const view = renderNotice()
  expect(await screen.findByRole('img', { name: 'Reads: 13' })).toBeVisible()
  await waitFor(() => {
    expect(screen.getByText('Notice read')).toBeVisible()
    expect(
      screen.getByRole('group', { name: 'Notice activity' })
    ).toHaveAttribute('aria-busy', 'false')
  })
  expect(post).toHaveBeenCalledTimes(1)
  expect(post).toHaveBeenCalledWith(
    '/api/notice/read',
    { notice_hash: revision },
    { signal: expect.any(AbortSignal), skipAuthRefresh: true }
  )

  view.rerender(
    <StrictMode>
      <QueryClientProvider client={client}>
        <NoticePanel notice='Service notice' active={false} />
      </QueryClientProvider>
    </StrictMode>
  )
  expect(
    screen.queryByRole('region', { name: 'Notice content' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('group', { name: 'Notice activity' })
  ).not.toBeInTheDocument()
  view.rerender(
    <StrictMode>
      <QueryClientProvider client={client}>
        <NoticePanel notice='Service notice' active />
      </QueryClientProvider>
    </StrictMode>
  )
  expect(await screen.findByRole('img', { name: 'Reads: 13' })).toBeVisible()
  await act(async () => {
    scrollNotice(800)
  })
  expect(screen.getByText('Notice read')).toBeVisible()
  expect(screen.getByRole('img', { name: 'Reads: 13' })).toBeVisible()
  const like = screen.getByRole('button', { name: 'Like notice' })
  expect(like).toHaveTextContent(/^3$/)
  expect(like).toHaveAttribute('aria-pressed', 'false')
  expect(like).toBeEnabled()
  expect(
    screen.getByRole('group', { name: 'Notice activity' })
  ).toHaveAttribute('aria-busy', 'false')
  expect(post).toHaveBeenCalledTimes(1)
})

test('an image still loading never turns a temporarily short notice into a completed read', async () => {
  const { post } = mockStats()
  vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(false)
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(200)
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(120)
  renderNotice('![Service image](/notice-image.png)')
  await screen.findByRole('img', { name: 'Reads: 12' })
  expect(post).not.toHaveBeenCalled()
  const image = screen.getByRole('img', { name: 'Service image' })
  Object.defineProperty(image, 'complete', { configurable: true, value: true })
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(1000)
  fireEvent.load(image)
  expect(post).not.toHaveBeenCalled()
  scrollNotice(800)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
})

test('the shared preflight refresh finishes before sending a write for the same current session', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  let finishRefresh!: (headers: Record<string, string>) => void
  vi.mocked(getFreshAuthHeaders).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finishRefresh = resolve
      })
  )
  renderNotice()
  await user.click(await screen.findByRole('button', { name: 'Like notice' }))
  expect(post).not.toHaveBeenCalled()
  await act(async () =>
    finishRefresh({ Authorization: 'Bearer refreshed-test-access' })
  )
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(
    await screen.findByRole('button', { name: 'Unlike notice' })
  ).toHaveAttribute('aria-pressed', 'true')
})

test('switching accounts during preflight refresh cancels rather than writing with the new identity', async () => {
  const user = userEvent.setup()
  const { get, post } = mockStats()
  let finishRefresh!: (headers: Record<string, string>) => void
  vi.mocked(getFreshAuthHeaders).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finishRefresh = resolve
      })
  )
  renderNotice()
  await user.click(await screen.findByRole('button', { name: 'Like notice' }))
  get.mockResolvedValue({
    data: { success: true, data: { ...initialStats, likes: 8 } },
  })
  act(() => signIn(8, 'new-preflight-session'))
  await act(async () =>
    finishRefresh({ Authorization: 'Bearer ignored-test-access' })
  )
  expect(
    await screen.findByRole('button', { name: 'Like notice' })
  ).toHaveTextContent('8')
  expect(post).not.toHaveBeenCalled()
})

test('the HTTP fallback hashes the same trimmed UTF-8 notice as SHA-256', async () => {
  vi.stubGlobal('crypto', {})
  expect(await hashNotice('  hello\n')).toBe(
    '2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824'
  )
})

test('anonymous viewers see aggregate counts but cannot write or inherit another reader status', async () => {
  const { get, post, remove } = mockStats({
    ...initialStats,
    liked_by_me: true,
    read_by_me: true,
  })
  useAuthStore.getState().auth.reset()
  renderNotice()
  expect(await screen.findByRole('img', { name: 'Reads: 12' })).toBeVisible()
  expect(screen.getByRole('img', { name: 'Likes: 3' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: /Like notice|Unlike notice/ })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('Notice read')).not.toBeInTheDocument()
  scrollNotice(800)
  expect(get).toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
  expect(remove).not.toHaveBeenCalled()
})

test('liking by keyboard is independent of reading, disables overlapping writes, and can be undone', async () => {
  const user = userEvent.setup()
  const { post, remove } = mockStats()
  let finishLike!: (response: Reply) => void
  post.mockImplementationOnce(
    () =>
      new Promise<Reply>((resolve) => {
        finishLike = resolve
      })
  )
  renderNotice()
  const like = await screen.findByRole('button', { name: 'Like notice' })
  like.focus()
  await user.keyboard('{Enter}')
  const unlike = await screen.findByRole('button', { name: 'Unlike notice' })
  expect(unlike).toHaveAttribute('aria-pressed', 'true')
  expect(unlike).toHaveAttribute('aria-busy', 'true')
  expect(unlike).toBeDisabled()
  expect(unlike).toHaveTextContent('4')
  expect(post).toHaveBeenCalledTimes(1)
  expect(post).toHaveBeenCalledWith(
    '/api/notice/like',
    { notice_hash: revision },
    { signal: expect.any(AbortSignal), skipAuthRefresh: true }
  )
  expect(screen.queryByText('Notice read')).not.toBeInTheDocument()
  await act(async () =>
    finishLike({
      data: {
        success: true,
        data: { ...initialStats, likes: 4, liked_by_me: true },
      },
    })
  )
  await waitFor(() => expect(unlike).toBeEnabled())
  unlike.focus()
  await user.keyboard(' ')
  await waitFor(() =>
    expect(remove).toHaveBeenCalledWith('/api/notice/like', {
      data: { notice_hash: revision },
      signal: expect.any(AbortSignal),
      skipAuthRefresh: true,
    })
  )
  expect(
    await screen.findByRole('button', { name: 'Like notice' })
  ).toHaveAttribute('aria-pressed', 'false')
  expect(screen.getByRole('img', { name: 'Reads: 12' })).toBeVisible()
})

test.each(['read', 'like'] as const)(
  '%s finishing first preserves the other pending notice operation across surfaces',
  async (finishesFirst) => {
    const user = userEvent.setup()
    const { post } = mockStats()
    let finishRead!: (response: Reply) => void
    let finishLike!: (response: Reply) => void
    const readResponse = new Promise<Reply>((resolve) => {
      finishRead = resolve
    })
    const likeResponse = new Promise<Reply>((resolve) => {
      finishLike = resolve
    })
    post.mockImplementation((url) => {
      if (url === '/api/notice/read') return readResponse
      if (url === '/api/notice/like') return likeResponse
      throw new Error('Unexpected notice write')
    })
    const first = renderNotice()
    await screen.findByRole('img', { name: 'Reads: 12' })
    scrollNotice(800)
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    expect(post).toHaveBeenCalledWith(
      '/api/notice/read',
      { notice_hash: revision },
      { signal: expect.any(AbortSignal), skipAuthRefresh: true }
    )

    const second = renderNotice()
    await within(second.container).findByRole('button', { name: 'Like notice' })
    const activities = [first, second].map((view) =>
      within(view.container).getByRole('group', { name: 'Notice activity' })
    )
    await waitFor(() => {
      for (const activity of activities) {
        expect(activity).toHaveAttribute('aria-busy', 'true')
        const like = within(activity).getByRole('button', {
          name: 'Like notice',
        })
        expect(like).toBeEnabled()
        expect(like).toHaveAttribute('aria-busy', 'false')
      }
    })
    await user.click(
      within(first.container).getByRole('button', { name: 'Like notice' })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post).toHaveBeenCalledWith(
      '/api/notice/like',
      { notice_hash: revision },
      { signal: expect.any(AbortSignal), skipAuthRefresh: true }
    )
    await waitFor(() => {
      for (const activity of activities) {
        const unlike = within(activity).getByRole('button', {
          name: 'Unlike notice',
        })
        expect(unlike).toBeDisabled()
        expect(unlike).toHaveAttribute('aria-busy', 'true')
        expect(unlike).toHaveTextContent('4')
        expect(activity).toHaveAttribute('aria-busy', 'true')
      }
    })

    // Each endpoint returns a snapshot from before the other write completed.
    const readReply: Reply = {
      data: {
        success: true,
        data: { ...initialStats, reads: 13, read_by_me: true },
      },
    }
    const likeReply: Reply = {
      data: {
        success: true,
        data: { ...initialStats, likes: 4, liked_by_me: true },
      },
    }
    await act(async () => {
      if (finishesFirst === 'read') finishRead(readReply)
      else finishLike(likeReply)
    })
    await waitFor(() => {
      for (const activity of activities) {
        expect(activity).toHaveAttribute('aria-busy', 'true')
        const unlike = within(activity).getByRole('button', {
          name: 'Unlike notice',
        })
        expect(unlike).toHaveTextContent('4')
        expect(unlike).toHaveAttribute('aria-pressed', 'true')
        if (finishesFirst === 'read') {
          expect(unlike).toBeDisabled()
          expect(unlike).toHaveAttribute('aria-busy', 'true')
          expect(
            within(activity).getByRole('img', { name: 'Reads: 13' })
          ).toBeVisible()
          expect(within(activity).getByText('Notice read')).toBeVisible()
        } else {
          expect(unlike).toBeEnabled()
          expect(unlike).toHaveAttribute('aria-busy', 'false')
          expect(
            within(activity).getByRole('img', { name: 'Reads: 12' })
          ).toBeVisible()
          expect(
            within(activity).queryByText('Notice read')
          ).not.toBeInTheDocument()
        }
      }
    })
    await act(async () => {
      if (finishesFirst === 'read') finishLike(likeReply)
      else finishRead(readReply)
    })
    await waitFor(() => {
      for (const activity of activities) {
        expect(activity).toHaveAttribute('aria-busy', 'false')
        const unlike = within(activity).getByRole('button', {
          name: 'Unlike notice',
        })
        expect(unlike).toBeEnabled()
        expect(unlike).toHaveAttribute('aria-busy', 'false')
        expect(unlike).toHaveAttribute('aria-pressed', 'true')
        expect(unlike).toHaveTextContent('4')
        expect(
          within(activity).getByRole('img', { name: 'Reads: 13' })
        ).toBeVisible()
        expect(within(activity).getByText('Notice read')).toBeVisible()
      }
    })
    expect(post).toHaveBeenCalledTimes(2)
  }
)

test('a rejected like rolls back the visible count and leaves a keyboard-operable retry', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  post.mockRejectedValueOnce(new Error('Like unavailable'))
  renderNotice()
  await user.click(await screen.findByRole('button', { name: 'Like notice' }))
  const retry = await screen.findByRole('button', { name: 'Like notice' })
  await waitFor(() => expect(retry).toBeEnabled())
  expect(retry).toHaveTextContent('3')
  retry.focus()
  await user.keyboard('{Enter}')
  expect(
    await screen.findByRole('button', { name: 'Unlike notice' })
  ).toHaveTextContent('4')
})

test('a rejected pending like rolls back only likes after a concurrent read succeeds', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  let finishRead!: (response: Reply) => void
  let rejectLike!: (error: Error) => void
  const readResponse = new Promise<Reply>((resolve) => {
    finishRead = resolve
  })
  const likeResponse = new Promise<Reply>((_resolve, reject) => {
    rejectLike = reject
  })
  post.mockImplementation((url) => {
    if (url === '/api/notice/read') return readResponse
    if (url === '/api/notice/like') return likeResponse
    throw new Error('Unexpected notice write')
  })
  renderNotice()
  await screen.findByRole('img', { name: 'Reads: 12' })
  scrollNotice(800)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  await user.click(screen.getByRole('button', { name: 'Like notice' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(post).toHaveBeenNthCalledWith(
    1,
    '/api/notice/read',
    { notice_hash: revision },
    { signal: expect.any(AbortSignal), skipAuthRefresh: true }
  )
  expect(post).toHaveBeenNthCalledWith(
    2,
    '/api/notice/like',
    { notice_hash: revision },
    { signal: expect.any(AbortSignal), skipAuthRefresh: true }
  )
  await act(async () => {
    finishRead({
      data: {
        success: true,
        data: { ...initialStats, reads: 13, read_by_me: true },
      },
    })
  })
  await waitFor(() => {
    expect(screen.getByRole('img', { name: 'Reads: 13' })).toBeVisible()
    expect(screen.getByText('Notice read')).toBeVisible()
    const unlike = screen.getByRole('button', { name: 'Unlike notice' })
    expect(unlike).toHaveTextContent(/^4$/)
    expect(unlike).toHaveAttribute('aria-busy', 'true')
    expect(unlike).toBeDisabled()
  })

  await act(async () => {
    rejectLike(new Error('Like unavailable'))
  })
  await waitFor(() => {
    const like = screen.getByRole('button', { name: 'Like notice' })
    expect(like).toHaveTextContent(/^3$/)
    expect(like).toHaveAttribute('aria-pressed', 'false')
    expect(like).toHaveAttribute('aria-busy', 'false')
    expect(like).toBeEnabled()
    expect(screen.getByRole('img', { name: 'Reads: 13' })).toBeVisible()
    expect(screen.getByText('Notice read')).toBeVisible()
    expect(
      screen.getByRole('group', { name: 'Notice activity' })
    ).toHaveAttribute('aria-busy', 'false')
  })
  expect(post).toHaveBeenCalledTimes(2)
})

test('a failed read is retried only by the explicit retry action, not by another scroll event', async () => {
  const user = userEvent.setup()
  const { post } = mockStats()
  post.mockRejectedValueOnce(new Error('Read unavailable'))
  renderNotice()
  await screen.findByRole('img', { name: 'Reads: 12' })
  scrollNotice(800)
  const retry = await screen.findByRole('button', {
    name: 'Retry marking as read',
  })
  expect(screen.getByRole('img', { name: 'Reads: 12' })).toBeVisible()
  scrollNotice(800)
  expect(post).toHaveBeenCalledTimes(1)
  await user.click(retry)
  expect(await screen.findByRole('img', { name: 'Reads: 13' })).toBeVisible()
  expect(post).toHaveBeenCalledTimes(2)
})

test('a notice edit hides the old revision immediately and ignores an older pending like response', async () => {
  const user = userEvent.setup()
  const { get, post } = mockStats()
  let finishLike!: (response: Reply) => void
  post.mockImplementationOnce(
    () =>
      new Promise<Reply>((resolve) => {
        finishLike = resolve
      })
  )
  const view = renderNotice()
  await user.click(await screen.findByRole('button', { name: 'Like notice' }))
  digest.mockResolvedValue(Uint8Array.from({ length: 32 }, () => 187).buffer)
  get.mockResolvedValue({
    data: {
      success: true,
      data: { ...initialStats, notice_hash: nextRevision, reads: 2, likes: 0 },
    },
  })
  view.rerender(
    <StrictMode>
      <QueryClientProvider client={client}>
        <NoticePanel notice='New notice revision' active />
      </QueryClientProvider>
    </StrictMode>
  )
  expect(
    screen.queryByRole('img', { name: 'Reads: 12' })
  ).not.toBeInTheDocument()
  expect(await screen.findByRole('img', { name: 'Reads: 2' })).toBeVisible()
  await act(async () =>
    finishLike({
      data: {
        success: true,
        data: { ...initialStats, likes: 4, liked_by_me: true },
      },
    })
  )
  expect(screen.getByRole('button', { name: 'Like notice' })).toHaveTextContent(
    '0'
  )
  expect(
    screen.queryByRole('button', { name: 'Unlike notice' })
  ).not.toBeInTheDocument()
})

test('switching readers while a like is pending never exposes the previous reader state', async () => {
  const user = userEvent.setup()
  const { get, post } = mockStats()
  let finishLike!: (response: Reply) => void
  post.mockImplementationOnce(
    () =>
      new Promise<Reply>((resolve) => {
        finishLike = resolve
      })
  )
  renderNotice()
  await user.click(await screen.findByRole('button', { name: 'Like notice' }))
  get.mockResolvedValue({
    data: { success: true, data: { ...initialStats, reads: 21, likes: 8 } },
  })
  act(() => signIn(8, 'another-session'))
  expect(await screen.findByRole('img', { name: 'Reads: 21' })).toBeVisible()
  await act(async () =>
    finishLike({
      data: {
        success: true,
        data: { ...initialStats, likes: 4, liked_by_me: true },
      },
    })
  )
  expect(screen.getByRole('button', { name: 'Like notice' })).toHaveTextContent(
    '8'
  )
  act(() => useAuthStore.getState().auth.reset())
  expect(
    screen.queryByRole('button', { name: /Like notice|Unlike notice/ })
  ).not.toBeInTheDocument()
})

test.each(['inactive', 'empty', 'loading'])(
  '%s notice makes no stats or interaction request',
  async (state) => {
    const { get, post, remove } = mockStats()
    render(
      <QueryClientProvider client={client}>
        <NoticePanel
          notice={state === 'empty' ? '  ' : 'Service notice'}
          active={state !== 'inactive'}
          loading={state === 'loading'}
        />
      </QueryClientProvider>
    )
    await act(async () => undefined)
    expect(get).not.toHaveBeenCalled()
    expect(post).not.toHaveBeenCalled()
    expect(remove).not.toHaveBeenCalled()
    expect(
      screen.queryByRole('button', { name: /Like notice|Unlike notice/ })
    ).not.toBeInTheDocument()
  }
)

test.each([false, true])(
  'the mounted Notice host refreshes cached A to published B before querying or writing B (body retry: %s)',
  async (failFirstBodyFetch) => {
    const user = userEvent.setup()
    vi.stubGlobal('crypto', webcrypto)
    const oldBody = 'Cached service notice A'
    const newBody = 'Published service notice B'
    const newHash = createHash('sha256').update(newBody, 'utf8').digest('hex')
    let saved = {
      notice_hash: newHash,
      reads: 2,
      likes: 0,
      read_by_me: false,
      liked_by_me: false,
    }
    let finishBody!: (response: {
      data: { success: true; data: string }
    }) => void
    let rejectBody!: (error: Error) => void
    let bodyFetches = 0
    let statsFetches = 0
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/notice/stats') {
        statsFetches += 1
        // The server stays on B for the entire test, including retries.
        return { data: { success: true, data: saved } }
      }
      if (url === '/api/notice') {
        bodyFetches += 1
        return new Promise((resolve, reject) => {
          finishBody = resolve
          rejectBody = reject
        })
      }
      throw new Error(`Unexpected notice query: ${url}`)
    })
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/notice/like') {
        saved = { ...saved, likes: 1, liked_by_me: true }
      } else if (url === '/api/notice/read') {
        saved = { ...saved, reads: 3, read_by_me: true }
      } else {
        throw new Error(`Unexpected notice write: ${url}`)
      }
      return { data: { success: true, data: saved } }
    })
    client.setQueryData(['notice'], { success: true, data: oldBody })
    client.setQueryData(['status'], {
      announcements_enabled: false,
      announcements: [],
    })
    render(
      <StrictMode>
        <QueryClientProvider client={client}>
          <NotificationCenter />
        </QueryClientProvider>
      </StrictMode>
    )
    const trigger = screen.getByRole('button', { name: 'Notifications' })
    expect(get).not.toHaveBeenCalled()
    await user.click(trigger)
    expect(
      await screen.findByText('Notice activity is unavailable')
    ).toBeVisible()
    expect(screen.getByText(oldBody)).toBeVisible()
    expect(
      screen.queryByRole('img', { name: /^Reads:/ })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Like notice' })
    ).not.toBeInTheDocument()
    expect(bodyFetches).toBe(0)
    expect(statsFetches).toBe(1)
    expect(post).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(bodyFetches).toBe(1))
    expect(screen.getByRole('button', { name: 'Retry' })).toBeDisabled()
    expect(
      screen.getByRole('group', { name: 'Notice activity' })
    ).toHaveAttribute('aria-busy', 'true')
    expect(statsFetches).toBe(1)
    expect(post).not.toHaveBeenCalled()
    if (failFirstBodyFetch) {
      await act(async () => rejectBody(new Error('Notice content unavailable')))
      await waitFor(() =>
        expect(screen.getByRole('button', { name: 'Retry' })).toBeEnabled()
      )
      expect(screen.getByText(oldBody)).toBeVisible()
      expect(
        screen.queryByRole('img', { name: /^Reads:/ })
      ).not.toBeInTheDocument()
      expect(statsFetches).toBe(1)
      await user.click(screen.getByRole('button', { name: 'Retry' }))
      await waitFor(() => expect(bodyFetches).toBe(2))
    }
    await act(async () =>
      finishBody({ data: { success: true, data: newBody } })
    )
    expect(await screen.findByText(newBody)).toBeVisible()
    expect(screen.queryByText(oldBody)).not.toBeInTheDocument()
    expect(await screen.findByRole('img', { name: 'Reads: 2' })).toBeVisible()
    expect(
      screen.queryByText('Notice activity is unavailable')
    ).not.toBeInTheDocument()
    expect(statsFetches).toBe(2)
    expect(post).not.toHaveBeenCalled()
    expect(useNotificationStore.getState().lastReadNotice).toBe(oldBody)
    expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
      'id:17',
    ])

    const like = screen.getByRole('button', { name: 'Like notice' })
    like.focus()
    await user.keyboard('{Enter}')
    const unlike = await screen.findByRole('button', { name: 'Unlike notice' })
    await waitFor(() => expect(unlike).toBeEnabled())
    expect(screen.getByRole('img', { name: 'Reads: 2' })).toBeVisible()
    scrollNotice(800)
    expect(await screen.findByRole('img', { name: 'Reads: 3' })).toBeVisible()
    expect(screen.getByText('Notice read')).toBeVisible()
    expect(post).toHaveBeenCalledTimes(2)
    for (const [url, body] of post.mock.calls) {
      expect(url).toMatch(/^\/api\/notice\/(like|read)$/)
      expect(body).toEqual({ notice_hash: newHash })
    }
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() =>
      expect(trigger).toHaveAttribute('aria-expanded', 'false')
    )
    await user.click(trigger)
    expect(await screen.findByText('Notice read')).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Unlike notice' })
    ).toHaveTextContent(/^1$/)
    expect(post).toHaveBeenCalledTimes(2)
    expect(useNotificationStore.getState().lastReadNotice).toBe(newBody)
  }
)

test('the mounted host activates Notice only on its tab and preserves Timeline numeric details and local notification state', async () => {
  const user = userEvent.setup()
  client.setQueryData(['notice'], { success: true, data: 'Service notice' })
  client.setQueryData(['status'], {
    announcements_enabled: true,
    announcements: [
      {
        id: 17,
        content: 'Timeline release',
        extra: 'Existing timeline details',
      },
    ],
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/announcements/stats') {
      return {
        data: {
          success: true,
          data: { 17: { reads: 0, likes: 0, liked_by_me: false } },
        },
      }
    }
    if (url === '/api/notice/stats') {
      return { data: { success: true, data: initialStats } }
    }
    throw new Error(`Unexpected notification query: ${url}`)
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { reads: 1, likes: 0, liked_by_me: false } },
  })
  useNotificationStore.setState({
    readAnnouncementKeys: [],
    closedUntilDate: 'preserved-date',
  })
  render(
    <QueryClientProvider client={client}>
      <NotificationCenter />
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('button', { name: 'Notifications' }))
  expect(screen.getByRole('tab', { name: 'Timeline' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(
    screen.queryByRole('group', { name: 'Notice activity' })
  ).not.toBeInTheDocument()
  expect(api.get).not.toHaveBeenCalledWith(
    '/api/notice/stats',
    expect.anything()
  )
  expect(useNotificationStore.getState().lastReadNotice).toBe('Service notice')
  expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
    'id:17',
  ])
  await user.click(screen.getByRole('tab', { name: 'Notice' }))
  expect(
    await screen.findByRole('group', { name: 'Notice activity' })
  ).toBeVisible()
  expect(await screen.findByRole('img', { name: 'Reads: 12' })).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('tab', { name: 'Timeline' }))
  expect(
    screen.queryByRole('group', { name: 'Notice activity' })
  ).not.toBeInTheDocument()
  const details = screen.getByRole('button', { name: 'Click for details' })
  details.focus()
  await user.keyboard('{Enter}')
  const dialog = await screen.findByRole('dialog', {
    name: 'Announcement Details',
  })
  expect(within(dialog).getByText('Existing timeline details')).toBeVisible()
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post).toHaveBeenCalledWith('/api/announcements/17/read')
  await user.keyboard('{Escape}')
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  expect(useNotificationStore.getState().closedUntilDate).toBe('preserved-date')
})

test.each([
  ['negative counts', { ...initialStats, reads: -1 }],
  ['missing viewer field', { ...initialStats, read_by_me: undefined }],
])(
  '%s stats leave content available and offer a stats retry without inventing zero counts',
  async (_name, payload) => {
    const user = userEvent.setup()
    const { get, post } = mockStats()
    get.mockResolvedValue({ data: { success: true, data: payload } })
    renderNotice()
    expect(
      await screen.findByText('Notice activity is unavailable')
    ).toBeVisible()
    expect(screen.getByText('Service notice')).toBeVisible()
    expect(
      screen.queryByRole('img', { name: /^Reads:/ })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Like notice' })
    ).not.toBeInTheDocument()
    get.mockResolvedValue({ data: { success: true, data: initialStats } })
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('img', { name: 'Reads: 12' })).toBeVisible()
    expect(post).not.toHaveBeenCalled()
  }
)

test('a failed revision hash leaves content readable and retryable without a permanently busy activity bar', async () => {
  const user = userEvent.setup()
  const { get, post } = mockStats()
  digest.mockRejectedValueOnce(new Error('Hash unavailable'))
  renderNotice()
  expect(
    await screen.findByText('Notice activity is unavailable')
  ).toBeVisible()
  expect(screen.getByText('Service notice')).toBeVisible()
  expect(
    screen.getByRole('group', { name: 'Notice activity' })
  ).toHaveAttribute('aria-busy', 'false')
  expect(get).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('img', { name: 'Reads: 12' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Like notice' })).toBeEnabled()
})

test('a background stats failure hides a previous success and still preserves content', async () => {
  const { get } = mockStats()
  renderNotice()
  await screen.findByRole('img', { name: 'Reads: 12' })
  get.mockRejectedValue(new Error('Stats unavailable'))
  await act(async () => {
    await client.invalidateQueries({ queryKey: ['notice', 'stats'] })
  })
  await waitFor(() =>
    expect(
      screen.queryByRole('img', { name: /^Reads:/ })
    ).not.toBeInTheDocument()
  )
  expect(screen.getByText('Service notice')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Retry' })).toBeEnabled()
})

test.each([
  [
    'en',
    en,
    'Notice content',
    'Notice activity',
    'Notice read',
    'Like notice',
    'Unlike notice',
  ],
  ['zhCN', zhCN, '通知内容', '通知互动', '已读', '点赞通知', '取消点赞通知'],
  ['zhTW', zhTW, '通知內容', '通知互動', '已讀', '按讚通知', '取消按讚通知'],
  [
    'fr',
    fr,
    'Contenu de l’avis',
    'Activité de l’avis',
    'Avis lu',
    'Aimer l’avis',
    'Ne plus aimer l’avis',
  ],
  [
    'ru',
    ru,
    'Содержимое уведомления',
    'Активность уведомления',
    'Прочитано',
    'Нравится уведомлению',
    'Убрать «нравится» у уведомления',
  ],
  [
    'ja',
    ja,
    '通知の内容',
    '通知のアクティビティ',
    '既読',
    '通知にいいね',
    '通知のいいねを取り消す',
  ],
  [
    'vi',
    viLocale,
    'Nội dung thông báo',
    'Hoạt động thông báo',
    'Đã đọc',
    'Thích thông báo',
    'Bỏ thích thông báo',
  ],
] as const)(
  '%s notice actions use the shipped translations and update when the language changes',
  async (
    language,
    resource,
    contentLabel,
    activityLabel,
    readLabel,
    likeLabel,
    unlikeLabel
  ) => {
    const user = userEvent.setup()
    const instance = i18next.createInstance()
    await instance.init({
      lng: language,
      fallbackLng: 'en',
      nsSeparator: false,
      resources: { en, [language]: resource },
      interpolation: { escapeValue: false },
    })
    mockStats({ ...initialStats, read_by_me: true })
    render(
      <I18nextProvider i18n={instance}>
        <QueryClientProvider client={client}>
          <NoticePanel notice='Service notice' active />
        </QueryClientProvider>
      </I18nextProvider>
    )
    const like = await screen.findByRole('button', { name: likeLabel })
    expect(screen.getByRole('region', { name: contentLabel })).toBeVisible()
    const activity = screen.getByRole('group', { name: activityLabel })
    expect(within(activity).getByText(readLabel)).toBeVisible()
    like.focus()
    await user.keyboard('{Enter}')
    const unlike = await screen.findByRole('button', { name: unlikeLabel })
    await waitFor(() => expect(unlike).toBeEnabled())
    expect(unlike).toHaveAttribute('aria-pressed', 'true')
    await act(async () => {
      await instance.changeLanguage('en')
    })
    expect(screen.getByRole('region', { name: 'Notice content' })).toBeVisible()
    expect(
      screen.getByRole('group', { name: 'Notice activity' })
    ).toContainElement(screen.getByRole('button', { name: 'Unlike notice' }))
    expect(screen.getByText('Notice read')).toBeVisible()
  }
)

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
  'notice counters respond to switching the interface language to %s',
  async (language, reads, likes) => {
    if (language !== 'en' && language !== 'invalid_locale') {
      i18next.addResourceBundle(language, 'translation', {
        'Notice activity': 'Notice activity',
      })
    }
    mockStats({ ...initialStats, reads: 1234, likes: 2345 })
    renderNotice()
    await screen.findByRole('img', { name: 'Reads: 1,234' })
    await act(async () => {
      await i18next.changeLanguage(language)
    })
    const activity = screen.getByRole('group', { name: 'Notice activity' })
    const counter = within(activity).getByRole('img', { name: /^Reads:/ })
    expect(counter).toHaveAttribute('aria-label', `Reads: ${reads}`)
    expect(counter.textContent).toBe(reads)
    expect(
      within(activity).getByRole('button', { name: 'Like notice' }).textContent
    ).toBe(likes)
  }
)
