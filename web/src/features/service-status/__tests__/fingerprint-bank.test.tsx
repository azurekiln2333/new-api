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
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { ChannelFingerprintSection } from '@/features/channels/components/drawers/channel-fingerprint-section'
import type { ChannelModelFingerprintSnapshot } from '@/features/channels/types'
import { ROLE } from '@/lib/roles'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import { ChannelFingerprint } from '../fingerprint'
import {
  fingerprintBankBuiltAt,
  isFingerprintBankOutdated,
  type FingerprintBankCheck,
  type FingerprintBankStatus,
  type FingerprintBankUpdateTask,
} from '../fingerprint-bank-api'
import { FingerprintBankUpdate } from '../fingerprint-bank-panel'

const {
  getFingerprintBankStatus,
  checkFingerprintBankUpdate,
  startFingerprintBankUpdate,
  getFingerprintBankUpdateTask,
  resetFingerprintBank,
  getChannelOptions,
  getChannelFingerprintSnapshots,
} = vi.hoisted(() => ({
  getFingerprintBankStatus: vi.fn(),
  checkFingerprintBankUpdate: vi.fn(),
  startFingerprintBankUpdate: vi.fn(),
  getFingerprintBankUpdateTask: vi.fn(),
  resetFingerprintBank: vi.fn(),
  getChannelOptions: vi.fn(),
  getChannelFingerprintSnapshots: vi.fn(),
}))

vi.mock('../fingerprint-bank-api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../fingerprint-bank-api')>()),
  getFingerprintBankStatus,
  checkFingerprintBankUpdate,
  startFingerprintBankUpdate,
  getFingerprintBankUpdateTask,
  resetFingerprintBank,
}))

vi.mock('@/features/channels/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/channels/api')>()),
  getChannelOptions,
  getChannelFingerprintSnapshots,
}))

const originalAuth = useAuthStore.getState().auth
const rootUser: AuthUser = {
  id: 1,
  username: 'root',
  role: ROLE.SUPER_ADMIN,
  permissions: { admin_permissions: {} },
}
const operatorUser: AuthUser = {
  id: 2,
  username: 'operator',
  role: ROLE.CHANNEL_OPERATOR,
  permissions: {
    admin_permissions: { channel: { read: true, operate: true } },
  },
}

const builtinStatus: FingerprintBankStatus = {
  source: 'builtin',
  built_at: '2026-11-19T05:26:09.347356+00:00',
  model_count: 75,
  bank_sha256: 'a'.repeat(64),
  detector_sha256: 'b'.repeat(64),
  directory_override: false,
}

const officialStatus: FingerprintBankStatus = {
  source: 'official',
  built_at: '2026-12-22T02:55:47Z',
  model_count: 80,
  bank_sha256: 'c'.repeat(64),
  detector_sha256: 'd'.repeat(64),
  directory_override: false,
}

const newerCheck: FingerprintBankCheck = {
  ...builtinStatus,
  up_to_date: false,
  added_models: 7,
  removed_models: 2,
  latest: officialStatus,
}

const activeTask: FingerprintBankUpdateTask = {
  task_id: 'task-1',
  status: 'running',
  active: true,
}

/** The console renders timestamps in the viewer's local time zone. */
function localStamp(iso: string): string {
  const date = new Date(iso)
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

let client: QueryClient

function renderPanel() {
  return renderPanelWithClient(
    new QueryClient({ defaultOptions: { queries: { retry: false } } })
  )
}

function renderPanelWithClient(queryClient: QueryClient) {
  client = queryClient
  return render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18next}>
        <FingerprintBankUpdate />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

it('keeps polling after a running task is re-read and stops once it finishes', async () => {
  getFingerprintBankStatus.mockResolvedValue(builtinStatus)
  getFingerprintBankUpdateTask
    .mockResolvedValueOnce(activeTask)
    .mockResolvedValueOnce(activeTask)
    .mockResolvedValue(summaryTask('succeeded', officialStatus))
  renderPanel()
  expect(
    await screen.findByRole('button', { name: 'Updating…' })
  ).toBeDisabled()
  // Two polls of the same running task: the first refresh must not stop the
  // interval for the next one.
  await waitFor(
    () =>
      expect(
        getFingerprintBankUpdateTask.mock.calls.length
      ).toBeGreaterThanOrEqual(3),
    { timeout: 8000 }
  )
  await waitFor(
    () =>
      expect(toast.success).toHaveBeenCalledWith(
        'Fingerprint reference bank updated'
      ),
    { timeout: 8000 }
  )
  const callsAfterFinish = getFingerprintBankUpdateTask.mock.calls.length
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 3200))
  })
  expect(getFingerprintBankUpdateTask.mock.calls.length).toBe(callsAfterFinish)
})

it('keeps polling while the same running task stays active across re-renders', async () => {
  getFingerprintBankStatus.mockResolvedValue(builtinStatus)
  let polls = 0
  getFingerprintBankUpdateTask.mockImplementation(() => {
    polls += 1
    if (polls <= 4) return Promise.resolve(activeTask)
    return Promise.resolve(summaryTask('succeeded', officialStatus))
  })
  renderPanel()
  expect(
    await screen.findByRole('button', { name: 'Updating…' })
  ).toBeDisabled()
  // The status query resolving forces a re-render while the same task id is
  // still active; the poll must keep running afterwards.
  await waitFor(() => expect(getFingerprintBankStatus).toHaveBeenCalled())
  await waitFor(
    () =>
      expect(
        getFingerprintBankUpdateTask.mock.calls.length
      ).toBeGreaterThanOrEqual(5),
    { timeout: 10000 }
  )
  await waitFor(() =>
    expect(toast.success).toHaveBeenCalledWith(
      'Fingerprint reference bank updated'
    )
  )
  const callsAfterFinish = getFingerprintBankUpdateTask.mock.calls.length
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 3200))
  })
  expect(getFingerprintBankUpdateTask.mock.calls.length).toBe(callsAfterFinish)
})

it('does not toast a failed task that finished before this page mounted but still shows its reason', async () => {
  getFingerprintBankStatus.mockResolvedValue(builtinStatus)
  getFingerprintBankUpdateTask.mockResolvedValue({
    task_id: 'task-old',
    status: 'failed',
    active: false,
    error: 'bundle.json returned HTTP 503',
  })
  const first = renderPanel()
  expect(
    await screen.findByText(
      'Failed to update the fingerprint reference bank: bundle.json returned HTTP 503'
    )
  ).toBeVisible()
  expect(toast.error).not.toHaveBeenCalled()
  expect(toast.success).not.toHaveBeenCalled()
  first.unmount()

  // A fresh page load reads the same finished task back: still no toast.
  renderPanelWithClient(
    new QueryClient({ defaultOptions: { queries: { retry: false } } })
  )
  expect(
    await screen.findByText(
      'Failed to update the fingerprint reference bank: bundle.json returned HTTP 503'
    )
  ).toBeVisible()
  expect(toast.error).not.toHaveBeenCalled()
  expect(toast.success).not.toHaveBeenCalled()
})

it('does not toast a succeeded task that finished before this page mounted', async () => {
  getFingerprintBankStatus.mockResolvedValue(officialStatus)
  getFingerprintBankUpdateTask.mockResolvedValue(
    summaryTask('succeeded', officialStatus)
  )
  renderPanel()
  expect(
    await screen.findByRole('button', { name: 'Reference bank: Official' })
  ).toBeEnabled()
  await waitFor(() => expect(getFingerprintBankUpdateTask).toHaveBeenCalled())
  expect(toast.success).not.toHaveBeenCalled()
  expect(
    screen.queryByText('Fingerprint reference bank updated')
  ).not.toBeInTheDocument()
})
it('shows the timeout text itself when the check times out', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  try {
    getFingerprintBankStatus.mockResolvedValue(builtinStatus)
    checkFingerprintBankUpdate.mockImplementation(
      () => new Promise<FingerprintBankCheck>(() => undefined)
    )
    renderPanel()
    const updateButton = await screen.findByRole('button', {
      name: 'Update fingerprint bank',
    })
    await waitFor(() => expect(updateButton).toBeEnabled())
    await userEvent.click(updateButton)
    act(() => {
      vi.advanceTimersByTime(15_000)
    })
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        'Checking for updates timed out after 15 seconds'
      )
    )
    expect(toast.error).toHaveBeenCalledTimes(1)
  } finally {
    vi.useRealTimers()
  }
})

function renderSnapshotSection() {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18next}>
        <ChannelFingerprintSection
          channelId={7}
          models={['gpt-4.1']}
          onMappingApplied={() => undefined}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

function snapshot(
  overrides: Partial<ChannelModelFingerprintSnapshot> = {}
): ChannelModelFingerprintSnapshot {
  return {
    model_name: 'gpt-4.1',
    effective_upstream_model: 'gpt-4.1',
    requested_match_percent: 88,
    top_matched_model: 'gpt-4.1',
    top_match_percent: 88,
    is_routed_mismatch: false,
    sampled_at: 1795000000,
    status: 'completed',
    error_code: '',
    fresh: true,
    revision: 'run-1',
    bank_sha256: 'a'.repeat(64),
    ...overrides,
  }
}

beforeEach(() => {
  window.sessionStorage.clear()
  useAuthStore.setState({ auth: { ...originalAuth, user: rootUser } })
  vi.resetAllMocks()
  vi.spyOn(toast, 'success').mockReturnValue('toast-id')
  vi.spyOn(toast, 'error').mockReturnValue('toast-id')
  getFingerprintBankStatus.mockResolvedValue(builtinStatus)
  getFingerprintBankUpdateTask.mockResolvedValue(null)
  getChannelOptions.mockResolvedValue({
    success: true,
    data: {
      items: [{ id: 7, name: 'channel-seven', models: ['gpt-4.1'] }],
      page: 1,
      page_size: 30,
      total: 1,
      has_more: false,
    },
  })
  getChannelFingerprintSnapshots.mockResolvedValue([snapshot()])
})

afterEach(() => {
  cleanup()
  client?.clear()
  window.sessionStorage.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

it('formats the bank build time and reports an outdated result only when both identities are known', () => {
  expect(fingerprintBankBuiltAt('2026-12-22T02:55:47Z', (key) => key)).toBe(
    localStamp('2026-12-22T02:55:47Z')
  )
  expect(fingerprintBankBuiltAt('', (key) => key)).toBe('Unknown')
  expect(fingerprintBankBuiltAt('not-a-date', (key) => key)).toBe('Unknown')
  expect(isFingerprintBankOutdated('a'.repeat(64), 'b'.repeat(64))).toBe(true)
  expect(isFingerprintBankOutdated('a'.repeat(64), 'a'.repeat(64))).toBe(false)
  expect(isFingerprintBankOutdated('', 'b'.repeat(64))).toBe(false)
  expect(isFingerprintBankOutdated('a'.repeat(64), null)).toBe(false)
})

it('puts the bank identity behind one header button and keeps every fact inside the popover', async () => {
  renderPanel()
  const bankButton = await screen.findByRole('button', {
    name: 'Reference bank: Built-in',
  })
  expect(bankButton).toBeEnabled()
  const update = screen.getByRole('button', { name: 'Update fingerprint bank' })
  expect(update).toBeEnabled()

  // The header shows the identity once; facts live only in the popover.
  expect(
    screen.queryByText(localStamp('2026-11-19T05:26:09.347356+00:00'))
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText(
      'Results are ranked against the reference bank active when they were scored.'
    )
  ).not.toBeInTheDocument()

  await userEvent.click(bankButton)
  const popover = await screen.findByText('Reference bank built')
  const layer = popover.closest('[data-slot="popover-content"]') as HTMLElement
  expect(layer).not.toBeNull()
  expect(within(layer).getByText('Built-in')).toBeVisible()
  expect(
    within(layer).getByText(localStamp('2026-11-19T05:26:09.347356+00:00'))
  ).toBeVisible()
  expect(within(layer).getByText('75')).toBeVisible()
  // Only the first 12 hex digits are shown; hovering the value reveals the full checksum.
  const shortChecksum = within(layer).getByText('a'.repeat(12))
  expect(shortChecksum).toHaveAttribute('title', 'a'.repeat(64))
  expect(within(layer).queryByText('a'.repeat(64))).not.toBeInTheDocument()
  expect(
    within(layer).getByRole('button', { name: 'Copy to clipboard' })
  ).toBeInTheDocument()
  expect(
    within(layer).getByText(
      'Results are ranked against the reference bank active when they were scored.'
    )
  ).toBeVisible()
  expect(
    within(layer).queryByRole('button', { name: 'Use built-in bank' })
  ).not.toBeInTheDocument()
})

it('shows the built-in source label for the built-in bank and hides the update button from a non-writing administrator', async () => {
  renderPanel()
  expect(
    await screen.findByRole('button', { name: 'Reference bank: Built-in' })
  ).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Update fingerprint bank' })
  ).toBeEnabled()

  cleanup()
  useAuthStore.setState({ auth: { ...originalAuth, user: operatorUser } })
  getFingerprintBankStatus.mockClear()
  renderPanel()
  expect(
    screen.queryByRole('button', { name: 'Update fingerprint bank' })
  ).not.toBeInTheDocument()
  expect(getFingerprintBankStatus).not.toHaveBeenCalled()
})

it('labels the official bank and closes the confirmation dialog as soon as the background update starts', async () => {
  getFingerprintBankStatus
    .mockResolvedValueOnce(builtinStatus)
    .mockResolvedValue(officialStatus)
  checkFingerprintBankUpdate.mockResolvedValue(newerCheck)
  startFingerprintBankUpdate.mockResolvedValue({ ...activeTask, created: true })
  getFingerprintBankUpdateTask
    .mockResolvedValueOnce(null)
    .mockResolvedValueOnce(activeTask)
    .mockResolvedValue(summaryTask('succeeded', officialStatus))
  renderPanel()

  expect(
    await screen.findByRole('button', { name: 'Reference bank: Built-in' })
  ).toBeEnabled()
  await userEvent.click(
    screen.getByRole('button', { name: 'Update fingerprint bank' })
  )
  const dialog = await screen.findByRole('alertdialog')
  expect(
    within(dialog).getByText(localStamp('2026-11-19T05:26:09.347356+00:00'))
  ).toBeVisible()
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Update fingerprint bank' })
  )
  // The dialog closes immediately, the button shows the running state, and the
  // request only queued the update.
  await waitFor(() =>
    expect(startFingerprintBankUpdate).toHaveBeenCalledExactlyOnceWith(
      'd'.repeat(64)
    )
  )
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(screen.getByRole('button', { name: 'Updating…' })).toBeDisabled()
})

it('polls while the running task stays active, then stops and reports success with the refreshed bank', async () => {
  await pollRunningTaskCase()
})

async function pollRunningTaskCase() {
  const statuses = [builtinStatus, officialStatus]
  getFingerprintBankStatus.mockImplementation(() =>
    Promise.resolve(statuses.length > 1 ? statuses.shift() : officialStatus)
  )
  checkFingerprintBankUpdate.mockResolvedValue(newerCheck)
  startFingerprintBankUpdate.mockResolvedValue({ ...activeTask, created: true })
  let polls = 0
  getFingerprintBankUpdateTask.mockImplementation(() => {
    polls += 1
    // The initial load finds no task; the refetch after the mutation finds the
    // queued task running; later polls find it finished.
    if (polls === 1) return Promise.resolve(null)
    if (polls <= 3) return Promise.resolve(activeTask)
    return Promise.resolve(summaryTask('succeeded', officialStatus))
  })
  const { container } = renderPanel()
  container.setAttribute('data-testid', 'poll-case')
  const updateButton = await screen.findByRole('button', {
    name: 'Update fingerprint bank',
  })
  await waitFor(() => expect(updateButton).toBeEnabled())
  await userEvent.click(updateButton)
  const dialog = await screen.findByRole('alertdialog')
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Update fingerprint bank' })
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Updating…' })).toBeDisabled()
  )
  await waitFor(
    () =>
      expect(
        getFingerprintBankUpdateTask.mock.calls.length
      ).toBeGreaterThanOrEqual(4),
    { timeout: 5000 }
  )
  await waitFor(() =>
    expect(toast.success).toHaveBeenCalledWith(
      'Fingerprint reference bank updated'
    )
  )
  expect(
    await screen.findByRole('button', { name: 'Reference bank: Official' })
  ).toBeEnabled()
  // After the terminal state the poll stops.
  const callsAfterFinish = getFingerprintBankUpdateTask.mock.calls.length
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 3500))
  })
  expect(getFingerprintBankUpdateTask.mock.calls.length).toBe(callsAfterFinish)
}

it('reports a failed update with its real reason and lets the operator retry', async () => {
  checkFingerprintBankUpdate.mockResolvedValue(newerCheck)
  startFingerprintBankUpdate.mockResolvedValue({ ...activeTask, created: true })
  let polls = 0
  getFingerprintBankUpdateTask.mockImplementation(() => {
    polls += 1
    if (polls <= 2) return Promise.resolve(activeTask)
    return Promise.resolve({
      task_id: 'task-1',
      status: 'failed',
      active: false,
      error: 'bundle.json returned HTTP 503',
    })
  })
  const { container } = renderPanel()
  const updateButton = await screen.findByRole('button', {
    name: 'Update fingerprint bank',
  })
  await waitFor(() => expect(updateButton).toBeEnabled())
  await userEvent.click(updateButton)
  const dialog = await screen.findByRole('alertdialog')
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Update fingerprint bank' })
  )
  // The failed task the page reads back (the poll that finds it failed) is
  // reported with its real reason.
  await waitFor(
    () =>
      expect(toast.error).toHaveBeenCalledWith(
        'Failed to update the fingerprint reference bank: bundle.json returned HTTP 503'
      ),
    { timeout: 6000 }
  )
  expect(
    screen.getByText(
      'Failed to update the fingerprint reference bank: bundle.json returned HTTP 503'
    )
  ).toBeVisible()
  const retry = screen.getByRole('button', { name: 'Update fingerprint bank' })
  expect(retry).toBeEnabled()
  void container
})

it('shows the running state and disables the controls while a task already runs on load', async () => {
  getFingerprintBankStatus.mockResolvedValue(officialStatus)
  getFingerprintBankUpdateTask.mockResolvedValue(activeTask)
  renderPanel()

  expect(
    await screen.findByRole('button', { name: 'Updating…' })
  ).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Reference bank: Official' })
  ).toBeEnabled()
  expect(checkFingerprintBankUpdate).not.toHaveBeenCalled()
})

it('shows a checking state and reports a timeout reason when checking takes over 15 seconds', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  try {
    getFingerprintBankStatus.mockResolvedValue(builtinStatus)
    let settle: ((value: FingerprintBankCheck) => void) | null = null
    checkFingerprintBankUpdate.mockImplementation(
      () =>
        new Promise<FingerprintBankCheck>((resolve) => {
          settle = resolve
        })
    )
    renderPanel()
    const updateButton = await screen.findByRole('button', {
      name: 'Update fingerprint bank',
    })
    await waitFor(() => expect(updateButton).toBeEnabled())
    await userEvent.click(updateButton)
    expect(
      screen.getByRole('button', { name: 'Checking for updates…' })
    ).toBeDisabled()
    // The check settles after the 15 second budget: its reason is reported and
    // the button is usable again.
    act(() => {
      vi.advanceTimersByTime(15_000)
    })
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(
        'Checking for updates timed out after 15 seconds'
      )
    )
    expect(
      screen.getByRole('button', { name: 'Update fingerprint bank' })
    ).toBeEnabled()
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    // A late response must not open the confirmation after the timeout.
    act(() => {
      settle?.(newerCheck)
    })
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  } finally {
    vi.useRealTimers()
  }
})

it('reports an already up-to-date bank without showing a confirmation dialog', async () => {
  getFingerprintBankStatus.mockResolvedValue(officialStatus)
  checkFingerprintBankUpdate.mockResolvedValue({
    ...officialStatus,
    up_to_date: true,
    added_models: 0,
    removed_models: 0,
    latest: officialStatus,
  })
  renderPanel()
  await userEvent.click(
    await screen.findByRole('button', { name: 'Update fingerprint bank' })
  )
  await waitFor(() =>
    expect(checkFingerprintBankUpdate).toHaveBeenCalledTimes(1)
  )
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(startFingerprintBankUpdate).not.toHaveBeenCalled()
  expect(toast.success).toHaveBeenCalledWith(
    'The fingerprint reference bank is already up to date'
  )
})

it('disables the update button and explains the reason when FINGERPRINT_DATA_DIR is set', async () => {
  const reason =
    'FINGERPRINT_DATA_DIR is set, so the reference bank is read from that directory'
  getFingerprintBankStatus.mockResolvedValue({
    ...officialStatus,
    source: 'directory',
    directory_override: true,
    disabled_reason: reason,
  })
  renderPanel()
  const bankButton = await screen.findByRole('button', {
    name: 'Reference bank: Directory',
  })
  expect(bankButton).toBeEnabled()
  const update = screen.getByRole('button', { name: 'Update fingerprint bank' })
  expect(update).toBeDisabled()
  const visibleReason = screen.getByText(reason)
  expect(visibleReason).toBeVisible()
  // The reason is a real visible line tied to the button, not hover-only text.
  expect(visibleReason).toHaveAttribute('id')
  expect(update).toHaveAttribute(
    'aria-describedby',
    visibleReason.getAttribute('id')
  )
  expect(checkFingerprintBankUpdate).not.toHaveBeenCalled()
})

it('restores the built-in bank from the popover on confirmation and reports a failed check', async () => {
  getFingerprintBankStatus
    .mockResolvedValueOnce(officialStatus)
    .mockResolvedValue(builtinStatus)
  resetFingerprintBank.mockResolvedValue(builtinStatus)
  renderPanel()
  await userEvent.click(
    await screen.findByRole('button', { name: 'Reference bank: Official' })
  )
  await userEvent.click(
    await screen.findByRole('button', { name: 'Use built-in bank' })
  )
  const dialog = await screen.findByRole('alertdialog')
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Use built-in bank' })
  )
  await waitFor(() => expect(resetFingerprintBank).toHaveBeenCalledTimes(1))
  expect(
    await screen.findByRole('button', { name: 'Reference bank: Built-in' })
  ).toBeEnabled()
  expect(toast.success).toHaveBeenCalledWith(
    'Restored the built-in fingerprint reference bank'
  )

  checkFingerprintBankUpdate.mockRejectedValue(
    new Error('Official feed unavailable')
  )
  await userEvent.click(
    screen.getByRole('button', { name: 'Update fingerprint bank' })
  )
  await waitFor(() =>
    expect(toast.error).toHaveBeenCalledWith('Official feed unavailable')
  )
})

it('marks only a recorded snapshot scored against another bank as an older bank', async () => {
  getFingerprintBankStatus.mockResolvedValue(officialStatus)
  getChannelFingerprintSnapshots.mockResolvedValue([
    snapshot({ bank_sha256: 'a'.repeat(64) }),
  ])
  renderSnapshotSection()
  expect(await screen.findByText('Older bank')).toBeVisible()
  expect(
    screen.getByText(
      `Reference bank: Official · ${localStamp('2026-12-22T02:55:47Z')} · 80 models`
    )
  ).toBeVisible()

  cleanup()
  getChannelFingerprintSnapshots.mockResolvedValue([
    snapshot({ bank_sha256: '' }),
  ])
  renderSnapshotSection()
  expect(await screen.findByText('gpt-4.1')).toBeVisible()
  expect(screen.queryByText('Older bank')).not.toBeInTheDocument()
})

it('shows the bank controls in the fingerprint page actions', async () => {
  render(
    <QueryClientProvider
      client={
        (client = new QueryClient({
          defaultOptions: { queries: { retry: false } },
        }))
      }
    >
      <I18nextProvider i18n={i18next}>
        <ChannelFingerprint />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Update fingerprint bank' })
    ).toBeEnabled()
  )
  expect(
    screen.getByRole('button', { name: 'Reference bank: Built-in' })
  ).toBeVisible()
  expect(getFingerprintBankStatus).toHaveBeenCalled()
})

/** A finished task row as the status endpoint reports it. */
function summaryTask(
  status: 'succeeded' | 'failed',
  bankStatus?: FingerprintBankStatus
): FingerprintBankUpdateTask {
  return {
    task_id: 'task-1',
    status,
    active: false,
    ...(status === 'failed' ? { error: 'bundle.json returned HTTP 503' } : {}),
    ...(bankStatus ? { bank_status: bankStatus } : {}),
  }
}
