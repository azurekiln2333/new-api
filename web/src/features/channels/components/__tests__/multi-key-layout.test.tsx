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
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { Channel, KeyStatus } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { MultiKeyManageDialog } from '../dialogs/multi-key-manage-dialog'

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
  models: 'model-a,model-b',
  group: 'default',
  used_quota: 0,
  other_info: '',
  remark: '',
  max_input_tokens: 0,
  channel_info: {
    is_multi_key: true,
    multi_key_size: 40,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
  settings: '{}',
}

const manyKeys: KeyStatus[] = Array.from({ length: 10 }, (_, index) => {
  let status = 1
  if (index === 1) status = 2
  if (index === 2) status = 3
  return { index, status, scope_mode: 'all' as const }
})

function DialogHarness({ target }: { target?: Channel }) {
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
          <OpenWithRow channel={target} />
        </ChannelsProvider>
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

let rerenderDialog: (target: Channel) => void = () => {}

function OpenWithRow(props: { channel?: Channel }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel ?? channel)
  }, [props.channel, setCurrentRow])
  return <MultiKeyManageDialog open onOpenChange={() => {}} />
}

const singleKeyChannel: Channel = {
  ...channel,
  id: 8,
  channel_info: {
    is_multi_key: false,
    multi_key_size: 0,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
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
  vi.spyOn(api, 'post').mockImplementation(handlePost)
  const rendered = render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  rerenderDialog = (target: Channel) => {
    rendered.rerender(
      <I18nextProvider i18n={i18n}>
        <DialogHarness target={target} />
      </I18nextProvider>
    )
  }
})

async function handlePost(url: string) {
  if (url === '/api/channel/multi_key/manage') {
    return {
      data: {
        success: true,
        data: {
          keys: manyKeys,
          total: 40,
          page: 1,
          page_size: 10,
          total_pages: 4,
          enabled_count: 38,
          manual_disabled_count: 1,
          auto_disabled_count: 1,
        },
      },
    }
  }
  return { data: { success: true } }
}

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

async function findKeyList() {
  await screen.findByRole('columnheader', { name: 'Actions' })
  return screen.getByRole('region', { name: 'API Keys' })
}

test('dialog widens beyond the default narrow width on desktop viewports', async () => {
  await findKeyList()

  expect(screen.getByRole('dialog')).toHaveClass('sm:max-w-[min(90vw,72rem)]')
})

test('the key list is the only scroll region and is keyboard focusable', async () => {
  const keyList = await findKeyList()

  expect(keyList).toHaveClass('overflow-auto', 'min-h-0', 'flex-1')
  expect(keyList).toHaveAttribute('tabindex', '0')
  expect(screen.getByRole('dialog')).toContainElement(keyList)
})

test('statistics, toolbar and pagination stay outside the scrolling key list', async () => {
  const keyList = await findKeyList()
  const dialog = within(screen.getByRole('dialog'))

  expect(keyList).not.toContainElement(
    dialog.getByText('Manual Disabled', { selector: 'div' })
  )
  expect(keyList).not.toContainElement(
    dialog.getByText('Auto Disabled', { selector: 'div' })
  )
  expect(keyList).not.toContainElement(
    screen.getByRole('button', { name: 'Refresh' })
  )
  expect(keyList).not.toContainElement(screen.getByText('Page 1 of 4'))
})

test('the toolbar offers exactly one refresh control', async () => {
  await findKeyList()
  const dialog = within(screen.getByRole('dialog'))

  expect(dialog.getAllByRole('button', { name: /^Refresh/ })).toHaveLength(1)
  expect(
    dialog.queryByRole('button', { name: 'Refresh concurrency' })
  ).not.toBeInTheDocument()
  expect(dialog.getByRole('button', { name: 'Refresh' })).toHaveAttribute(
    'aria-busy',
    'false'
  )
})

test('R35 displays Key ID, Name and Key first, preserves the other columns and keeps Status immediately before pinned Actions', async () => {
  await findKeyList()
  expect(
    screen.getAllByRole('columnheader').map((header) => header.textContent)
  ).toEqual([
    'Key ID',
    'Name',
    'Key',
    'Allowed Models',
    'Remark',
    'Concurrency group',
    'Priority',
    'Weight',
    'Quota',
    'Bound User',
    'Disabled Reason',
    'Disabled Time',
    'Status',
    'Actions',
  ])
})

test('column headers stick to the top of the key list', async () => {
  await findKeyList()

  expect(screen.getByRole('columnheader', { name: 'Status' })).toHaveClass(
    'sticky',
    'top-0'
  )
})

test('per-key actions stay pinned to the right edge without wrapping', async () => {
  await findKeyList()
  const [firstMenu] = screen.getAllByRole('button', { name: 'Open menu' })

  expect(screen.getByRole('columnheader', { name: 'Actions' })).toHaveClass(
    'sticky',
    'top-0',
    'right-0'
  )
  expect(firstMenu.closest('td')).toHaveClass('sticky', 'right-0')
  expect(firstMenu.parentElement).toHaveClass('flex-nowrap')
})

test('disabled Key rows and sticky actions stay gray on hover and menu expansion without graying enabled rows', async () => {
  const keyList = await findKeyList()
  const user = userEvent.setup()
  const enabledHoverBackground =
    'group-hover:[background-color:color-mix(in_oklch,var(--muted)_50%,var(--popover))]'
  const sharedRowBackground =
    '[background-color:color-mix(in_oklch,var(--muted)_50%,var(--background))]'
  const enabledRow = within(keyList).getByRole('row', { name: /\b1\.\s*-/ })
  expect(enabledRow).not.toHaveClass('bg-muted')
  expect(
    within(enabledRow).getByRole('button', { name: 'Open menu' }).closest('td')
  ).toHaveClass('bg-popover', enabledHoverBackground)
  for (const { name, status } of [
    { name: /\b2\.\s*-/, status: 'Manual Disabled' },
    { name: /\b3\.\s*-/, status: 'Auto Disabled' },
  ]) {
    const row = within(keyList).getByRole('row', { name })
    const menuTrigger = within(row).getByRole('button', { name: 'Open menu' })
    const actionsCell = menuTrigger.closest('td')
    await user.hover(row)
    expect(row).toHaveClass('bg-muted', 'hover:[background-color:var(--muted)]')
    expect(row).not.toHaveClass(`hover:${sharedRowBackground}`)
    expect(within(row).getByRole('button', { name: 'Enable' })).toBeEnabled()
    await user.click(menuTrigger)
    const menu = await screen.findByRole('menu')
    expect(menu).toBeVisible()
    expect(menuTrigger).toHaveAttribute('aria-expanded', 'true')
    expect(within(row).getByText(status)).toBeVisible()
    expect(row).toHaveClass(
      'bg-muted',
      'has-aria-expanded:[background-color:var(--muted)]'
    )
    expect(row).not.toHaveClass(`has-aria-expanded:${sharedRowBackground}`)
    expect(actionsCell).toHaveClass('sticky', 'right-0', 'bg-muted')
    expect(actionsCell).not.toHaveClass(enabledHoverBackground)
    await user.keyboard('{Escape}')
    await waitFor(() => expect(menu).not.toBeInTheDocument())
    expect(menuTrigger).toHaveAttribute('aria-expanded', 'false')
  }
})

test('opening the models editor keeps it outside the scrolling key list', async () => {
  const keyList = await findKeyList()
  const user = userEvent.setup()
  const editableKeys = manyKeys.map((key, index) =>
    index === 0 ? { ...key, id: '1001', rev: 2 } : key
  )
  // The single toolbar refresh runs the concurrency reconciliation for an
  // operator; the dialog's registered projection reloads the Key list.
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/channel/concurrency/refresh') {
      return {
        data: {
          success: true,
          data: { expired_owners: 0, retired_boot_owners: 0 },
        },
      }
    }
    if (url === '/api/channel/multi_key/manage') {
      return {
        data: {
          success: true,
          data: {
            keys: editableKeys,
            total: 40,
            page: 1,
            page_size: 10,
            total_pages: 4,
            revision: 10,
            enabled_count: 38,
            manual_disabled_count: 1,
            auto_disabled_count: 1,
          },
        },
      }
    }
    return { data: { success: true } }
  })

  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() =>
    expect(screen.getByRole('row', { name: /1001/ })).toBeVisible()
  )
  await user.click(screen.getAllByRole('button', { name: 'Open menu' })[0])
  await user.click(await screen.findByRole('menuitem', { name: 'Edit' }))

  const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  const modelsSelect = within(editor).getByRole('switch', {
    name: 'All models',
  })
  expect(keyList).not.toContainElement(modelsSelect)
  expect(within(editor).getByRole('button', { name: 'Save' })).toBeVisible()
})

test('the Edit Key dialog widens to a readable desktop width and never overflows horizontally', async () => {
  await findKeyList()
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/channel/concurrency/refresh') {
      return {
        data: {
          success: true,
          data: { expired_owners: 0, retired_boot_owners: 0 },
        },
      }
    }
    if (url === '/api/channel/multi_key/manage') {
      return {
        data: {
          success: true,
          data: {
            keys: manyKeys.map((key, index) =>
              index === 0 ? { ...key, id: '1001', rev: 2 } : key
            ),
            total: 40,
            page: 1,
            page_size: 10,
            total_pages: 4,
            revision: 10,
          },
        },
      }
    }
    return { data: { success: true } }
  })

  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() =>
    expect(screen.getByRole('row', { name: /1001/ })).toBeVisible()
  )
  await user.click(screen.getAllByRole('button', { name: 'Open menu' })[0])
  await user.click(await screen.findByRole('menuitem', { name: 'Edit' }))

  const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  // A viewport-relative width keeps long model names and Key IDs wrapping
  // instead of pushing the dialog past the screen edges.
  expect(editor).toHaveClass('w-[min(96vw,56rem)]', 'min-w-0')
  expect(editor).toHaveClass('sm:max-w-[min(96vw,56rem)]')
  expect(editor).not.toHaveClass('sm:max-w-2xl')
  const scroller = editor.querySelector(':scope > div.overscroll-contain')
  expect(scroller).not.toBeNull()
  expect(scroller).toHaveClass('overflow-x-hidden')
})

test('clicking the single toolbar refresh reconciles concurrency and reloads the Key list', async () => {
  await findKeyList()
  const user = userEvent.setup()
  const posted: string[] = []
  vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    posted.push(url)
    if (url === '/api/channel/concurrency/refresh') {
      return {
        data: {
          success: true,
          data: { expired_owners: 0, retired_boot_owners: 0 },
        },
      }
    }
    const request = body as { action: string }
    expect(request.action).toBe('get_key_status')
    const calls = posted.filter((called) => called === url).length
    return {
      data: {
        success: true,
        data: {
          keys: [
            {
              id: '701',
              index: 0,
              rev: 1,
              status: 1,
              name: calls === 1 ? 'Before refresh' : 'After refresh',
            },
          ],
          total: 1,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 1,
          manual_disabled_count: 0,
          auto_disabled_count: 0,
        },
      },
    }
  })

  const dialog = within(screen.getByRole('dialog'))
  const refresh = dialog.getByRole('button', { name: 'Refresh' })
  expect(dialog.getAllByRole('button', { name: /^Refresh/ })).toHaveLength(1)
  expect(refresh).toHaveAttribute('aria-busy', 'false')
  await user.click(refresh)
  await waitFor(() =>
    expect(posted).toContain('/api/channel/concurrency/refresh')
  )
  await waitFor(() =>
    expect(
      posted.filter((called) => called === '/api/channel/multi_key/manage')
    ).toHaveLength(1)
  )
  expect(refresh).toBeEnabled()
  expect(refresh).toHaveAttribute('aria-busy', 'false')
})

test('a single-Key dialog also exposes only the merged refresh control', async () => {
  await findKeyList()
  rerenderDialog(singleKeyChannel)

  const dialog = within(await screen.findByRole('alertdialog'))
  const refresh = await dialog.findByRole('button', { name: 'Refresh' })
  expect(dialog.getAllByRole('button', { name: /^Refresh/ })).toHaveLength(1)
  expect(
    dialog.queryByRole('button', { name: 'Refresh concurrency' })
  ).not.toBeInTheDocument()
  expect(refresh).toBeEnabled()
})
