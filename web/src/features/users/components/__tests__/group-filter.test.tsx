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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { Route as UsersRoute } from '@/routes/_authenticated/users/index'
import { useAuthStore } from '@/stores/auth-store'

import { UsersProvider } from '../users-provider'
import { UsersTable } from '../users-table'

const clients: QueryClient[] = []
const languageBundles: string[] = []
const premiumSearchUrl =
  '/api/user/search?keyword=&group=premium&p=1&page_size=20'

beforeEach(async () => {
  await i18next.changeLanguage('en')
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
})

afterEach(async () => {
  clients.splice(0).forEach((client) => client.clear())
  localStorage.clear()
  useAuthStore.getState().auth.reset()
  for (const language of languageBundles.splice(0)) {
    i18next.removeResourceBundle(language, 'translation')
  }
  await i18next.changeLanguage('en')
})

async function renderUsers(
  initialEntry = '/users/',
  options: {
    omitCounts?: boolean
    empty?: boolean
    fail?: boolean
    totalUsers?: number
    waitForGroup?: Promise<void>
  } = {}
) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default', 'premium'] } }
    }
    if (options.fail) {
      return { data: { success: false, message: 'Failed to load users' } }
    }
    const filtered = String(url).includes('group=premium')
    if (filtered) await options.waitForGroup
    const total = filtered ? 3 : 12
    return {
      data: {
        success: true,
        counts: options.omitCounts
          ? undefined
          : {
              total: options.totalUsers ?? 12,
              enabled: 8,
              disabled: 3,
              filtered: options.empty ? 0 : total,
            },
        data: {
          items: options.empty
            ? []
            : [
                {
                  id: 2,
                  username: 'premium-user',
                  display_name: '',
                  role: 1,
                  status: 1,
                  quota: 0,
                  used_quota: 0,
                  request_count: 0,
                  group: 'premium',
                },
              ],
          total: options.empty ? 0 : total,
        },
      },
    }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const users = createRoute({
    getParentRoute: () => auth,
    path: 'users/',
    validateSearch: UsersRoute.options.validateSearch,
    component: () => (
      <TooltipProvider>
        <UsersProvider>
          <UsersTable />
        </UsersProvider>
      </TooltipProvider>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([users])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  if (options.empty || options.fail) {
    await screen.findByText('No Users Found')
  } else {
    await screen.findByText('premium-user')
  }
  return { get, router }
}

// The User Group column header is a sort menu with the same name; the
// filter chip is the one that opens a dialog.
function getGroupFilterTrigger() {
  const trigger = screen
    .getAllByRole('button', { name: /^User Group/ })
    .find((button) => button.getAttribute('aria-haspopup') === 'dialog')
  expect(trigger).toBeDefined()
  return trigger as HTMLElement
}

it('searches only the selected user group and lists all users again after the filter is cleared', async () => {
  const user = userEvent.setup()
  const { get, router } = await renderUsers()
  expect(get).toHaveBeenCalledWith('/api/user/', {
    params: { p: 1, page_size: 20 },
  })

  await user.click(getGroupFilterTrigger())
  await user.click(await screen.findByRole('option', { name: /^premium/ }))

  await waitFor(() => expect(get).toHaveBeenLastCalledWith(premiumSearchUrl))
  expect(router.state.location.search).toMatchObject({ group: ['premium'] })
  expect(getGroupFilterTrigger()).toHaveTextContent('premium')

  await user.click(screen.getByRole('option', { name: 'Clear filters' }))

  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/user/', {
      params: { p: 1, page_size: 20 },
    })
  )
  expect(router.state.location.search).not.toHaveProperty('group')
})

it('shows global summary tiles and updates the count beside User Group when the group changes', async () => {
  const user = userEvent.setup()
  await renderUsers()

  const filters = screen.getByRole('region', { name: 'User filters' })
  expect(
    within(filters).getByPlaceholderText('Filter by username, name or email...')
  ).toBeVisible()
  const summary = screen.getByRole('group', { name: 'User statistics' })
  for (const [label, value] of [
    ['Total users', '12'],
    ['Normal', '8'],
    ['Banned', '3'],
    ['Filtered', '12'],
  ]) {
    expect(within(summary).getByText(label).parentElement).toHaveTextContent(
      value
    )
  }
  const count = screen.getByRole('status', { name: 'Filtered users' })
  expect(count).toHaveTextContent('12 users')
  expect(getGroupFilterTrigger().parentElement).toContainElement(count)

  await user.click(getGroupFilterTrigger())
  await user.click(await screen.findByRole('option', { name: /^premium/ }))

  await waitFor(() => expect(count).toHaveTextContent('3 users'))
  for (const [label, value] of [
    ['Filtered', '3'],
    ['Total users', '12'],
    ['Normal', '8'],
    ['Banned', '3'],
  ]) {
    expect(within(summary).getByText(label).parentElement).toHaveTextContent(
      value
    )
  }
})

it('shows zero matches while retaining global totals when the filters return no users', async () => {
  await renderUsers('/users/?group=%5B%22premium%22%5D', { empty: true })

  const summary = screen.getByRole('group', { name: 'User statistics' })
  expect(
    within(summary).getByText('Total users').parentElement
  ).toHaveTextContent('12')
  expect(within(summary).getByText('Filtered').parentElement).toHaveTextContent(
    '0'
  )
  expect(
    screen.getByRole('status', { name: 'Filtered users' })
  ).toHaveTextContent('0 users')
})

it('uses the list total for filtered users without inventing global totals from an older API response', async () => {
  await renderUsers('/users/?group=%5B%22premium%22%5D', { omitCounts: true })

  const summary = screen.getByRole('group', { name: 'User statistics' })
  for (const label of ['Total users', 'Normal', 'Banned']) {
    expect(within(summary).getByText(label).parentElement).toHaveTextContent(
      '—'
    )
  }
  expect(within(summary).getByText('Filtered').parentElement).toHaveTextContent(
    '3'
  )
  expect(
    screen.getByRole('status', { name: 'Filtered users' })
  ).toHaveTextContent('3 users')
})

it('shows unavailable counts rather than zero when the list request fails', async () => {
  await renderUsers('/users/', { fail: true })

  const summary = screen.getByRole('group', { name: 'User statistics' })
  for (const label of ['Total users', 'Normal', 'Banned', 'Filtered']) {
    expect(within(summary).getByText(label).parentElement).toHaveTextContent(
      '—'
    )
  }
  expect(
    screen.getByRole('status', { name: 'Filtered users' })
  ).toHaveTextContent('—')
})

it('does not present the previous filter count as the new result while a group request is pending', async () => {
  let releaseGroup = () => {}
  const waitForGroup = new Promise<void>((resolve) => {
    releaseGroup = resolve
  })
  const user = userEvent.setup()
  await renderUsers('/users/', { waitForGroup })

  await user.click(getGroupFilterTrigger())
  await user.click(await screen.findByRole('option', { name: /^premium/ }))
  const count = screen.getByRole('status', { name: 'Filtered users' })
  await waitFor(() => {
    expect(count).toHaveAttribute('aria-busy', 'true')
    expect(count).toHaveTextContent('—')
  })
  await act(async () => releaseGroup())
  await waitFor(() => expect(count).toHaveTextContent('3 users'))
  expect(count).toHaveAttribute('aria-busy', 'false')
})

it.each([
  ['en', '12,345'],
  ['zhCN', '12,345'],
  ['zhTW', '12,345'],
  ['fr', '12\u202f345'],
  ['ja', '12,345'],
  ['ru', '12\u00a0345'],
  ['vi', '12.345'],
  ['invalid_locale', '12,345'],
])(
  '%s counts reformat after switching language',
  async (language, expected) => {
    // The test environment has an empty English bundle. Give this locale the
    // two queried labels so resolvedLanguage does not fall back to English.
    for (const bundle of new Set([language, 'vi'])) {
      if (bundle === 'en') continue
      i18next.addResourceBundle(bundle, 'translation', {
        'User statistics': 'User statistics',
        'Total users': 'Total users',
      })
      languageBundles.push(bundle)
    }
    await i18next.changeLanguage(language)
    await renderUsers('/users/', { totalUsers: 12345 })

    const total = within(
      screen.getByRole('group', { name: 'User statistics' })
    ).getByText('Total users').parentElement
    // Read raw text so NBSP grouping remains distinct from an ordinary space.
    expect(total?.textContent).toBe(`Total users${expected}`)
    await act(async () => {
      await i18next.changeLanguage('vi')
    })
    await waitFor(() => expect(total?.textContent).toBe('Total users12.345'))
  }
)

it('restores the user group filter from the page URL on load', async () => {
  const { get } = await renderUsers('/users/?group=%5B%22premium%22%5D')

  expect(get).toHaveBeenCalledWith(premiumSearchUrl)
  expect(get).not.toHaveBeenCalledWith('/api/user/', expect.anything())
  expect(getGroupFilterTrigger()).toHaveTextContent('premium')
})
