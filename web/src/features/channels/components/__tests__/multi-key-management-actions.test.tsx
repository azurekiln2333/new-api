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
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useEffect, useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import { useKeyManagerPreferencesStore } from '@/stores/key-manager-preferences-store'

import type { Channel, KeyConcurrencyGroup, KeyStatus } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { MultiKeyManageDialog } from '../dialogs/multi-key-manage-dialog'

// Empty resources make every t() call return its English source string, so the
// assertions below match the exact text the console renders.
const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const originalAuth = useAuthStore.getState().auth
let client: QueryClient

const channel: Channel = {
  id: 7,
  type: 1,
  key: '',
  status: 1,
  name: 'multi',
  created_time: 0,
  test_time: 0,
  response_time: 0,
  other: '',
  balance: 0,
  balance_updated_time: 0,
  models: 'model-a',
  group: 'default',
  used_quota: 0,
  other_info: '',
  remark: '',
  max_input_tokens: 0,
  channel_info: {
    is_multi_key: true,
    multi_key_size: 3,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
  settings: '{}',
}

const GROUPS: KeyConcurrencyGroup[] = [
  {
    id: 'g1',
    name: 'Pool A',
    max_concurrent_requests: 10,
    assigned_keys: 1,
    current: 0,
    scope: 'instance',
    sample_time: 0,
  },
  {
    id: 'g2',
    name: 'Pool B',
    max_concurrent_requests: 5,
    assigned_keys: 0,
    current: 0,
    scope: 'instance',
    sample_time: 0,
  },
]

type ManageRequest = {
  action: string
  page?: number
  page_size?: number
  status?: number
  concurrency_group_filter?: string
  key_entry_id?: string
  expected_rev?: number
  expected_revision?: number
  remark?: string
  secret?: string
  name?: string
}

type PostBody = { data: unknown }

function keyStatusPage(
  keys: KeyStatus[],
  page: number,
  totalPages: number,
  revision = 10
) {
  return {
    data: {
      success: true,
      data: {
        keys,
        revision,
        total: keys.length * totalPages,
        page,
        page_size: 10,
        total_pages: totalPages,
        enabled_count: keys.length,
        manual_disabled_count: 0,
        auto_disabled_count: 0,
      },
    },
  }
}

function DialogHarness() {
  const [router] = useState(() =>
    createRouter({
      routeTree: createRootRoute(),
      history: createMemoryHistory({ initialEntries: ['/'] }),
    })
  )
  return (
    <QueryClientProvider client={client}>
      <RouterContextProvider router={router}>
        <ChannelsProvider>
          <OpenWithRow />
        </ChannelsProvider>
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

function OpenWithRow() {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(channel)
  }, [setCurrentRow])
  return <MultiKeyManageDialog open onOpenChange={() => {}} />
}

function renderDialog() {
  return render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
}

async function findKeyList() {
  await screen.findByRole('columnheader', { name: 'Actions' })
  return screen.getByRole('region', { name: 'API Keys' })
}

/** Reads the request body of every manage call that matches `action`. */
function manageCalls(action: string) {
  const post = api.post as unknown as {
    mock: { calls: unknown[][] }
  }
  return post.mock.calls
    .map(([, body]) => body as ManageRequest)
    .filter((body) => body.action === action)
}

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  useKeyManagerPreferencesStore.setState({ statusFilter: null })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  useKeyManagerPreferencesStore.setState({ statusFilter: null })
  vi.restoreAllMocks()
})

test('Batch Edit collects every row matching the active filter, not just the visible page', async () => {
  const visiblePage: KeyStatus[] = [
    {
      id: 'k1',
      rev: 3,
      index: 0,
      status: 1,
      key_preview: 'sk-aaaa',
      name: 'Alpha',
      remark: 'first',
      concurrency_group_id: 'g1',
    },
  ]
  const secondPage: KeyStatus[] = [
    {
      id: 'k2',
      rev: 4,
      index: 1,
      status: 1,
      key_preview: 'sk-bbbb',
      name: 'Beta',
      remark: 'second',
      concurrency_group_id: 'g1',
    },
  ]
  vi.spyOn(api, 'post').mockImplementation(
    async (_url, body): Promise<PostBody> => {
      const request = body as ManageRequest
      if (request.action === 'get_concurrency_groups') {
        return {
          data: {
            success: true,
            data: { revision: 10, concurrency_groups: GROUPS },
          },
        }
      }
      if (request.action !== 'get_key_status') {
        return { data: { success: true } }
      }
      // The manager table asks for its 10-row page; the batch entry must ask
      // for every match in one bounded page instead.
      if (request.page_size === 100) {
        return keyStatusPage(
          request.page === 1 ? visiblePage : secondPage,
          request.page ?? 1,
          2
        )
      }
      return keyStatusPage(visiblePage, 1, 2)
    }
  )
  const user = userEvent.setup()
  renderDialog()
  await findKeyList()

  await user.click(screen.getByRole('button', { name: 'Batch Edit' }))

  const batchDialog = await screen.findByRole('dialog', {
    name: 'Batch edit Keys',
  })
  await waitFor(() =>
    expect(within(batchDialog).getAllByTestId(/^batch-key-row-/)).toHaveLength(
      2
    )
  )
  expect(
    within(batchDialog).getByTestId('batch-key-row-k2')
  ).toBeInTheDocument()

  const bulkReads = manageCalls('get_key_status').filter(
    (request) => request.page_size === 100
  )
  expect(bulkReads.map((request) => request.page)).toEqual([1, 2])
  // The visible table page is not what the batch editor saves from.
  expect(bulkReads.every((request) => request.page_size === 100)).toBe(true)
})

test.each([false, true])(
  'Batch Edit chains revisions and refreshes after a partial failure (%s)',
  async (conflict) => {
    const report = vi.spyOn(toast, 'error')
    const keys: KeyStatus[] = [
      {
        id: 'k1',
        rev: 3,
        index: 0,
        status: 1,
        key_preview: 'sk-aaaa',
        name: 'Alpha',
        remark: 'first',
      },
      {
        id: 'k2',
        rev: 4,
        index: 1,
        status: 1,
        key_preview: 'sk-bbbb',
        name: 'Beta',
        remark: 'second',
      },
    ]
    let releaseFirst: (() => void) | undefined
    const firstSaveGate = new Promise<void>((resolve) => {
      releaseFirst = resolve
    })
    const saveBodies: ManageRequest[] = []
    vi.spyOn(api, 'post').mockImplementation(
      async (_url, body): Promise<PostBody> => {
        const request = body as ManageRequest
        if (request.action === 'get_concurrency_groups') {
          return {
            data: {
              success: true,
              data: { revision: 10, concurrency_groups: GROUPS },
            },
          }
        }
        if (request.action === 'get_key_status') {
          return keyStatusPage(keys, 1, 1)
        }
        if (request.action !== 'set_key_configuration') {
          return { data: { success: true } }
        }
        saveBodies.push(request)
        if (saveBodies.length === 1) {
          await firstSaveGate
          return {
            data: {
              success: true,
              data: { revision: 11, key_entry_id: 'k1', rev: 21 },
            },
          }
        }
        if (conflict) {
          return {
            data: {
              success: false,
              message: 'Channel key configuration changed, reload and retry',
            },
          }
        }
        return {
          data: {
            success: true,
            data: { revision: 12, key_entry_id: 'k2', rev: 22 },
          },
        }
      }
    )
    const user = userEvent.setup()
    renderDialog()
    await findKeyList()

    await user.click(screen.getByRole('button', { name: 'Batch Edit' }))
    const batchDialog = await screen.findByRole('dialog', {
      name: 'Batch edit Keys',
    })
    const firstRow = within(batchDialog).getByTestId('batch-key-row-k1')
    const firstRemark = within(firstRow).getByLabelText('Remark')
    await user.clear(firstRemark)
    await user.type(firstRemark, 'updated first')
    const secondRow = within(batchDialog).getByTestId('batch-key-row-k2')
    const secondRemark = within(secondRow).getByLabelText('Remark')
    await user.clear(secondRemark)
    await user.type(secondRemark, 'updated second')
    await user.click(
      within(batchDialog).getByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(saveBodies).toHaveLength(1))
    // The second write waits for the first response so it can chain its revision.
    expect(saveBodies).toHaveLength(1)
    expect(saveBodies[0]).toMatchObject({
      key_entry_id: 'k1',
      expected_rev: 3,
      expected_revision: 10,
      remark: 'updated first',
    })
    // A blank secret keeps the saved credential, so the field stays absent.
    expect(saveBodies[0]).not.toHaveProperty('secret')

    releaseFirst?.()
    await waitFor(() => expect(saveBodies).toHaveLength(2))
    expect(saveBodies[1]).toMatchObject({
      key_entry_id: 'k2',
      expected_rev: 4,
      expected_revision: 11,
      remark: 'updated second',
    })
    expect(saveBodies[1]).not.toHaveProperty('secret')

    await waitFor(() => expect(batchDialog).not.toBeInTheDocument())
    expect(manageCalls('get_key_status').length).toBeGreaterThan(2)
    if (conflict) {
      expect(report).toHaveBeenCalledWith(
        'Saved 1 of 2 Keys. Check the list before retrying.'
      )
    } else expect(report).not.toHaveBeenCalled()
    const saves = manageCalls('set_key_configuration')
    expect(saves.map((request) => request.key_entry_id)).toEqual(['k1', 'k2'])
  }
)

test('the concurrency filter offers every group, the ungrouped bucket and All groups', async () => {
  vi.spyOn(api, 'post').mockImplementation(
    async (_url, body): Promise<PostBody> => {
      const request = body as ManageRequest
      if (request.action === 'get_concurrency_groups') {
        return {
          data: {
            success: true,
            data: { revision: 10, concurrency_groups: GROUPS },
          },
        }
      }
      if (request.action === 'get_key_status') {
        return keyStatusPage(
          [
            {
              id: 'k1',
              rev: 3,
              index: 0,
              status: 1,
              key_preview: 'sk-aaaa',
              concurrency_group_id: 'g1',
            },
          ],
          1,
          1
        )
      }
      return { data: { success: true } }
    }
  )
  const user = userEvent.setup()
  renderDialog()
  await findKeyList()

  const filter = screen.getByRole('combobox', {
    name: 'Filter by concurrency group',
  })
  await user.click(filter)
  expect(
    await screen.findByRole('option', { name: 'All groups' })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('option', { name: 'No concurrency group' })
  ).toBeInTheDocument()
  expect(screen.getByRole('option', { name: 'Pool A' })).toBeInTheDocument()
  expect(screen.getByRole('option', { name: 'Pool B' })).toBeInTheDocument()
})

test('the concurrency filter stacks with the status filter and returns to the first page', async () => {
  vi.spyOn(api, 'post').mockImplementation(
    async (_url, body): Promise<PostBody> => {
      const request = body as ManageRequest
      if (request.action === 'get_concurrency_groups') {
        return {
          data: {
            success: true,
            data: { revision: 10, concurrency_groups: GROUPS },
          },
        }
      }
      if (request.action === 'get_key_status') {
        return keyStatusPage(
          [
            {
              id: 'k1',
              rev: 3,
              index: 0,
              status: 1,
              key_preview: 'sk-aaaa',
              concurrency_group_id: 'g1',
            },
          ],
          request.page ?? 1,
          3
        )
      }
      return { data: { success: true } }
    }
  )
  const user = userEvent.setup()
  renderDialog()
  await findKeyList()

  const statusFilter = screen.getByRole('combobox', { name: 'Status' })
  await user.click(statusFilter)
  await user.click(await screen.findByRole('option', { name: 'Enabled' }))
  await waitFor(() =>
    expect(
      manageCalls('get_key_status').some((request) => request.status === 1)
    ).toBe(true)
  )

  await user.click(screen.getByRole('button', { name: 'Next page' }))
  await waitFor(() =>
    expect(
      manageCalls('get_key_status').some((request) => request.page === 2)
    ).toBe(true)
  )

  await user.click(
    screen.getByRole('combobox', { name: 'Filter by concurrency group' })
  )
  await user.click(
    await screen.findByRole('option', { name: 'No concurrency group' })
  )

  await waitFor(() => {
    const stacked = manageCalls('get_key_status').filter(
      (request) => request.concurrency_group_filter === 'none'
    )
    expect(stacked.length).toBeGreaterThan(0)
    // A filter change restarts paging; the status filter keeps applying.
    expect(stacked.every((request) => request.page === 1)).toBe(true)
    expect(stacked.every((request) => request.status === 1)).toBe(true)
  })
})

test('paging keeps the concurrency filter and the status filter', async () => {
  vi.spyOn(api, 'post').mockImplementation(
    async (_url, body): Promise<PostBody> => {
      const request = body as ManageRequest
      if (request.action === 'get_concurrency_groups') {
        return {
          data: {
            success: true,
            data: { revision: 10, concurrency_groups: GROUPS },
          },
        }
      }
      if (request.action === 'get_key_status') {
        return keyStatusPage(
          [
            {
              id: 'k1',
              rev: 3,
              index: 0,
              status: 1,
              key_preview: 'sk-aaaa',
              concurrency_group_id: 'g1',
            },
          ],
          request.page ?? 1,
          3
        )
      }
      return { data: { success: true } }
    }
  )
  const user = userEvent.setup()
  renderDialog()
  await findKeyList()

  await user.click(screen.getByRole('combobox', { name: 'Status' }))
  await user.click(await screen.findByRole('option', { name: 'Enabled' }))
  await user.click(
    screen.getByRole('combobox', { name: 'Filter by concurrency group' })
  )
  await user.click(await screen.findByRole('option', { name: 'Pool A' }))
  await waitFor(() =>
    expect(
      manageCalls('get_key_status').some(
        (request) => request.concurrency_group_filter === 'g1'
      )
    ).toBe(true)
  )

  await user.click(screen.getByRole('button', { name: 'Next page' }))
  await waitFor(() => {
    const secondPage = manageCalls('get_key_status').filter(
      (request) => request.page === 2
    )
    expect(secondPage.length).toBeGreaterThan(0)
    expect(
      secondPage.every(
        (request) =>
          request.concurrency_group_filter === 'g1' && request.status === 1
      )
    ).toBe(true)
  })
})

test('All groups clears the concurrency filter while the status filter stays', async () => {
  vi.spyOn(api, 'post').mockImplementation(
    async (_url, body): Promise<PostBody> => {
      const request = body as ManageRequest
      if (request.action === 'get_concurrency_groups') {
        return {
          data: {
            success: true,
            data: { revision: 10, concurrency_groups: GROUPS },
          },
        }
      }
      if (request.action === 'get_key_status') {
        return keyStatusPage(
          [
            {
              id: 'k1',
              rev: 3,
              index: 0,
              status: 1,
              key_preview: 'sk-aaaa',
              concurrency_group_id: 'g1',
            },
          ],
          request.page ?? 1,
          2
        )
      }
      return { data: { success: true } }
    }
  )
  const user = userEvent.setup()
  renderDialog()
  await findKeyList()

  await user.click(screen.getByRole('combobox', { name: 'Status' }))
  await user.click(await screen.findByRole('option', { name: 'Enabled' }))
  await user.click(
    screen.getByRole('combobox', { name: 'Filter by concurrency group' })
  )
  await user.click(await screen.findByRole('option', { name: 'Pool A' }))
  await waitFor(() =>
    expect(
      manageCalls('get_key_status').some(
        (request) => request.concurrency_group_filter === 'g1'
      )
    ).toBe(true)
  )

  await user.click(
    screen.getByRole('combobox', { name: 'Filter by concurrency group' })
  )
  await user.click(await screen.findByRole('option', { name: 'All groups' }))

  await waitFor(() => {
    const cleared = manageCalls('get_key_status').at(-1)
    expect(cleared).toMatchObject({ page: 1, status: 1 })
    expect(cleared?.concurrency_group_filter).toBeUndefined()
  })
})

test('a saved group that the channel list has not caught up with keeps showing its current name', async () => {
  vi.spyOn(api, 'post').mockImplementation(
    async (_url, body): Promise<PostBody> => {
      const request = body as ManageRequest
      if (request.action === 'get_concurrency_groups') {
        return {
          data: {
            success: true,
            data: { revision: 10, concurrency_groups: GROUPS },
          },
        }
      }
      if (request.action === 'get_key_status') {
        return keyStatusPage(
          [
            {
              id: 'k1',
              rev: 3,
              index: 0,
              status: 1,
              key_preview: 'sk-aaaa',
              concurrency_group_id: 'g1',
            },
          ],
          1,
          1
        )
      }
      return { data: { success: true } }
    }
  )
  renderDialog()
  const keyList = await findKeyList()
  expect(within(keyList).getByText('Pool A')).toBeInTheDocument()
})
