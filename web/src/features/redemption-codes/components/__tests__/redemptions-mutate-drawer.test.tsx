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
  fireEvent,
  render,
  screen,
  waitFor,
  type RenderResult,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { createRedemption } from '../../api'
import type { Redemption } from '../../types'

const i18n = (await import('i18next')).default
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { Toaster, toast } = await import('sonner')
const { api } = await import('@/lib/api')
const { useSystemConfigStore } = await import('@/stores/system-config-store')
const { CodeExportProvider } =
  await import('@/components/code-export/code-export-provider')
const { RedemptionsProvider } = await import('../redemptions-provider')
const { RedemptionsMutateDrawer } = await import('../redemptions-mutate-drawer')

await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: {
    en: {
      translation: {
        'Failed to load': 'Failed to load',
        'Loading...': 'Loading...',
        'Save changes': 'Save changes',
        'Something went wrong!': 'Something went wrong!',
      },
    },
  },
})

type ApiMethod = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  put: ApiMethod
}
type RenderedDrawer = {
  result: RenderResult
}
type CurrencyFixture = {
  quotaDisplayType: 'USD' | 'CNY'
  usdExchangeRate: number
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPut = apiClient.put
const originalConsoleLog = Reflect.get(console, 'log')
let renderedDrawer: RenderedDrawer | null = null
const drawerClient = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})

function operationIdFromRequestConfig(config: unknown) {
  return (config as { params?: { operation_id?: string } } | undefined)?.params
    ?.operation_id
}

beforeEach(() => {
  sessionStorage.clear()
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
})

function redemption(id: number, quota = 500001): Redemption {
  return {
    id,
    user_id: 1,
    name: `code-${id}`,
    key: `key-${id}`,
    status: 1,
    quota,
    created_time: 1,
    redeemed_time: 0,
    expired_time: 0,
    used_user_id: 0,
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((promiseResolve, promiseReject) => {
    resolve = promiseResolve
    reject = promiseReject
  })
  return { promise, reject, resolve }
}

function drawerTree(
  currentRow?: Redemption,
  open = true,
  initialPlanId?: number
) {
  return (
    <QueryClientProvider client={drawerClient}>
      <I18nextProvider i18n={i18n}>
        <CodeExportProvider scope='redemption'>
          <RedemptionsProvider>
            <RedemptionsMutateDrawer
              open={open}
              currentRow={currentRow}
              initialPlanId={initialPlanId}
              onOpenChange={() => undefined}
            />
          </RedemptionsProvider>
        </CodeExportProvider>
        <Toaster duration={60_000} />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

async function renderDrawer(
  currentRow?: Redemption,
  currency: CurrencyFixture = {
    quotaDisplayType: 'USD',
    usdExchangeRate: 1,
  }
): Promise<void> {
  useSystemConfigStore.getState().setConfig({
    currency: {
      displayInCurrency: true,
      quotaDisplayType: currency.quotaDisplayType,
      quotaPerUnit: 500000,
      usdExchangeRate: currency.usdExchangeRate,
      customCurrencySymbol: '¤',
      customCurrencyExchangeRate: 1,
    },
  })

  renderedDrawer = { result: render(drawerTree(currentRow)) }
}

async function rerenderDrawer(
  currentRow?: Redemption,
  open = true
): Promise<void> {
  if (!renderedDrawer) {
    throw new Error('Expected a rendered redemption drawer')
  }
  renderedDrawer.result.rerender(drawerTree(currentRow, open))
}

function getSaveButton(): HTMLButtonElement {
  return screen.getByRole('button', { name: 'Save changes' })
}

test('a plan Generate codes draft uses the shared drawer and sends subscription metadata instead of wallet quota', async () => {
  apiClient.get = async () => ({
    data: {
      success: true,
      data: [{ plan: { id: 7, title: 'Code-only Pro', enabled: true } }],
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({
      data: {
        success: true,
        data: ['issued-code'],
        operation_id: 'subscription-create',
      },
    })
  renderedDrawer = { result: render(drawerTree(undefined, true, 7)) }
  await screen.findByRole('combobox', { name: 'Subscription plan' })
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Subscription plan' })
    ).toHaveValue('Code-only Pro')
  )
  expect(
    screen.queryByRole('spinbutton', { name: 'Quota (USD)' })
  ).not.toBeInTheDocument()
  changeInput(getControlByLabel('Name'), 'Launch')
  submitForm()
  await waitFor(() => expect(post).toHaveBeenCalled())
  expect(post.mock.calls[0][1]).toMatchObject({
    kind: 'subscription',
    subscription_plan_id: 7,
    quota: 0,
    count: 1,
  })
})

test('subscription quantities above 100 use replayable bounded requests and retain the generation after a partial failure', async () => {
  apiClient.get = async (url) => ({
    data: {
      success: true,
      data: url.startsWith('/api/redemption/batches')
        ? { items: [], total: 0 }
        : [{ plan: { id: 7, title: 'Code-only Pro', enabled: true } }],
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: { success: true, data: ['first'], operation_id: 'first' },
    })
    .mockRejectedValueOnce(new Error('Connection interrupted'))
    .mockResolvedValue({
      data: { success: true, data: ['retry'], operation_id: 'retry' },
    })
  renderedDrawer = { result: render(drawerTree(undefined, true, 7)) }
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Subscription plan' })
    ).toHaveValue('Code-only Pro')
  )
  changeInput(getControlByLabel('Name'), 'Launch')
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Quantity' }), {
    target: { value: '201' },
  })
  submitForm()
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  await waitFor(() => expect(getSaveButton()).toBeEnabled())
  expect(post.mock.calls[0][1]).toMatchObject({
    count: 100,
    kind: 'subscription',
  })
  const firstIdentity = operationIdFromRequestConfig(post.mock.calls[0][2])
  const generation = (post.mock.calls[0][1] as { generation_id: string })
    .generation_id
  expect(generation).toBeTruthy()
  submitForm()
  await waitFor(() => expect(post).toHaveBeenCalledTimes(5))
  expect(operationIdFromRequestConfig(post.mock.calls[2][2])).toBe(
    firstIdentity
  )
  expect(
    post.mock.calls.slice(2).map((call) => (call[1] as { count: number }).count)
  ).toEqual([100, 100, 1])
  for (const call of post.mock.calls)
    expect(call[1]).toMatchObject({ generation_id: generation })
  expect(
    await screen.findByRole('dialog', { name: 'Create history' })
  ).toBeVisible()
})

test('ordinary quota generation retains its 100-code limit', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  await renderDrawer()
  changeInput(getControlByLabel('Name'), 'Quota batch')
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Quantity' }), {
    target: { value: '101' },
  })
  submitForm()
  expect(
    await screen.findByText('Count must be between 1 and 100')
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})

test('the existing Type control switches between quota and subscription validation without leaking plan metadata', async () => {
  apiClient.get = async () => ({
    data: {
      success: true,
      data: [{ plan: { id: 7, title: 'Code-only Pro', enabled: true } }],
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({
      data: {
        success: true,
        data: ['issued-code'],
        operation_id: 'type-choice',
      },
    })
  await renderDrawer()
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: 'Type' }))
  await user.click(await screen.findByRole('option', { name: 'Subscription' }))
  changeInput(getControlByLabel('Name'), 'Selected plan')
  submitForm()
  expect(
    await screen.findByText('Select a subscription plan', {
      selector: '[data-slot="form-message"]',
    })
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('combobox', { name: 'Subscription plan' }))
  await user.click(await screen.findByRole('option', { name: 'Code-only Pro' }))
  await user.click(screen.getByRole('combobox', { name: 'Type' }))
  await user.click(await screen.findByRole('option', { name: 'Quota' }))
  expect(
    screen.queryByRole('combobox', { name: 'Subscription plan' })
  ).not.toBeInTheDocument()
  expect(getControlByLabel('Quota (USD)')).toBeVisible()
  submitForm()
  await waitFor(() => expect(post).toHaveBeenCalled())
  expect(post.mock.calls[0][1]).toMatchObject({ kind: 'quota', quota: 5000000 })
  expect(post.mock.calls[0][1]).not.toHaveProperty('subscription_plan_id', 7)
})

test.each(['1.5', '0', '9007199254740992'])(
  'subscription quantity %s is rejected before dispatch',
  async (count) => {
    apiClient.get = async () => ({
      data: {
        success: true,
        data: [{ plan: { id: 7, title: 'Code-only Pro', enabled: true } }],
      },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    renderedDrawer = { result: render(drawerTree(undefined, true, 7)) }
    await waitFor(() =>
      expect(
        screen.getByRole('combobox', { name: 'Subscription plan' })
      ).toHaveValue('Code-only Pro')
    )
    changeInput(getControlByLabel('Name'), 'Launch')
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Quantity' }), {
      target: { value: count },
    })
    submitForm()
    expect(await screen.findByText('Enter a positive integer')).toBeVisible()
    expect(post).not.toHaveBeenCalled()
  }
)

test('an existing subscription code keeps its type and plan immutable without showing a quota editor', async () => {
  const code = {
    ...redemption(82),
    kind: 'subscription' as const,
    subscription_plan_id: 7,
    quota: 0,
  }
  apiClient.get = async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/subscription/admin/plans'
          ? [{ plan: { id: 7, title: 'Code-only Pro', enabled: true } }]
          : code,
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: code } })
  await renderDrawer(code)
  await waitFor(() => expect(getSaveButton()).toBeEnabled())
  expect(screen.getByRole('combobox', { name: 'Type' })).toBeDisabled()
  expect(
    screen.getByRole('combobox', { name: 'Subscription plan' })
  ).toBeDisabled()
  expect(
    screen.queryByRole('spinbutton', { name: 'Quota (USD)' })
  ).not.toBeInTheDocument()
  changeInput(getControlByLabel('Name'), 'Renamed')
  submitForm()
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0][1]).toMatchObject({
    kind: 'subscription',
    subscription_plan_id: 7,
    quota: 0,
  })
})

test('existing batch membership is visible and cannot be changed', async () => {
  const code = { ...redemption(81), batch_id: 'fixed-batch-81' }
  apiClient.get = async () => ({ data: { success: true, data: code } })
  await renderDrawer(code)
  await waitFor(() => expect(getSaveButton()).toBeEnabled())
  const toggle = screen.getByRole('switch', {
    name: 'One redemption per user per batch',
  })
  expect(toggle).toBeChecked()
  expect(toggle).toHaveAttribute('aria-disabled', 'true')
  fireEvent.click(toggle)
  expect(toggle).toBeChecked()
  expect(screen.getByText('fixed-batch-81')).toBeVisible()
})

function getControlByLabel(labelText: 'Name'): HTMLInputElement
function getControlByLabel(labelText: 'Quota (CNY)'): HTMLInputElement
function getControlByLabel(labelText: 'Quota (USD)'): HTMLInputElement
function getControlByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }
  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>('[data-slot="form-control"], input')
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

function submitForm(): void {
  const form = document.querySelector<HTMLFormElement>('#redemption-form')
  if (!form) {
    throw new Error('Expected redemption form')
  }
  fireEvent.submit(form)
}

async function waitForLoadedForm(): Promise<void> {
  await waitFor(() => expect(getSaveButton()).toBeEnabled())
}

afterEach(() => {
  drawerClient.clear()
  vi.restoreAllMocks()
  apiClient.get = originalGet
  apiClient.put = originalPut
  Reflect.set(console, 'log', originalConsoleLog)
  toast.dismiss()
  localStorage.clear()
  sessionStorage.clear()
  useAuthStore.getState().auth.setUser(null)
  renderedDrawer = null
})

describe('redemption drawer', () => {
  test.each(['lost response', 'server rejection'])(
    'reuses the redemption operation ID after %s for an unchanged create',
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
          operation_id: 'replayed-operation',
          replayed: true,
          batch_id: 'original-claim-batch',
        },
      })
      await renderDrawer()
      await waitForLoadedForm()
      changeInput(getControlByLabel('Name'), 'Launch')
      submitForm()
      await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
      await waitForLoadedForm()
      expect(
        screen.queryByRole('dialog', { name: 'Export codes' })
      ).not.toBeInTheDocument()
      expect(operationIdFromRequestConfig(post.mock.calls[0]?.[2])).toBeTruthy()

      submitForm()
      await screen.findByRole('dialog', { name: 'Export codes' })
      expect(post).toHaveBeenNthCalledWith(
        2,
        '/api/redemption/',
        post.mock.calls[0]?.[1],
        post.mock.calls[0]?.[2]
      )
    }
  )

  test('uses a new redemption operation ID when a failed create payload changes', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: false, message: 'Database temporarily unavailable' },
    })
    await renderDrawer()
    await waitForLoadedForm()
    changeInput(getControlByLabel('Name'), 'Launch')
    submitForm()
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    await waitForLoadedForm()
    const originalId = operationIdFromRequestConfig(post.mock.calls[0]?.[2])

    changeInput(getControlByLabel('Name'), 'Partners')
    submitForm()
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    await waitForLoadedForm()
    expect(originalId).toBeTruthy()
    expect(post.mock.calls[1]?.[1]).toEqual(
      expect.objectContaining({ name: 'Partners' })
    )
    expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).toEqual(
      expect.any(String)
    )
    expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).not.toBe(
      originalId
    )
  })

  test('uses a new redemption operation ID for another create after success', async () => {
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: ['first-code'],
          operation_id: 'first-operation',
        },
      })
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: ['second-code'],
          operation_id: 'second-operation',
        },
      })
    await renderDrawer()
    await waitForLoadedForm()
    changeInput(getControlByLabel('Name'), 'Launch')
    submitForm()
    await screen.findByRole('dialog', { name: 'Export codes' })
    const originalId = operationIdFromRequestConfig(post.mock.calls[0]?.[2])

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await rerenderDrawer(undefined, false)
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await rerenderDrawer()
    await waitForLoadedForm()
    changeInput(getControlByLabel('Name'), 'Launch')
    submitForm()
    await screen.findByRole('dialog', { name: 'Export codes' })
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

  test('keeps redemption keys and replay metadata in the create API response', async () => {
    const input = {
      name: 'Launch',
      quota: 500000,
      expired_time: 0,
      count: 1,
      limit_per_user: true,
    }
    const response = {
      success: true,
      data: ['original-code'],
      operation_id: 'retry-operation',
      replayed: true,
      batch_id: 'original-claim-batch',
    }
    const post = vi.spyOn(api, 'post').mockResolvedValue({ data: response })

    await expect(createRedemption(input, 'retry-operation')).resolves.toEqual(
      response
    )
    expect(post).toHaveBeenCalledWith('/api/redemption/', input, {
      params: { operation_id: 'retry-operation' },
    })
  })

  test('recovers a lost redemption response after remount and clears confirmed success', async () => {
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('response lost'))
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: ['original-code'],
          operation_id: 'recovered-operation',
          replayed: true,
        },
      })
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: ['fresh-code'],
          operation_id: 'fresh-operation',
        },
      })
    await renderDrawer()
    await waitForLoadedForm()
    changeInput(getControlByLabel('Name'), 'Launch')
    submitForm()
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    await waitForLoadedForm()
    const originalId = operationIdFromRequestConfig(post.mock.calls[0]?.[2])
    expect(originalId).toBeTruthy()
    expect(sessionStorage.length).toBe(1)
    renderedDrawer?.result.unmount()

    await renderDrawer()
    await waitForLoadedForm()
    changeInput(getControlByLabel('Name'), 'Launch')
    submitForm()
    await screen.findByRole('dialog', { name: 'Export codes' })
    expect(operationIdFromRequestConfig(post.mock.calls[1]?.[2])).toBe(
      originalId
    )
    expect(sessionStorage.length).toBe(0)
    renderedDrawer?.result.unmount()

    await renderDrawer()
    await waitForLoadedForm()
    changeInput(getControlByLabel('Name'), 'Launch')
    submitForm()
    await screen.findByRole('dialog', { name: 'Export codes' })
    expect(operationIdFromRequestConfig(post.mock.calls[2]?.[2])).not.toBe(
      originalId
    )
    expect(sessionStorage.length).toBe(0)
  })

  test('shows the reported CNY quota without floating-point noise', async () => {
    const original = redemption(1, 13888889)
    apiClient.get = async () => ({ data: { success: true, data: original } })

    await renderDrawer(original, {
      quotaDisplayType: 'CNY',
      usdExchangeRate: 7.2,
    })
    await waitForLoadedForm()

    expect(getControlByLabel('Quota (CNY)').value).toBe('200')
  })

  test('blocks updates and reports an error when loading rejects', async () => {
    const updates: unknown[] = []
    Reflect.set(console, 'log', () => undefined)
    apiClient.get = async () => {
      throw new Error('network failure')
    }
    apiClient.put = async (_url, data) => {
      updates.push(data)
      return { data: { success: true } }
    }

    await renderDrawer(redemption(1))
    await waitFor(() =>
      expect(document.body).toHaveTextContent('network failure')
    )

    expect(getSaveButton()).toBeDisabled()
    submitForm()
    expect(updates).toEqual([])
  })

  test.each([
    {
      message: 'Redemption code is no longer available',
      expected: 'Redemption code is no longer available',
    },
    { message: undefined, expected: 'Failed to load' },
  ])(
    'blocks updates and reports the server reason or localized fallback: $expected',
    async ({ message, expected }) => {
      apiClient.get = async () => ({
        data: { success: false, message },
      })
      await renderDrawer(redemption(1))
      await waitFor(() => expect(document.body).toHaveTextContent(expected))
      expect(getSaveButton()).toBeDisabled()
    }
  )

  test('keeps the original quota when another field changes', async () => {
    const original = redemption(1)
    const updates: Array<Record<string, unknown>> = []
    apiClient.get = async () => ({ data: { success: true, data: original } })
    apiClient.put = async (_url, data) => {
      expect(data && typeof data === 'object').toBeTruthy()
      updates.push(data as Record<string, unknown>)
      return { data: { success: true, data: original } }
    }

    await renderDrawer(original)
    await waitForLoadedForm()
    expect(getControlByLabel('Quota (USD)').value).toBe('1')

    changeInput(getControlByLabel('Name'), 'renamed')
    submitForm()
    await waitFor(() => expect(updates).toHaveLength(1))

    expect(updates[0]?.name).toBe('renamed')
    expect(updates[0]?.quota).toBe(500001)
  })

  test('recalculates quota when the quota field changes', async () => {
    const original = redemption(1)
    const updates: Array<Record<string, unknown>> = []
    apiClient.get = async () => ({ data: { success: true, data: original } })
    apiClient.put = async (_url, data) => {
      expect(data && typeof data === 'object').toBeTruthy()
      updates.push(data as Record<string, unknown>)
      return { data: { success: true, data: original } }
    }

    await renderDrawer(original)
    await waitForLoadedForm()
    changeInput(getControlByLabel('Quota (USD)'), '2')
    submitForm()
    await waitFor(() => expect(updates).toHaveLength(1))

    expect(updates[0]?.quota).toBe(1000000)
  })

  test('keeps a non-expiring code unchanged after closing an expiring code', async () => {
    const first = { ...redemption(1), expired_time: 2000000000 }
    const second = redemption(2)
    const detail = deferred<{ data: unknown }>()
    const updates: unknown[] = []
    apiClient.get = (url) =>
      url === '/api/redemption/1'
        ? Promise.resolve({ data: { success: true, data: first } })
        : detail.promise
    apiClient.put = async (_url, data) => {
      updates.push(data)
      return { data: { success: true } }
    }
    await renderDrawer(first)
    await waitForLoadedForm()
    await waitFor(() => expect(screen.getByLabelText('Time')).toBeEnabled())
    fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
    await rerenderDrawer(first, false)
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await rerenderDrawer(second)
    expect(screen.getByRole('button', { name: 'Loading...' })).toBeDisabled()
    detail.resolve({ data: { success: true, data: second } })
    await waitForLoadedForm()
    expect(screen.getByRole('button', { name: 'Never expires' })).toBeVisible()
    expect(screen.getByLabelText('Time')).toBeDisabled()
    fireEvent.click(getSaveButton())
    await waitFor(() =>
      expect(updates).toEqual([
        expect.objectContaining({ id: 2, expired_time: 0 }),
      ])
    )
  })

  test.each(['Never', 'Clear'])(
    'submits a non-expiring code when its date is cleared with %s',
    async (action) => {
      const original = { ...redemption(1), expired_time: 2000000000 }
      const updates: unknown[] = []
      apiClient.get = async () => ({ data: { success: true, data: original } })
      apiClient.put = async (_url, data) => {
        updates.push(data)
        return { data: { success: true } }
      }
      await renderDrawer(original)
      await waitForLoadedForm()
      await waitFor(() => expect(screen.getByLabelText('Time')).toBeEnabled())
      fireEvent.click(screen.getByRole('button', { name: action }))
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(getSaveButton())
      await waitFor(() =>
        expect(updates).toEqual([
          expect.objectContaining({ id: 1, expired_time: 0 }),
        ])
      )
    }
  )

  test('ignores an older response after switching records', async () => {
    const first = redemption(1, 500001)
    const second = redemption(2, 1000001)
    const firstRequest = deferred<{ data: unknown }>()
    const secondRequest = deferred<{ data: unknown }>()
    const requestedUrls: string[] = []
    const updates: Array<Record<string, unknown>> = []
    apiClient.get = (url) => {
      requestedUrls.push(url)
      if (url === '/api/redemption/1') return firstRequest.promise
      if (url === '/api/redemption/2') return secondRequest.promise
      throw new Error(`Unexpected GET ${url}`)
    }
    apiClient.put = async (_url, data) => {
      expect(data && typeof data === 'object').toBeTruthy()
      updates.push(data as Record<string, unknown>)
      return { data: { success: true, data: second } }
    }

    await renderDrawer(first)
    await rerenderDrawer(second)
    await waitFor(() => expect(requestedUrls).toContain('/api/redemption/2'))
    secondRequest.resolve({ data: { success: true, data: second } })
    await waitForLoadedForm()

    firstRequest.resolve({ data: { success: true, data: first } })
    expect(getControlByLabel('Name').value).toBe('code-2')

    changeInput(getControlByLabel('Name'), 'second')
    submitForm()
    await waitFor(() => expect(updates).toHaveLength(1))

    expect(updates[0]?.id).toBe(2)
    expect(updates[0]?.quota).toBe(1000001)
  })
})
