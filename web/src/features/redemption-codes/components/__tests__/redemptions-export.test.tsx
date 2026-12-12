/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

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
import { useState } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { CodeBatchHistoryDialog } from '@/components/code-export/code-batch-history-dialog'
import type {
  CodeBatchSummary,
  CodeExportScope,
} from '@/components/code-export/code-export-api'
import {
  CodeExportProvider,
  useCodeExport,
} from '@/components/code-export/code-export-provider'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { formatQuota, formatTimestampToDate } from '@/lib/format'
import { useAuthStore, type AuthBundle } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { Redemptions } from '../../index'
import type { Redemption } from '../../types'
import { RedemptionsMutateDrawer } from '../redemptions-mutate-drawer'
import { RedemptionsProvider } from '../redemptions-provider'

type Download = { filename: string; blob: Blob }

const clients: QueryClient[] = []

function captureDownloads() {
  const downloads: Download[] = []
  let currentBlob: Blob
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, {
      createObjectURL: vi.fn((blob: Blob) => {
        currentBlob = blob
        return 'blob:redemption-export'
      }),
      revokeObjectURL: vi.fn(),
    })
  )
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement
  ) {
    downloads.push({ filename: this.download, blob: currentBlob })
  })
  return downloads
}

function readDownload(download: Download): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => resolve(String(reader.result)), {
      once: true,
    })
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsText(download.blob)
  })
}

function CreateDrawer() {
  const [open, setOpen] = useState(true)
  return (
    <CodeExportProvider scope='redemption'>
      <RedemptionsProvider>
        <RedemptionsMutateDrawer open={open} onOpenChange={setOpen} />
      </RedemptionsProvider>
    </CodeExportProvider>
  )
}

function ExportActions() {
  const actions = useCodeExport()
  return (
    <>
      <Button onClick={() => actions.exportBatch('saved-batch')}>
        Batch export
      </Button>
      <Button onClick={() => actions.exportIds([5, 61])}>
        Selected export
      </Button>
      <Button
        onClick={() =>
          actions.exportFiltered({ keyword: 'release batch', status: '1' })
        }
      >
        Filtered export
      </Button>
      <Button onClick={actions.openHistory}>Create history</Button>
    </>
  )
}

function renderExports(scope: CodeExportScope = 'redemption') {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <CodeExportProvider scope={scope}>
        <ExportActions />
      </CodeExportProvider>
    </QueryClientProvider>
  )
}

async function renderRedemptionsPage(
  mobile: boolean,
  item: Redemption,
  search = ''
) {
  const matchMedia = window.matchMedia.bind(window)
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches:
      query === '(max-width: 640px)' ? mobile : matchMedia(query).matches,
  }))
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { items: [item], total: 1 }
    if (url === '/api/subscription/admin/plans') {
      data = [{ plan: { id: 7, title: 'Launch Pro', enabled: true } }]
    }
    if (url === `/api/redemption/${item.id}`) data = item
    return { data: { success: true, data } }
  })
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const redemptions = createRoute({
    getParentRoute: () => authenticated,
    path: 'redemption-codes/',
    validateSearch: (value: Record<string, unknown>) => value,
    component: Redemptions,
  })
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren([redemptions])]),
    history: createMemoryHistory({
      initialEntries: [`/redemption-codes${search}`],
    }),
  })
  await router.load()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return screen.findByRole(mobile ? 'group' : 'row', {
    name: `Details #${item.id}: ${item.name}`,
  })
}

const detailCode: Redemption = {
  id: 7,
  user_id: 19,
  key: 'redemption-private-full-code',
  name: 'Partner redemption',
  status: 1,
  quota: 500_000,
  created_time: 1_700_000_000,
  expired_time: 0,
  redeemed_time: 0,
  used_user_id: 0,
  batch_id: 'shared-redemption-batch',
}

test.each([false, true])(
  'redemption row/card opens all stored fields and supports keyboard reopening',
  async (mobile) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const used = {
      ...detailCode,
      status: 3,
      used_user_id: 42,
      redeemed_time: 1_700_000_060,
      expired_time: 1_700_003_600,
    }
    const row = await renderRedemptionsPage(mobile, used)
    await user.click(row)
    const dialog = await screen.findByRole('dialog', {
      name: 'Redemption code details',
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
      'Type',
      'Quota',
      'Created by',
      'Created time',
      'Expiration time',
      'Redeemed By',
      'Redeemed at',
      'Redemption batch ID',
    ])
    expect(
      within(dialog)
        .getAllByRole('definition')
        .map((field) => field.textContent)
    ).toEqual([
      used.key,
      '7',
      used.name,
      'Used (3)',
      'Quota',
      formatQuota(used.quota),
      '19',
      formatTimestampToDate(used.created_time),
      formatTimestampToDate(used.expired_time),
      '42',
      formatTimestampToDate(used.redeemed_time),
      used.batch_id,
    ])
    expect(within(dialog).getByText(used.key)).toHaveClass('wrap-anywhere')
    await user.click(
      within(dialog).getByRole('button', { name: 'Copy redemption code' })
    )
    expect(copy).toHaveBeenCalledWith(used.key)
    await user.keyboard('{Escape}')
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    expect(row).toHaveFocus()
    await user.keyboard('{Enter}')
    expect(
      await screen.findByRole('dialog', { name: 'Redemption code details' })
    ).toBeVisible()
  }
)

test.each([false, true])(
  'redemption rows keep shared inactive styling and status precedence (mobile=%s)',
  async (mobile) => {
    const now = 1_900_000_000
    vi.spyOn(Date, 'now').mockReturnValue(now * 1000)
    const row = await renderRedemptionsPage(mobile, {
      ...detailCode,
      status: 3,
      expired_time: now - 1,
    })
    expect(row).toHaveClass('[background-color:var(--table-disabled)]')
    const badge = within(row).getByTitle('Used')
    expect(badge).toHaveAttribute('data-slot', 'status-badge')
    expect(badge).toHaveClass('text-muted-foreground')
    expect(within(row).queryByTitle('Expired')).not.toBeInTheDocument()
  }
)

test.each([false, true])(
  'redemption copy and Edit keep their actions instead of opening details (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const row = await renderRedemptionsPage(mobile, detailCode)
    if (!mobile) {
      expect(screen.getByRole('columnheader', { name: 'Type' })).toBeVisible()
    }
    await user.click(
      within(row).getByRole('button', { name: 'Copy redemption code' })
    )
    expect(copy).toHaveBeenCalledWith(detailCode.key)
    expect(
      screen.queryByRole('dialog', { name: 'Redemption code details' })
    ).not.toBeInTheDocument()
    const checkbox = within(row).getByRole('checkbox')
    await user.click(checkbox)
    expect(checkbox).toBeChecked()
    expect(checkbox).toHaveFocus()
    if (mobile) expect(row).toHaveAttribute('data-state', 'selected')
    const toolbar = screen.getByRole('toolbar')
    await user.click(
      within(toolbar).getByRole('button', { name: 'Copy selected codes' })
    )
    expect(copy).toHaveBeenLastCalledWith(
      `${detailCode.name}\t${detailCode.key}`
    )
    await user.click(
      within(toolbar).getByRole('button', {
        name: 'Export selected redemption codes',
      })
    )
    const exportDialog = await screen.findByRole('dialog', {
      name: 'Export codes',
    })
    expect(exportDialog).toHaveTextContent('1 selected codes')
    await user.click(
      within(exportDialog).getByRole('button', { name: 'Cancel' })
    )
    expect(
      screen.queryByRole('dialog', { name: 'Redemption code details' })
    ).not.toBeInTheDocument()
    await user.click(within(row).getByRole('button', { name: 'Open menu' }))
    expect(await screen.findByRole('menu')).toBeVisible()
    await user.keyboard('{Escape}')
    await user.click(within(row).getByRole('button', { name: 'Edit' }))
    expect(
      await screen.findByRole('dialog', { name: 'Update Redemption Code' })
    ).toBeVisible()
    expect(
      screen.queryByRole('dialog', { name: 'Redemption code details' })
    ).not.toBeInTheDocument()
  }
)

test.each([false, true])(
  'disabled unused redemption codes retain inline and menu editing (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const row = await renderRedemptionsPage(mobile, {
      ...detailCode,
      status: 2,
    })
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeEnabled()
    await user.click(within(row).getByRole('button', { name: 'Open menu' }))
    const edit = await screen.findByRole('menuitem', { name: 'Edit' })
    expect(edit).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(edit)
    expect(
      await screen.findByRole('dialog', { name: 'Update Redemption Code' })
    ).toBeVisible()
    expect(
      screen.queryByRole('dialog', { name: 'Redemption code details' })
    ).not.toBeInTheDocument()
  }
)

test.each([false, true])(
  'a failed inline redemption status change preserves the code and supports a pending-safe retry (mobile=%s)',
  async (mobile) => {
    const pending = pendingResponse<{ data: { success: boolean } }>()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValueOnce({ data: { success: false } })
      .mockImplementationOnce(() => pending.promise)
    const user = userEvent.setup()
    const row = await renderRedemptionsPage(mobile, detailCode)
    await user.click(within(row).getByRole('button', { name: 'Disable' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const disable = within(row).getByRole('button', { name: 'Disable' })
    await waitFor(() => expect(disable).toBeEnabled())
    expect(within(row).getByTitle('Unused')).toBeVisible()
    expect(row).not.toHaveClass('[background-color:var(--table-disabled)]')
    await user.click(disable)
    await waitFor(() => expect(disable).toBeDisabled())
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeDisabled()
    await user.click(disable)
    expect(put.mock.calls).toEqual([
      ['/api/redemption/?status_only=true', { id: detailCode.id, status: 2 }],
      ['/api/redemption/?status_only=true', { id: detailCode.id, status: 2 }],
    ])
    pending.resolve({ data: { success: true } })
    await waitFor(() =>
      expect(within(row).getByRole('button', { name: 'Disable' })).toBeEnabled()
    )
    expect(
      screen.queryByRole('dialog', { name: 'Redemption code details' })
    ).not.toBeInTheDocument()
  }
)

test.each([false, true])(
  'used redemption codes keep visible disabled edit and status actions (mobile=%s)',
  async (mobile) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    const row = await renderRedemptionsPage(mobile, {
      ...detailCode,
      status: 3,
    })
    const edit = within(row).getByRole('button', { name: 'Edit' })
    const enable = within(row).getByRole('button', { name: 'Enable' })
    expect(edit).toBeDisabled()
    expect(enable).toBeDisabled()
    await user.click(edit)
    await user.click(enable)
    expect(put).not.toHaveBeenCalled()
    await user.click(within(row).getByRole('button', { name: 'Open menu' }))
    const menu = await screen.findByRole('menu')
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((action) => action.textContent)
    ).toEqual(['Edit', 'Enable', 'Download', 'Delete'])
    expect(
      within(menu).getByRole('menuitem', { name: 'Edit' })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(
      within(menu).getByRole('menuitem', { name: 'Enable' })
    ).toHaveAttribute('aria-disabled', 'true')
  }
)

test.each([false, true])(
  'expired unused redemption codes retain status-only toggling and can be redated through Edit (mobile=%s)',
  async (mobile) => {
    const now = 1_900_000_000
    vi.spyOn(Date, 'now').mockReturnValue(now * 1000)
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    let row = await renderRedemptionsPage(mobile, {
      ...detailCode,
      expired_time: now - 1,
    })
    expect(within(row).getByTitle('Expired')).toBeVisible()
    expect(row).toHaveClass('[background-color:var(--table-disabled)]')
    expect(within(row).getByRole('button', { name: 'Edit' })).toBeEnabled()
    await user.click(within(row).getByRole('button', { name: 'Disable' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/redemption/?status_only=true', {
        id: detailCode.id,
        status: 2,
      })
    )
    row = await screen.findByRole(mobile ? 'group' : 'row', {
      name: 'Details #' + detailCode.id + ': ' + detailCode.name,
    })
    await waitFor(() =>
      expect(within(row).getByRole('button', { name: 'Edit' })).toBeEnabled()
    )
    await user.click(within(row).getByRole('button', { name: 'Open menu' }))
    const menu = await screen.findByRole('menu')
    expect(
      within(menu).getByRole('menuitem', { name: 'Disable' })
    ).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(within(menu).getByRole('menuitem', { name: 'Edit' }))
    const dialog = await screen.findByRole('dialog', {
      name: 'Update Redemption Code',
    })
    await waitFor(() =>
      expect(
        within(dialog).getByRole('button', { name: 'Save changes' })
      ).toBeEnabled()
    )
    await user.click(within(dialog).getByRole('button', { name: 'Never' }))
    await user.click(
      within(dialog).getByRole('button', { name: 'Save changes' })
    )
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/redemption/',
        expect.objectContaining({
          id: detailCode.id,
          name: detailCode.name,
          quota: detailCode.quota,
          expired_time: 0,
        })
      )
    )
    expect(
      screen.queryByRole('dialog', { name: 'Redemption code details' })
    ).not.toBeInTheDocument()
  }
)

test.each([false, true])(
  'subscription codes display Type and plan instead of wallet quota (mobile=%s)',
  async (mobile) => {
    const row = await renderRedemptionsPage(mobile, {
      ...detailCode,
      kind: 'subscription',
      subscription_plan_id: 7,
      subscription_plan_title: 'Launch Pro',
      quota: 0,
    })
    expect(within(row).getByText('Subscription', { exact: true })).toBeVisible()
    expect(within(row).getByText('Launch Pro', { exact: true })).toBeVisible()
    expect(within(row).queryByText(formatQuota(0))).not.toBeInTheDocument()
    await userEvent.setup().click(row)
    const dialog = await screen.findByRole('dialog', {
      name: 'Redemption code details',
    })
    expect(
      within(dialog).getByText('Subscription', { exact: true })
    ).toBeVisible()
    expect(
      within(dialog).getByText('Launch Pro', { exact: true })
    ).toBeVisible()
  }
)

test('changing Type and plan in the existing toolbar updates the server-side selection', async () => {
  const user = userEvent.setup()
  await renderRedemptionsPage(false, {
    ...detailCode,
    kind: 'subscription',
    subscription_plan_id: 7,
  })
  await user.click(screen.getByRole('button', { name: 'Type' }))
  await user.click(await screen.findByRole('option', { name: 'Subscription' }))
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      expect.stringMatching(/kind=subscription/)
    )
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Subscription plan' }))
  await user.click(await screen.findByRole('option', { name: 'Launch Pro' }))
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      expect.stringMatching(/kind=subscription.*subscription_plan_id=7/)
    )
  )
})

test('Type and plan filters survive navigation and reach the matching filtered export', async () => {
  captureDownloads()
  await renderRedemptionsPage(
    false,
    { ...detailCode, kind: 'subscription', subscription_plan_id: 7 },
    '?kind=%5B%22subscription%22%5D&subscription_plan_id=%5B%227%22%5D'
  )
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      expect.stringMatching(/kind=subscription.*subscription_plan_id=7/)
    )
  )
  expect(screen.getByRole('button', { name: /Type/ })).toBeVisible()
  expect(
    screen.getByRole('button', { name: /Subscription plan/ })
  ).toBeVisible()
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Export filtered' }))
  vi.mocked(api.get).mockResolvedValueOnce(
    exportResponse('subscription export')
  )
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Download' }))
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      expect.stringMatching(
        /\/api\/redemption\/export\?.*kind=subscription.*subscription_plan_id=7/
      ),
      expect.anything()
    )
  )
})

test('redemption details shows never/unredeemed fields without inventing values', async () => {
  const row = await renderRedemptionsPage(false, {
    ...detailCode,
    batch_id: '',
  })
  await userEvent.setup().click(row)
  const dialog = await screen.findByRole('dialog', {
    name: 'Redemption code details',
  })
  expect(within(dialog).getByText('Never')).toBeVisible()
  expect(within(dialog).getAllByText('-')).toHaveLength(3)
})

function exportResponse(
  body: string,
  contentType = 'text/plain;charset=utf-8'
) {
  // jsdom's Blob lacks text(); keep an actual Blob for the download path.
  const blob = Object.assign(new Blob([body], { type: contentType }), {
    text: async () => body,
  })
  return { data: blob, headers: { 'content-type': contentType } }
}

function pendingResponse<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((resolvePromise) => {
    resolve = resolvePromise
  })
  return { promise, resolve }
}

function batch(operationID: string, count: number): CodeBatchSummary {
  return {
    operation_id: operationID,
    operation_type: 'redemption.create',
    actor_user_id: 1,
    created_at: 1700000000,
    creation_batch_id: '',
    count,
  }
}

const adminBundle: AuthBundle = {
  access_token: 'test-access',
  token_type: 'Bearer',
  access_expires_at: 2000000000,
  user: {
    id: 1,
    username: 'admin',
    role: 10,
    permissions: { admin_permissions: { invitation: { read: true } } },
  },
  session: {
    sid: 'code-history-session',
    current: true,
    login_method: 'password',
    ip: '',
    user_agent: '',
    created_at: 1700000000,
    last_active_at: 1700000000,
    expires_at: 2000000000,
  },
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  sessionStorage.clear()
})

test('successful creation exports the committed batch through the shared server flow', async () => {
  const downloads = captureDownloads()
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CNY',
      usdExchangeRate: 7.2,
    },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: ['createdA', 'createdB'],
      operation_id: 'operation-123',
      replayed: false,
    },
  })
  const exportedBody = 'batch\tcreatedA\t¥2,000\nbatch\tcreatedB\t¥2,000\n'
  const exportRequest = vi
    .spyOn(api, 'get')
    .mockResolvedValue(exportResponse(exportedBody))

  render(<CreateDrawer />)
  const createDialog = screen.getByRole('dialog', {
    name: 'Create Redemption Code',
  })
  fireEvent.change(within(createDialog).getByLabelText('Name'), {
    target: { value: 'batch' },
  })
  fireEvent.change(within(createDialog).getByLabelText('Quantity'), {
    target: { value: '2' },
  })
  fireEvent.change(within(createDialog).getByLabelText('Quota (CNY)'), {
    target: { value: '2000' },
  })
  await user.click(
    within(createDialog).getByRole('button', { name: 'Save changes' })
  )

  const exportDialog = await screen.findByRole('dialog', {
    name: 'Export codes',
  })
  expect(api.post).toHaveBeenCalledWith(
    '/api/redemption/',
    expect.objectContaining({ count: 2, limit_per_user: true }),
    { params: { operation_id: expect.any(String) } }
  )
  expect(exportDialog).toHaveTextContent('Every code in this create batch')
  expect(exportDialog).not.toHaveTextContent('createdA')
  expect(exportDialog).not.toHaveTextContent('createdB')
  expect(
    within(exportDialog).getByRole('checkbox', { name: 'Include quota' })
  ).toBeChecked()

  await user.click(within(exportDialog).getByRole('button', { name: 'Copy' }))
  await waitFor(() => expect(copy).toHaveBeenCalledWith(exportedBody))
  expect(downloads).toHaveLength(0)
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(exportDialog).toBeInTheDocument()
  await waitFor(() =>
    expect(
      within(exportDialog).getByRole('button', { name: 'Download' })
    ).toBeEnabled()
  )

  await user.click(
    within(exportDialog).getByRole('button', { name: 'Download' })
  )
  await waitFor(() => expect(downloads).toHaveLength(1))
  expect(exportRequest).toHaveBeenCalledTimes(2)
  expect(exportRequest).toHaveBeenCalledWith(
    '/api/redemption/export?operation_id=operation-123&format=txt',
    { responseType: 'blob', signal: expect.any(AbortSignal) }
  )
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(downloads[0]?.filename).toMatch(/^redemption-codes-\d+\.txt$/)
  expect(await readDownload(downloads[0])).toBe(
    'batch\tcreatedA\t¥2,000\nbatch\tcreatedB\t¥2,000\n'
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog', { name: 'Export codes' })).toBeNull()
  )
})

test.each(['invitation', 'redemption'] as const)(
  '%s Copy exports every filtered page with the selected format and fields',
  async (scope) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const write = vi
      .spyOn(api, 'post')
      .mockRejectedValue(new Error('No writes'))
    const downloads = captureDownloads()
    const pending = pendingResponse<ReturnType<typeof exportResponse>>()
    const get = vi.spyOn(api, 'get').mockReturnValue(pending.promise)
    renderExports(scope)

    await user.click(screen.getByRole('button', { name: 'Filtered export' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export codes' })
    expect(dialog).toHaveTextContent(
      'Every code matching the current filters, across all pages'
    )
    await user.click(
      within(dialog).getByRole('radio', { name: 'Save as Markdown' })
    )
    await user.click(
      within(dialog).getByRole('checkbox', { name: 'Include name' })
    )
    if (scope === 'redemption') {
      await user.click(
        within(dialog).getByRole('checkbox', { name: 'Include quota' })
      )
    } else {
      expect(
        within(dialog).queryByRole('checkbox', { name: 'Include quota' })
      ).not.toBeInTheDocument()
    }
    await user.click(within(dialog).getByRole('button', { name: 'Copy' }))
    expect(
      within(dialog).getByRole('button', { name: 'Copying...' })
    ).toBeDisabled()
    const download = within(dialog).getByRole('button', { name: 'Download' })
    expect(download).toBeDisabled()
    expect(
      within(dialog).getByRole('button', { name: 'Cancel' })
    ).toBeDisabled()
    await user.click(download)
    expect(get).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledWith(
      `/api/${scope}/export?keyword=release+batch&status=1&format=md&include_name=false&include_quota=false`,
      { responseType: 'blob', signal: expect.any(AbortSignal) }
    )

    const body = '| Code |\n| --- |\n| first-page-code |\n| later-page-code |\n'
    await act(async () => {
      pending.resolve(exportResponse(body, 'text/markdown;charset=utf-8'))
    })
    await waitFor(() => expect(copy).toHaveBeenCalledWith(body))
    expect(copy).toHaveBeenCalledTimes(1)
    expect(downloads).toHaveLength(0)
    expect(write).not.toHaveBeenCalled()
    expect(dialog).not.toHaveTextContent('later-page-code')
    expect(within(dialog).getByRole('button', { name: 'Copy' })).toBeEnabled()
    expect(
      within(dialog).getByRole('radio', { name: 'Save as Markdown' })
    ).toBeChecked()
    expect(
      within(dialog).getByRole('checkbox', { name: 'Include name' })
    ).not.toBeChecked()
  }
)

test.each(['Copy', 'Download'] as const)(
  '%s rejects a JSON error without exporting it and retries the same selected IDs',
  async (action) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const errorToast = vi.spyOn(toast, 'error')
    const write = vi
      .spyOn(api, 'post')
      .mockRejectedValue(new Error('No writes'))
    const downloads = captureDownloads()
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce(
        exportResponse(
          '{"success":false,"message":"Nothing to export for the current selection"}',
          'application/json'
        )
      )
      .mockResolvedValueOnce(
        exportResponse('selected-five\nselected-sixty-one\n')
      )
    renderExports()
    await user.click(screen.getByRole('button', { name: 'Selected export' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export codes' })
    expect(dialog).toHaveTextContent('2 selected codes')
    await user.click(within(dialog).getByRole('button', { name: action }))
    await waitFor(() =>
      expect(errorToast).toHaveBeenCalledWith(
        'Nothing to export for the current selection'
      )
    )
    expect(copy).not.toHaveBeenCalled()
    expect(downloads).toHaveLength(0)
    await waitFor(() =>
      expect(within(dialog).getByRole('button', { name: action })).toBeEnabled()
    )
    await user.click(within(dialog).getByRole('button', { name: action }))
    if (action === 'Copy') {
      await waitFor(() =>
        expect(copy).toHaveBeenCalledWith('selected-five\nselected-sixty-one\n')
      )
    } else {
      await waitFor(() => expect(downloads).toHaveLength(1))
      expect(await readDownload(downloads[0])).toBe(
        'selected-five\nselected-sixty-one\n'
      )
    }
    expect(get).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenNthCalledWith(
      1,
      '/api/redemption/export?ids=5%2C61&format=txt',
      { responseType: 'blob', signal: expect.any(AbortSignal) }
    )
    expect(get).toHaveBeenNthCalledWith(
      2,
      '/api/redemption/export?ids=5%2C61&format=txt',
      { responseType: 'blob', signal: expect.any(AbortSignal) }
    )
    expect(write).not.toHaveBeenCalled()
  }
)

test('history distinguishes pending and failed reads from an empty result and retries', async () => {
  const user = userEvent.setup()
  const pending = pendingResponse<{
    data: { success: boolean; message: string }
  }>()
  const get = vi
    .spyOn(api, 'get')
    .mockReturnValueOnce(pending.promise)
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [], total: 0 } },
    })
  renderExports()
  await user.click(screen.getByRole('button', { name: 'Create history' }))
  const history = await screen.findByRole('dialog', { name: 'Create history' })
  expect(within(history).getByText('Loading...')).toBeInTheDocument()
  expect(within(history).queryByText('No create batches yet.')).toBeNull()
  await act(async () => {
    pending.resolve({
      data: { success: false, message: 'History unavailable' },
    })
  })
  expect(await within(history).findByText('History unavailable')).toBeVisible()
  expect(within(history).queryByText('No create batches yet.')).toBeNull()
  await user.click(within(history).getByRole('button', { name: 'Retry' }))
  expect(
    await within(history).findByText('No create batches yet.')
  ).toBeVisible()
  expect(get).toHaveBeenCalledTimes(2)
  expect(get).toHaveBeenCalledWith('/api/redemption/batches?p=1&page_size=50', {
    signal: expect.any(AbortSignal),
  })
})

test('history loads beyond fifty batches, retries the failed page and copies the recovered batch without creating codes', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  const write = vi.spyOn(api, 'post').mockRejectedValue(new Error('No writes'))
  const firstPage = Array.from({ length: 50 }, (_, index) =>
    batch(`recent-${index}`, index + 1)
  )
  const pending = pendingResponse<{
    data: { success: boolean; message: string }
  }>()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: true, data: { items: firstPage, total: 51 } },
    })
    .mockReturnValueOnce(pending.promise)
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { items: [batch('older-recovered-batch', 51)], total: 51 },
      },
    })
    .mockResolvedValueOnce(exportResponse('older-a\nolder-b\n'))
  renderExports()
  await user.click(screen.getByRole('button', { name: 'Create history' }))
  const history = await screen.findByRole('dialog', { name: 'Create history' })
  expect(await within(history).findAllByRole('listitem')).toHaveLength(50)
  const loadMore = within(history).getByRole('button', { name: 'Load more' })
  await user.click(loadMore)
  expect(within(history).getAllByRole('listitem')).toHaveLength(50)
  expect(
    within(history).getByRole('button', { name: 'Loading...' })
  ).toBeDisabled()
  expect(get).toHaveBeenNthCalledWith(
    2,
    '/api/redemption/batches?p=2&page_size=50',
    { signal: expect.any(AbortSignal) }
  )
  await act(async () => {
    pending.resolve({
      data: { success: false, message: 'Older page unavailable' },
    })
  })
  expect(
    await within(history).findByText('Older page unavailable')
  ).toBeVisible()
  expect(within(history).getAllByRole('listitem')).toHaveLength(50)
  expect(within(history).queryByText('No create batches yet.')).toBeNull()
  await user.click(within(history).getByRole('button', { name: 'Retry' }))
  expect(await within(history).findByText('51 codes')).toBeVisible()
  expect(within(history).getAllByRole('listitem')).toHaveLength(51)
  expect(
    within(history).queryByRole('button', { name: 'Load more' })
  ).toBeNull()
  expect(get).toHaveBeenNthCalledWith(
    3,
    '/api/redemption/batches?p=2&page_size=50',
    { signal: expect.any(AbortSignal) }
  )
  await user.click(
    within(within(history).getAllByRole('listitem')[50]).getByRole('button', {
      name: 'Export',
    })
  )
  const dialog = await screen.findByRole('dialog', { name: 'Export codes' })
  expect(dialog).toHaveTextContent('Every code in this create batch')
  await user.click(within(dialog).getByRole('button', { name: 'Copy' }))
  await waitFor(() => expect(copy).toHaveBeenCalledWith('older-a\nolder-b\n'))
  expect(get).toHaveBeenNthCalledWith(
    4,
    '/api/redemption/export?operation_id=older-recovered-batch&format=txt',
    { responseType: 'blob', signal: expect.any(AbortSignal) }
  )
  expect(write).not.toHaveBeenCalled()
})

test.each(['account', 'session', 'role', 'demotion', 'permission'] as const)(
  'history immediately hides the previous viewer after a live %s change',
  async (change) => {
    useAuthStore.getState().auth.setBundle(adminBundle)
    const pending = pendingResponse<{
      data: {
        success: boolean
        data: { items: CodeBatchSummary[]; total: number }
      }
    }>()
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: { items: [batch('old-viewer', 1)], total: 1 },
        },
      })
      .mockReturnValueOnce(pending.promise)
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    clients.push(client)
    render(
      <QueryClientProvider client={client}>
        <CodeBatchHistoryDialog
          scope='invitation'
          onExportBatch={vi.fn()}
          onClose={vi.fn()}
        />
      </QueryClientProvider>
    )
    expect(await screen.findByText('1 codes')).toBeVisible()
    const next = {
      ...adminBundle,
      user: { ...adminBundle.user },
      session: { ...adminBundle.session },
    }
    if (change === 'account') next.user.id = 2
    if (change === 'session') next.session.sid = 'replacement-session'
    if (change === 'role') next.user.role = 100
    if (change === 'demotion') next.user.role = 1
    if (change === 'permission') {
      next.user.permissions = {
        admin_permissions: { invitation: { read: false } },
      }
    }
    await act(async () => useAuthStore.getState().auth.setBundle(next))
    expect(screen.queryByText('1 codes')).not.toBeInTheDocument()
    if (change === 'demotion' || change === 'permission') {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(get).toHaveBeenCalledTimes(1)
      return
    }
    expect(screen.getByText('Loading...')).toBeInTheDocument()
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
    expect(get).toHaveBeenNthCalledWith(
      2,
      '/api/invitation/batches?p=1&page_size=50',
      { signal: expect.any(AbortSignal) }
    )
    await act(async () => {
      pending.resolve({
        data: {
          success: true,
          data: { items: [batch('new-viewer', 2)], total: 1 },
        },
      })
    })
    expect(await screen.findByText('2 codes')).toBeVisible()
    expect(screen.queryByText('1 codes')).not.toBeInTheDocument()
  }
)

test('history ignores a late prior-account response while the replacement account is loading', async () => {
  const previous = pendingResponse<{
    data: {
      success: boolean
      data: { items: CodeBatchSummary[]; total: number }
    }
  }>()
  const replacement = pendingResponse<{
    data: {
      success: boolean
      data: { items: CodeBatchSummary[]; total: number }
    }
  }>()
  const get = vi
    .spyOn(api, 'get')
    .mockReturnValueOnce(previous.promise)
    .mockReturnValueOnce(replacement.promise)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <CodeBatchHistoryDialog
        scope='redemption'
        onExportBatch={vi.fn()}
        onClose={vi.fn()}
      />
    </QueryClientProvider>
  )
  await waitFor(() => expect(get).toHaveBeenCalledTimes(1))
  const previousSignal = get.mock.calls[0]?.[1]?.signal as AbortSignal
  await act(async () =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'other', role: 100 })
  )
  await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
  expect(previousSignal.aborted).toBe(true)
  await act(async () => {
    previous.resolve({
      data: {
        success: true,
        data: { items: [batch('old-account-batch', 99)], total: 1 },
      },
    })
  })
  expect(screen.queryByText('99 codes')).not.toBeInTheDocument()
  expect(screen.getByText('Loading...')).toBeInTheDocument()
  await act(async () => {
    replacement.resolve({
      data: {
        success: true,
        data: { items: [batch('replacement-account-batch', 2)], total: 1 },
      },
    })
  })
  expect(await screen.findByText('2 codes')).toBeVisible()
  expect(screen.queryByText('99 codes')).not.toBeInTheDocument()
})

test('closing history aborts its read and ignores a late successful transport', async () => {
  const user = userEvent.setup()
  const pending = pendingResponse<{
    data: {
      success: boolean
      data: { items: CodeBatchSummary[]; total: number }
    }
  }>()
  const get = vi.spyOn(api, 'get').mockReturnValue(pending.promise)
  renderExports()
  await user.click(screen.getByRole('button', { name: 'Create history' }))
  const history = await screen.findByRole('dialog', { name: 'Create history' })
  const signal = get.mock.calls[0]?.[1]?.signal as AbortSignal
  expect(signal).toBeInstanceOf(AbortSignal)
  await user.click(within(history).getByText('Close', { selector: 'button' }))
  await waitFor(() => expect(signal.aborted).toBe(true))
  await act(async () => {
    pending.resolve({
      data: {
        success: true,
        data: { items: [batch('late-batch', 99)], total: 1 },
      },
    })
  })
  expect(screen.queryByRole('dialog', { name: 'Create history' })).toBeNull()
  expect(screen.queryByText('99 codes')).not.toBeInTheDocument()
})

test.each(['Copy', 'Download'] as const)(
  'switching accounts while %s is pending aborts the export without leaking the old batch',
  async (action) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const downloads = captureDownloads()
    const pending = pendingResponse<ReturnType<typeof exportResponse>>()
    const get = vi.spyOn(api, 'get').mockReturnValue(pending.promise)
    renderExports()
    await user.click(screen.getByRole('button', { name: 'Batch export' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export codes' })
    await user.click(within(dialog).getByRole('button', { name: action }))
    const signal = get.mock.calls[0]?.[1]?.signal as AbortSignal
    expect(signal).toBeInstanceOf(AbortSignal)
    await act(async () =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'other', role: 100 })
    )
    expect(screen.queryByRole('dialog', { name: 'Export codes' })).toBeNull()
    expect(signal.aborted).toBe(true)
    await act(async () =>
      pending.resolve(exportResponse('previous-viewer-code\n'))
    )
    expect(copy).not.toHaveBeenCalled()
    expect(downloads).toHaveLength(0)
    expect(screen.queryByText('previous-viewer-code')).not.toBeInTheDocument()
  }
)
