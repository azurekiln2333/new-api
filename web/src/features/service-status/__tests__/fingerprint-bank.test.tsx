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
} from '../fingerprint-bank-api'
import { FingerprintBankUpdate } from '../fingerprint-bank-panel'

const {
  getFingerprintBankStatus,
  checkFingerprintBankUpdate,
  updateFingerprintBank,
  resetFingerprintBank,
  getChannelOptions,
  getChannelFingerprintSnapshots,
} = vi.hoisted(() => ({
  getFingerprintBankStatus: vi.fn(),
  checkFingerprintBankUpdate: vi.fn(),
  updateFingerprintBank: vi.fn(),
  resetFingerprintBank: vi.fn(),
  getChannelOptions: vi.fn(),
  getChannelFingerprintSnapshots: vi.fn(),
}))

vi.mock('../fingerprint-bank-api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../fingerprint-bank-api')>()),
  getFingerprintBankStatus,
  checkFingerprintBankUpdate,
  updateFingerprintBank,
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
  stored_available: true,
}

const officialStatus: FingerprintBankStatus = {
  source: 'official',
  built_at: '2026-12-22T02:55:47Z',
  model_count: 80,
  bank_sha256: 'c'.repeat(64),
  detector_sha256: 'd'.repeat(64),
  directory_override: false,
  stored_available: true,
}

const newerCheck: FingerprintBankCheck = {
  ...builtinStatus,
  up_to_date: false,
  added_models: 7,
  removed_models: 2,
  latest: officialStatus,
}

/** The console renders timestamps in the viewer's local time zone. */
function localStamp(iso: string): string {
  const date = new Date(iso)
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

let client: QueryClient

function renderPanel() {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18next}>
        <FingerprintBankUpdate />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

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

it('shows the active bank facts and hides the update button from a non-writing administrator', async () => {
  renderPanel()
  expect(await screen.findByText('Built-in')).toBeVisible()
  expect(
    screen.getByText(localStamp('2026-11-19T05:26:09.347356+00:00'))
  ).toBeVisible()
  expect(screen.getByText('75')).toBeVisible()
  expect(screen.getByText('a'.repeat(64))).toBeVisible()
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

it('confirms the published diff before updating and refreshes the displayed bank', async () => {
  checkFingerprintBankUpdate.mockResolvedValue(newerCheck)
  updateFingerprintBank.mockResolvedValue(officialStatus)
  getFingerprintBankStatus
    .mockResolvedValueOnce(builtinStatus)
    .mockResolvedValue(officialStatus)
  renderPanel()
  await userEvent.click(
    await screen.findByRole('button', { name: 'Update fingerprint bank' })
  )
  const dialog = await screen.findByRole('alertdialog')
  expect(
    within(dialog).getByText(localStamp('2026-11-19T05:26:09.347356+00:00'))
  ).toBeVisible()
  expect(
    within(dialog).getByText(localStamp('2026-12-22T02:55:47Z'))
  ).toBeVisible()
  expect(within(dialog).getByText('7')).toBeVisible()
  expect(within(dialog).getByText('2')).toBeVisible()
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Update fingerprint bank' })
  )
  await waitFor(() =>
    expect(updateFingerprintBank).toHaveBeenCalledExactlyOnceWith(
      'd'.repeat(64)
    )
  )
  expect(await screen.findByText('Official')).toBeVisible()
  expect(screen.getByText('80')).toBeVisible()
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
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
  expect(updateFingerprintBank).not.toHaveBeenCalled()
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
  expect(await screen.findByText('Directory')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Update fingerprint bank' })
  ).toBeDisabled()
  expect(screen.getByText(reason)).toBeVisible()
  expect(checkFingerprintBankUpdate).not.toHaveBeenCalled()
})

it('restores the built-in bank on confirmation and reports a failed check', async () => {
  getFingerprintBankStatus
    .mockResolvedValueOnce(officialStatus)
    .mockResolvedValue(builtinStatus)
  resetFingerprintBank.mockResolvedValue(builtinStatus)
  renderPanel()
  await userEvent.click(
    await screen.findByRole('button', { name: 'Use built-in bank' })
  )
  const dialog = await screen.findByRole('alertdialog')
  await userEvent.click(
    within(dialog).getByRole('button', { name: 'Use built-in bank' })
  )
  await waitFor(() => expect(resetFingerprintBank).toHaveBeenCalledTimes(1))
  expect(await screen.findByText('Built-in')).toBeVisible()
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
  expect(screen.getByText('Built-in')).toBeVisible()
  expect(getFingerprintBankStatus).toHaveBeenCalled()
})
