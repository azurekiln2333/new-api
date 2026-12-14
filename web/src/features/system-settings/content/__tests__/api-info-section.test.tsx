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
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zhCN from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY, STATUS_STORAGE_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { useSystemOptions } from '../../hooks/use-system-options'
import type { SystemOptionsResponse } from '../../types'
import { ApiInfoSection } from '../api-info-section'

let client: QueryClient
const rootUser = { id: 1, username: 'root', role: ROLE.SUPER_ADMIN }
const originalSystemConfig = useSystemConfigStore.getState()
const instances = [
  {
    node_name: 'node-a',
    status: 'online',
    stale_after_seconds: 90,
    started_at: 1,
    last_seen_at: 2,
  },
  {
    node_name: 'node-stale',
    status: 'stale',
    stale_after_seconds: 90,
    started_at: 1,
    last_seen_at: 1,
  },
]

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(STATUS_QUERY_KEY, {
    api_info_enabled: true,
    api_info: publicEntries,
  })
  useAuthStore.getState().auth.setUser(rootUser)
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, message: '', data: instances },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.setUser(null)
  useSystemConfigStore.setState(originalSystemConfig, true)
  window.localStorage.removeItem(STATUS_STORAGE_KEY)
  vi.restoreAllMocks()
})

const publicEntries = [
  {
    id: 7,
    url: 'https://primary.example.com',
    route: 'Primary',
    description: 'First',
    color: 'blue',
  },
  {
    id: 12,
    url: 'https://secondary.example.com',
    route: 'Secondary',
    description: 'Second',
    color: 'green',
  },
]
const configuredEntries = [
  { ...publicEntries[0], node_name: 'node-a' },
  publicEntries[1],
]
const addressKey = 'console_setting.api_info'
const enabledKey = 'console_setting.api_info_enabled'

function ApiInfoObserver() {
  const options = useSystemOptions().data?.data
  return (
    <ApiInfoSection
      enabled={
        options?.find((option) => option.key === enabledKey)?.value !== 'false'
      }
      data={options?.find((option) => option.key === addressKey)?.value ?? '[]'}
    />
  )
}

function PublicApiAddresses() {
  const { items } = useApiInfo()
  return (
    <output aria-label='Public API addresses'>
      {items.map((item) => item.url).join(', ')}
    </output>
  )
}

function seedSystemOptions(data = JSON.stringify(configuredEntries)) {
  client.setQueryData<SystemOptionsResponse>(['system-options'], {
    success: true,
    message: '',
    data: [
      { key: addressKey, value: data },
      { key: enabledKey, value: 'true' },
    ],
  })
}

function renderSection(
  data = JSON.stringify(configuredEntries),
  showPublic = false
) {
  seedSystemOptions(data)
  return render(
    <QueryClientProvider client={client}>
      <ApiInfoObserver />
      {showPublic && <PublicApiAddresses />}
    </QueryClientProvider>
  )
}

function addressRow(url: string) {
  return within(screen.getByRole('row', { name: (name) => name.includes(url) }))
}

function savedApiInfo(payload: unknown) {
  const spy = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, message: '', data: null },
  })
  return { spy, payload }
}

describe('ApiInfoSection', () => {
  it('hides and shows one saved address immediately without a dialog or another save', async () => {
    const put = savedApiInfo(null).spy
    const success = vi.spyOn(toast, 'success')
    const user = userEvent.setup()
    renderSection()
    const row = addressRow(configuredEntries[0].url)
    const hide = row.getByRole('button', { name: 'Hide' })
    hide.focus()
    await user.keyboard('{Enter}')
    const show = await row.findByRole('button', { name: 'Show' })
    await waitFor(() => expect(show).toBeEnabled())
    expect(row.getByText('Hidden')).toBeVisible()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(success).toHaveBeenCalledExactlyOnceWith(
      'Setting updated successfully'
    )
    expect(put).toHaveBeenCalledExactlyOnceWith('/api/option/', {
      key: addressKey,
      value: JSON.stringify([
        { ...configuredEntries[0], hidden: true },
        configuredEntries[1],
      ]),
    })
    await user.click(show)
    await waitFor(() =>
      expect(row.getByRole('button', { name: 'Hide' })).toBeEnabled()
    )
    expect(put).toHaveBeenCalledTimes(2)
    expect(put).toHaveBeenLastCalledWith('/api/option/', {
      key: addressKey,
      value: JSON.stringify([
        { ...configuredEntries[0], hidden: false },
        configuredEntries[1],
      ]),
    })
    expect(row.queryByText('Hidden')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save Settings' })).toBeDisabled()
  })

  it('hides only the chosen address even when stored rows share a legacy id', async () => {
    const put = savedApiInfo(null).spy
    const user = userEvent.setup()
    const duplicate = { ...configuredEntries[1], id: configuredEntries[0].id }
    renderSection(JSON.stringify([configuredEntries[0], duplicate]))

    const first = addressRow(configuredEntries[0].url)
    const second = addressRow(duplicate.url)
    await user.click(second.getByRole('button', { name: 'Hide' }))
    expect(await second.findByText('Hidden')).toBeVisible()
    expect(first.queryByText('Hidden')).not.toBeInTheDocument()
    expect(put).toHaveBeenCalledExactlyOnceWith('/api/option/', {
      key: addressKey,
      value: JSON.stringify([
        configuredEntries[0],
        { ...duplicate, id: 8, hidden: true },
      ]),
    })
  })

  it('keeps address identities distinct at the safe integer boundary', async () => {
    const put = savedApiInfo(null).spy
    const user = userEvent.setup()
    const large = { ...configuredEntries[0], id: Number.MAX_SAFE_INTEGER + 1 }
    const view = renderSection(JSON.stringify([large]))
    await user.click(
      addressRow(large.url).getByRole('button', { name: 'Hide' })
    )
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const saved = JSON.parse((put.mock.calls[0][1] as { value: string }).value)
    expect(Number.isSafeInteger(saved[0].id)).toBe(true)
    view.unmount()

    const duplicate = { ...configuredEntries[1], id: large.id }
    renderSection(JSON.stringify([large, duplicate]))
    await user.click(
      addressRow(duplicate.url).getByRole('button', { name: 'Hide' })
    )
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    const rows = JSON.parse((put.mock.calls[1][1] as { value: string }).value)
    expect(rows[0].id).not.toBe(rows[1].id)
    expect(rows[0].hidden).toBeUndefined()
    expect(rows[1].hidden).toBe(true)
  })

  it('a pending visibility save prevents repeated clicks and failure retains the saved visibility for retry', async () => {
    const put = savedApiInfo(null).spy
    let rejectSave!: (error: Error) => void
    put.mockImplementationOnce(
      () =>
        new Promise((_resolve, reject) => {
          rejectSave = reject
        })
    )
    const user = userEvent.setup()
    renderSection()
    const row = addressRow(configuredEntries[0].url)
    const hide = row.getByRole('button', { name: 'Hide' })
    const otherHide = addressRow(configuredEntries[1].url).getByRole('button', {
      name: 'Hide',
    })
    const enabled = screen.getByRole('switch', { name: 'Enabled' })
    await user.click(hide)
    await waitFor(() => expect(hide).toBeDisabled())
    expect(otherHide).toBeDisabled()
    expect(enabled).toHaveAttribute('aria-disabled', 'true')
    await user.click(enabled)
    await user.click(hide)
    await user.click(otherHide)
    expect(put).toHaveBeenCalledTimes(1)
    await act(async () => rejectSave(new Error('Visibility save failed')))
    await waitFor(() => expect(hide).toBeEnabled())
    expect(row.queryByText('Hidden')).not.toBeInTheDocument()
    await user.click(hide)
    expect(await row.findByText('Hidden')).toBeVisible()
    expect(put).toHaveBeenCalledTimes(2)
  })

  it('quick visibility persists only that change while preserving an unsaved reorder draft', async () => {
    const put = savedApiInfo(null).spy
    const user = userEvent.setup()
    renderSection()
    const first = addressRow(configuredEntries[0].url)
    const second = addressRow(configuredEntries[1].url)
    await user.click(second.getByRole('button', { name: 'Move up' }))
    await user.click(first.getByRole('button', { name: 'Hide' }))
    expect(await first.findByText('Hidden')).toBeVisible()
    expect(
      JSON.parse((put.mock.calls[0][1] as { value: string }).value)
    ).toEqual([{ ...configuredEntries[0], hidden: true }, configuredEntries[1]])
    const save = await screen.findByRole('button', { name: 'Save Settings' })
    expect(save).toBeEnabled()
    await user.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(
      JSON.parse((put.mock.calls[1][1] as { value: string }).value)
    ).toEqual([configuredEntries[1], { ...configuredEntries[0], hidden: true }])
  })

  it('does not let a new address reuse a deleted saved identity or toggle that saved address', async () => {
    const put = savedApiInfo(null).spy
    const user = userEvent.setup()
    renderSection()
    const removedRow = screen
      .getByText(configuredEntries[1].url)
      .closest('tr') as HTMLElement
    await user.click(
      within(removedRow).getByRole('button', { name: 'Open menu' })
    )
    await user.click(await screen.findByRole('menuitem', { name: 'Delete' }))
    await user.click(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Delete',
      })
    )
    await user.click(screen.getByRole('button', { name: 'Add API' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(
      within(dialog).getByRole('textbox', { name: 'API URL' }),
      'https://new.example.com'
    )
    await user.type(
      within(dialog).getByRole('textbox', { name: 'Route Description' }),
      'New route'
    )
    await user.type(
      within(dialog).getByRole('textbox', { name: 'Description' }),
      'New address'
    )
    await user.click(within(dialog).getByRole('button', { name: 'Add' }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    const newRow = screen
      .getByText('https://new.example.com')
      .closest('tr') as HTMLElement
    const hide = within(newRow).getByRole('button', { name: 'Hide' })
    expect(hide).toBeDisabled()
    await user.click(hide)
    expect(put).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const stored = JSON.parse((put.mock.calls[0][1] as { value: string }).value)
    expect(stored[0]).toEqual(configuredEntries[0])
    expect(stored[1]).toMatchObject({
      id: 13,
      url: 'https://new.example.com',
      hidden: false,
    })
    expect(stored).toHaveLength(2)
    await waitFor(() =>
      expect(
        within(
          screen
            .getByText('https://new.example.com')
            .closest('tr') as HTMLElement
        ).getByRole('button', { name: 'Hide' })
      ).toBeEnabled()
    )
    const savedRow = screen
      .getByText('https://new.example.com')
      .closest('tr') as HTMLElement
    await user.click(within(savedRow).getByRole('button', { name: 'Hide' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    const hidden = JSON.parse((put.mock.calls[1][1] as { value: string }).value)
    expect(
      hidden.map((entry: { id: number; hidden?: boolean }) => [
        entry.id,
        entry.hidden ?? false,
      ])
    ).toEqual([
      [7, false],
      [13, true],
    ])
  })

  it.each([12, Number.MAX_SAFE_INTEGER])(
    'keeps pending and replacement draft IDs distinct with maximum %s',
    async (maxId) => {
      const put = savedApiInfo(null).spy
      let finishSave!: (value: {
        data: { success: boolean; message: string }
      }) => void
      put.mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishSave = resolve
          })
      )
      const user = userEvent.setup()
      renderSection(
        JSON.stringify([
          configuredEntries[0],
          { ...configuredEntries[1], id: maxId },
        ])
      )
      await user.click(screen.getByRole('button', { name: 'Add API' }))
      let dialog = await screen.findByRole('dialog')
      await user.type(
        within(dialog).getByRole('textbox', { name: 'API URL' }),
        'https://submitted.example.com'
      )
      await user.type(
        within(dialog).getByRole('textbox', { name: 'Route Description' }),
        'Submitted route'
      )
      await user.type(
        within(dialog).getByRole('textbox', { name: 'Description' }),
        'Submitted address'
      )
      await user.click(within(dialog).getByRole('button', { name: 'Add' }))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      await user.click(screen.getByRole('button', { name: 'Save Settings' }))
      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      const submitted = screen
        .getByText('https://submitted.example.com')
        .closest('tr') as HTMLElement
      await user.click(within(submitted).getByRole('checkbox'))
      await user.click(screen.getByRole('button', { name: 'Delete (1)' }))
      await user.click(
        within(screen.getByRole('alertdialog')).getByRole('button', {
          name: 'Delete',
        })
      )
      await user.click(screen.getByRole('button', { name: 'Add API' }))
      dialog = await screen.findByRole('dialog')
      await user.type(
        within(dialog).getByRole('textbox', { name: 'API URL' }),
        'https://replacement.example.com'
      )
      await user.type(
        within(dialog).getByRole('textbox', { name: 'Route Description' }),
        'Replacement route'
      )
      await user.type(
        within(dialog).getByRole('textbox', { name: 'Description' }),
        'Replacement address'
      )
      await user.click(within(dialog).getByRole('button', { name: 'Add' }))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      await act(async () =>
        finishSave({ data: { success: true, message: '' } })
      )
      await waitFor(() =>
        expect(
          screen.getByRole('button', { name: 'Save Settings' })
        ).toBeEnabled()
      )
      const replacement = screen
        .getByText('https://replacement.example.com')
        .closest('tr') as HTMLElement
      expect(
        within(replacement).getByRole('button', { name: 'Hide' })
      ).toBeDisabled()
      await user.click(screen.getByRole('button', { name: 'Save Settings' }))
      await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
      const stored = JSON.parse(
        (put.mock.calls[1][1] as { value: string }).value
      )
      expect(
        stored.map((entry: { id: number; url: string }) => [
          entry.id,
          entry.url,
        ])
      ).toEqual([
        [7, configuredEntries[0].url],
        [maxId, configuredEntries[1].url],
        [maxId === 12 ? 14 : 2, 'https://replacement.example.com'],
      ])
    }
  )

  it('the shortcut dialog puts Show / Hide before API URL and omits the two redundant descriptions', async () => {
    const user = userEvent.setup()
    renderSection()
    await user.click(screen.getByRole('button', { name: 'Add API' }))
    const dialog = await screen.findByRole('dialog')
    const show = within(dialog).getByRole('switch', { name: 'Show / Hide' })
    const url = within(dialog).getByRole('textbox', { name: 'API URL' })
    expect(show).toBeChecked()
    expect(
      show.compareDocumentPosition(url) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    const labels = [...dialog.querySelectorAll('label')].map(
      (label) => label.textContent
    )
    expect(labels.slice(0, 2)).toEqual(['Show / Hide', 'API URL'])
    expect(
      within(dialog).queryByText('Visual indicator color for the API card')
    ).not.toBeInTheDocument()
    expect(
      within(dialog).queryByText(
        'Bind this API domain to a system instance. One instance can serve multiple domains.'
      )
    ).not.toBeInTheDocument()
  })

  it('uses the existing Show and Hide keys in all seven locales and updates the controls when the language changes', async () => {
    const resources = { en, fr, ja, ru, vi: viLocale, zhCN, zhTW }
    for (const [language, { translation }] of Object.entries(resources)) {
      expect(translation.Show?.trim(), `${language}: Show`).toBeTruthy()
      expect(translation.Hide?.trim(), `${language}: Hide`).toBeTruthy()
      if (language === 'en') continue
      expect(translation.Show, language).not.toBe('Show')
      expect(translation.Hide, language).not.toBe('Hide')
    }

    const i18n = createInstance()
    await i18n.init({ lng: 'en', resources, fallbackLng: false })
    const user = userEvent.setup()
    seedSystemOptions(
      JSON.stringify([
        configuredEntries[0],
        { ...configuredEntries[1], hidden: true },
      ])
    )
    render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <ApiInfoObserver />
        </QueryClientProvider>
      </I18nextProvider>
    )
    const first = addressRow(configuredEntries[0].url)
    const second = addressRow(configuredEntries[1].url)
    expect(first.getByRole('button', { name: 'Hide' })).toBeVisible()
    expect(second.getByRole('button', { name: 'Show' })).toBeVisible()

    await act(async () => {
      await i18n.changeLanguage('fr')
    })
    expect(first.getByRole('button', { name: 'Masquer' })).toBeVisible()
    expect(second.getByRole('button', { name: 'Afficher' })).toBeVisible()
    await user.click(first.getByRole('button', { name: 'Modifier' }))
    const dialog = await screen.findByRole('dialog')
    expect(
      within(dialog).getByRole('switch', { name: 'Afficher / Masquer' })
    ).toBeChecked()
  })

  it('toggling Enabled saves on its own and refreshes the public consumers', async () => {
    const put = savedApiInfo(null).spy
    vi.mocked(api.get).mockImplementation(async (url) => ({
      data: {
        success: true,
        message: '',
        data: url === '/api/status' ? { api_info_enabled: false } : instances,
      },
    }))
    const user = userEvent.setup()
    renderSection(undefined, true)

    const enabled = screen.getByRole('switch', { name: 'Enabled' })
    const publicAddresses = screen.getByRole('status', {
      name: 'Public API addresses',
    })
    expect(enabled).toBeChecked()
    expect(publicAddresses).toHaveTextContent(configuredEntries[0].url)
    expect(api.get).not.toHaveBeenCalled()
    await user.click(enabled)

    // The switch commits its own option key and never the address list.
    await waitFor(() => expect(enabled).not.toBeChecked())
    expect(put).toHaveBeenCalledExactlyOnceWith('/api/option/', {
      key: enabledKey,
      value: false,
    })
    await waitFor(() => expect(publicAddresses).toBeEmptyDOMElement())
    expect(api.get).toHaveBeenCalledWith('/api/status')

    // Later authoritative data must not be masked by the last click.
    act(() => seedSystemOptions())
    await waitFor(() => expect(enabled).toBeChecked())
  })

  it('a failed Enabled toggle keeps the previous switch state', async () => {
    const put = savedApiInfo(null).spy
    put.mockResolvedValueOnce({ data: { success: false, message: 'Rejected' } })
    const failure = vi.spyOn(toast, 'error')
    const user = userEvent.setup()
    renderSection()

    const enabled = screen.getByRole('switch', { name: 'Enabled' })
    expect(enabled).toBeChecked()
    await user.click(enabled)

    await waitFor(() =>
      expect(failure).toHaveBeenCalledExactlyOnceWith('Rejected')
    )
    expect(put).toHaveBeenCalledExactlyOnceWith('/api/option/', {
      key: enabledKey,
      value: false,
    })
    expect(enabled).toBeChecked()
  })

  it('the immediate save refreshes public API address consumers instead of retaining the pre-hide cache', async () => {
    savedApiInfo(null)
    vi.mocked(api.get).mockImplementation(async (url) => ({
      data: {
        success: true,
        message: '',
        data:
          url === '/api/status'
            ? { api_info: [configuredEntries[1]] }
            : instances,
      },
    }))
    const user = userEvent.setup()
    renderSection(undefined, true)
    const row = addressRow(configuredEntries[0].url)
    const publicAddresses = screen.getByRole('status', {
      name: 'Public API addresses',
    })
    expect(publicAddresses).toHaveTextContent(configuredEntries[0].url)
    await user.click(row.getByRole('button', { name: 'Hide' }))
    await waitFor(() =>
      expect(publicAddresses).not.toHaveTextContent(configuredEntries[0].url)
    )
    expect(publicAddresses).toHaveTextContent(configuredEntries[1].url)
    expect(api.get).toHaveBeenCalledWith('/api/status')
  })

  it('a rejected visibility response leaves the address and public status unchanged', async () => {
    const put = savedApiInfo(null).spy
    put.mockResolvedValueOnce({ data: { success: false, message: 'Rejected' } })
    const failure = vi.spyOn(toast, 'error')
    const user = userEvent.setup()
    renderSection(undefined, true)
    const row = addressRow(configuredEntries[0].url)
    const hide = row.getByRole('button', { name: 'Hide' })
    await user.click(hide)
    await waitFor(() =>
      expect(failure).toHaveBeenCalledExactlyOnceWith('Rejected')
    )
    await waitFor(() => expect(hide).toBeEnabled())
    expect(row.queryByText('Hidden')).not.toBeInTheDocument()
    expect(
      screen.getByRole('status', { name: 'Public API addresses' })
    ).toHaveTextContent(configuredEntries[0].url)
    expect(api.get).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Save Settings' })).toBeDisabled()
  })

  it('hides a legacy address without losing its binding', async () => {
    const put = savedApiInfo(null)
    const user = userEvent.setup()
    renderSection(JSON.stringify([configuredEntries[0]]))

    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const dialog = await screen.findByRole('dialog')
    const visibility = within(dialog).getByRole('switch', {
      name: 'Show / Hide',
    })
    expect(visibility).toBeChecked()
    visibility.focus()
    await user.keyboard(' ')
    expect(visibility).not.toBeChecked()
    await user.click(within(dialog).getByRole('button', { name: 'Update' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const row = screen.getByText(configuredEntries[0].url).closest('tr')
    expect(row).not.toBeNull()
    expect(within(row as HTMLElement).getByText('Hidden')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(put.spy).toHaveBeenCalled())
    const body = put.spy.mock.calls[0][1] as { value: string }
    expect(JSON.parse(body.value)).toEqual([
      { ...configuredEntries[0], hidden: true },
    ])
  })

  it('keeps hidden addresses editable and saves unhiding', async () => {
    const put = savedApiInfo(null)
    const user = userEvent.setup()
    renderSection(JSON.stringify([{ ...configuredEntries[0], hidden: true }]))

    const row = screen.getByText(configuredEntries[0].url).closest('tr')
    expect(row).not.toBeNull()
    expect(within(row as HTMLElement).getByText('Hidden')).toBeVisible()
    await user.click(
      within(row as HTMLElement).getByRole('button', { name: 'Edit' })
    )
    const dialog = await screen.findByRole('dialog')
    const visibility = within(dialog).getByRole('switch', {
      name: 'Show / Hide',
    })
    expect(visibility).not.toBeChecked()
    await user.click(visibility)
    await user.click(within(dialog).getByRole('button', { name: 'Update' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByText('Hidden')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(put.spy).toHaveBeenCalled())
    const body = put.spy.mock.calls[0][1] as { value: string }
    expect(JSON.parse(body.value)).toEqual([
      { ...configuredEntries[0], hidden: false },
    ])
  })

  it('selects one authorized instance for multiple API domains without changing ids', async () => {
    const put = savedApiInfo(null)
    const user = userEvent.setup()
    renderSection()

    expect(await screen.findByText('https://primary.example.com')).toBeVisible()
    expect(screen.getByText('https://secondary.example.com')).toBeVisible()
    expect(api.get).not.toHaveBeenCalled()

    const secondaryRow = screen
      .getByText('https://secondary.example.com')
      .closest('tr')
    expect(secondaryRow).not.toBeNull()
    await user.click(
      within(secondaryRow as HTMLElement).getByRole('button', { name: 'Edit' })
    )
    const dialog = await screen.findByRole('dialog', {
      name: 'Edit API Shortcut',
    })
    const binding = within(dialog).getByRole('combobox', { name: 'Instance' })
    expect(binding).toHaveTextContent('Unbound')
    expect(
      within(dialog).queryByRole('textbox', { name: 'Instance' })
    ).toBeNull()
    await user.click(binding)
    await user.click(
      await screen.findByRole('option', { name: 'node-a (Online)' })
    )
    expect(api.get).toHaveBeenCalledWith('/api/system-info/instances')
    expect(binding).toHaveTextContent('node-a (Online)')
    await user.click(within(dialog).getByRole('button', { name: 'Update' }))
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))

    await waitFor(() => {
      expect(put.spy).toHaveBeenCalled()
    })
    const body = put.spy.mock.calls[0][1] as { key: string; value: string }
    expect(body.key).toBe('console_setting.api_info')
    const stored = JSON.parse(body.value) as Array<Record<string, unknown>>
    expect(stored.map((entry) => entry.node_name)).toEqual(['node-a', 'node-a'])
    expect(stored.map((entry) => entry.id)).toEqual([7, 12])
  })

  it('reorders entries without changing their persistent ids', async () => {
    const put = savedApiInfo(null)
    renderSection()

    expect(await screen.findByText('https://primary.example.com')).toBeVisible()

    // Move the second entry up.
    const rows = screen.getAllByRole('row')
    const secondaryRow = rows.find((row) =>
      within(row).queryByText('https://secondary.example.com')
    )
    expect(secondaryRow).toBeDefined()
    await userEvent.click(
      within(secondaryRow as HTMLElement).getByRole('button', {
        name: 'Move up',
      })
    )

    await userEvent.click(screen.getByRole('button', { name: 'Save Settings' }))

    await waitFor(() => {
      expect(put.spy).toHaveBeenCalled()
    })
    const body = put.spy.mock.calls[0][1] as { value: string }
    const stored = JSON.parse(body.value) as Array<Record<string, unknown>>
    // New order, same identities: reordering must never re-key an entry.
    expect(stored.map((entry) => entry.url)).toEqual([
      'https://secondary.example.com',
      'https://primary.example.com',
    ])
    expect(stored.map((entry) => entry.id)).toEqual([12, 7])
  })

  it('assigns a persistent id to a legacy entry that has none', async () => {
    const put = savedApiInfo(null)
    const legacy = [
      {
        url: 'https://legacy.example.com',
        route: 'Legacy',
        description: 'No id yet',
        color: 'blue',
      },
    ]
    renderSection(JSON.stringify(legacy))

    expect(await screen.findByText('https://legacy.example.com')).toBeVisible()

    await userEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await userEvent.click(screen.getByRole('button', { name: 'Update' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save Settings' }))

    await waitFor(() => {
      expect(put.spy).toHaveBeenCalled()
    })
    const body = put.spy.mock.calls[0][1] as { value: string }
    const stored = JSON.parse(body.value) as Array<Record<string, unknown>>
    // A stable positive id is persisted so future consumers stop depending on
    // array position.
    expect(stored[0].id).toBe(1)
  })

  it('gives two legacy rows distinct ids so one edit cannot touch both', async () => {
    // Two rows saved before ids existed. Sharing one id would make an edit or a
    // delete hit every legacy row at once.
    const legacy = [
      {
        id: 4,
        url: 'https://kept.example.com',
        route: 'Kept',
        description: 'Has an id',
        color: 'blue',
      },
      {
        url: 'https://legacy-one.example.com',
        route: 'Legacy One',
        description: 'No id',
        color: 'green',
      },
      {
        url: 'https://legacy-two.example.com',
        route: 'Legacy Two',
        description: 'No id either',
        color: 'red',
      },
    ]
    const put = savedApiInfo(null)
    renderSection(JSON.stringify(legacy))

    expect(
      await screen.findByText('https://legacy-one.example.com')
    ).toBeVisible()
    expect(screen.getByText('https://legacy-two.example.com')).toBeVisible()

    // Edit exactly one legacy row. Only that row may change.
    const oneRow = screen
      .getByText('https://legacy-one.example.com')
      .closest('tr')
    expect(oneRow).not.toBeNull()
    await userEvent.click(
      within(oneRow as HTMLElement).getByRole('button', { name: 'Edit' })
    )
    const description = await screen.findByLabelText('Description')
    await userEvent.clear(description)
    await userEvent.type(description, 'Edited legacy row')
    // The edit dialog submits with "Update".
    await userEvent.click(screen.getByRole('button', { name: 'Update' }))

    await userEvent.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => {
      expect(put.spy).toHaveBeenCalled()
    })
    const body = put.spy.mock.calls[0][1] as { value: string }
    const stored = JSON.parse(body.value) as Array<Record<string, unknown>>

    // Distinct ids above the existing maximum, existing id preserved.
    expect(stored.map((entry) => entry.id)).toEqual([4, 5, 6])
    expect(stored[0].description).toBe('Has an id')
    expect(stored[1].description).toBe('Edited legacy row')
    expect(stored[2].description).toBe('No id either')
  })

  it('deletes only the selected legacy row', async () => {
    const legacy = [
      {
        url: 'https://legacy-one.example.com',
        route: 'Legacy One',
        description: 'First legacy',
        color: 'green',
      },
      {
        url: 'https://legacy-two.example.com',
        route: 'Legacy Two',
        description: 'Second legacy',
        color: 'red',
      },
    ]
    const put = savedApiInfo(null)
    renderSection(JSON.stringify(legacy))

    expect(
      await screen.findByText('https://legacy-one.example.com')
    ).toBeVisible()

    const twoRow = screen
      .getByText('https://legacy-two.example.com')
      .closest('tr')
    expect(twoRow).not.toBeNull()
    await userEvent.click(
      within(twoRow as HTMLElement).getByRole('button', { name: 'Open menu' })
    )
    await userEvent.click(
      await screen.findByRole('menuitem', { name: 'Delete' })
    )
    // Confirm in the alert dialog, which also uses "Delete" as its action.
    await userEvent.click(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Delete',
      })
    )

    await userEvent.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => {
      expect(put.spy).toHaveBeenCalled()
    })
    const body = put.spy.mock.calls[0][1] as { value: string }
    const stored = JSON.parse(body.value) as Array<Record<string, unknown>>
    // Only the chosen row is gone; the sibling legacy row survives with its own
    // distinct id.
    expect(stored.map((entry) => entry.url)).toEqual([
      'https://legacy-one.example.com',
    ])
    expect(stored[0].id).toBe(1)
  })

  it.each([
    { nodeName: 'node-stale', label: 'node-stale (Stale)' },
    { nodeName: 'node-missing', label: 'node-missing (Unavailable)' },
  ])(
    'preserves the configured $nodeName binding while editing',
    async ({ nodeName, label }) => {
      const put = savedApiInfo(null)
      const user = userEvent.setup()
      renderSection(
        JSON.stringify([{ ...configuredEntries[0], node_name: nodeName }])
      )

      await user.click(screen.getByRole('button', { name: 'Edit' }))
      const binding = screen.getByRole('combobox', { name: 'Instance' })
      await waitFor(() => expect(binding).toHaveTextContent(label))
      await user.click(binding)
      expect(await screen.findByRole('option', { name: label })).toBeVisible()
      await user.keyboard('{Escape}')
      await user.click(screen.getByRole('button', { name: 'Update' }))
      await user.click(screen.getByRole('button', { name: 'Save Settings' }))
      await waitFor(() => expect(put.spy).toHaveBeenCalled())
      const body = put.spy.mock.calls[0][1] as { value: string }
      expect(JSON.parse(body.value)[0]).toMatchObject({
        id: 7,
        node_name: nodeName,
      })
    }
  )

  it('clears a binding only when Unbound is explicitly chosen', async () => {
    const put = savedApiInfo(null)
    const user = userEvent.setup()
    renderSection(JSON.stringify([configuredEntries[0]]))

    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const binding = screen.getByRole('combobox', { name: 'Instance' })
    await waitFor(() => expect(binding).toHaveTextContent('node-a (Online)'))
    await user.click(binding)
    await user.click(await screen.findByRole('option', { name: 'Unbound' }))
    expect(binding).toHaveTextContent('Unbound')
    await user.click(screen.getByRole('button', { name: 'Update' }))
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(put.spy).toHaveBeenCalled())
    const body = put.spy.mock.calls[0][1] as { value: string }
    expect(JSON.parse(body.value)[0]).not.toHaveProperty('node_name')
  })

  it('keeps the configured binding during loading and after a network failure', async () => {
    let rejectList!: (reason: Error) => void
    const pending = new Promise<never>((_resolve, reject) => {
      rejectList = reject
    })
    vi.mocked(api.get).mockReturnValueOnce(pending)
    const put = savedApiInfo(null)
    const user = userEvent.setup()
    renderSection(JSON.stringify([configuredEntries[0]]))

    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const binding = screen.getByRole('combobox', { name: 'Instance' })
    expect(await screen.findByText('Loading...')).toBeVisible()
    expect(binding).toHaveTextContent('node-a (Unknown)')
    await act(async () => {
      rejectList(new Error('offline'))
    })
    expect(
      await screen.findByText('We could not load instances.')
    ).toBeVisible()
    expect(binding).toHaveTextContent('node-a (Unknown)')
    await user.click(screen.getByRole('button', { name: 'Update' }))
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(put.spy).toHaveBeenCalled())
    const body = put.spy.mock.calls[0][1] as { value: string }
    expect(JSON.parse(body.value)[0]).toMatchObject({ node_name: 'node-a' })
  })

  it('treats a rejected instance response as an error and retries without changing the binding', async () => {
    vi.mocked(api.get).mockResolvedValueOnce({
      data: { success: false, message: 'Unavailable', data: instances },
    })
    const user = userEvent.setup()
    renderSection(JSON.stringify([configuredEntries[0]]))

    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const binding = screen.getByRole('combobox', { name: 'Instance' })
    expect(
      await screen.findByText('We could not load instances.')
    ).toBeVisible()
    expect(binding).toHaveTextContent('node-a (Unknown)')
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(binding).toHaveTextContent('node-a (Online)'))
    expect(screen.queryByText('We could not load instances.')).toBeNull()
  })

  it.each([ROLE.USER, ROLE.ADMIN])(
    'does not request or expose cached instance choices for role %s',
    async (role) => {
      useAuthStore.getState().auth.setUser({ id: 2, username: 'viewer', role })
      client.setQueryData(
        ['system-info', 'instances', 2, role, false],
        [{ node_name: 'private-node', status: 'online' }]
      )
      const user = userEvent.setup()
      renderSection(JSON.stringify([configuredEntries[0]]))

      await user.click(screen.getByRole('button', { name: 'Edit' }))
      const binding = screen.getByRole('combobox', { name: 'Instance' })
      expect(binding).toBeDisabled()
      expect(binding).toHaveTextContent('node-a (Unknown)')
      expect(screen.queryByText(/private-node/)).toBeNull()
      expect(api.get).not.toHaveBeenCalled()
    }
  )

  it('discards another root user instance choices and hides them after demotion', async () => {
    let finishNext!: (response: {
      data: { success: boolean; data: typeof instances }
    }) => void
    const nextList = new Promise<{
      data: { success: boolean; data: typeof instances }
    }>((resolve) => {
      finishNext = resolve
    })
    const user = userEvent.setup()
    renderSection(JSON.stringify([configuredEntries[0]]))
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    let binding = screen.getByRole('combobox', { name: 'Instance' })
    await user.click(binding)
    expect(
      await screen.findByRole('option', { name: 'node-stale (Stale)' })
    ).toBeVisible()
    vi.mocked(api.get).mockReturnValueOnce(nextList)

    act(() => {
      useAuthStore.getState().auth.setUser({ ...rootUser, id: 2 })
    })
    binding = screen.getByRole('combobox', { name: 'Instance' })
    expect(binding).toHaveTextContent('node-a (Unknown)')
    await user.click(binding)
    expect(
      screen.queryByRole('option', { name: 'node-stale (Stale)' })
    ).toBeNull()
    await user.keyboard('{Escape}')
    act(() => {
      useAuthStore.getState().auth.setUser({
        id: 2,
        username: 'viewer',
        role: ROLE.USER,
      })
    })
    binding = screen.getByRole('combobox', { name: 'Instance' })
    expect(binding).toBeDisabled()
    await act(async () => {
      finishNext({
        data: {
          success: true,
          data: [{ ...instances[1], node_name: 'late-private-node' }],
        },
      })
    })
    expect(binding).toHaveTextContent('node-a (Unknown)')
    expect(screen.queryByText(/late-private-node|node-stale/)).toBeNull()
    expect(api.get).toHaveBeenCalledTimes(2)
  })

  it('shows the instance binding column and an unbound entry as unbound', async () => {
    renderSection()

    expect(await screen.findByText('https://primary.example.com')).toBeVisible()
    expect(screen.getByText('node-a')).toBeVisible()
    expect(screen.getByText('Unbound')).toBeVisible()
  })
})
