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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import {
  completeCodeCreateOperation,
  getCodeCreateOperation,
} from '@/lib/code-create-operation'
import { formatTimestampToDate } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import type { Invitation } from '../api'
import { InvitationEditor } from '../components/invitation-editor'
import { InvitationCodes } from '../index'
import {
  buildInvitationLink,
  getInvitedCodeFromLocation,
  MAX_INVITATION_CODE_LENGTH,
} from '../lib/invitation-link'

const clients: QueryClient[] = []
const actor = { id: 1, username: 'admin', role: 100 }

function operationIdFromRequestConfig(config: unknown) {
  return (config as { params?: { operation_id?: string } } | undefined)?.params
    ?.operation_id
}

const item: Invitation = {
  id: 7,
  user_id: 19,
  key: 'private-invitation-code',
  name: 'Launch invitations',
  status: 1,
  created_time: 1,
  expired_time: 0,
  used_user_id: 0,
  used_time: 0,
}
beforeEach(() => {
  sessionStorage.clear()
  useAuthStore.getState().auth.setUser(actor)
})
afterEach(() => {
  cleanup()
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  sessionStorage.clear()
  localStorage.clear()
  window.getSelection()?.removeAllRanges()
  useAuthStore.getState().auth.setUser(null)
  window.history.replaceState({}, '', '/invitation-codes')
})

function queryClient() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  return client
}

async function renderManager(
  items: Invitation[],
  failure = false,
  mobile = false
) {
  const matchMedia = window.matchMedia.bind(window)
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches:
      query === '(max-width: 640px)' ? mobile : matchMedia(query).matches,
  }))
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  const get = vi.spyOn(api, 'get').mockImplementation(async () => {
    if (failure) throw new Error('offline')
    return { data: { success: true, data: { items, total: items.length } } }
  })
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const invitations = createRoute({
    getParentRoute: () => authenticated,
    path: 'invitation-codes/',
    component: InvitationCodes,
  })
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren([invitations])]),
    history: createMemoryHistory({ initialEntries: ['/invitation-codes'] }),
  })
  await router.load()
  const client = queryClient()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('button', { name: 'Generate invitation codes' })
  return {
    client,
    get,
    recover: () => {
      failure = false
    },
    removeItem: () => {
      items = []
    },
  }
}

function renderCreateEditor() {
  const saved = vi.fn()
  const result = render(
    <QueryClientProvider client={queryClient()}>
      <InvitationEditor onClose={vi.fn()} onSaved={saved} />
    </QueryClientProvider>
  )
  return { saved, user: userEvent.setup(), result }
}

it('generates a batch and returns the codes for export', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: ['code-a', 'code-b'],
      operation_id: 'replayed-operation',
      replayed: true,
      batch_id: '',
    },
  })
  const { saved, user } = renderCreateEditor()
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await user.clear(screen.getByRole('spinbutton', { name: 'Count' }))
  await user.type(screen.getByRole('spinbutton', { name: 'Count' }), '2')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(saved).toHaveBeenCalledWith({
      keys: ['code-a', 'code-b'],
      operationId: 'replayed-operation',
      creationBatchId: '',
      replayed: true,
    })
  )
  expect(post).toHaveBeenCalledWith(
    '/api/invitation/',
    { name: 'Launch', count: 2, expired_time: 0 },
    { params: { operation_id: expect.any(String) } }
  )
})

it.each(['lost response', 'server rejection'])(
  'reuses the invitation operation ID after %s for the same normalized payload',
  async (failure) => {
    const post = vi.spyOn(api, 'post')
    if (failure === 'lost response') {
      post.mockRejectedValueOnce(new Error('response lost'))
    } else {
      post.mockResolvedValueOnce({
        data: { success: false, message: 'Database temporarily unavailable' },
      })
    }
    post.mockResolvedValueOnce({
      data: {
        success: true,
        data: ['original-code'],
        replayed: true,
        batch_id: '',
      },
    })
    const { saved, user } = renderCreateEditor()
    const name = screen.getByRole('textbox', { name: 'Name' })
    await user.type(name, ' Launch ')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
    )
    expect(saved).not.toHaveBeenCalled()
    expect(operationIdFromRequestConfig(post.mock.calls[0]?.[2])).toBeTruthy()

    await user.clear(name)
    await user.type(name, 'Launch')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(saved).toHaveBeenCalledWith({
        keys: ['original-code'],
        operationId: '',
        creationBatchId: '',
        replayed: true,
      })
    )
    expect(post).toHaveBeenNthCalledWith(
      2,
      '/api/invitation/',
      { name: 'Launch', count: 1, expired_time: 0 },
      post.mock.calls[0]?.[2]
    )
  }
)

it('uses a new invitation operation ID when a failed create payload changes', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Database temporarily unavailable' },
  })
  const { saved, user } = renderCreateEditor()
  const name = screen.getByRole('textbox', { name: 'Name' })
  await user.type(name, 'Launch')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  const originalId = operationIdFromRequestConfig(post.mock.calls[0]?.[2])

  await user.clear(name)
  await user.type(name, 'Partners')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  expect(originalId).toBeTruthy()
  expect(post.mock.calls[1]?.[1]).toEqual({
    name: 'Partners',
    count: 1,
    expired_time: 0,
  })
  expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).toEqual(
    expect.any(String)
  )
  expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).not.toBe(
    originalId
  )
  expect(saved).not.toHaveBeenCalled()
})

it('uses a new invitation operation ID for another create after success', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: ['first-code'] } })
    .mockResolvedValueOnce({ data: { success: true, data: ['second-code'] } })
  const { saved, user } = renderCreateEditor()
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(saved).toHaveBeenCalledWith({
      keys: ['first-code'],
      operationId: '',
      creationBatchId: '',
      replayed: false,
    })
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  const originalId = operationIdFromRequestConfig(post.mock.calls[0]?.[2])

  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(saved).toHaveBeenLastCalledWith({
      keys: ['second-code'],
      operationId: '',
      creationBatchId: '',
      replayed: false,
    })
  )
  expect(post).toHaveBeenCalledTimes(2)
  expect(post.mock.calls[1]?.[1]).toEqual(post.mock.calls[0]?.[1])
  expect(originalId).toBeTruthy()
  expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).toEqual(
    expect.any(String)
  )
  expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).not.toBe(
    originalId
  )
})

it('recovers a lost invitation response after remount and clears only confirmed success', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce(new Error('response lost'))
    .mockResolvedValueOnce({
      data: { success: true, data: ['original-code'], replayed: true },
    })
    .mockResolvedValueOnce({ data: { success: true, data: ['fresh-code'] } })
  const first = renderCreateEditor()
  await first.user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await first.user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  const originalId = operationIdFromRequestConfig(post.mock.calls[0]?.[2])
  expect(originalId).toBeTruthy()
  expect(sessionStorage.length).toBe(1)
  first.result.unmount()

  const retry = renderCreateEditor()
  await retry.user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await retry.user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(retry.saved).toHaveBeenCalledWith({
      keys: ['original-code'],
      operationId: '',
      creationBatchId: '',
      replayed: true,
    })
  )
  expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).toBe(originalId)
  expect(sessionStorage.length).toBe(0)
  retry.result.unmount()

  const fresh = renderCreateEditor()
  await fresh.user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await fresh.user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(fresh.saved).toHaveBeenCalledWith({
      keys: ['fresh-code'],
      operationId: '',
      creationBatchId: '',
      replayed: false,
    })
  )
  expect(operationIdFromRequestConfig(post.mock.calls[2]?.[2])).not.toBe(
    originalId
  )
  expect(sessionStorage.length).toBe(0)
})

it.each([
  { label: 'another user', nextActor: { id: 2, username: 'other', role: 100 } },
  { label: 'another role', nextActor: { ...actor, role: 10 } },
])('isolates pending invitation creates for $label', async ({ nextActor }) => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Database temporarily unavailable' },
  })
  const first = renderCreateEditor()
  await first.user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await first.user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  const originalId = operationIdFromRequestConfig(post.mock.calls[0]?.[2])
  first.result.unmount()
  useAuthStore.getState().auth.setUser(nextActor)

  const next = renderCreateEditor()
  await next.user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await next.user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  expect(originalId).toBeTruthy()
  expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).not.toBe(
    originalId
  )
  next.result.unmount()
  useAuthStore.getState().auth.setUser(actor)

  const retry = renderCreateEditor()
  await retry.user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await retry.user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(3))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  expect(operationIdFromRequestConfig(post.mock.calls[2]?.[2])).toBe(originalId)
})

it('does not create invitations when browser storage cannot preserve the retry ID', async () => {
  const post = vi.spyOn(api, 'post')
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new Error('storage blocked')
  })
  const client = queryClient()
  const reportedError = vi.fn()
  client.setDefaultOptions({
    mutations: { retry: false, onError: reportedError },
  })
  render(
    <QueryClientProvider client={client}>
      <InvitationEditor onClose={vi.fn()} onSaved={vi.fn()} />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Launch')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(reportedError).toHaveBeenCalled())
  expect(post).not.toHaveBeenCalled()
  expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Launch')
})

it('keeps code types independent and never persists keys or auth data', () => {
  const input = {
    name: 'Launch',
    count: 1,
    expired_time: 0,
    quota: 500000,
    limit_per_user: true,
    key: 'generated-secret-code',
    access_token: 'private-auth-token',
  }
  const invitation = getCodeCreateOperation(actor, 'invitation', input)
  const redemption = getCodeCreateOperation(actor, 'redemption', input)
  expect(redemption.id).not.toBe(invitation.id)
  expect(getCodeCreateOperation(actor, 'invitation', input).id).toBe(
    invitation.id
  )
  expect(getCodeCreateOperation(actor, 'redemption', input).id).toBe(
    redemption.id
  )
  for (let index = 0; index < sessionStorage.length; index += 1) {
    const stored = sessionStorage.getItem(sessionStorage.key(index) ?? '')
    expect(stored).not.toContain(input.key)
    expect(stored).not.toContain(input.access_token)
  }
})

it('keeps a newer pending payload when an older create confirms success', () => {
  const input = { name: 'Launch', count: 1, expired_time: 0 }
  const first = getCodeCreateOperation(actor, 'invitation', input)
  const changedInput = { ...input, name: 'Partners' }
  const second = getCodeCreateOperation(actor, 'invitation', changedInput)
  completeCodeCreateOperation(first)
  expect(getCodeCreateOperation(actor, 'invitation', changedInput).id).toBe(
    second.id
  )
  completeCodeCreateOperation(second)
  expect(getCodeCreateOperation(actor, 'invitation', changedInput).id).not.toBe(
    second.id
  )
})

it('does not replay a confirmed invitation when storage cleanup fails', () => {
  const input = { name: 'Launch', count: 1, expired_time: 0 }
  const original = getCodeCreateOperation(actor, 'invitation', input)
  vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => undefined)
  completeCodeCreateOperation(original)
  const next = getCodeCreateOperation(actor, 'invitation', input)
  expect(next.id).not.toBe(original.id)
  expect(getCodeCreateOperation(actor, 'invitation', input).id).toBe(next.id)
})

it('keeps editing available after a rejected save and persists a successful retry', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Invitation code cannot be changed' },
    })
    .mockResolvedValue({ data: { success: true } })
  const saved = vi.fn()
  render(
    <QueryClientProvider client={queryClient()}>
      <InvitationEditor invitation={item} onClose={vi.fn()} onSaved={saved} />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.clear(screen.getByRole('textbox', { name: 'Name' }))
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Renamed')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  expect(saved).not.toHaveBeenCalled()
  expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Renamed')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(saved).toHaveBeenCalledWith({
      keys: [],
      operationId: '',
      creationBatchId: '',
      replayed: false,
    })
  )
  expect(put).toHaveBeenLastCalledWith('/api/invitation/', {
    id: 7,
    name: 'Renamed',
    expired_time: 0,
  })
})

it('shows a retry action on load failure and the empty state after recovery', async () => {
  const { recover } = await renderManager([], true)
  await screen.findByText('Failed to load invitation codes')
  recover()
  await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No invitation codes found')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Export current page' })
  ).toBeDisabled()
})

it.each([false, true])(
  'opens all invitation fields from a row/card click and restores focus after keyboard details (mobile=%s)',
  async (mobile) => {
    const used: Invitation = {
      ...item,
      status: 3,
      expired_time: 1_700_003_600,
      used_user_id: 42,
      used_time: 1_700_000_000,
    }
    await renderManager([used], false, mobile)
    const row = await screen.findByRole(mobile ? 'group' : 'row', {
      name: `Details #7: ${item.name}`,
    })
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await user.click(row)
    const dialog = await screen.findByRole('dialog', {
      name: 'Invitation code details',
    })
    expect(
      within(dialog)
        .getAllByRole('term')
        .map((field) => field.textContent)
    ).toEqual([
      'Full Code',
      'ID',
      'Name',
      'Status',
      'Created by',
      'Created time',
      'Expiration time',
      'Used by',
      'Used time',
    ])
    expect(
      within(dialog)
        .getAllByRole('definition')
        .map((field) => field.textContent)
    ).toEqual([
      item.key,
      '7',
      item.name,
      'Used (3)',
      '19',
      formatTimestampToDate(item.created_time),
      formatTimestampToDate(used.expired_time),
      '42',
      formatTimestampToDate(used.used_time),
    ])
    expect(within(dialog).getByText(item.key)).toHaveClass('wrap-anywhere')
    await user.click(
      within(dialog).getByRole('button', { name: 'Copy invitation code' })
    )
    expect(copy).toHaveBeenCalledWith(item.key)
    await user.keyboard('{Escape}')
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    expect(row).toHaveFocus()
    await user.keyboard('{Enter}')
    expect(
      await screen.findByRole('dialog', { name: 'Invitation code details' })
    ).toBeVisible()
  }
)

it.each([false, true])(
  'keeps invitation copy, selection, and menu actions independent from details (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await renderManager([item], false, mobile)
    const row = await screen.findByRole(mobile ? 'group' : 'row', {
      name: `Details #7: ${item.name}`,
    })
    await user.click(
      within(row).getByRole('button', { name: 'Copy invitation code' })
    )
    expect(copy).toHaveBeenCalledWith(item.key)
    expect(
      screen.queryByRole('dialog', { name: 'Invitation code details' })
    ).not.toBeInTheDocument()
    const checkbox = within(row).getByRole('checkbox')
    await user.click(checkbox)
    expect(checkbox).toBeChecked()
    if (mobile) expect(row).toHaveAttribute('data-state', 'selected')
    expect(checkbox).toHaveFocus()
    await user.keyboard(' ')
    expect(checkbox).not.toBeChecked()
    expect(checkbox).toHaveFocus()
    expect(
      screen.queryByRole('dialog', { name: 'Invitation code details' })
    ).not.toBeInTheDocument()
    const menu = within(row).getByRole('button', { name: 'Open menu' })
    menu.focus()
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('menu')).toBeVisible()
    await user.click(screen.getByRole('menuitem', { name: 'Edit' }))
    expect(
      await screen.findByRole('dialog', { name: 'Edit invitation code' })
    ).toBeVisible()
    expect(
      screen.queryByRole('dialog', { name: 'Invitation code details' })
    ).not.toBeInTheDocument()
  }
)

it('keeps select-all focused while selecting and clearing invitation rows', async () => {
  await renderManager([item])
  const user = userEvent.setup()
  const selectAll = screen.getByRole('checkbox', { name: 'Select all' })
  const row = await screen.findByRole('row', {
    name: `Details #7: ${item.name}`,
  })
  await user.click(selectAll)
  expect(selectAll).toBeChecked()
  expect(selectAll).toHaveFocus()
  expect(within(row).getByRole('checkbox')).toBeChecked()
  await user.keyboard(' ')
  expect(selectAll).not.toBeChecked()
  expect(selectAll).toHaveFocus()
  expect(within(row).getByRole('checkbox')).not.toBeChecked()
  expect(
    screen.queryByRole('dialog', { name: 'Invitation code details' })
  ).not.toBeInTheDocument()
})

it('ignores modified invitation row clicks and clicks made while selecting text', async () => {
  await renderManager([item])
  const row = await screen.findByRole('row', {
    name: `Details #7: ${item.name}`,
  })
  fireEvent.click(row, { ctrlKey: true })
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  const selection = window.getSelection()
  const range = document.createRange()
  range.selectNodeContents(within(row).getByText(item.name))
  selection?.addRange(range)
  fireEvent.click(row)
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  selection?.removeAllRanges()
  fireEvent.click(row)
  const dialog = await screen.findByRole('dialog', {
    name: 'Invitation code details',
  })
  expect(within(dialog).getByText('Never')).toBeVisible()
  expect(within(dialog).getAllByText('-')).toHaveLength(2)
})

it('updates open invitation details from refreshed rows and closes them when the code disappears', async () => {
  const manager = await renderManager([item])
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('row', {
      name: `Details #7: ${item.name}`,
    })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Invitation code details',
  })
  manager.get.mockResolvedValue({
    data: {
      success: true,
      data: { items: [{ ...item, name: 'Updated invitation' }], total: 1 },
    },
  })
  await act(async () => {
    await manager.client.invalidateQueries({ queryKey: ['invitations'] })
  })
  expect(await within(dialog).findByText('Updated invitation')).toBeVisible()
  manager.get.mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
  await act(async () => {
    await manager.client.invalidateQueries({ queryKey: ['invitations'] })
  })
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
})

it('closes invitation details immediately when the viewer changes', async () => {
  await renderManager([item])
  await userEvent.setup().click(
    await screen.findByRole('row', {
      name: `Details #7: ${item.name}`,
    })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Invitation code details',
  })
  act(() => {
    useAuthStore.getState().auth.setUser({ ...actor, id: 2 })
  })
  expect(dialog).not.toBeInTheDocument()
})

it('keeps long invitation names and row actions compact while preserving keyboard menu access', async () => {
  const name =
    'Launch invitations for regional partners across multiple deployment environments'
  await renderManager([{ ...item, name }])
  const user = userEvent.setup()
  const row = await screen.findByRole('row', { name: new RegExp(name) })
  const nameTrigger = within(row).getByText(name).closest('[tabindex]')
  expect(nameTrigger).toHaveClass('truncate')
  expect(nameTrigger).toHaveClass('max-w-64')
  const trigger = within(row).getByRole('button', { name: 'Open menu' })
  const actionsCell = trigger.closest('td') as HTMLElement
  expect(actionsCell).not.toBeNull()
  expect(within(actionsCell).getAllByRole('button')).toHaveLength(3)
  expect(
    within(actionsCell).getByRole('button', { name: 'Edit' })
  ).toBeVisible()
  expect(
    within(actionsCell).getByRole('button', { name: 'Disable' })
  ).toBeVisible()
  expect(trigger).toHaveAttribute('aria-haspopup', 'menu')
  expect(trigger).toHaveAttribute('aria-expanded', 'false')

  trigger.focus()
  await user.keyboard('{Enter}')
  const menu = await screen.findByRole('menu')
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(
    within(menu)
      .getAllByRole('menuitem')
      .map((action) => action.textContent)
  ).toEqual(['Edit', 'Disable', 'Download', 'Delete'])
  await user.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveFocus())
  expect(trigger).toHaveAttribute('aria-expanded', 'false')

  await user.click(trigger)
  await user.click(await screen.findByRole('menuitem', { name: 'Edit' }))
  const editor = await screen.findByRole('dialog', {
    name: 'Edit invitation code',
  })
  expect(within(editor).getByRole('textbox', { name: 'Name' })).toHaveValue(
    name
  )
})

it.each([
  {
    status: 1,
    action: 'Disable',
    nextStatus: 2,
    nextLabel: 'Disabled',
  },
  {
    status: 2,
    action: 'Enable',
    nextStatus: 1,
    nextLabel: 'Unused',
  },
])(
  'blocks repeated $action and editing until the invitation update settles',
  async ({ status, action, nextStatus, nextLabel }) => {
    let finishUpdate!: (response: { data: { success: boolean } }) => void
    const updateResponse = new Promise<{ data: { success: boolean } }>(
      (resolve) => {
        finishUpdate = resolve
      }
    )
    const put = vi.spyOn(api, 'put').mockImplementation(() => updateResponse)
    const { get } = await renderManager([{ ...item, status }])
    const user = userEvent.setup()
    await screen.findByText(item.name)
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(await screen.findByRole('menuitem', { name: action }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/invitation/', {
        id: item.id,
        status: nextStatus,
      })
    )
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    )
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(
      await screen.findByRole('menuitem', { name: 'Edit' })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByRole('menuitem', { name: action })).toHaveAttribute(
      'aria-disabled',
      'true'
    )

    get.mockResolvedValue({
      data: {
        success: true,
        data: { items: [{ ...item, status: nextStatus }], total: 1 },
      },
    })
    finishUpdate({ data: { success: true } })
    expect(await screen.findByRole('cell', { name: nextLabel })).toBeVisible()
    expect(put).toHaveBeenCalledTimes(1)
  }
)

it('downloads only the invitation chosen from the row menu', async () => {
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, {
      createObjectURL: vi.fn(() => 'blob:invitation-row-export'),
      revokeObjectURL: vi.fn(),
    })
  )
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(
    () => undefined
  )
  const { get } = await renderManager([
    item,
    {
      ...item,
      id: 8,
      key: 'partner-invitation-code',
      name: 'Partner invitations',
    },
  ])
  const user = userEvent.setup()
  const row = await screen.findByRole('row', { name: /Partner invitations/ })
  await user.click(within(row).getByRole('button', { name: 'Open menu' }))
  await user.click(await screen.findByRole('menuitem', { name: 'Download' }))
  const dialog = await screen.findByRole('dialog', { name: 'Export codes' })
  expect(dialog).toHaveTextContent('1 selected codes')
  get.mockResolvedValueOnce({
    data: new Blob(['Partner invitations\tpartner-invitation-code\n']),
    headers: { 'content-type': 'text/plain;charset=utf-8' },
  })
  await user.click(within(dialog).getByRole('button', { name: 'Download' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/invitation/export?ids=8&format=txt&include_quota=false',
      { responseType: 'blob', signal: expect.any(AbortSignal) }
    )
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog', { name: 'Export codes' })).toBeNull()
  )
})

it('exports the current page and requires confirmation before deleting a code', async () => {
  const downloads: { filename: string; blob: Blob }[] = []
  let currentBlob: Blob
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, {
      createObjectURL: vi.fn((blob: Blob) => {
        currentBlob = blob
        return 'blob:invitation-export'
      }),
      revokeObjectURL: vi.fn(),
    })
  )
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement
  ) {
    downloads.push({ filename: this.download, blob: currentBlob })
  })
  const exportedText = 'Launch invitations\tprivate-invitation-code\n'
  const exportedFile = new Blob([exportedText], {
    type: 'text/plain;charset=utf-8',
  })
  const { get, removeItem } = await renderManager([item])
  const post = vi.spyOn(api, 'post').mockImplementation(async () => {
    removeItem()
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  await screen.findByText(item.name)
  await user.click(screen.getByRole('button', { name: 'Export current page' }))
  const dialog = await screen.findByRole('dialog', { name: 'Export codes' })
  expect(dialog).toHaveTextContent('1 selected codes')
  expect(dialog).not.toHaveTextContent(item.key)
  expect(
    within(dialog).getByRole('checkbox', { name: 'Include name' })
  ).toBeChecked()
  expect(within(dialog).getByRole('button', { name: 'Download' })).toBeEnabled()
  get.mockResolvedValueOnce({
    data: exportedFile,
    headers: { 'content-type': 'text/plain;charset=utf-8' },
  })
  await user.click(within(dialog).getByRole('button', { name: 'Download' }))
  await waitFor(() => expect(downloads).toHaveLength(1))
  expect(get).toHaveBeenCalledWith(
    '/api/invitation/export?ids=7&format=txt&include_quota=false',
    { responseType: 'blob', signal: expect.any(AbortSignal) }
  )
  expect(downloads[0]?.filename).toMatch(/^invitation-codes-\d+\.txt$/)
  const downloadedText = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => resolve(String(reader.result)), {
      once: true,
    })
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsText(downloads[0].blob)
  })
  expect(downloadedText).toBe(exportedText)
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:invitation-export')
  await waitFor(() =>
    expect(screen.queryByRole('dialog', { name: 'Export codes' })).toBeNull()
  )
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  await user.click(await screen.findByRole('menuitem', { name: 'Delete' }))
  const confirm = await screen.findByRole('alertdialog')
  expect(post).not.toHaveBeenCalled()
  await user.click(within(confirm).getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/invitation/batch', { ids: [7] })
  )
  expect(await screen.findByText('No invitation codes found')).toBeVisible()
})

it.each([false, true])(
  'dims used, disabled, and expired invitation rows without dimming usable codes (mobile=%s)',
  async (mobile) => {
    const now = 1_900_000_000
    vi.spyOn(Date, 'now').mockReturnValue(now * 1000)
    const fixtures: Invitation[] = [
      { ...item, id: 1, name: 'Available invitation' },
      { ...item, id: 2, name: 'Used invitation', status: 3 },
      { ...item, id: 3, name: 'Disabled invitation', status: 2 },
      { ...item, id: 4, name: 'Expired invitation', expired_time: now - 1 },
      { ...item, id: 5, name: 'Boundary invitation', expired_time: now },
    ]
    await renderManager(fixtures, false, mobile)
    for (const fixture of fixtures) {
      const row = await screen.findByRole(mobile ? 'group' : 'row', {
        name: `Details #${fixture.id}: ${fixture.name}`,
      })
      if (fixture.id === 1) {
        expect(row).not.toHaveClass('[background-color:var(--table-disabled)]')
        if (mobile) {
          expect(row).not.toHaveStyle({
            backgroundColor: 'var(--table-disabled)',
          })
        }
      } else {
        expect(row).toHaveClass('[background-color:var(--table-disabled)]')
        if (mobile) {
          expect(row).toHaveStyle({
            backgroundColor: 'var(--table-disabled)',
          })
        }
      }
    }
  }
)

it.each([false, true])(
  'shows shared invitation status badges with used and disabled precedence over expiry (mobile=%s)',
  async (mobile) => {
    const now = 1_900_000_000
    vi.spyOn(Date, 'now').mockReturnValue(now * 1000)
    const fixtures = [
      {
        code: { ...item, id: 1, name: 'Available invitation' },
        label: 'Unused',
        color: 'text-success',
      },
      {
        code: {
          ...item,
          id: 2,
          name: 'Used invitation',
          status: 3,
          expired_time: now - 1,
        },
        label: 'Used',
        color: 'text-muted-foreground',
      },
      {
        code: {
          ...item,
          id: 3,
          name: 'Disabled invitation',
          status: 2,
          expired_time: now - 1,
        },
        label: 'Disabled',
        color: 'text-muted-foreground',
      },
      {
        code: {
          ...item,
          id: 4,
          name: 'Expired invitation',
          expired_time: now - 1,
        },
        label: 'Expired',
        color: 'text-warning',
      },
    ]
    await renderManager(
      fixtures.map((fixture) => fixture.code),
      false,
      mobile
    )
    for (const fixture of fixtures) {
      const row = await screen.findByRole(mobile ? 'group' : 'row', {
        name: `Details #${fixture.code.id}: ${fixture.code.name}`,
      })
      const badge = within(row).getByTitle(fixture.label)
      expect(badge).toHaveAttribute('data-slot', 'status-badge')
      expect(badge).toHaveClass(fixture.color)
      expect(badge).not.toHaveClass('cursor-copy')
    }
  }
)

it.each([false, true])(
  'provides inline invitation edit and status actions while preserving menu, copy, and details isolation (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const { get } = await renderManager([item], false, mobile)
    const row = await screen.findByRole(mobile ? 'group' : 'row', {
      name: `Details #7: ${item.name}`,
    })
    await user.click(
      within(row).getByRole('button', { name: 'Copy invitation code' })
    )
    expect(copy).toHaveBeenCalledWith(item.key)
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeVisible()
    get.mockResolvedValue({
      data: {
        success: true,
        data: { items: [{ ...item, status: 2 }], total: 1 },
      },
    })
    await user.click(within(row).getByRole('button', { name: 'Disable' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/invitation/', {
        id: item.id,
        status: 2,
      })
    )
    expect(await within(row).findByTitle('Disabled')).toHaveAttribute(
      'data-slot',
      'status-badge'
    )
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeEnabled()
    await user.click(within(row).getByRole('button', { name: 'Open menu' }))
    const menu = await screen.findByRole('menu')
    expect(
      within(menu).getByRole('menuitem', { name: 'Edit' })
    ).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((action) => action.textContent)
    ).toEqual(['Edit', 'Enable', 'Download', 'Delete'])
    await user.keyboard('{Escape}')
    expect(
      screen.queryByRole('dialog', { name: 'Invitation code details' })
    ).toBeNull()
  }
)

it.each([false, true])(
  'copies, exports, and deletes only selected invitation codes through the shared bulk bar (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    await renderManager(
      [
        item,
        {
          ...item,
          id: 8,
          key: 'second-private-code',
          name: 'Partner invitations',
        },
      ],
      false,
      mobile
    )
    const row = await screen.findByRole(mobile ? 'group' : 'row', {
      name: `Details #7: ${item.name}`,
    })
    await user.click(within(row).getByRole('checkbox'))
    const toolbar = screen.getByRole('toolbar')
    await user.click(
      within(toolbar).getByRole('button', {
        name: 'Copy selected invitation codes',
      })
    )
    expect(copy).toHaveBeenCalledWith(`${item.name}\t${item.key}`)
    await user.click(
      within(toolbar).getByRole('button', {
        name: 'Export selected invitation codes',
      })
    )
    const exportDialog = await screen.findByRole('dialog', {
      name: 'Export codes',
    })
    expect(exportDialog).toHaveTextContent('1 selected codes')
    await user.click(
      within(exportDialog).getByRole('button', { name: 'Cancel' })
    )
    const deleteButton = within(toolbar).getByRole('button', {
      name: 'Delete selected invitation codes',
    })
    await user.click(deleteButton)
    let confirmation = await screen.findByRole('alertdialog')
    expect(confirmation).toHaveAccessibleName('Delete invitation codes')
    await user.click(
      within(confirmation).getByRole('button', { name: 'Cancel' })
    )
    expect(post).not.toHaveBeenCalled()
    expect(within(row).getByRole('checkbox')).toBeChecked()
    await user.click(deleteButton)
    confirmation = await screen.findByRole('alertdialog')
    await user.click(
      within(confirmation).getByRole('button', { name: 'Continue' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith('/api/invitation/batch', { ids: [7] })
    )
  }
)

it.each([false, true])(
  'copies the registration link beside the code copy action (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await renderManager([item], false, mobile)
    const row = await screen.findByRole(mobile ? 'group' : 'row', {
      name: `Details #7: ${item.name}`,
    })

    // The link copy is a separate control; the original code copy is unchanged.
    await user.click(
      within(row).getByRole('button', { name: 'Copy invitation link' })
    )
    expect(copy).toHaveBeenLastCalledWith(
      `${window.location.origin}/sign-up?invite=${encodeURIComponent(item.key)}`
    )
    expect(
      screen.queryByRole('dialog', { name: 'Invitation code details' })
    ).not.toBeInTheDocument()

    await user.click(
      within(row).getByRole('button', { name: 'Copy invitation code' })
    )
    expect(copy).toHaveBeenLastCalledWith(item.key)
  }
)

it.each([false, true])(
  'copies the registration link from the details dialog and keeps code copy intact (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await renderManager([item], false, mobile)
    await user.click(
      await screen.findByRole(mobile ? 'group' : 'row', {
        name: `Details #7: ${item.name}`,
      })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Invitation code details',
    })
    await user.click(
      within(dialog).getByRole('button', { name: 'Copy invitation link' })
    )
    expect(copy).toHaveBeenLastCalledWith(
      `${window.location.origin}/sign-up?invite=${encodeURIComponent(item.key)}`
    )
    await user.click(
      within(dialog).getByRole('button', { name: 'Copy invitation code' })
    )
    expect(copy).toHaveBeenLastCalledWith(item.key)
  }
)

it('builds a sign-up link with the code encoded as a query value', () => {
  expect(buildInvitationLink('abc-123')).toBe(
    `${window.location.origin}/sign-up?invite=abc-123`
  )
  expect(buildInvitationLink('a b&c=d')).toBe(
    `${window.location.origin}/sign-up?invite=${encodeURIComponent('a b&c=d')}`
  )
})

it('reads a trimmed link code and caps it at the server bound', () => {
  window.history.replaceState({}, '', '/sign-up?invite=%20invite-42%20')
  expect(getInvitedCodeFromLocation()).toBe('invite-42')
  window.history.replaceState(
    {},
    '',
    `/sign-up?invite=${'x'.repeat(MAX_INVITATION_CODE_LENGTH + 10)}`
  )
  expect(getInvitedCodeFromLocation()).toHaveLength(MAX_INVITATION_CODE_LENGTH)
  window.history.replaceState({}, '', '/sign-up?invite=%20%20')
  expect(getInvitedCodeFromLocation()).toBe('')
})

it.each([
  { status: 1, name: 'usable' },
  { status: 2, name: 'disabled' },
  { status: 3, name: 'used' },
])(
  'keeps the registration link copyable for a $name invitation code',
  async ({ status }) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await renderManager([{ ...item, status }])
    const row = await screen.findByRole('row', {
      name: `Details #7: ${item.name}`,
    })
    await user.click(
      within(row).getByRole('button', { name: 'Copy invitation link' })
    )
    expect(copy).toHaveBeenCalledWith(
      `${window.location.origin}/sign-up?invite=${encodeURIComponent(item.key)}`
    )
  }
)

it('encodes an invitation code that contains URL-significant characters', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  const key = 'code with spaces&symbols=1'
  await renderManager([{ ...item, key }])
  await user.click(
    within(
      await screen.findByRole('row', { name: `Details #7: ${item.name}` })
    ).getByRole('button', { name: 'Copy invitation link' })
  )
  expect(copy).toHaveBeenCalledWith(
    `${window.location.origin}/sign-up?invite=${encodeURIComponent(key)}`
  )
  expect(copy.mock.calls[0]?.[0]).toContain(
    'invite=code%20with%20spaces%26symbols%3D1'
  )
})

it.each([false, true])(
  'expired invitation codes retain status-only toggling and expiry renewal (mobile=%s)',
  async (mobile) => {
    const now = 1_900_000_000
    vi.spyOn(Date, 'now').mockReturnValue(now * 1000)
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    await renderManager([{ ...item, expired_time: now - 1 }], false, mobile)
    const row = await screen.findByRole(mobile ? 'group' : 'row', {
      name: 'Details #7: ' + item.name,
    })
    expect(within(row).getByTitle('Expired')).toBeVisible()
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeEnabled()
    await user.click(within(row).getByRole('button', { name: 'Disable' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/invitation/', {
        id: item.id,
        status: 2,
      })
    )
    await waitFor(() =>
      expect(within(row).getByRole('button', { name: 'Edit' })).toBeEnabled()
    )
    await user.click(within(row).getByRole('button', { name: 'Open menu' }))
    const menu = await screen.findByRole('menu')
    const toggle =
      within(menu).queryByRole('menuitem', { name: 'Enable' }) ??
      within(menu).getByRole('menuitem', { name: 'Disable' })
    expect(toggle).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(within(menu).getByRole('menuitem', { name: 'Edit' }))
    const dialog = await screen.findByRole('dialog', {
      name: 'Edit invitation code',
    })
    fireEvent.change(within(dialog).getByLabelText('Expiration time'), {
      target: { value: '' },
    })
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/invitation/', {
        id: item.id,
        name: item.name,
        expired_time: 0,
      })
    )
    expect(
      screen.queryByRole('dialog', { name: 'Invitation code details' })
    ).not.toBeInTheDocument()
  }
)

it.each([false, true])(
  'prevents editing or re-enabling an already used code (mobile=%s)',
  async (mobile) => {
    await renderManager(
      [{ ...item, status: 3, used_user_id: 12, used_time: 2 }],
      false,
      mobile
    )
    await screen.findByText(item.name)
    expect(screen.getByRole('button', { name: 'Edit' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Enable' })).toBeDisabled()
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Open menu' }))
    expect(
      await screen.findByRole('menuitem', { name: 'Edit' })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByRole('menuitem', { name: 'Enable' })).toHaveAttribute(
      'aria-disabled',
      'true'
    )
    expect(
      screen.getByRole('menuitem', { name: 'Download' })
    ).not.toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('menuitem', { name: 'Delete' })
    ).not.toHaveAttribute('aria-disabled', 'true')
  }
)
