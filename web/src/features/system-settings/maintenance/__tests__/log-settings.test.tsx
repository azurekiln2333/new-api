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
  focusManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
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
import { createInstance } from 'i18next'
import { Profiler, useMemo, useState, type ComponentProps } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'
import { api, type ApiRequestConfig } from '@/lib/api'
import { formatTimestampToDate } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsPageProvider } from '../../components/settings-page-context'
import type {
  UsageStatisticsVerificationResult,
  UsageStatisticsVerificationTask,
} from '../../types'
import { HistoryLogCleanup } from '../history-log-cleanup'
import { LogSettingsSection } from '../log-settings-section'

type LogSettingsDefaults = ComponentProps<
  typeof LogSettingsSection
>['defaultValues']

function Fixture(props: {
  defaultValues?: Partial<LogSettingsDefaults>
  sections?: ComponentProps<typeof LogSettingsSection>['sections']
}) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const defaultValues = useMemo(
    () => ({
      LogConsumeEnabled: true,
      'log_setting.user_export_enabled': true,
      'log_setting.max_range_days': 30,
      'log_setting.retention_days': 0,
      'log_setting.usage_event_retention_days': 0,
      'log_setting.usage_event_cleanup_batch': 500,
      'log_setting.request_content_retention_days': 0,
      'log_setting.request_content_enabled': true,
      'log_setting.request_content_max_bytes': 262144,
      'log_setting.request_content_capacity_bytes': 0,
      'log_setting.total_capacity_bytes': 0,
      'log_setting.record_ip_enabled': true,
      'system_task_setting.retention_days': 30,
      ...props.defaultValues,
    }),
    [props.defaultValues]
  )
  return (
    <>
      <div ref={setContainer} />
      <SettingsPageProvider actionsContainer={container}>
        <LogSettingsSection
          defaultValues={defaultValues}
          sections={props.sections}
        />
      </SettingsPageProvider>
    </>
  )
}

const clients: QueryClient[] = []
const rootUser = { id: 1, username: 'root', role: ROLE.SUPER_ADMIN }
const verificationResult: UsageStatisticsVerificationResult = {
  source_kind: 'relational',
  observed_at: 1806451200,
  target_timestamp: null,
  min_timestamp: 1806278400,
  max_timestamp: 1806364800,
  total: 40,
  checked: 40,
  verified: 40,
  blocked: 0,
  progress: 100,
  scan_complete: true,
  snapshot_verified: true,
  source_changed: false,
  cleanup_supported: true,
  activation_installed: true,
  reason_code: 'verified',
  full_history_coverage: 'unknown',
}
const verificationTask: UsageStatisticsVerificationTask = {
  id: 11,
  task_id: 'verify_11',
  type: 'usage_statistics_verify',
  status: 'succeeded',
  payload: {},
  state: verificationResult,
  result: verificationResult,
  created_at: 1806451200,
  updated_at: 1806451201,
}
const runningVerificationTask: UsageStatisticsVerificationTask = {
  ...verificationTask,
  status: 'running',
  result: undefined,
  state: {
    ...verificationResult,
    checked: 10,
    verified: 8,
    blocked: 2,
    progress: 25,
  },
}

function isVerificationTaskRequest(
  url: string,
  config?: ApiRequestConfig
): boolean {
  const params = config?.params
  return (
    url === '/api/system-task/current' &&
    typeof params === 'object' &&
    params !== null &&
    'type' in params &&
    params.type === 'usage_statistics_verify'
  )
}

function renderHistory(onRender?: () => void) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const view = render(
    <QueryClientProvider client={client}>
      <Profiler id='history-log-cleanup' onRender={() => onRender?.()}>
        <HistoryLogCleanup />
      </Profiler>
    </QueryClientProvider>
  )
  return { ...view, client }
}

async function renderSettings(defaultValues?: Partial<LogSettingsDefaults>) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <Fixture defaultValues={defaultValues} />
    </QueryClientProvider>
  )
  return screen.findByRole('spinbutton', {
    name: 'Longest log time range (days)',
  })
}

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  focusManager.setFocused(undefined)
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

beforeEach(() => {
  useAuthStore.getState().auth.reset()
  useAuthStore.getState().auth.setUser(rootUser)
  vi.spyOn(api, 'delete').mockResolvedValue({ data: { success: true } })
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true } })
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/performance/logs'
          ? { enabled: true, log_dir: '/var/log/new-api', file_count: 3 }
          : null,
    },
  }))
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

test('the storage retention grid top-aligns its rows so a long description never misaligns a neighbor input', async () => {
  await renderSettings()
  const retention = screen.getByRole('group', { name: 'Storage retention' })
  const usageLogRetention = within(retention).getByRole('spinbutton', {
    name: 'Usage log retention (days)',
  })
  const grid = usageLogRetention.closest('[data-settings-form-span="full"]')
  expect(grid).not.toBeNull()
  expect(grid).toHaveClass('items-start')
  expect(grid).toHaveClass('lg:grid-cols-2')
  // A neighbor with a long description shares the grid and must not stretch
  // the row: top alignment keeps every input on the same baseline.
  expect(
    within(retention).getByRole('spinbutton', {
      name: 'Usage event detail retention (days)',
    })
  ).toBeVisible()
  expect(
    within(retention).getByText(
      /Usage events older than this are rolled into hourly totals/
    )
  ).toBeVisible()
})

test('the page shows the log modules in order, each with its own controls', async () => {
  await renderSettings()

  expect(
    screen.getAllByRole('heading', { level: 4 }).map((h) => h.textContent)
  ).toEqual([
    'Log recording',
    'IP recording',
    'Log search and export',
    'Storage retention',
    'System task records',
    'Clean history logs',
    'Server Log Management',
  ])
  const recording = screen.getByRole('group', { name: 'Log recording' })
  expect(within(recording).getAllByRole('switch')).toHaveLength(1)
  expect(
    within(recording).getByRole('switch', { name: 'Record quota usage' })
  ).toBeVisible()
  const search = screen.getByRole('group', { name: 'Log search and export' })
  expect(
    within(search).getByRole('switch', { name: 'Allow users to export logs' })
  ).toBeVisible()
  expect(
    within(search).getByRole('spinbutton', {
      name: 'Longest log time range (days)',
    })
  ).toBeVisible()
  const tasks = screen.getByRole('group', { name: 'System task records' })
  expect(
    within(tasks).getByRole('spinbutton', {
      name: 'Keep finished tasks for (days)',
    })
  ).toHaveValue(30)
  const cleanup = screen.getByRole('group', { name: 'Clean history logs' })
  expect(
    within(cleanup).getByRole('button', { name: 'Clean logs' })
  ).toBeVisible()
  const server = screen.getByRole('group', { name: 'Server Log Management' })
  expect(
    await within(server).findByRole('button', { name: 'Clean Up Log Files' })
  ).toBeVisible()
})

test('the IP-only section saves only the IP policy after other edited sections are hidden', async () => {
  const user = userEvent.setup()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const view = render(
    <QueryClientProvider client={client}>
      <Fixture />
    </QueryClientProvider>
  )
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Usage log retention (days)' }),
    { target: { value: '14' } }
  )

  view.rerender(
    <QueryClientProvider client={client}>
      <Fixture sections={['ip-recording']} />
    </QueryClientProvider>
  )
  expect(
    screen.queryByRole('spinbutton', { name: 'Usage log retention (days)' })
  ).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('switch', { name: 'Record client IP address' })
  )
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))

  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
    options: [{ key: 'log_setting.record_ip_enabled', value: false }],
  })
})

test('confirming a history cleanup starts the task and shows its progress in that module', async () => {
  const user = userEvent.setup()
  vi.mocked(api.post).mockResolvedValue({
    data: {
      success: true,
      data: {
        task_id: 'systask_1',
        status: 'running',
        state: { total: 40, processed: 10, progress: 25, remaining: 30 },
      },
    },
  })
  await renderSettings()
  const cleanup = screen.getByRole('group', { name: 'Clean history logs' })

  await user.click(within(cleanup).getByRole('button', { name: 'Clean logs' }))
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Delete logs',
    })
  )

  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/system-task/log-cleanup',
      null,
      {
        params: { target_timestamp: expect.any(Number) },
        signal: expect.any(AbortSignal),
      }
    )
  )
  expect(
    await within(cleanup).findByText('10 of 40 log entries processed.')
  ).toBeVisible()
  expect(
    within(cleanup).getByRole('button', { name: 'Cleaning...' })
  ).toBeDisabled()
})

test('maintenance observers stop off-screen or hidden and do not overlap a slow cleanup read', async () => {
  vi.useFakeTimers()
  let notify: IntersectionObserverCallback = () => {}
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(callback: IntersectionObserverCallback) {
        notify = callback
      }
      observe() {}
      disconnect() {}
    }
  )
  type CleanupResponse = {
    data: { success: boolean; data: { task_id: string; status: string } }
  }
  let resolveCleanup!: (value: CleanupResponse) => void
  const pendingCleanup = new Promise<CleanupResponse>((resolve) => {
    resolveCleanup = resolve
  })
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (isVerificationTaskRequest(url, config)) {
      return { data: { success: true, data: runningVerificationTask } }
    }
    if (url === '/api/system-task/current') {
      return {
        data: {
          success: true,
          data: { task_id: 'cleanup_1', status: 'running' },
        },
      }
    }
    if (url === '/api/system-task/cleanup_1') return pendingCleanup
    if (url === '/api/system-task/verify_11') {
      return { data: { success: true, data: runningVerificationTask } }
    }
    return { data: { success: true, data: null } }
  })
  const view = renderHistory()
  const intersect = (isIntersecting: boolean) =>
    act(() =>
      notify(
        [{ isIntersecting } as IntersectionObserverEntry],
        {} as IntersectionObserver
      )
    )
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(api.get).not.toHaveBeenCalled()
  intersect(true)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1)
  })
  expect(screen.getByText('Verification in progress')).toBeVisible()
  const reads = (url: string) =>
    vi.mocked(api.get).mock.calls.filter(([path]) => path === url).length
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15_000)
  })
  expect(reads('/api/system-task/verify_11')).toBe(2)
  expect(reads('/api/system-task/cleanup_1')).toBe(1)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(reads('/api/system-task/cleanup_1')).toBe(1)
  intersect(false)
  const verificationReads = reads('/api/system-task/verify_11')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(reads('/api/system-task/verify_11')).toBe(verificationReads)
  act(() => focusManager.setFocused(false))
  intersect(true)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(reads('/api/system-task/verify_11')).toBe(verificationReads)
  expect(reads('/api/system-task/cleanup_1')).toBe(1)
  view.unmount()
  resolveCleanup({
    data: {
      success: true,
      data: { task_id: 'cleanup_1', status: 'succeeded' },
    },
  })
  await pendingCleanup
})

test('retained verification is explicit and never starts cleanup automatically', async () => {
  const user = userEvent.setup()
  vi.mocked(api.post).mockResolvedValue({
    data: { success: true, data: runningVerificationTask },
  })
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/system-task/verify_11' ? verificationTask : null,
    },
  }))
  renderHistory()
  const check = screen.getByRole('button', { name: 'Check retained logs' })
  await waitFor(() => expect(check).toBeEnabled())
  expect(screen.getByRole('status')).toHaveTextContent('Not checked')
  expect(api.post).not.toHaveBeenCalled()

  await user.click(check)
  expect(api.post).toHaveBeenCalledWith(
    '/api/system/tasks/usage-statistics-verify',
    null,
    { params: undefined, signal: expect.any(AbortSignal) }
  )
  expect(await screen.findByText('Captured log set verified')).toBeVisible()
  const verification = screen.getByRole('region', {
    name: 'Retained log verification',
  })
  expect(
    within(verification).getByText(
      formatTimestampToDate(verificationResult.observed_at)
    )
  ).toBeVisible()
  expect(
    within(verification).getByText(
      `${formatTimestampToDate(1806278400)} to ${formatTimestampToDate(1806364800)}`
    )
  ).toBeVisible()
  expect(
    within(verification).getByText('All retained numeric logs')
  ).toBeVisible()
  expect(
    within(verification).getByText('Verified logs').nextElementSibling
  ).toHaveTextContent('40')
  expect(
    within(verification).getByText('Blocked logs').nextElementSibling
  ).toHaveTextContent('0')
  expect(
    within(verification).getByText(
      'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.'
    )
  ).toBeVisible()
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(api.delete).not.toHaveBeenCalled()
})

test('a real task observer resumes the exact pending task, defers success and stops polling when finished', async () => {
  let finishPoll: (value: {
    data: { success: boolean; data: UsageStatisticsVerificationTask }
  }) => void = () => undefined
  const pendingPoll = new Promise<{
    data: { success: boolean; data: UsageStatisticsVerificationTask }
  }>((resolve) => {
    finishPoll = resolve
  })
  let detailReads = 0
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (isVerificationTaskRequest(url, config)) {
      return { data: { success: true, data: runningVerificationTask } }
    }
    if (url === '/api/system-task/verify_11') {
      detailReads += 1
      if (detailReads === 1) return pendingPoll
      return { data: { success: true, data: verificationTask } }
    }
    return { data: { success: true, data: null } }
  })
  vi.useFakeTimers()
  renderHistory()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1)
  })
  expect(screen.getByText('Verification in progress')).toBeVisible()
  expect(detailReads).toBe(1)
  expect(
    screen.getByRole('button', { name: 'Check retained logs' })
  ).toBeDisabled()
  expect(
    screen.queryByText('Captured log set verified')
  ).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalled()
  await act(async () => {
    finishPoll({ data: { success: true, data: runningVerificationTask } })
    await pendingPoll
    await vi.advanceTimersByTimeAsync(1)
  })
  expect(
    screen.getByRole('progressbar', {
      name: 'Retained log verification progress',
    })
  ).toHaveAttribute('aria-valuenow', '25')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15_000)
    await vi.advanceTimersByTimeAsync(1)
  })
  expect(screen.getByText('Captured log set verified')).toBeVisible()
  expect(api.get).toHaveBeenCalledWith('/api/system-task/verify_11', {
    signal: expect.any(AbortSignal),
  })
  expect(detailReads).toBe(2)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(detailReads).toBe(2)
  expect(api.post).not.toHaveBeenCalled()
  expect(api.delete).not.toHaveBeenCalled()
})

test.each([
  {
    label: 'failed task with a stale successful result',
    task: { ...verificationTask, status: 'failed' as const },
  },
  {
    label: 'unfinished task with a stale successful result',
    task: { ...verificationTask, status: 'running' as const },
  },
  {
    label: 'changed source',
    task: {
      ...verificationTask,
      result: {
        ...verificationResult,
        source_changed: true,
        reason_code: 'source_changed',
      },
    },
  },
  {
    label: 'incomplete scan',
    task: {
      ...verificationTask,
      result: { ...verificationResult, scan_complete: false },
    },
  },
  {
    label: 'missing activation',
    task: {
      ...verificationTask,
      result: {
        ...verificationResult,
        activation_installed: false,
        reason_code: 'lineage_not_installed',
      },
    },
  },
  {
    label: 'blocked rows',
    task: {
      ...verificationTask,
      result: {
        ...verificationResult,
        verified: 39,
        blocked: 1,
        reason_code: 'row_proof_blocked',
      },
    },
  },
  {
    label: 'unsupported ClickHouse cleanup',
    task: {
      ...verificationTask,
      result: {
        ...verificationResult,
        source_kind: 'clickhouse' as const,
        cleanup_supported: false,
        reason_code: 'clickhouse_cleanup_unsupported',
      },
    },
  },
  {
    label: 'evidence read failure',
    task: {
      ...verificationTask,
      status: 'failed' as const,
      result: {
        ...verificationResult,
        snapshot_verified: false,
        reason_code: 'query_failed',
      },
    },
    reason: 'The check could not read the required evidence. Run a new check.',
  },
  {
    label: 'cancelled scan',
    task: {
      ...verificationTask,
      status: 'failed' as const,
      result: {
        ...verificationResult,
        snapshot_verified: false,
        reason_code: 'cancelled',
      },
    },
    reason: 'Verification was cancelled before it could be confirmed.',
  },
  {
    label: 'invalid cutoff',
    task: {
      ...verificationTask,
      status: 'failed' as const,
      result: {
        ...verificationResult,
        snapshot_verified: false,
        reason_code: 'invalid_target_timestamp',
      },
    },
    reason: 'The verification cutoff is invalid. Start a new check.',
  },
  {
    label: 'unsaved progress',
    task: {
      ...verificationTask,
      status: 'failed' as const,
      result: {
        ...verificationResult,
        snapshot_verified: false,
        reason_code: 'state_update_failed',
      },
    },
    reason: 'Verification progress could not be saved. Run a new check.',
  },
  {
    label: 'unknown future reason',
    task: {
      ...verificationTask,
      result: { ...verificationResult, reason_code: 'future_private_value' },
    },
    reason:
      'Verification was not completed or could not be confirmed. Run a new check.',
  },
])(
  '$label is never shown as verified and never starts cleanup',
  async ({ task, reason }) => {
    vi.mocked(api.get).mockImplementation(async (url, config) => ({
      data: {
        success: true,
        data:
          isVerificationTaskRequest(url, config) ||
          url === '/api/system-task/verify_11'
            ? task
            : null,
      },
    }))
    renderHistory()
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith('/api/system-task/verify_11', {
        signal: expect.any(AbortSignal),
      })
    )
    await waitFor(() =>
      expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
    )
    expect(
      screen.queryByText('Captured log set verified')
    ).not.toBeInTheDocument()
    expect(screen.queryByText('future_private_value')).not.toBeInTheDocument()
    if (reason) expect(await screen.findByText(reason)).toBeVisible()
    expect(api.post).not.toHaveBeenCalled()
    expect(api.delete).not.toHaveBeenCalled()
  }
)

test('a failed task read hides cached success and Retry only rereads the exact task', async () => {
  const user = userEvent.setup()
  let fail = false
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (isVerificationTaskRequest(url, config)) {
      return { data: { success: true, data: verificationTask } }
    }
    if (url === '/api/system-task/verify_11') {
      if (fail) {
        return {
          data: { success: false, message: 'Verification read unavailable' },
        }
      }
      return { data: { success: true, data: verificationTask } }
    }
    return { data: { success: true, data: null } }
  })
  const { client } = renderHistory()
  expect(await screen.findByText('Captured log set verified')).toBeVisible()
  fail = true
  await act(async () => {
    await client.invalidateQueries({
      queryKey: [
        'usage-statistics-verification',
        rootUser.id,
        undefined,
        rootUser.role,
        'verify_11',
      ],
      exact: true,
    })
  })
  expect(
    await screen.findByText('Failed to load verification task')
  ).toBeVisible()
  expect(
    screen.queryByText('Captured log set verified')
  ).not.toBeInTheDocument()
  fail = false
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Captured log set verified')).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
  expect(api.delete).not.toHaveBeenCalled()
})

test('a completed verification keeps its exact task after current discovery returns no active task', async () => {
  let current: UsageStatisticsVerificationTask | null = runningVerificationTask
  let completed = verificationTask
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (isVerificationTaskRequest(url, config)) {
      return { data: { success: true, data: current } }
    }
    return {
      data: {
        success: true,
        data: url === '/api/system-task/verify_11' ? completed : null,
      },
    }
  })
  const { client } = renderHistory()
  expect(await screen.findByText('Captured log set verified')).toBeVisible()

  current = null
  await act(async () => {
    await client.invalidateQueries({
      queryKey: [
        'usage-statistics-verification',
        rootUser.id,
        undefined,
        rootUser.role,
        'current',
      ],
      exact: true,
    })
  })
  expect(await screen.findByText('Captured log set verified')).toBeVisible()

  completed = {
    ...verificationTask,
    result: {
      ...verificationResult,
      snapshot_verified: false,
      source_changed: true,
      reason_code: 'source_changed',
    },
  }
  await act(async () => {
    await client.invalidateQueries({
      queryKey: [
        'usage-statistics-verification',
        rootUser.id,
        undefined,
        rootUser.role,
        'verify_11',
      ],
      exact: true,
    })
  })
  expect(
    await screen.findByText(
      'The retained log set changed during the check. Run a new check.'
    )
  ).toBeVisible()
  expect(
    screen.queryByText('Captured log set verified')
  ).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalled()
  expect(api.delete).not.toHaveBeenCalled()
})

test('a cached successful result is withheld while the mounted task read is deferred', async () => {
  let reads = 0
  let finishRead: (value: {
    data: { success: boolean; data: UsageStatisticsVerificationTask }
  }) => void = () => undefined
  const pendingRead = new Promise<{
    data: { success: boolean; data: UsageStatisticsVerificationTask }
  }>((resolve) => {
    finishRead = resolve
  })
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (isVerificationTaskRequest(url, config)) {
      return { data: { success: true, data: verificationTask } }
    }
    if (url === '/api/system-task/verify_11') {
      reads += 1
      if (reads > 1) return pendingRead
      return { data: { success: true, data: verificationTask } }
    }
    return { data: { success: true, data: null } }
  })
  const { client } = renderHistory()
  expect(await screen.findByText('Captured log set verified')).toBeVisible()
  await act(async () => {
    void client.invalidateQueries({
      queryKey: [
        'usage-statistics-verification',
        rootUser.id,
        undefined,
        rootUser.role,
        'verify_11',
      ],
      exact: true,
    })
  })
  await waitFor(() => expect(reads).toBe(2))
  await waitFor(() =>
    expect(
      screen.queryByText('Captured log set verified')
    ).not.toBeInTheDocument()
  )
  expect(screen.getByText('Loading...')).toBeVisible()
  await act(async () => {
    finishRead({
      data: {
        success: true,
        data: {
          ...verificationTask,
          result: {
            ...verificationResult,
            source_changed: true,
            snapshot_verified: false,
            reason_code: 'source_changed',
          },
        },
      },
    })
    await pendingRead
  })
  expect(
    await screen.findByText(
      'The retained log set changed during the check. Run a new check.'
    )
  ).toBeVisible()
  expect(
    screen.queryByText('Captured log set verified')
  ).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalled()
  expect(api.delete).not.toHaveBeenCalled()
})

test('an uncertain start can retry task discovery without repeating the start or deleting logs', async () => {
  const user = userEvent.setup()
  let discovered = false
  vi.mocked(api.post).mockRejectedValue(new Error('connection lost'))
  vi.mocked(api.get).mockImplementation(async (url, config) => ({
    data: {
      success: true,
      data:
        discovered &&
        (isVerificationTaskRequest(url, config) ||
          url === '/api/system-task/verify_11')
          ? verificationTask
          : null,
    },
  }))
  renderHistory()
  const check = screen.getByRole('button', { name: 'Check retained logs' })
  await waitFor(() => expect(check).toBeEnabled())
  await user.click(check)
  expect(await screen.findByText('Failed to start verification')).toBeVisible()
  expect(check).toBeDisabled()
  discovered = true
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Captured log set verified')).toBeVisible()
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(api.delete).not.toHaveBeenCalled()
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
})

test('an uncertain start stays unconfirmed when discovery finds no active task', async () => {
  const user = userEvent.setup()
  vi.mocked(api.post).mockRejectedValue(new Error('connection lost'))
  renderHistory()
  const check = screen.getByRole('button', { name: 'Check retained logs' })
  await waitFor(() => expect(check).toBeEnabled())
  await user.click(check)
  expect(await screen.findByText('Failed to start verification')).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() =>
    expect(
      vi
        .mocked(api.get)
        .mock.calls.filter(([url, config]) =>
          isVerificationTaskRequest(url, config)
        )
    ).toHaveLength(2)
  )
  expect(screen.getByText('Failed to start verification')).toBeVisible()
  expect(screen.getByRole('status')).toHaveTextContent(
    'Retained log verification not confirmed'
  )
  expect(check).toBeDisabled()
  expect(
    screen.queryByText('Captured log set verified')
  ).not.toBeInTheDocument()
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(api.delete).not.toHaveBeenCalled()
})

test.each([
  { label: 'empty retained store', total: 0, cutoff: null },
  { label: 'exclusive cleanup cutoff', total: 40, cutoff: 1806451200 },
])(
  '$label is displayed without fabricating history or deleting logs',
  async ({ total, cutoff }) => {
    const result: UsageStatisticsVerificationResult = {
      ...verificationResult,
      total,
      checked: total,
      verified: total,
      target_timestamp: cutoff,
      min_timestamp: total === 0 ? null : verificationResult.min_timestamp,
      max_timestamp: total === 0 ? null : verificationResult.max_timestamp,
    }
    vi.mocked(api.get).mockImplementation(async (url, config) => ({
      data: {
        success: true,
        data:
          isVerificationTaskRequest(url, config) ||
          url === '/api/system-task/verify_11'
            ? { ...verificationTask, state: result, result }
            : null,
      },
    }))
    renderHistory()
    expect(await screen.findByText('Captured log set verified')).toBeVisible()
    if (cutoff == null) {
      expect(screen.getByText('No retained log time range')).toBeVisible()
      expect(screen.getByText('All retained numeric logs')).toBeVisible()
    } else {
      expect(
        screen.getByText(
          `Logs before ${formatTimestampToDate(cutoff)} (exclusive)`
        )
      ).toBeVisible()
    }
    expect(api.post).not.toHaveBeenCalled()
    expect(api.delete).not.toHaveBeenCalled()
  }
)

test.each(['unmount', 'demotion', 'account switch'] as const)(
  '%s aborts the real task observer and discards a late verified response',
  async (change) => {
    let finishPoll: (value: {
      data: { success: boolean; data: UsageStatisticsVerificationTask }
    }) => void = () => undefined
    const pendingPoll = new Promise<{
      data: { success: boolean; data: UsageStatisticsVerificationTask }
    }>((resolve) => {
      finishPoll = resolve
    })
    let pollSignal: AbortSignal | undefined
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (isVerificationTaskRequest(url, config)) {
        const data =
          useAuthStore.getState().auth.user?.id === rootUser.id
            ? runningVerificationTask
            : null
        return { data: { success: true, data } }
      }
      if (url === '/api/system-task/verify_11') {
        pollSignal = config?.signal as AbortSignal
        return pendingPoll
      }
      return { data: { success: true, data: null } }
    })
    const commits: string[] = []
    const view = renderHistory(() =>
      commits.push(document.body.textContent ?? '')
    )
    await waitFor(() => expect(pollSignal).toBeInstanceOf(AbortSignal))
    expect(screen.getByText('Verification in progress')).toBeVisible()
    commits.length = 0
    await act(async () => {
      if (change === 'unmount') view.unmount()
      else {
        useAuthStore.getState().auth.setUser({
          ...rootUser,
          id: change === 'account switch' ? 2 : rootUser.id,
          role: change === 'demotion' ? ROLE.ADMIN : ROLE.SUPER_ADMIN,
        })
      }
    })
    expect(pollSignal?.aborted).toBe(true)
    expect(
      screen.queryByText('Verification in progress')
    ).not.toBeInTheDocument()
    await act(async () => {
      finishPoll({ data: { success: true, data: verificationTask } })
      await pendingPoll
    })
    expect(
      screen.queryByText('Captured log set verified')
    ).not.toBeInTheDocument()
    for (const text of commits) {
      expect(text).not.toContain('Captured log set verified')
      expect(text).not.toContain('Verification in progress')
    }
    expect(api.post).not.toHaveBeenCalled()
    expect(api.delete).not.toHaveBeenCalled()
  }
)

test('saving sends only the log export settings that changed', async () => {
  const user = userEvent.setup()
  const days = await renderSettings()
  expect(days).toHaveValue(30)

  await user.click(
    screen.getByRole('switch', { name: 'Allow users to export logs' })
  )
  fireEvent.change(days, { target: { value: '90' } })
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))

  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
    options: [
      { key: 'log_setting.user_export_enabled', value: false },
      { key: 'log_setting.max_range_days', value: 90 },
    ],
  })
})

test('a time range under one day shows a field error and is not saved', async () => {
  const user = userEvent.setup()
  const days = await renderSettings()

  fireEvent.change(days, { target: { value: '0' } })
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))

  await waitFor(() => expect(days).toHaveAttribute('aria-invalid', 'true'))
  expect(api.put).not.toHaveBeenCalled()
})

test('retention defaults keep forever and changed content settings save in one batch', async () => {
  const user = userEvent.setup()
  await renderSettings()
  const usage = screen.getByRole('spinbutton', {
    name: 'Usage log retention (days)',
  })
  const content = screen.getByRole('spinbutton', {
    name: 'Request content retention (days)',
  })
  const bytes = screen.getByRole('spinbutton', {
    name: 'Request content limit (bytes)',
  })
  expect(usage).toHaveValue(0)
  expect(content).toHaveValue(0)
  expect(bytes).toHaveValue(262144)
  expect(
    screen.getByRole('switch', { name: 'Capture request content' })
  ).toBeChecked()
  fireEvent.change(usage, { target: { value: '30' } })
  fireEvent.change(content, { target: { value: '7' } })
  fireEvent.change(bytes, { target: { value: '4096' } })
  await user.click(
    screen.getByRole('switch', { name: 'Capture request content' })
  )
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
    options: [
      { key: 'log_setting.retention_days', value: 30 },
      { key: 'log_setting.request_content_retention_days', value: 7 },
      { key: 'log_setting.request_content_enabled', value: false },
      { key: 'log_setting.request_content_max_bytes', value: 4096 },
    ],
  })
})

test.each([256, 134217728])(
  'saving zero retention and a capture limit of %i preserves explicit boundary values',
  async (limit) => {
    const user = userEvent.setup()
    await renderSettings({
      'log_setting.retention_days': 30,
      'log_setting.request_content_retention_days': 7,
      'log_setting.request_content_enabled': false,
    })
    fireEvent.change(
      screen.getByRole('spinbutton', { name: 'Usage log retention (days)' }),
      { target: { value: '0' } }
    )
    fireEvent.change(
      screen.getByRole('spinbutton', {
        name: 'Request content retention (days)',
      }),
      { target: { value: '0' } }
    )
    fireEvent.change(
      screen.getByRole('spinbutton', { name: 'Request content limit (bytes)' }),
      { target: { value: String(limit) } }
    )
    await user.click(
      screen.getByRole('switch', { name: 'Capture request content' })
    )
    await user.click(screen.getByRole('button', { name: 'Save log settings' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
    expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
      options: [
        { key: 'log_setting.retention_days', value: 0 },
        { key: 'log_setting.request_content_retention_days', value: 0 },
        { key: 'log_setting.request_content_enabled', value: true },
        { key: 'log_setting.request_content_max_bytes', value: limit },
      ],
    })
  }
)

test('saves usage event archive retention and cleanup batch', async () => {
  const user = userEvent.setup()
  await renderSettings()
  fireEvent.change(
    screen.getByRole('spinbutton', {
      name: 'Usage event detail retention (days)',
    }),
    { target: { value: '14' } }
  )
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Usage event cleanup batch' }),
    { target: { value: '250' } }
  )
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
    options: [
      { key: 'log_setting.usage_event_retention_days', value: 14 },
      { key: 'log_setting.usage_event_cleanup_batch', value: 250 },
    ],
  })
})

test.each([
  ['negative usage retention', 'Usage log retention (days)', '-1'],
  ['fractional usage retention', 'Usage log retention (days)', '1.5'],
  ['excessive usage retention', 'Usage log retention (days)', '36501'],
  [
    'excessive usage event retention',
    'Usage event detail retention (days)',
    '36501',
  ],
  ['undersized usage event cleanup batch', 'Usage event cleanup batch', '0'],
  ['excessive usage event cleanup batch', 'Usage event cleanup batch', '2001'],
  ['negative content retention', 'Request content retention (days)', '-1'],
  ['fractional content retention', 'Request content retention (days)', '1.5'],
  ['excessive content retention', 'Request content retention (days)', '36501'],
  ['undersized capture limit', 'Request content limit (bytes)', '255'],
  ['fractional capture limit', 'Request content limit (bytes)', '4096.5'],
  ['excessive capture limit', 'Request content limit (bytes)', '134217729'],
])('%s shows a field error without saving', async (_name, label, value) => {
  const user = userEvent.setup()
  await renderSettings()
  const input = screen.getByRole('spinbutton', { name: label })
  fireEvent.change(input, { target: { value } })
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))
  await waitFor(() => expect(input).toHaveAttribute('aria-invalid', 'true'))
  expect(api.put).not.toHaveBeenCalled()
})

test.each([0, 3, 5.25, 10])(
  'a capacity of %s GB saves decimal bytes without changing the capture budget',
  async (gb) => {
    const user = userEvent.setup()
    await renderSettings({ 'log_setting.request_content_capacity_bytes': 1e9 })
    const capacity = screen.getByRole('spinbutton', {
      name: 'Request content capacity (GB)',
    })
    expect(capacity).toHaveValue(1)
    fireEvent.change(capacity, { target: { value: String(gb) } })
    await user.click(screen.getByRole('button', { name: 'Save log settings' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
    expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
      options: [
        { key: 'log_setting.request_content_capacity_bytes', value: gb * 1e9 },
      ],
    })
    expect(
      screen.getByRole('spinbutton', {
        name: 'Request content limit (bytes)',
      })
    ).toHaveValue(262144)
  }
)

test.each([
  { language: 'en', resource: en, label: 'Request content capacity (GB)' },
  { language: 'zhCN', resource: zh, label: '原始请求日志容量上限（GB）' },
  { language: 'zhTW', resource: zhTW, label: '原始請求日誌容量上限（GB）' },
  {
    language: 'fr',
    resource: fr,
    label: 'Capacité du contenu des requêtes (Go)',
  },
  { language: 'ja', resource: ja, label: '元のリクエストログの容量上限（GB）' },
  {
    language: 'ru',
    resource: ru,
    label: 'Лимит объёма содержимого запросов (ГБ)',
  },
  {
    language: 'vi',
    resource: viLocale,
    label: 'Giới hạn dung lượng nội dung yêu cầu (GB)',
  },
])(
  'generated $language capacity copy is complete and labels the real setting',
  async ({ language, resource, label }) => {
    const keys = [
      'Request content capacity (GB)',
      'Zero disables the capacity limit. 1 GB is 1,000,000,000 captured bytes. Capacity and day retention remove the oldest eligible content independently.',
      'Captured request content: {{used}}, measured {{time}}',
      'Request content capacity: {{limit}}',
      'Request content usage has not been measured on this node',
      'Capacity counts original captured JSON bytes. Database allocation is shown separately below.',
      'Request content maintenance is pending',
      'Request content maintenance completed at {{time}}',
      'Request content maintenance is deferred while writers are active',
      'Deleted request content space is reusable inside the database',
      'ClickHouse is waiting to remove inactive request content parts',
      'Request content maintenance failed; the next scheduled attempt will retry',
      'Request content capacity must be a whole number of bytes between 0 and 9007199254740991',
    ]
    const translations: Record<string, string> = resource.translation
    for (const key of keys) {
      const value = translations[key]
      expect(value, `${language}: ${key}`).toBeTypeOf('string')
      expect(value?.trim(), `${language}: ${key}`).toBeTruthy()
      expect(value?.match(/{{[^{}]+}}/g)?.sort() ?? []).toEqual(
        key.match(/{{[^{}]+}}/g)?.sort() ?? []
      )
      if (language === 'en') expect(value).toBe(key)
      else expect(value).not.toBe(key)
    }

    const translationsInstance = createInstance()
    await translationsInstance.init({
      lng: language,
      fallbackLng: false,
      resources: { [language]: resource },
      nsSeparator: false,
      interpolation: { escapeValue: false },
    })
    const client = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    })
    clients.push(client)
    render(
      <I18nextProvider i18n={translationsInstance}>
        <QueryClientProvider client={client}>
          <Fixture />
        </QueryClientProvider>
      </I18nextProvider>
    )
    expect(await screen.findByRole('spinbutton', { name: label })).toHaveValue(
      0
    )
    expect(
      screen.getByText(translations[keys[1]], { exact: true })
    ).toBeVisible()
  }
)

test.each(['-1', '-0.0000000001', '9007200'])(
  'invalid capacity %s GB shows a field error without saving',
  async (value) => {
    const user = userEvent.setup()
    await renderSettings()
    const capacity = screen.getByRole('spinbutton', {
      name: 'Request content capacity (GB)',
    })
    fireEvent.change(capacity, { target: { value } })
    await user.click(screen.getByRole('button', { name: 'Save log settings' }))
    await waitFor(() =>
      expect(capacity).toHaveAttribute('aria-invalid', 'true')
    )
    expect(api.put).not.toHaveBeenCalled()
  }
)

test.each([
  {
    used: 3250000000,
    limit: 5000000000,
    state: 'reusable',
    message: 'Deleted request content space is reusable inside the database',
  },
  {
    used: null,
    limit: 0,
    state: 'pending',
    message: 'Request content usage has not been measured on this node',
  },
  {
    used: 0,
    limit: 3000000000,
    state: 'deferred_writer',
    message: 'Request content maintenance is deferred while writers are active',
  },
  {
    used: 1,
    limit: 3000000000,
    state: 'pending_parts',
    message: 'ClickHouse is waiting to remove inactive request content parts',
  },
])(
  'capacity status displays $state without inventing measured bytes',
  async ({ used, limit, state, message }) => {
    vi.mocked(api.get).mockImplementation(async (url) => ({
      data: {
        success: true,
        data:
          url === '/api/option/log_storage'
            ? {
                tables: [],
                capture_enabled: true,
                capture_max_bytes: 262144,
                capture_enabled_override: false,
                capture_max_bytes_override: false,
                request_content_capacity: {
                  used_bytes: used,
                  limit_bytes: limit,
                  measured_at: 1806451200,
                  last_sweep_at: 1806451200,
                  last_reclaimed_at: 0,
                  engine: 'postgres',
                  reclaim_state: state,
                },
              }
            : null,
      },
    }))
    await renderSettings()
    expect(await screen.findByText(message)).toBeVisible()
    if (used === null) {
      expect(
        screen.queryByText(/Captured request content:/)
      ).not.toBeInTheDocument()
      expect(
        screen.getByText('Request content capacity: Unlimited')
      ).toBeVisible()
    } else {
      expect(screen.getByText(/Captured request content:/)).toHaveTextContent(
        formatTimestampToDate(1806451200)
      )
      expect(screen.getByText(/Request content capacity:/)).toHaveTextContent(
        limit === 5000000000 ? '5 GB' : '3 GB'
      )
    }
  }
)

test('pending storage metadata does not block saving and later shows known, zero and estimated sizes', async () => {
  const user = userEvent.setup()
  let releaseMetadata: () => void = () => undefined
  const metadataReady = new Promise<void>((resolve) => {
    releaseMetadata = resolve
  })
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/option/log_storage') {
      await metadataReady
      return {
        data: {
          success: true,
          data: {
            tables: [
              {
                name: 'logs',
                database: 'postgres',
                bytes: 2600000000,
                estimated: false,
              },
              {
                name: 'log_request_details',
                database: 'postgres',
                bytes: 0,
                estimated: false,
              },
              {
                name: 'log_request_content_protections',
                database: 'mysql',
                bytes: 1500,
                estimated: true,
              },
            ],
            capture_enabled: true,
            capture_max_bytes: 4096,
            capture_enabled_override: false,
            capture_max_bytes_override: false,
          },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  await renderSettings()
  const storage = screen.getByRole('group', { name: 'Storage retention' })
  expect(within(storage).getByText('Loading...')).toBeVisible()
  expect(
    within(storage).queryByText('Storage metadata unavailable')
  ).not.toBeInTheDocument()
  expect(within(storage).queryByText('0 B')).not.toBeInTheDocument()

  fireEvent.change(
    within(storage).getByRole('spinbutton', {
      name: 'Usage log retention (days)',
    }),
    { target: { value: '14' } }
  )
  await user.click(screen.getByRole('button', { name: 'Save log settings' }))
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
    options: [{ key: 'log_setting.retention_days', value: 14 }],
  })
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Save log settings' })
    ).toBeEnabled()
  )
  expect(within(storage).getByText('Loading...')).toBeVisible()

  await act(async () => releaseMetadata())
  expect(await within(storage).findByText('2.6 GB')).toBeVisible()
  expect(within(storage).getByText('0 B')).toBeVisible()
  expect(within(storage).getByText('1.5 KB (Estimated)')).toBeVisible()
  expect(within(storage).queryByText('Loading...')).not.toBeInTheDocument()
  expect(
    within(storage).queryByText(
      'Environment overrides are active on this node. Saved capture settings apply only where no override is configured.'
    )
  ).not.toBeInTheDocument()
  expect(
    within(storage).getByText(
      'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.'
    )
  ).toBeVisible()
})

test('storage metadata shows unknown bytes and environment override without inventing zero', async () => {
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/option/log_storage'
          ? {
              tables: [
                {
                  name: 'logs',
                  database: 'sqlite',
                  bytes: null,
                  estimated: false,
                },
              ],
              capture_enabled: false,
              capture_max_bytes: 4096,
              capture_enabled_override: true,
              capture_max_bytes_override: false,
            }
          : null,
    },
  }))
  await renderSettings()
  expect(await screen.findByText('Unknown')).toBeVisible()
  expect(
    screen.getByText(
      'Environment overrides are active on this node. Saved capture settings apply only where no override is configured.'
    )
  ).toBeVisible()
  expect(
    screen.getByText('Effective capture on this node: Disabled, limit 4.1 KB')
  ).toBeVisible()
})

test('failed storage metadata remains unknown and does not block settings', async () => {
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/option/log_storage') throw new Error('unavailable')
    return { data: { success: true, data: null } }
  })
  await renderSettings()
  expect(await screen.findByText('Storage metadata unavailable')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Save log settings' })
  ).toBeEnabled()
})

test('the task retention saves whole days and rejects less than one day', async () => {
  const user = userEvent.setup()
  await renderSettings()
  const retention = screen.getByRole('spinbutton', {
    name: 'Keep finished tasks for (days)',
  })
  const save = screen.getByRole('button', { name: 'Save log settings' })

  fireEvent.change(retention, { target: { value: '0' } })
  await user.click(save)
  await waitFor(() => expect(retention).toHaveAttribute('aria-invalid', 'true'))
  expect(api.put).not.toHaveBeenCalled()

  fireEvent.change(retention, { target: { value: '7' } })
  await user.click(save)
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
    options: [{ key: 'system_task_setting.retention_days', value: 7 }],
  })
})

test('controlled number inputs allow deleting zero while typing and restore on blur', async () => {
  const user = userEvent.setup()
  await renderSettings({
    'log_setting.retention_days': 0,
    'log_setting.request_content_capacity_bytes': 0,
  })

  const capacity = screen.getByRole('spinbutton', {
    name: 'Request content capacity (GB)',
  })
  expect(capacity).toHaveValue(0)
  await user.click(capacity)
  await user.clear(capacity)
  expect(capacity).toHaveValue(null)
  await user.type(capacity, '2')
  expect(capacity).toHaveValue(2)

  const retention = screen.getByRole('spinbutton', {
    name: 'Usage log retention (days)',
  })
  expect(retention).toHaveValue(0)
  await user.click(retention)
  await user.clear(retention)
  expect(retention).toHaveValue(null)
  await user.tab()
  expect(retention).toHaveValue(0)
})

test.each([0, 3, 5.25, 10])(
  'a total log capacity of %s GB saves decimal bytes on its own key',
  async (gb) => {
    const user = userEvent.setup()
    await renderSettings({ 'log_setting.total_capacity_bytes': 1e9 })
    const capacity = screen.getByRole('spinbutton', {
      name: 'Total log capacity (GB)',
    })
    expect(capacity).toHaveValue(1)
    fireEvent.change(capacity, { target: { value: String(gb) } })
    await user.click(screen.getByRole('button', { name: 'Save log settings' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
    expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
      options: [{ key: 'log_setting.total_capacity_bytes', value: gb * 1e9 }],
    })
    expect(
      screen.getByRole('spinbutton', {
        name: 'Request content capacity (GB)',
      })
    ).toHaveValue(0)
  }
)

test.each(['-1', '-0.0000000001', '9007200'])(
  'invalid total log capacity %s GB shows a field error without saving',
  async (value) => {
    const user = userEvent.setup()
    await renderSettings()
    const capacity = screen.getByRole('spinbutton', {
      name: 'Total log capacity (GB)',
    })
    fireEvent.change(capacity, { target: { value } })
    await user.click(screen.getByRole('button', { name: 'Save log settings' }))
    await waitFor(() =>
      expect(capacity).toHaveAttribute('aria-invalid', 'true')
    )
    expect(api.put).not.toHaveBeenCalled()
  }
)

test.each([
  { language: 'en', resource: en, label: 'Total log capacity (GB)' },
  { language: 'zhCN', resource: zh, label: '全部日志容量上限（GB）' },
  { language: 'zhTW', resource: zhTW, label: '全部日誌容量上限（GB）' },
  { language: 'fr', resource: fr, label: 'Capacité totale des journaux (Go)' },
  { language: 'ja', resource: ja, label: '全ログ容量上限（GB）' },
  { language: 'ru', resource: ru, label: 'Общий лимит журналов (ГБ)' },
  {
    language: 'vi',
    resource: viLocale,
    label: 'Tổng dung lượng nhật ký (GB)',
  },
])(
  'generated $language total capacity copy is complete and labels the real setting',
  async ({ language, resource, label }) => {
    const keys = [
      'Total log capacity (GB)',
      'Zero disables the total limit. 1 GB is 1,000,000,000 bytes. When estimated usage is over the limit, the oldest original request content, then usage logs and usage event detail are removed until usage falls below 90% of the limit.',
      'Total log capacity: {{limit}}',
      'Usage event detail from the last 7 days always stays. A longer usage event retention setting takes precedence.',
      'Data that must stay takes {{protected}}, more than the {{limit}} limit; nothing more was removed',
      'Still over the limit; no other data can be removed',
      '{{rows}} usage logs without matching usage detail stay',
      'Usage measurement failed at {{time}} for {{table}}; the numbers above are from the last successful measurement',
      'Usage measurement failed; it is retried within 20 minutes',
      'Target {{percent}}% of the limit',
      'Estimated usage has not been measured yet',
      'Estimated usage: {{used}}',
      'Database disk size: {{disk}}',
      'Usage estimated at {{time}}',
      'Usage not estimated yet',
      'Last cleanup check: {{time}}',
      'No cleanup check yet',
      'Last cleanup result: {{result}}',
      'Last cleanup removed {{logs}} logs, {{events}} usage events and {{contents}} request contents',
      'Total capacity counts all log tables shown below. Usage is estimated from row counts and samples. Deleted space is reused by the database instead of shrinking the database file immediately.',
      'No sweep yet',
      'Unlimited; no automatic cleanup',
      'Below the limit; nothing removed',
      'Removed oldest data to stay below the limit',
      'Usage could not be estimated for {{table}}; nothing removed',
      'a log table',
      'Stopped at the per-run batch limit; cleanup continues at the next check',
      'Stopped at the per-run time limit; cleanup continues at the next check',
    ]
    const translations: Record<string, string> = resource.translation
    for (const key of keys) {
      const value = translations[key]
      expect(value, `${language}: ${key}`).toBeTypeOf('string')
      expect(value?.trim(), `${language}: ${key}`).toBeTruthy()
      expect(value?.match(/{{[^{}]+}}/g)?.sort() ?? []).toEqual(
        key.match(/{{[^{}]+}}/g)?.sort() ?? []
      )
      if (language === 'en') expect(value).toBe(key)
      else expect(value).not.toBe(key)
    }

    const translationsInstance = createInstance()
    await translationsInstance.init({
      lng: language,
      fallbackLng: false,
      resources: { [language]: resource },
      nsSeparator: false,
      interpolation: { escapeValue: false },
    })
    const client = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    })
    clients.push(client)
    render(
      <I18nextProvider i18n={translationsInstance}>
        <QueryClientProvider client={client}>
          <Fixture />
        </QueryClientProvider>
      </I18nextProvider>
    )
    expect(await screen.findByRole('spinbutton', { name: label })).toHaveValue(
      0
    )
  }
)

test.each([
  {
    name: 'swept below limit',
    status: {
      used_bytes: 2000000000,
      disk_bytes: 9000000000,
      protected_bytes: 6000000000,
      measurement_failed_at: 0,
      limit_bytes: 5000000000,
      measured_at: 1806451200,
      last_sweep_at: 1806451260,
      reason: 'swept',
      blocked_rows: 0,
      deleted_logs: 12,
      deleted_events: 3,
      deleted_contents: 1,
      engine: 'postgres',
      target_percent: 90,
    },
    limitText: '5 GB',
    result: 'Removed oldest data to stay below the limit',
  },
  {
    name: 'blocked rows keep the limit',
    status: {
      used_bytes: 6000000000,
      disk_bytes: 9000000000,
      protected_bytes: 6000000000,
      measurement_failed_at: 0,
      limit_bytes: 5000000000,
      measured_at: 1806451200,
      last_sweep_at: 1806451260,
      reason: 'blocked',
      blocked_rows: 7,
      deleted_logs: 0,
      deleted_events: 0,
      deleted_contents: 0,
      engine: 'postgres',
      target_percent: 90,
    },
    limitText: '5 GB',
    result: 'Still over the limit; no other data can be removed',
    detail: '7 usage logs without matching usage detail stay',
  },
  {
    name: 'data that must stay exceeds the limit',
    status: {
      used_bytes: 6000000000,
      disk_bytes: 9000000000,
      limit_bytes: 5000000000,
      protected_bytes: 6000000000,
      measured_at: 1806451200,
      measurement_failed_at: 0,
      last_sweep_at: 1806451260,
      reason: 'protected_over_limit',
      blocked_rows: 0,
      deleted_logs: 0,
      deleted_events: 0,
      deleted_contents: 0,
      engine: 'postgres',
      target_percent: 90,
    },
    limitText: '5 GB',
    result:
      'Data that must stay takes 6 GB, more than the 5 GB limit; nothing more was removed',
  },
  {
    name: 'failed measurement keeps the last numbers',
    status: {
      used_bytes: 6000000000,
      disk_bytes: 9000000000,
      limit_bytes: 5000000000,
      protected_bytes: 0,
      measured_at: 1806451200,
      measurement_failed_at: 1806451260,
      last_sweep_at: 1806451260,
      reason: 'measurement_failed',
      blocked_rows: 0,
      deleted_logs: 0,
      deleted_events: 0,
      deleted_contents: 0,
      engine: 'postgres',
      target_percent: 90,
      unmeasured_table: 'usage_events',
    },
    limitText: '5 GB',
    result: 'Usage measurement failed; it is retried within 20 minutes',
    detail:
      /^Usage measurement failed at .+ for usage_events; the numbers above are from the last successful measurement$/,
  },
  {
    name: 'unmeasurable table deletes nothing',
    status: {
      used_bytes: null,
      disk_bytes: 9000000000,
      protected_bytes: 6000000000,
      measurement_failed_at: 0,
      limit_bytes: 5000000000,
      measured_at: 0,
      last_sweep_at: 1806451260,
      reason: 'unmeasurable',
      blocked_rows: 0,
      deleted_logs: 0,
      deleted_events: 0,
      deleted_contents: 0,
      engine: 'postgres',
      target_percent: 90,
      unmeasured_table: 'usage_events',
    },
    limitText: '5 GB',
    result: 'Usage could not be estimated for usage_events; nothing removed',
  },
  {
    name: 'unlimited ceiling',
    status: {
      used_bytes: 2000000000,
      disk_bytes: 9000000000,
      protected_bytes: 6000000000,
      measurement_failed_at: 0,
      limit_bytes: 0,
      measured_at: 1806451200,
      last_sweep_at: 1806451260,
      reason: 'unlimited',
      blocked_rows: 0,
      deleted_logs: 0,
      deleted_events: 0,
      deleted_contents: 0,
      engine: 'postgres',
      target_percent: 90,
    },
    limitText: 'Unlimited',
    result: 'Unlimited; no automatic cleanup',
  },
])(
  'total capacity summary shows estimate, disk size and cleanup result: $name',
  async ({ status, limitText, result, detail }) => {
    vi.mocked(api.get).mockImplementation(async (url) => ({
      data: {
        success: true,
        data:
          url === '/api/option/log_storage'
            ? {
                tables: [],
                capture_enabled: true,
                capture_max_bytes: 262144,
                capture_enabled_override: false,
                capture_max_bytes_override: false,
                request_content_capacity: {
                  used_bytes: 0,
                  limit_bytes: 0,
                  measured_at: 0,
                  last_sweep_at: 0,
                  last_reclaimed_at: 0,
                  engine: 'postgres',
                  reclaim_state: 'pending',
                },
                total_capacity: status,
                usage_event_retention: null,
              }
            : null,
      },
    }))
    await renderSettings()
    expect(
      await screen.findByText(`Total log capacity: ${limitText}`)
    ).toBeVisible()
    expect(
      screen.getByText('Database disk size: 9 GB', { exact: true })
    ).toBeVisible()
    if (status.used_bytes !== null) {
      expect(screen.getByText(/Estimated usage: /)).toHaveTextContent(
        status.used_bytes === 6000000000 ? '6 GB' : '2 GB'
      )
    } else {
      expect(
        screen.getByText('Estimated usage has not been measured yet')
      ).toBeVisible()
    }
    expect(
      screen.getByText(`Last cleanup result: ${result}`, { exact: true })
    ).toBeVisible()
    if (detail) expect(screen.getByText(detail)).toBeVisible()
    expect(
      screen.getByText(
        'Total capacity counts all log tables shown below. Usage is estimated from row counts and samples. Deleted space is reused by the database instead of shrinking the database file immediately.'
      )
    ).toBeVisible()
  }
)

test('total capacity summary reports removed rows after a sweep', async () => {
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/option/log_storage'
          ? {
              tables: [],
              capture_enabled: true,
              capture_max_bytes: 262144,
              capture_enabled_override: false,
              capture_max_bytes_override: false,
              request_content_capacity: {
                used_bytes: 0,
                limit_bytes: 0,
                measured_at: 0,
                last_sweep_at: 0,
                last_reclaimed_at: 0,
                engine: 'postgres',
                reclaim_state: 'pending',
              },
              total_capacity: {
                used_bytes: 2000000000,
                disk_bytes: 8000000000,
                protected_bytes: 6000000000,
                measurement_failed_at: 0,
                limit_bytes: 5000000000,
                measured_at: 1806451200,
                last_sweep_at: 1806451260,
                reason: 'swept',
                blocked_rows: 0,
                deleted_logs: 12,
                deleted_events: 3,
                deleted_contents: 1,
                engine: 'postgres',
                target_percent: 90,
              },
              usage_event_retention: null,
            }
          : null,
    },
  }))
  await renderSettings()
  expect(
    await screen.findByText(
      'Last cleanup removed 12 logs, 3 usage events and 1 request contents',
      { exact: true }
    )
  ).toBeVisible()
  expect(
    screen.getByText(/Usage estimated at /, { exact: false })
  ).toBeVisible()
  expect(
    screen.getByText(/Last cleanup check: /, { exact: false })
  ).toBeVisible()
})

test('IP recording and server log retention copy is translated cleanly', () => {
  for (const resource of [en, zh, zhTW, fr, ja, ru, viLocale]) {
    const trans = resource.translation as Record<string, string>
    expect(trans['Record client IP address']).toBeTruthy()
    expect(
      trans[
        'Usage and error logs store the caller IP of every request. Users cannot turn this off.'
      ]
    ).toBeTruthy()
  }
  expect(
    (zh.translation as Record<string, string>)['Record client IP address']
  ).not.toBe('Record client IP address')
  expect(
    (zh.translation as Record<string, string>)['Retain last N files']
  ).toBe('保留最近N个文件')
  expect(
    (zhTW.translation as Record<string, string>)['Retain last N files']
  ).toBe('保留最近N個檔案')
})
