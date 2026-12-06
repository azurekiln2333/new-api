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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import type { ErrorMonitorFilters, ErrorMonitorGroup } from '../api'
import { ErrorMonitorExportDialog } from '../components/error-monitor-export-dialog'

const DAY_MS = 24 * 60 * 60 * 1000
const createObjectURL = vi.fn((_blob: Blob) => 'blob:error-groups')

const group: ErrorMonitorGroup = {
  fingerprint: 'd'.repeat(64),
  category: 'upstream',
  status_code: 503,
  code: 'upstream_error',
  protocol: 'openai',
  phase: 'attempt',
  count: 4,
  first_seen: 1796097500,
  latest_seen: 1796097600,
  channel_ids: [38],
  channel_ids_truncated: false,
  model_names: ['gpt-4o'],
  model_names_truncated: false,
}

beforeEach(() => {
  vi.spyOn(Date, 'now').mockReturnValue(Date.UTC(2026, 11, 5, 12, 0, 0, 500))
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

function searchedFilters(overrides: Partial<ErrorMonitorFilters> = {}) {
  const now = Math.floor(Date.now() / 1000)
  return {
    page: 2,
    page_size: 20,
    category: 'upstream',
    status_code: 503,
    channel_id: 38,
    model_name: 'gpt-4o',
    start_timestamp: now - DAY_MS / 1000,
    end_timestamp: now,
    ...overrides,
  }
}

function readDownloadedCsv(): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => resolve(String(reader.result)), {
      once: true,
    })
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsText(createObjectURL.mock.calls[0][0])
  })
}

async function openAndExport() {
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Export' }))
  await user.click(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Export' })
  )
}

it('exports the searched seven-day historical window with the same filters and grouped rows', async () => {
  const onLoad = vi.fn().mockResolvedValue({ items: [group], total: 1 })
  const success = vi.spyOn(toast, 'success')
  const now = Math.floor(Date.now() / 1000)
  const searched = searchedFilters({
    start_timestamp: now - (7 * DAY_MS) / 1000,
    end_timestamp: now,
  })
  render(<ErrorMonitorExportDialog filters={searched} onLoad={onLoad} />)

  await openAndExport()

  await waitFor(() => expect(createObjectURL).toHaveBeenCalledTimes(1))
  expect(onLoad).toHaveBeenCalledTimes(1)
  const [filters, signal] = onLoad.mock.calls[0]
  expect(filters).toEqual({ ...searched, page: 1, page_size: 100 })
  expect(signal).toBeInstanceOf(AbortSignal)
  const csv = await readDownloadedCsv()
  const rows = csv.replace(/^\uFEFF/, '').split('\r\n')
  expect(rows[0]).toContain('"Category"')
  expect(rows[0]).toContain('"Latest seen"')
  expect(rows[1]).toContain('"503"')
  expect(rows[1]).toContain('"#38"')
  expect(success).toHaveBeenCalledWith('Exported 1 error groups')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

it.each([150, 200])(
  'exports all %i groups including the final page before downloading',
  async (total) => {
    const groups = Array.from({ length: total }, (_, index) => ({
      ...group,
      fingerprint: (index + 1).toString(16).padStart(64, '0'),
      code: `upstream_error_${index + 1}`,
    }))
    const onLoad = vi
      .fn()
      .mockResolvedValueOnce({ items: groups.slice(0, 100), total })
      .mockResolvedValueOnce({ items: groups.slice(100), total })
    const success = vi.spyOn(toast, 'success')
    const searched = searchedFilters()
    render(<ErrorMonitorExportDialog filters={searched} onLoad={onLoad} />)

    await openAndExport()

    await waitFor(() => expect(createObjectURL).toHaveBeenCalledTimes(1))
    expect(onLoad).toHaveBeenCalledTimes(2)
    expect(onLoad.mock.calls.map(([filters]) => filters)).toEqual([
      { ...searched, page: 1, page_size: 100 },
      { ...searched, page: 2, page_size: 100 },
    ])
    const csv = await readDownloadedCsv()
    const rows = csv.trimEnd().split('\r\n')
    expect(rows).toHaveLength(total + 1)
    expect(rows[101]).toContain('"upstream_error_101"')
    expect(rows[total]).toContain(`"upstream_error_${total}"`)
    expect(success).toHaveBeenCalledWith(`Exported ${total} error groups`)
  }
)

it.each([
  {
    name: 'a window wider than seven days',
    startSecondsAgo: 8 * 24 * 60 * 60,
    endSecondsAgo: 0,
    message: 'The time range cannot exceed 7 days',
  },
  {
    name: 'a one-day historical window starting before retention',
    startSecondsAgo: 8 * 24 * 60 * 60,
    endSecondsAgo: 7 * 24 * 60 * 60,
    message: 'The time range cannot start before 7 days ago',
  },
  {
    name: 'a short window starting one second before retention',
    startSecondsAgo: 7 * 24 * 60 * 60 + 1,
    endSecondsAgo: 24 * 60 * 60,
    message: 'The time range cannot start before 7 days ago',
  },
  {
    name: 'an end before the start',
    startSecondsAgo: 60 * 60,
    endSecondsAgo: 2 * 60 * 60,
    message: 'End time must be after start time',
  },
])('refuses $name before loading anything', async (testCase) => {
  const onLoad = vi.fn()
  const user = userEvent.setup()
  render(
    <ErrorMonitorExportDialog
      filters={searchedFilters({
        start_timestamp:
          Math.floor(Date.now() / 1000) - testCase.startSecondsAgo,
        end_timestamp: Math.floor(Date.now() / 1000) - testCase.endSecondsAgo,
      })}
      onLoad={onLoad}
    />
  )

  await user.click(screen.getByRole('button', { name: 'Export' }))

  expect(await screen.findByRole('alert')).toHaveTextContent(testCase.message)
  expect(
    within(screen.getByRole('dialog')).getByRole('button', { name: 'Export' })
  ).toBeDisabled()
  expect(onLoad).not.toHaveBeenCalled()
})

it.each(['Start Time', 'End Time'])(
  'disables export when %s is cleared without loading anything',
  async (label) => {
    const onLoad = vi.fn()
    const user = userEvent.setup()
    render(
      <ErrorMonitorExportDialog filters={searchedFilters()} onLoad={onLoad} />
    )
    await user.click(screen.getByRole('button', { name: 'Export' }))
    const dialog = screen.getByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: / ~ / }))
    fireEvent.change(screen.getByLabelText(label), { target: { value: '' } })
    await user.click(screen.getByRole('button', { name: 'Confirm' }))

    const exportButton = within(dialog).getByRole('button', { name: 'Export' })
    expect(exportButton).toBeDisabled()
    await user.click(exportButton)
    expect(onLoad).not.toHaveBeenCalled()
    expect(createObjectURL).not.toHaveBeenCalled()
  }
)

it.each([1, 200])(
  'cancels a pending export of %i groups without downloading a late page',
  async (total) => {
    let complete:
      | ((value: { items: ErrorMonitorGroup[]; total: number }) => void)
      | undefined
    const onLoad = vi
      .fn()
      .mockRejectedValue(new Error('Unexpected monitor page'))
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            complete = resolve
          })
      )
    const success = vi.spyOn(toast, 'success')
    const error = vi.spyOn(toast, 'error')
    const user = userEvent.setup()
    render(
      <ErrorMonitorExportDialog filters={searchedFilters()} onLoad={onLoad} />
    )
    await openAndExport()
    await waitFor(() => expect(complete).toBeDefined())
    const signal = onLoad.mock.calls[0][1] as AbortSignal
    const dialog = screen.getByRole('dialog')
    expect(
      within(dialog).getByRole('button', { name: 'Export' })
    ).toBeDisabled()

    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(signal.aborted).toBe(true)
    await act(async () => {
      complete?.({ items: [group], total })
    })

    expect(onLoad).toHaveBeenCalledTimes(1)
    expect(createObjectURL).not.toHaveBeenCalled()
    expect(success).not.toHaveBeenCalled()
    expect(error).not.toHaveBeenCalled()
  }
)

it('reports the monitor failure detail and keeps the dialog open without a download', async () => {
  const onLoad = vi.fn().mockRejectedValue(new Error('monitor unavailable'))
  const error = vi.spyOn(toast, 'error')
  render(
    <ErrorMonitorExportDialog filters={searchedFilters()} onLoad={onLoad} />
  )

  await openAndExport()

  await waitFor(() => expect(error).toHaveBeenCalledWith('monitor unavailable'))
  expect(createObjectURL).not.toHaveBeenCalled()
  expect(screen.getByRole('dialog')).toBeVisible()
})
