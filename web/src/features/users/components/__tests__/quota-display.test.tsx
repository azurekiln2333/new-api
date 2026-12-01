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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { formatTimestampToDate } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { userSchema } from '../../types'
import { useUsersColumns } from '../users-columns'
import { UsersProvider } from '../users-provider'
import { UsersTable } from '../users-table'

const clients: QueryClient[] = []
const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

function QuotaTable(props: {
  remaining: number
  used: number
  subscriptionBalanceUsed?: number | null
  includeSubscription?: boolean
}) {
  const columnIds = ['quota', 'used_quota']
  if (props.includeSubscription) {
    columnIds.push('subscription_balance_used_quota')
  }
  const columns = useUsersColumns().filter((column) =>
    columnIds.includes(
      column.id ?? ('accessorKey' in column ? String(column.accessorKey) : '')
    )
  )
  const table = useReactTable({
    columns,
    data: [
      userSchema.parse({
        id: 1,
        username: 'test',
        display_name: '',
        role: 1,
        status: 1,
        quota: props.remaining,
        used_quota: props.used,
        subscription_balance_used_quota: props.subscriptionBalanceUsed,
        request_count: 0,
        group: 'default',
      }),
    ],
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <table>
      <thead>
        {table.getHeaderGroups().map((group) => (
          <tr key={group.id}>
            {group.headers.map((header) => (
              <th key={header.id} data-sortable={header.column.getCanSort()}>
                {flexRender(
                  header.column.columnDef.header,
                  header.getContext()
                )}
              </th>
            ))}
          </tr>
        ))}
      </thead>
      <tbody>
        {table.getRowModel().rows.map((row) => (
          <tr key={row.id}>
            {row.getVisibleCells().map((cell) => (
              <td key={cell.id}>
                {flexRender(cell.column.columnDef.cell, cell.getContext())}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})
afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

it('shows balance and total used in separate sortable columns and opens quota details on click', async () => {
  render(
    <I18nextProvider i18n={i18n}>
      <QuotaTable remaining={1900} used={1100} />
    </I18nextProvider>
  )
  expect(
    screen.getByRole('columnheader', { name: 'Available Balance ($)' })
  ).toHaveAttribute('data-sortable', 'true')
  expect(
    screen.getByRole('columnheader', { name: 'Total Used ($)' })
  ).toHaveAttribute('data-sortable', 'true')
  expect(screen.getAllByRole('columnheader')).toHaveLength(2)
  const cells = screen.getAllByRole('cell')
  expect(within(cells[0]).getByText('0.0038')).toBeInTheDocument()
  expect(cells).toHaveLength(2)
  expect(
    within(cells[0]).queryByText('Available Balance')
  ).not.toBeInTheDocument()
  expect(within(cells[0]).queryByText('0.0022')).not.toBeInTheDocument()
  expect(within(cells[1]).getByText('0.0022')).toBeInTheDocument()
  expect(screen.queryByText('Used amount')).not.toBeInTheDocument()
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  expect(screen.queryByText('0.006')).not.toBeInTheDocument()
  const trigger = screen.getByRole('button', {
    name: 'Available Balance 0.0038; Used amount 0.0022',
  })
  await userEvent.click(trigger)
  const detail = await screen.findByRole('dialog', { name: 'Quota ($)' })
  expect(within(detail).getByText('Available Balance')).toBeInTheDocument()
  expect(within(detail).getByText('Total Used')).toBeInTheDocument()
  expect(within(detail).getByText('0.0038')).toBeInTheDocument()
  expect(within(detail).getByText('0.0022')).toBeInTheDocument()
  expect(within(detail).queryByRole('progressbar')).not.toBeInTheDocument()
  await userEvent.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(trigger).toHaveFocus()
})

it.each([
  { display: 'USD', unit: '$', expected: '15' },
  { display: 'CNY', unit: '¥', expected: '105' },
  { display: 'CUSTOM', unit: '🐱', expected: '30' },
  { display: 'TOKENS', unit: 'Tokens', expected: '7500k' },
] as const)(
  'shows subscription purchases separately without enabling server sorting in $display mode',
  ({ display, unit, expected }) => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: display,
        usdExchangeRate: 7,
        customCurrencySymbol: '🐱',
        customCurrencyExchangeRate: 2,
      },
    })
    render(
      <I18nextProvider i18n={i18n}>
        <QuotaTable
          remaining={500000}
          used={1000000}
          subscriptionBalanceUsed={7500000}
          includeSubscription
        />
      </I18nextProvider>
    )
    expect(
      screen.getByRole('columnheader', {
        name: `Subscription Balance Used (${unit})`,
      })
    ).toHaveAttribute('data-sortable', 'false')
    const cells = screen.getAllByRole('cell')
    expect(cells).toHaveLength(3)
    expect(cells[2].textContent).toBe(expected)
    expect(cells[0].textContent).not.toBe(expected)
    expect(cells[1].textContent).not.toBe(expected)
  }
)

it.each([
  { subscriptionBalanceUsed: undefined, expected: '—' },
  { subscriptionBalanceUsed: null, expected: '—' },
  { subscriptionBalanceUsed: 0, expected: '0' },
])(
  'distinguishes an absent subscription purchase total from a recorded zero ($expected)',
  ({ subscriptionBalanceUsed, expected }) => {
    render(
      <I18nextProvider i18n={i18n}>
        <QuotaTable
          remaining={1900}
          used={1100}
          subscriptionBalanceUsed={subscriptionBalanceUsed}
          includeSubscription
        />
      </I18nextProvider>
    )
    expect(screen.getAllByRole('cell')[2].textContent).toBe(expected)
  }
)

it.each([
  { language: 'en', expected: '15.5' },
  { language: 'zhCN', expected: '15.5' },
  { language: 'zhTW', expected: '15.5' },
  { language: 'fr', expected: '15,5' },
  { language: 'ru', expected: '15,5' },
  { language: 'ja', expected: '15.5' },
  { language: 'vi', expected: '15,5' },
  { language: 'invalid-language', expected: '15.5' },
])(
  'formats the subscription purchase total with the normalized $language locale',
  async ({ language, expected }) => {
    const localeI18n = createInstance()
    await localeI18n.init({
      lng: language,
      fallbackLng: 'en',
      resources: { [language]: { translation: {} } },
      initAsync: false,
    })
    render(
      <I18nextProvider i18n={localeI18n}>
        <QuotaTable
          remaining={500000}
          used={1000000}
          subscriptionBalanceUsed={7750000}
          includeSubscription
        />
      </I18nextProvider>
    )
    expect(screen.getAllByRole('cell')[2].textContent).toBe(expected)
  }
)

it.each([0, 500000])(
  'keeps zero balances and usage visible in their own columns (used=%s)',
  async (used) => {
    render(
      <I18nextProvider i18n={i18n}>
        <QuotaTable remaining={0} used={used} />
      </I18nextProvider>
    )
    if (used === 0) {
      expect(screen.getAllByRole('cell')[0]).toHaveTextContent(/^No Quota$/)
      expect(screen.getAllByRole('cell')[1]).toHaveTextContent(/^0$/)
      expect(screen.queryByText('Used amount')).not.toBeInTheDocument()
      await userEvent.click(screen.getByRole('button', { name: 'No Quota' }))
      const detail = await screen.findByRole('dialog', { name: 'Quota ($)' })
      expect(within(detail).getAllByText('0')).toHaveLength(2)
      return
    }
    expect(screen.queryByText('No Quota')).not.toBeInTheDocument()
    expect(
      within(screen.getAllByRole('cell')[0]).getByText('0')
    ).toBeInTheDocument()
    expect(
      within(screen.getAllByRole('cell')[1]).getByText('1')
    ).toBeInTheDocument()
  }
)

it('preserves negative balances in details opened with the keyboard', async () => {
  render(
    <I18nextProvider i18n={i18n}>
      <QuotaTable remaining={-500000} used={1000000} />
    </I18nextProvider>
  )
  expect(screen.getByText('-1')).toHaveClass('text-destructive')
  expect(screen.getByText('2')).toBeInTheDocument()
  await userEvent.tab()
  await userEvent.keyboard('{Enter}')
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('-1')).toBeInTheDocument()
  expect(within(detail).getByText('2')).toBeInTheDocument()
})

it('shows the custom symbol only in the column header', () => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CUSTOM',
      customCurrencySymbol: '🐱',
      customCurrencyExchangeRate: 1,
    },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QuotaTable remaining={1900} used={1100} />
    </I18nextProvider>
  )
  expect(
    screen.getByRole('columnheader', { name: 'Available Balance (🐱)' })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('columnheader', { name: 'Total Used (🐱)' })
  ).toBeInTheDocument()
  for (const cell of screen.getAllByRole('cell')) {
    expect(cell).not.toHaveTextContent('🐱')
  }
  expect(
    within(screen.getAllByRole('cell')[0]).getByText('0.0038')
  ).toBeInTheDocument()
  expect(
    within(screen.getAllByRole('cell')[1]).getByText('0.0022')
  ).toBeInTheDocument()
})

function UsersPage() {
  return (
    <TooltipProvider>
      <UsersProvider>
        <UsersTable />
      </UsersProvider>
    </TooltipProvider>
  )
}

async function renderUsersList(
  emptyInvitation = false,
  initialEntry = '/users/',
  total = 1
) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
  const usersResponse = {
    data: {
      success: true,
      data: {
        items: [
          {
            id: 2,
            username: 'long-user-name-for-table-layout',
            display_name: 'A display name',
            role: 1,
            status: 1,
            quota: 1900,
            used_quota: 1100,
            subscription_balance_used_quota: 7500000,
            request_count: 0,
            created_at: Math.floor(Date.now() / 1000) - 86400,
            last_login_at: Math.floor(Date.now() / 1000) - 20,
            group: 'default',
            aff_count: emptyInvitation ? 0 : 2,
            aff_history_quota: emptyInvitation ? 0 : 500000,
            inviter_id: emptyInvitation ? 0 : 42,
          },
        ],
        total,
      },
    },
  }
  const get = vi
    .spyOn(api, 'get')
    .mockImplementation(async (url) =>
      url === '/api/group/'
        ? { data: { success: true, data: ['default'] } }
        : usersResponse
    )
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const users = createRoute({
    getParentRoute: () => auth,
    path: 'users/',
    component: UsersPage,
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
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText('long-user-name-for-table-layout')
  return get
}

it('sends balance sorting to the server and keeps invitation details on two lines', async () => {
  const get = await renderUsersList()
  expect(
    screen.getByRole('columnheader', { name: 'User Group' })
  ).toBeInTheDocument()
  await userEvent.click(
    screen.getByRole('button', { name: 'Available Balance ($)' })
  )
  await userEvent.click(screen.getByRole('menuitem', { name: 'Desc' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith('/api/user/', {
      params: expect.objectContaining({ sort_by: 'quota', sort_order: 'desc' }),
    })
  )
  expect(
    screen.getByRole('button', { name: 'Total Used ($)' })
  ).toBeInTheDocument()
  const subscriptionHeader = screen.getByRole('columnheader', {
    name: 'Subscription Balance Used ($)',
  })
  expect(within(subscriptionHeader).queryByRole('button')).toBeNull()
  const row = screen.getByRole('row', {
    name: /long-user-name-for-table-layout/,
  })
  expect(within(row).getByText('15')).toBeInTheDocument()
  expect(within(row).getByText('0.0022')).toBeInTheDocument()
  expect(screen.getByText('Inviter ID: 42')).toBeInTheDocument()
  expect(screen.getByText(/Invited 2 users · Earnings:/)).toBeInTheDocument()
})

it('sends used balance sorting to the server and resets pagination', async () => {
  const get = await renderUsersList(false, '/users/?page=2&pageSize=20', 42)
  expect(get).toHaveBeenCalledWith('/api/user/', {
    params: expect.objectContaining({ p: 2, page_size: 20 }),
  })
  for (const [label, order] of [
    ['Asc', 'asc'],
    ['Desc', 'desc'],
  ] as const) {
    await userEvent.click(
      screen.getByRole('button', { name: 'Total Used ($)' })
    )
    await userEvent.click(screen.getByRole('menuitem', { name: label }))
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith('/api/user/', {
        params: expect.objectContaining({
          p: 1,
          page_size: 20,
          sort_by: 'used_quota',
          sort_order: order,
        }),
      })
    )
  }
})

it('preserves search and column filters when sorting used balance', async () => {
  const search = new URLSearchParams({
    page: '2',
    pageSize: '20',
    filter: 'long-user',
    group: '["default"]',
    role: '["1"]',
    status: '["1"]',
  })
  const get = await renderUsersList(false, `/users/?${search}`, 42)
  await userEvent.click(screen.getByRole('button', { name: 'Total Used ($)' }))
  await userEvent.click(screen.getByRole('menuitem', { name: 'Asc' }))
  await waitFor(() => {
    const request = get.mock.calls
      .map(([url]) => String(url))
      .reverse()
      .find((url) => url.includes('sort_by=used_quota'))
    expect(request).toBeDefined()
    const params = new URL(request ?? '', 'http://localhost').searchParams
    expect(Object.fromEntries(params)).toEqual({
      p: '1',
      page_size: '20',
      keyword: 'long-user',
      group: 'default',
      role: '1',
      status: '1',
      sort_by: 'used_quota',
      sort_order: 'asc',
    })
  })
})

it('shows separate balance and usage fields on mobile cards in Chinese', async () => {
  const originalMatchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...originalMatchMedia(query),
    matches: query.includes('max-width'),
  }))
  i18n.addResourceBundle('zh', 'translation', zh.translation)
  await i18n.changeLanguage('zh')
  try {
    await renderUsersList()
    expect(screen.getByText('可用余额 ($)')).toBeInTheDocument()
    expect(screen.getByText('累计已用 ($)')).toBeInTheDocument()
    expect(
      screen.getByText(`${i18n.t('Subscription Balance Used')} ($)`)
    ).toBeInTheDocument()
    expect(screen.getByText('15')).toBeInTheDocument()
    expect(screen.getByText('0.0038')).toBeInTheDocument()
    expect(screen.getByText('0.0022')).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    await userEvent.click(
      screen.getByRole('button', { name: /可用余额 0.0038/ })
    )
    const detail = await screen.findByRole('dialog', { name: '额度 ($)' })
    expect(within(detail).getByText('累计已用')).toBeInTheDocument()
    expect(within(detail).getByText('0.0022')).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
  } finally {
    await i18n.changeLanguage('en')
  }
})

it('combines creation and last login into one column with full dates visible directly', async () => {
  vi.spyOn(Date, 'now').mockReturnValue(Date.UTC(2026, 8, 8, 12))
  await renderUsersList(true)
  expect(screen.getByRole('columnheader', { name: /Time/ })).toBeInTheDocument()
  expect(
    screen.queryByRole('columnheader', { name: /Last Login/ })
  ).not.toBeInTheDocument()
  const row = screen.getByRole('row', {
    name: /long-user-name-for-table-layout/,
  })
  expect(within(row).getByText('—')).toBeInTheDocument()
  const times = within(row).getAllByRole('time')
  expect(times).toHaveLength(2)
  expect(times[0]).toHaveTextContent(
    formatTimestampToDate(Math.floor(Date.now() / 1000) - 86400)
  )
  expect(times[1]).toHaveTextContent(
    formatTimestampToDate(Math.floor(Date.now() / 1000) - 20)
  )
  expect(within(row).queryByText('Just now')).not.toBeInTheDocument()
  expect(within(row).getByText('Created')).toBeInTheDocument()
  expect(within(row).getByText('Last Login')).toBeInTheDocument()
  expect(screen.queryByText('No Inviter')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'View' }))
  await userEvent.click(screen.getByRole('menuitemcheckbox', { name: 'Time' }))
  expect(
    screen.queryByRole('columnheader', { name: /Time/ })
  ).not.toBeInTheDocument()
})

it('updates the header unit and converted amounts together when currency settings change', () => {
  render(
    <I18nextProvider i18n={i18n}>
      <QuotaTable
        remaining={500000}
        used={1000000}
        subscriptionBalanceUsed={7500000}
        includeSubscription
      />
    </I18nextProvider>
  )
  act(() =>
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 7,
      },
    })
  )
  expect(
    screen.getByRole('columnheader', { name: 'Available Balance (¥)' })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('columnheader', { name: 'Total Used (¥)' })
  ).toBeInTheDocument()
  expect(
    within(screen.getAllByRole('cell')[0]).getByText('7')
  ).toBeInTheDocument()
  expect(
    within(screen.getAllByRole('cell')[1]).getByText('14')
  ).toBeInTheDocument()
  expect(
    screen.getByRole('columnheader', {
      name: 'Subscription Balance Used (¥)',
    })
  ).toBeInTheDocument()
  expect(screen.getAllByRole('cell')[2]).toHaveTextContent(/^105$/)
  for (const cell of screen.getAllByRole('cell')) {
    expect(cell).not.toHaveTextContent('¥')
  }
})

it('labels raw quota mode as tokens without introducing a currency symbol', () => {
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'TOKENS' },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QuotaTable remaining={100} used={200} />
    </I18nextProvider>
  )
  expect(
    screen.getByRole('columnheader', { name: 'Available Balance (Tokens)' })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('columnheader', { name: 'Total Used (Tokens)' })
  ).toBeInTheDocument()
  expect(
    within(screen.getAllByRole('cell')[0]).getByText('100')
  ).toBeInTheDocument()
  expect(
    within(screen.getAllByRole('cell')[1]).getByText('200')
  ).toBeInTheDocument()
})

it('keeps the quota formatter for token balances when language changes', async () => {
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'TOKENS' },
  })
  const tokenI18n = createInstance()
  await tokenI18n.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: {
      en: { translation: { Tokens: 'Tokens' } },
      zhCN: { translation: { Tokens: '令牌' } },
    },
  })
  render(
    <I18nextProvider i18n={tokenI18n}>
      <QuotaTable
        remaining={318574217}
        used={1500000}
        subscriptionBalanceUsed={7500000}
        includeSubscription
      />
    </I18nextProvider>
  )
  expect(screen.getAllByRole('cell')[0]).toHaveTextContent('318574.2k')
  expect(screen.getAllByRole('cell')[1]).toHaveTextContent('1500k')
  expect(screen.getAllByRole('cell')[2]).toHaveTextContent(/^7500k$/)
  await act(() => tokenI18n.changeLanguage('zhCN'))
  expect(screen.getAllByRole('cell')[0]).toHaveTextContent('318574.2k')
  expect(screen.getAllByRole('cell')[1]).toHaveTextContent('1500k')
  expect(screen.getAllByRole('cell')[2]).toHaveTextContent(/^7500k$/)
  expect(
    screen.getByRole('columnheader', {
      name: 'Subscription Balance Used (令牌)',
    })
  ).toBeInTheDocument()
  await userEvent.click(screen.getByRole('button'))
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('318574.2k')).toBeVisible()
  expect(within(detail).getByText('1500k')).toBeVisible()
})
