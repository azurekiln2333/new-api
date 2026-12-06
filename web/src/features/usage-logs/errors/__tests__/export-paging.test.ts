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
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createElement } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { getErrorMonitorGroups, type ErrorMonitorGroup } from '../api'
import { ErrorMonitorExportDialog } from '../components/error-monitor-export-dialog'

const createObjectURL = vi.fn((_blob: Blob) => 'blob:error-groups')

const metadata = {
  capture_enabled: true,
  retention_seconds: 604800,
  capacity: 50000,
  window_truncated: false,
  incomplete: true,
  capture_continuity_verified: false,
  discarded_total: 0,
  discarded_total_saturated: false,
  truncated_until: 0,
  observed_at: 1796097600,
  coverage_started_at: 1796097500,
}

const group: ErrorMonitorGroup = {
  fingerprint: 'b'.repeat(64),
  category: 'upstream',
  status_code: 503,
  code: 'upstream_error',
  protocol: 'openai',
  phase: 'attempt',
  count: 3,
  first_seen: 1796097500,
  latest_seen: 1796097600,
  channel_ids: [12, 34],
  channel_ids_truncated: true,
  model_names: ['gpt-4o'],
  model_names_truncated: false,
}

function groupsPage(
  items: ErrorMonitorGroup[],
  total: number,
  page: number,
  pageSize = 100
) {
  return {
    data: {
      success: true,
      data: { ...metadata, items, total, page, page_size: pageSize },
    },
  }
}

beforeEach(() => {
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    value: createObjectURL,
  })
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    value: vi.fn(),
  })
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
})

afterEach(() => {
  cleanup()
  Reflect.deleteProperty(URL, 'createObjectURL')
  Reflect.deleteProperty(URL, 'revokeObjectURL')
  vi.restoreAllMocks()
})

// The export reuses this list reader, so its paging contract is the export's.
it('reads the requested list page from the shared grouped endpoint', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue(groupsPage([group], 1, 1, 20))
  const controller = new AbortController()

  const page = await getErrorMonitorGroups(
    { page: 1, page_size: 20 },
    controller.signal
  )

  expect(page.items).toHaveLength(1)
  expect(get).toHaveBeenCalledWith('/api/log/errors', {
    params: { page: 1, page_size: 20 },
    signal: controller.signal,
    disableDuplicate: true,
  })
})

it('downloads the loaded groups and stops when the next page is empty despite a larger total', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockRejectedValue(new Error('Unexpected monitor page'))
    .mockResolvedValueOnce(groupsPage([group], 300, 1))
    .mockResolvedValueOnce(groupsPage([], 300, 2))
  const now = Math.floor(Date.now() / 1000)
  const filters = {
    page: 3,
    page_size: 20,
    category: 'upstream',
    status_code: 503,
    channel_id: 12,
    model_name: 'gpt-4o',
    start_timestamp: now - 24 * 60 * 60,
    end_timestamp: now,
  }
  render(
    createElement(ErrorMonitorExportDialog, {
      filters,
      onLoad: getErrorMonitorGroups,
    })
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Export' }))
  await user.click(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Export' })
  )

  await waitFor(() => expect(createObjectURL).toHaveBeenCalledTimes(1))
  expect(get).toHaveBeenCalledTimes(2)
  const signal = get.mock.calls[0][1]?.signal
  expect(signal).toBeInstanceOf(AbortSignal)
  expect(signal?.aborted).toBe(false)
  expect(get).toHaveBeenNthCalledWith(1, '/api/log/errors', {
    params: { ...filters, page: 1, page_size: 100 },
    signal,
    disableDuplicate: true,
  })
  expect(get).toHaveBeenNthCalledWith(2, '/api/log/errors', {
    params: { ...filters, page: 2, page_size: 100 },
    signal,
    disableDuplicate: true,
  })
  const csv = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => resolve(String(reader.result)), {
      once: true,
    })
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsText(createObjectURL.mock.calls[0][0])
  })
  const rows = csv.trimEnd().split('\r\n')
  expect(rows).toHaveLength(2)
  expect(rows[1]).toContain('"upstream_error"')
})

it('discards loaded groups when the final monitor page returns a business failure', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(groupsPage([group], 200, 1))
    .mockResolvedValueOnce({
      data: { success: false, message: 'Invalid parameters' },
    })
  const success = vi.spyOn(toast, 'success')
  const error = vi.spyOn(toast, 'error')
  const now = Math.floor(Date.now() / 1000)
  render(
    createElement(ErrorMonitorExportDialog, {
      filters: {
        page: 1,
        page_size: 20,
        start_timestamp: now - 24 * 60 * 60,
        end_timestamp: now,
      },
      onLoad: getErrorMonitorGroups,
    })
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Export' }))
  await user.click(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Export' })
  )

  await waitFor(() => expect(error).toHaveBeenCalledWith('Invalid parameters'))
  expect(get).toHaveBeenCalledTimes(2)
  expect(get.mock.calls[1][1]?.params).toMatchObject({
    page: 2,
    page_size: 100,
  })
  expect(createObjectURL).not.toHaveBeenCalled()
  expect(success).not.toHaveBeenCalled()
  expect(screen.getByRole('dialog')).toBeVisible()
  expect(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Export' })
  ).toBeEnabled()
})

it('aborts a pending final monitor page on Cancel without downloading loaded groups', async () => {
  let pendingSignal: AbortSignal | undefined
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(groupsPage([group], 200, 1))
    .mockImplementationOnce((_url, config) => {
      pendingSignal = config?.signal as AbortSignal
      return new Promise((_resolve, reject) => {
        pendingSignal?.addEventListener(
          'abort',
          () => reject(new DOMException('aborted', 'AbortError')),
          { once: true }
        )
      })
    })
  const success = vi.spyOn(toast, 'success')
  const error = vi.spyOn(toast, 'error')
  const now = Math.floor(Date.now() / 1000)
  render(
    createElement(ErrorMonitorExportDialog, {
      filters: {
        page: 1,
        page_size: 20,
        start_timestamp: now - 24 * 60 * 60,
        end_timestamp: now,
      },
      onLoad: getErrorMonitorGroups,
    })
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Export' }))
  await user.click(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Export' })
  )
  await waitFor(() => expect(pendingSignal).toBeInstanceOf(AbortSignal))
  expect(get.mock.calls[1][1]?.params).toMatchObject({
    page: 2,
    page_size: 100,
  })
  await user.click(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' })
  )

  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(pendingSignal?.aborted).toBe(true)
  expect(get).toHaveBeenCalledTimes(2)
  expect(createObjectURL).not.toHaveBeenCalled()
  expect(success).not.toHaveBeenCalled()
  expect(error).not.toHaveBeenCalled()
})
