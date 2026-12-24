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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError } from 'axios'
import i18next, { createInstance } from 'i18next'
import { useEffect, useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, expect, test, vi } from 'vitest'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet'
import enLocale from '@/i18n/locales/en.json'
import frLocale from '@/i18n/locales/fr.json'
import jaLocale from '@/i18n/locales/ja.json'
import ruLocale from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTWLocale from '@/i18n/locales/zh-TW.json'
import zhLocale from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import { useKeyManagerPreferencesStore } from '@/stores/key-manager-preferences-store'

import { channelsQueryKeys } from '../../lib'
import {
  channelSchema,
  type Channel,
  type ChannelBudgetView,
  type KeyConcurrencyGroup,
  type KeyStatus,
} from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { MultiKeyConcurrencyEditor } from '../dialogs/multi-key-concurrency-editor'
import { MultiKeyManageDialog } from '../dialogs/multi-key-manage-dialog'
import { MultiKeyModelsEditor } from '../dialogs/multi-key-models-editor'

afterEach(async () => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
  useKeyManagerPreferencesStore.setState({ statusFilter: null })
  localStorage.removeItem('newapi:key-manager:v1:status')
  await i18next.changeLanguage('en')
})

const multiKeyChannel = {
  id: 7,
  type: 61,
  key: '',
  name: 'Account Live',
  status: 1,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  channel_info: {
    is_multi_key: true,
    multi_key_size: 2,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
}

function keyStatusResponse(keys: KeyStatus[]) {
  const enabled = keys.filter((key) => key.status === 1).length
  return {
    data: {
      success: true,
      data: {
        keys,
        revision: 10,
        quota_supported: keys.some((key) => key.quota?.ledger_enabled === true),
        total: keys.length,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: enabled,
        manual_disabled_count: 0,
        auto_disabled_count: keys.length - enabled,
      },
    },
  }
}

async function selectKeyMenuAction(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
  row?: HTMLElement
): Promise<void> {
  const trigger = row
    ? within(row).getByRole('button', { name: 'Open menu' })
    : await screen.findByRole('button', { name: 'Open menu' })
  await user.click(trigger)
  const menu = await screen.findByRole('menu')
  await user.click(within(menu).getByRole('menuitem', { name }))
}

function OpenDialog(props: { channel: Channel; open?: boolean }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return (
    <MultiKeyManageDialog open={props.open ?? true} onOpenChange={() => {}} />
  )
}

test.each([
  {
    status: 1,
    label: 'Disable',
    action: 'disable_key',
    color: 'text-destructive',
  },
  { status: 2, label: 'Enable', action: 'enable_key', color: 'text-success' },
  { status: 3, label: 'Enable', action: 'enable_key', color: 'text-success' },
])(
  'R35 the $label power action immediately targets its stable Key and is disabled while status $status is pending',
  async ({ status, label, action, color }) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let currentKey = { ...editableAllocation, status }
    let finish!: (value: { data: { success: boolean } }) => void
    const pending = new Promise<{ data: { success: boolean } }>((resolve) => {
      finish = resolve
    })
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse([currentKey])
        }
        return pending
      })
    const success = vi.spyOn(toast, 'success')
    const user = userEvent.setup()
    const client = new QueryClient()
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    render(
      <QueryClientProvider client={client}>
        <ChannelsProvider>
          <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const row = await screen.findByRole('row', {
      name: /^9007199254740995 /,
    })
    const power = within(row).getByRole('button', { name: label })
    expect(power).toHaveClass(color)
    expect(power.textContent).toBe('')
    power.focus()
    await user.keyboard('{Enter}')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action,
          key_entry_id: editableAllocation.id,
          expected_rev: 4,
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    expect(power).toBeDisabled()
    expect(power).toHaveAttribute('aria-busy', 'true')
    await user.click(power)
    expect(post).toHaveBeenCalledTimes(2)
    expect(success).not.toHaveBeenCalled()
    currentKey = { ...currentKey, status: status === 1 ? 2 : 1, rev: 5 }
    await act(async () => {
      finish({ data: { success: true } })
      await pending
    })
    const nextLabel = status === 1 ? 'Enable' : 'Disable'
    await waitFor(() =>
      expect(screen.getByRole('button', { name: nextLabel })).toBeEnabled()
    )
    expect(success).toHaveBeenCalled()
    expect(screen.getByRole('dialog').contains(document.activeElement)).toBe(
      true
    )
    expect(post).toHaveBeenCalledTimes(3)
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: channelsQueryKeys.lists(),
    })
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: channelsQueryKeys.pluginCredentials(7),
    })
  }
)

test.each([
  { outcome: 'rejection', status: 1, label: 'Disable', action: 'disable_key' },
  { outcome: 'conflict', status: 2, label: 'Enable', action: 'enable_key' },
] as const)(
  'R35 immediate $label handles $outcome without replaying its mutation',
  async ({ outcome, status, label, action }) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let rejected = false
    const error = vi.spyOn(toast, 'error')
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse([
            {
              ...editableAllocation,
              status: rejected && outcome === 'conflict' ? 3 : status,
              rev: rejected ? 6 : 4,
              reason:
                rejected && outcome === 'conflict'
                  ? 'Server-disabled account'
                  : '',
            },
          ])
        }
        rejected = true
        if (outcome === 'rejection') throw new Error('Power change rejected')
        return {
          data: {
            success: false,
            error_code: 'channel_key_revision_conflict',
            message: 'Channel key configuration changed, reload and retry',
          },
        }
      })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await userEvent
      .setup()
      .click(await screen.findByRole('button', { name: label }))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await waitFor(() => expect(error).toHaveBeenCalled())
    if (outcome === 'conflict') {
      expect(await screen.findByText('Server-disabled account')).toBeVisible()
    }
    await waitFor(() =>
      expect(screen.getByRole('button', { name: label })).toBeEnabled()
    )
    expect(screen.getByRole('button', { name: label })).not.toHaveAttribute(
      'aria-busy'
    )
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action === action
      )
    ).toHaveLength(1)
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      )
    ).toHaveLength(outcome === 'conflict' ? 2 : 1)
  }
)

test.each(['success', 'conflict'] as const)(
  'R35 a previous channel power result ignores its late %s without reloading the current manager',
  async (outcome) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let finish!: (value: {
      data: { success: boolean; error_code?: string }
    }) => void
    const pending = new Promise<Parameters<typeof finish>[0]>((resolve) => {
      finish = resolve
    })
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as { action: string; channel_id: number }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([
            {
              ...editableAllocation,
              id: request.channel_id === 7 ? '1001' : '2001',
              name:
                request.channel_id === 7 ? 'Old account' : 'Current account',
            },
          ])
        }
        return pending
      })
    const success = vi.spyOn(toast, 'success')
    const error = vi.spyOn(toast, 'error')
    const client = new QueryClient()
    const first = channelSchema.parse(multiKeyChannel)
    const second = channelSchema.parse({
      ...multiKeyChannel,
      id: 8,
      name: 'Current Channel',
    })
    const view = (channel: Channel) => (
      <QueryClientProvider client={client}>
        <ChannelsProvider>
          <OpenDialog channel={channel} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const { rerender } = render(view(first))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Disable' }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    rerender(view(second))
    expect(await screen.findByText('Current account')).toBeVisible()
    await act(async () => {
      finish({
        data: {
          success: outcome === 'success',
          error_code:
            outcome === 'conflict'
              ? 'channel_key_revision_conflict'
              : undefined,
        },
      })
      await pending
    })
    expect(screen.getByText('Current account')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Disable' })).toBeEnabled()
    expect(success).not.toHaveBeenCalled()
    expect(error).not.toHaveBeenCalled()
    expect(post).toHaveBeenCalledTimes(3)
  }
)

test.each([
  { label: 'Delete', action: 'delete_key', bulk: false },
  { label: 'Enable All', action: 'enable_all_keys', bulk: true },
  { label: 'Disable All', action: 'disable_all_keys', bulk: true },
  { label: 'Delete Auto-Disabled', action: 'delete_disabled_keys', bulk: true },
])(
  'R35 $label still requires confirmation before its existing request',
  async ({ label, action, bulk }) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const keys = [
      editableAllocation,
      { ...editableAllocation, id: '9007199254740997', index: 2, status: 3 },
    ]
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse(keys)
        }
        return { data: { success: true } }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const row = await screen.findByRole('row', { name: /^9007199254740995 / })
    const trigger = bulk
      ? screen.getByRole('button', { name: label })
      : within(row).getByRole('button', { name: 'Open menu' })
    await user.click(trigger)
    if (!bulk) {
      await user.click(await screen.findByRole('menuitem', { name: label }))
    }
    let confirmation = await screen.findByRole('alertdialog', {
      name: 'Confirm Action',
    })
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(
      within(confirmation).getByRole('button', { name: 'Cancel' })
    )
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(post).toHaveBeenCalledTimes(1)
    if (!bulk) {
      await user.click(trigger)
      await user.click(await screen.findByRole('menuitem', { name: label }))
    } else {
      await user.click(trigger)
    }
    confirmation = await screen.findByRole('alertdialog', {
      name: 'Confirm Action',
    })
    await user.click(
      within(confirmation).getByRole('button', { name: 'Continue' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining(
          bulk
            ? { channel_id: 7, action, expected_revision: 10 }
            : {
                channel_id: 7,
                action,
                key_entry_id: editableAllocation.id,
                expected_rev: 4,
              }
        ),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
  }
)

test.each([
  { language: 'en', addLabel: 'Add key', idLabel: 'Key ID' },
  { language: 'zh', addLabel: '添加密钥', idLabel: /^密钥\s*ID$/ },
  { language: 'zh-TW', addLabel: '新增金鑰', idLabel: '金鑰 ID' },
  { language: 'fr', addLabel: 'Ajouter une clé', idLabel: 'ID de clé' },
  { language: 'ja', addLabel: 'キーを追加', idLabel: 'キー ID' },
  { language: 'ru', addLabel: 'Добавить ключ', idLabel: 'ID ключа' },
  { language: 'vi', addLabel: 'Thêm khóa', idLabel: 'ID khóa' },
])(
  'R35 $language uses Key wording for the add action, title, confirm and ID header',
  async ({ language, addLabel, idLabel }) => {
    const translated = createInstance()
    await translated.init({
      lng: language,
      fallbackLng: 'en',
      resources: {
        en: { translation: enLocale.translation },
        zh: { translation: zhLocale.translation },
        'zh-TW': { translation: zhTWLocale.translation },
        fr: { translation: frLocale.translation },
        ja: { translation: jaLocale.translation },
        ru: { translation: ruLocale.translation },
        vi: { translation: viLocale.translation },
      },
      initAsync: false,
    })
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue(keyStatusResponse([editableAllocation]))
    const { unmount } = render(
      <I18nextProvider i18n={translated}>
        <QueryClientProvider client={new QueryClient()}>
          <ChannelsProvider>
            <OpenDialog
              channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
            />
          </ChannelsProvider>
        </QueryClientProvider>
      </I18nextProvider>
    )
    expect(
      await screen.findByRole('columnheader', { name: idLabel })
    ).toBeVisible()
    const manager = screen.getByRole('dialog')
    expect(manager).not.toHaveTextContent(/allocation|分配条目/i)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: addLabel }))
    const addition = await screen.findByRole('alertdialog', { name: addLabel })
    expect(
      within(addition).getByRole('button', { name: addLabel })
    ).toBeDisabled()
    expect(addition).not.toHaveTextContent(/allocation|分配条目/i)
    expect(
      within(addition).getByLabelText(translated.t('Upstream Key'))
    ).toHaveValue('')

    unmount()
    post.mockResolvedValue(
      keyStatusResponse([{ ...editableAllocation, index: 0 }])
    )
    render(
      <I18nextProvider i18n={translated}>
        <QueryClientProvider client={new QueryClient()}>
          <ChannelsProvider>
            <OpenDialog
              channel={channelSchema.parse({
                ...multiKeyChannel,
                type: 1,
                channel_info: {
                  ...multiKeyChannel.channel_info,
                  is_multi_key: false,
                  multi_key_size: 1,
                },
              })}
            />
          </ChannelsProvider>
        </QueryClientProvider>
      </I18nextProvider>
    )
    const singleManager = await screen.findByRole('alertdialog', {
      name: translated.t('Multi-Key Management'),
    })
    expect(within(singleManager).getByText(idLabel)).toBeVisible()
    expect(singleManager).not.toHaveTextContent(translated.t('Allocation ID'))
    await user.click(
      within(singleManager).getByRole('button', {
        name: translated.t('Key concurrency limit'),
      })
    )
    const concurrency = await screen.findByRole('dialog', {
      name: translated.t('Edit Key'),
    })
    const description = `${translated.t('Key ID')}: ${editableAllocation.id}`
    expect(concurrency).toHaveAccessibleDescription(description)
    expect(within(concurrency).getByText(description)).toBeVisible()
    expect(concurrency).not.toHaveTextContent(translated.t('Allocation ID'))
    expect(
      post.mock.calls.every(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      )
    ).toBe(true)
  }
)

test('operating permission controls power separately from sensitive menu edits', async () => {
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'operator',
    role: ROLE.ADMIN,
    permissions: {
      admin_permissions: {
        channel: { operate: false, sensitive_write: false },
      },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(keyStatusResponse([editableAllocation]))
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const power = await screen.findByRole('button', { name: 'Disable' })
  expect(power).toBeDisabled()
  await user.click(power)
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  const menu = await screen.findByRole('menu')
  for (const name of [
    'Edit',
    'Model Mapping',
    'Edit Key routing',
    'Bind User',
  ]) {
    expect(within(menu).getByRole('menuitem', { name })).toHaveAttribute(
      'aria-disabled',
      'true'
    )
  }
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  )
  await act(async () => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'operator',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: {
          channel: { operate: true, sensitive_write: false },
        },
      },
    })
  })
  expect(screen.getByRole('button', { name: 'Disable' })).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  const restrictedMenu = await screen.findByRole('menu')
  for (const name of [
    'Edit',
    'Model Mapping',
    'Edit Key routing',
    'Bind User',
  ]) {
    expect(
      within(restrictedMenu).getByRole('menuitem', { name })
    ).toHaveAttribute('aria-disabled', 'true')
  }
  expect(post).toHaveBeenCalledTimes(1)
})

test('the bound Key menu offers Unbind and confirms before clearing only its own binding', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'get_key_status') {
      return keyStatusResponse([
        { ...editableAllocation, id: '9007199254740993', index: 0, rev: 2 },
        { ...editableAllocation, user_id: 12, username: 'alice' },
      ])
    }
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', {
    name: /^9007199254740995 /,
  })
  expect(
    within(row).queryByRole('button', { name: 'Unbind' })
  ).not.toBeInTheDocument()
  await selectKeyMenuAction(user, 'Unbind', row)
  const confirmation = await screen.findByRole('alertdialog', {
    name: 'Unbind User',
  })
  expect(post).toHaveBeenCalledTimes(1)
  await user.click(
    within(confirmation).getByRole('button', { name: 'Continue' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_user',
        key_entry_id: editableAllocation.id,
        expected_rev: 4,
        user_id: 0,
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test.each([1, 14])(
  'type %s saves a Key protocol through the single Edit Key editor and uses the returned revision',
  async (type) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const keys: KeyStatus[] = [
      {
        id: '9007199254740993',
        rev: 2,
        index: 0,
        status: 1,
        key_preview: 'same…key',
        upstream_protocol: 'inherit',
      },
      {
        id: '9007199254740995',
        rev: 4,
        index: 1,
        status: 1,
        key_preview: 'same…key',
        upstream_protocol: 'inherit',
      },
    ]
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as { action: string; upstream_protocol?: string }
        if (request.action === 'get_key_status') return keyStatusResponse(keys)
        keys[1] = {
          ...keys[1],
          rev: 9,
          upstream_protocol:
            request.upstream_protocol as KeyStatus['upstream_protocol'],
        }
        return {
          data: {
            success: true,
            data: {
              revision: 11,
              key_entry_id: '9007199254740995',
              rev: 9,
              upstream_protocol: request.upstream_protocol,
            },
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({ ...multiKeyChannel, type })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const row = await screen.findByRole('row', {
      name: /^9007199254740995 /,
    })
    await selectKeyMenuAction(user, 'Edit', row)
    let editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    let protocol = within(editor).getByRole('combobox', {
      name: 'Upstream protocol',
    })
    expect(protocol).toHaveTextContent('Inherit existing routing')
    await user.click(protocol)
    await user.click(
      await screen.findByRole('option', {
        name: 'Anthropic Messages (/v1/messages)',
      })
    )
    expect(protocol).toHaveTextContent('Anthropic Messages (/v1/messages)')
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: '9007199254740995',
          expected_rev: 4,
          upstream_protocol: 'messages',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(keys[0].upstream_protocol).toBe('inherit')
    await selectKeyMenuAction(user, 'Edit', row)
    editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    protocol = within(editor).getByRole('combobox', {
      name: 'Upstream protocol',
    })
    expect(protocol).toHaveTextContent('Anthropic Messages (/v1/messages)')
    await user.click(protocol)
    await user.click(
      await screen.findByRole('option', { name: 'Inherit existing routing' })
    )
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: '9007199254740995',
          expected_rev: 9,
          upstream_protocol: 'inherit',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
  }
)
test.each([1, 14])(
  'a type %s single-Key protocol stays editable without an active ledger',
  async (type) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { ledger_enabled: false } },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as { action: string }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([
            { id: '9007199254740995', rev: 4, index: 0, status: 1 },
          ])
        }
        return {
          data: {
            success: true,
            data: {
              revision: 11,
              key_entry_id: '9007199254740995',
              rev: 5,
              upstream_protocol: 'responses',
            },
          },
        }
      })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type,
              channel_info: {
                is_multi_key: false,
                multi_key_size: 1,
                multi_key_polling_index: 0,
                multi_key_mode: 'random',
              },
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    const manager = await screen.findByRole('alertdialog', {
      name: 'Multi-Key Management',
    })
    await user.click(within(manager).getByRole('button', { name: 'Edit' }))
    const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    const protocol = within(editor).getByRole('combobox', {
      name: 'Upstream protocol',
    })
    expect(protocol).toBeEnabled()
    await user.click(protocol)
    await user.click(
      await screen.findByRole('option', { name: 'Responses only' })
    )
    expect(protocol).toHaveTextContent('Responses only')
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: '9007199254740995',
          expected_rev: 4,
          upstream_protocol: 'responses',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
  }
)

test.each([1, 14, 3])(
  'a type %s single-Key name saves, clears and cancels with its current allocation revision and independent remark',
  async (type) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let currentKey: KeyStatus = {
      id: '9007199254740995',
      rev: 4,
      index: 0,
      status: 1,
      name: 'Single account',
      remark: 'Keep allocation note',
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as {
          action: string
          key_entry_id?: string
          name?: string
        }
        if (request.action === 'get_key_status') {
          const response = keyStatusResponse([currentKey])
          response.data.data.revision = (currentKey.rev ?? 4) + 6
          return response
        }
        if (request.action === 'set_key_configuration') {
          currentKey = {
            ...currentKey,
            rev: (currentKey.rev ?? 4) + 1,
            name: request.name,
          }
          return {
            data: {
              success: true,
              data: {
                revision: (currentKey.rev ?? 4) + 6,
                key_entry_id: request.key_entry_id,
                rev: currentKey.rev,
                name: currentKey.name,
              },
            },
          }
        }
        return { data: { success: true } }
      })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type,
              key: 'single-key-secret-not-for-display',
              channel_info: {
                is_multi_key: false,
                key_entry_revision: 10,
                multi_key_size: 1,
                multi_key_polling_index: 0,
                multi_key_mode: 'random',
              },
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const manager = await screen.findByRole('alertdialog', {
      name: 'Multi-Key Management',
    })
    expect(await within(manager).findByText('Single account')).toBeVisible()
    expect(manager).not.toHaveTextContent('single-key-secret-not-for-display')
    expect(within(manager).getByLabelText('Upstream Key')).toHaveValue('')
    expect(
      within(manager).getByRole('button', { name: 'Add key' })
    ).toBeDisabled()

    await user.click(within(manager).getByRole('button', { name: 'Edit' }))
    let editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    await user.clear(within(editor).getByRole('textbox', { name: 'Name' }))
    await user.type(
      within(editor).getByRole('textbox', { name: 'Name' }),
      'Discard single name'
    )
    await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action !== 'get_key_status'
      )
    ).toHaveLength(0)
    expect(within(manager).getByText('Single account')).toBeVisible()
    await waitFor(() =>
      expect(manager.contains(document.activeElement)).toBe(true)
    )

    await user.click(within(manager).getByRole('button', { name: 'Edit' }))
    editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    const input = within(editor).getByRole('textbox', { name: 'Name' })
    expect(input).toHaveValue('Single account')
    await user.clear(input)
    await user.type(input, 'Renamed single account')
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: '9007199254740995',
          expected_rev: 4,
          name: 'Renamed single account',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(
      await within(manager).findByText('Renamed single account')
    ).toBeVisible()
    await waitFor(() =>
      expect(
        within(manager).getByRole('button', { name: 'Edit' })
      ).toBeEnabled()
    )
    expect(currentKey.remark).toBe('Keep allocation note')

    await user.click(within(manager).getByRole('button', { name: 'Edit' }))
    editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    await user.clear(within(editor).getByRole('textbox', { name: 'Name' }))
    expect(within(editor).getByRole('textbox', { name: 'Name' })).toHaveValue(
      ''
    )
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: '9007199254740995',
          expected_rev: 5,
          name: '',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(currentKey).toMatchObject({
      id: '9007199254740995',
      rev: 6,
      name: '',
      remark: 'Keep allocation note',
    })
    expect(await within(manager).findByText('-')).toBeVisible()
    expect(within(manager).getByLabelText('Upstream Key')).toHaveValue('')
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action !== 'get_key_status'
      )
    ).toHaveLength(2)
    expect(put).not.toHaveBeenCalled()
    await user.type(
      within(manager).getByLabelText('Upstream Key'),
      'new-allocation'
    )
    await user.click(within(manager).getByRole('button', { name: 'Add key' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/channel/',
        {
          id: 7,
          key: 'new-allocation',
          key_mode: 'append',
          to_multi_key: true,
          expected_revision: 12,
        },
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
  }
)

test.each([
  { permission: false, id: '31', rev: 2 },
  { permission: true, id: '031', rev: 2 },
  { permission: true, id: '31', rev: 0 },
])(
  'a single-Key name is read-only with sensitive permission $permission and allocation $id revision $rev',
  async ({ permission, id, rev }) => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'operator',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: {
          channel: { operate: true, sensitive_write: permission },
        },
      },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue(
        keyStatusResponse([
          { id, rev, index: 0, status: 1, name: 'Visible name' },
        ])
      )
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 1,
              channel_info: { is_multi_key: false, multi_key_size: 1 },
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    expect(await screen.findByText('Visible name')).toBeVisible()
    const edit = screen.getByRole('button', { name: 'Edit' })
    expect(edit).toBeDisabled()
    await userEvent.setup().click(edit)
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
    expect(
      post.mock.calls.every(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      )
    ).toBe(true)
  }
)

test('a failed single-Key protocol load exposes retry without fabricating an inherited row', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { ledger_enabled: false } },
  })
  vi.spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Failed to load key status' },
    })
    .mockResolvedValue(
      keyStatusResponse([
        { id: '31', rev: 2, index: 0, status: 1, upstream_protocol: 'chat' },
      ])
    )
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            type: 1,
            channel_info: {
              is_multi_key: false,
              multi_key_size: 1,
              multi_key_polling_index: 0,
              multi_key_mode: 'random',
            },
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  expect(await screen.findByText('Failed to load key status')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Edit' })).not.toBeInTheDocument()
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  const manager = await screen.findByRole('alertdialog', {
    name: 'Multi-Key Management',
  })
  await user.click(within(manager).getByRole('button', { name: 'Edit' }))
  expect(
    within(await screen.findByRole('dialog', { name: 'Edit Key' })).getByRole(
      'combobox',
      { name: 'Upstream protocol' }
    )
  ).toHaveTextContent('Chat Completions only')
})

test('protocol conflict reloads the authoritative row instead of retaining the rejected selection', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let conflicted = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'get_key_status') {
      return keyStatusResponse([
        {
          id: '31',
          rev: conflicted ? 6 : 2,
          index: 0,
          status: 1,
          upstream_protocol: conflicted ? 'chat' : 'inherit',
        },
      ])
    }
    conflicted = true
    return {
      data: {
        success: false,
        error_code: 'channel_key_revision_conflict',
        message: 'Channel key configuration changed, reload and retry',
      },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await selectKeyMenuAction(user, 'Edit')
  const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.click(
    within(editor).getByRole('combobox', { name: 'Upstream protocol' })
  )
  await user.click(
    await screen.findByRole('option', { name: 'Responses only' })
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  await selectKeyMenuAction(user, 'Edit')
  const reloaded = await screen.findByRole('dialog', { name: 'Edit Key' })
  expect(
    within(reloaded).getByRole('combobox', { name: 'Upstream protocol' })
  ).toHaveTextContent('Chat Completions only')
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(1)
})

test('protocol controls require sensitive permission and canonical stable identity, not ledger or model scope', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi.spyOn(api, 'post').mockResolvedValue(
    keyStatusResponse([
      { id: '001', rev: 2, index: 0, status: 1 },
      { id: '32', rev: 0, index: 1, status: 1 },
      {
        id: '33',
        rev: 4,
        index: 2,
        status: 1,
        scope_mode: 'allowlist',
        models: [],
      },
    ])
  )
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  const rowFor = async (id: string) =>
    screen.getByRole('row', { name: new RegExp(`^${id} `) })
  const editItem = async (id: string) => {
    const row = await rowFor(id)
    await user.click(within(row).getByRole('button', { name: 'Open menu' }))
    const menu = await screen.findByRole('menu')
    const item = within(menu).getByRole('menuitem', { name: 'Edit' })
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    )
    return item
  }
  await screen.findByRole('row', { name: /^001 / })
  expect(await editItem('001')).toHaveAttribute('aria-disabled', 'true')
  expect(await editItem('32')).toHaveAttribute('aria-disabled', 'true')
  expect(await editItem('33')).not.toHaveAttribute('aria-disabled', 'true')
  await act(async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'viewer', role: ROLE.USER })
  })
  await waitFor(async () =>
    expect(await editItem('33')).toHaveAttribute('aria-disabled', 'true')
  )
  expect(
    post.mock.calls.every(
      ([, body]) => (body as { action: string }).action === 'get_key_status'
    )
  ).toBe(true)
})

test('translates the disabled reasons the server writes and shows upstream text as written', async () => {
  i18next.addResourceBundle('zh', 'translation', {
    'Plugin credential needs a new login': '插件凭证需要重新登录',
  })
  await i18next.changeLanguage('zh')
  const upstream = 'upstream said {{bad}}'
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        keys: [
          {
            index: 0,
            status: 3,
            disabled_time: 1,
            reason: 'Plugin credential needs a new login',
          },
          { index: 1, status: 3, disabled_time: 1, reason: upstream },
        ],
        total: 2,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: 0,
        manual_disabled_count: 0,
        auto_disabled_count: 2,
      },
    },
  })
  const channel = channelSchema.parse(multiKeyChannel)

  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  expect(await screen.findByText('插件凭证需要重新登录')).toBeInTheDocument()
  expect(screen.getByText(upstream)).toBeInTheDocument()
})

/** Opens Manage Keys from inside another dialog, as the channel drawer does. */
function ManageKeysInsideDialog(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  const [editOpen, setEditOpen] = useState(true)
  const [manageOpen, setManageOpen] = useState(false)
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return (
    <Dialog open={editOpen} onOpenChange={setEditOpen} title='Edit Channel'>
      <Button onClick={() => setManageOpen(true)}>Manage Keys</Button>
      <MultiKeyManageDialog open={manageOpen} onOpenChange={setManageOpen} />
    </Dialog>
  )
}

test('after a key is deleted, Escape closes Manage Keys and not the dialog that opened it', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi.spyOn(api, 'post')
  post
    .mockResolvedValueOnce(
      keyStatusResponse([
        { index: 0, status: 1 },
        { index: 1, status: 1 },
      ])
    )
    .mockResolvedValueOnce({ data: { success: true, message: '' } })
    .mockResolvedValueOnce(keyStatusResponse([{ index: 0, status: 1 }]))
  const queryClient = new QueryClient()
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  const user = userEvent.setup()

  render(
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <ManageKeysInsideDialog
          channel={channelSchema.parse(multiKeyChannel)}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await user.click(screen.getByRole('button', { name: 'Manage Keys' }))
  const manage = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  const row = await within(manage).findByRole('row', { name: /\b2\.\s*-/ })
  await user.click(within(row).getByRole('button', { name: 'Open menu' }))
  await user.click(await screen.findByRole('menuitem', { name: 'Delete' }))
  await user.click(await screen.findByRole('button', { name: 'Continue' }))

  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(
    within(manage).queryByRole('row', { name: /\b2\.\s*-/ })
  ).not.toBeInTheDocument()
  expect(post).toHaveBeenNthCalledWith(
    2,
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'delete_key',
      key_index: 1,
    }),
    expect.anything()
  )
  // The credential panel in the edit drawer shows the lines that are left.
  expect(invalidate).toHaveBeenCalledWith({
    queryKey: channelsQueryKeys.pluginCredentials(7),
  })
  await waitFor(() =>
    expect(manage.contains(document.activeElement)).toBe(true)
  )

  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: /Multi-Key Management/ })
    ).not.toBeInTheDocument()
  )
  expect(screen.getByRole('dialog', { name: 'Edit Channel' })).toBeVisible()
})

function ManageKeysInsideSheet(props: {
  channel: Channel
  onSubmit: () => void
}) {
  const { setCurrentRow } = useChannels()
  const [manageOpen, setManageOpen] = useState(false)
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return (
    <Sheet open>
      <SheetContent>
        <SheetTitle>Edit Channel</SheetTitle>
        <form
          onSubmit={(event) => {
            event.preventDefault()
            props.onSubmit()
          }}
        >
          <Button type='button' onClick={() => setManageOpen(true)}>
            Manage Keys
          </Button>
          <MultiKeyManageDialog
            open={manageOpen}
            onOpenChange={setManageOpen}
          />
        </form>
      </SheetContent>
    </Sheet>
  )
}

const allocationQuota: ChannelBudgetView = {
  scope_type: 'key',
  scope_id: '9007199254740995',
  channel_id: 7,
  ledger_enabled: true,
  enabled: true,
  limit_quota: 1000,
  period_used_quota: 30,
  lifetime_used_quota: 50,
  reserved_quota: 10,
  remaining_quota: 960,
  config_version: 8,
  reset_epoch: 2,
  accounting_started_at: 1,
}

const editableAllocation: KeyStatus = {
  id: '9007199254740995',
  rev: 4,
  index: 1,
  status: 1,
  key_preview: 'same…key',
  quota: allocationQuota,
}

test.each([
  {
    action: 'Set Quota',
    inputRole: 'textbox',
    inputName: 'Local limit (site quota units)',
    value: '2000',
    payload: {
      action: 'set_key_quota',
      expected_config_version: 8,
      enabled: true,
      limit_quota: 2000,
    },
  },
  {
    action: 'Bind User',
    inputRole: 'spinbutton',
    inputName: 'User ID',
    value: '12',
    payload: { action: 'set_key_user', user_id: 12 },
  },
])(
  '$action from a row inside a Sheet opens a focused scrollable editor and saves that allocation',
  async ({ action, inputRole, inputName, value, payload }) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const keys = [
      { ...editableAllocation, id: '9007199254740993', index: 0, rev: 2 },
      editableAllocation,
    ]
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse(keys)
        }
        return { data: { success: true } }
      })
    const onSubmit = vi.fn()
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <ManageKeysInsideSheet
            channel={channelSchema.parse(multiKeyChannel)}
            onSubmit={onSubmit}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )

    await user.click(screen.getByRole('button', { name: 'Manage Keys' }))
    const manager = await screen.findByRole('dialog', {
      name: /Multi-Key Management/,
    })
    const keyList = within(manager).getByRole('region', { name: 'API Keys' })
    const row = await within(manager).findByRole('row', {
      name: /^9007199254740995 /,
    })
    if (action === 'Bind User') {
      await selectKeyMenuAction(user, action, row)
    } else {
      await user.click(within(row).getByRole('button', { name: action }))
    }

    const editor = await screen.findByRole('dialog', { name: action })
    expect(editor).toHaveClass('overflow-y-auto')
    expect(manager).not.toContainElement(editor)
    expect(keyList).not.toContainElement(editor)
    await waitFor(() =>
      expect(editor.contains(document.activeElement)).toBe(true)
    )
    const input = within(editor).getByRole(inputRole, { name: inputName })
    await user.clear(input)
    await user.type(input, value)
    await user.click(within(editor).getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          key_entry_id: '9007199254740995',
          expected_rev: 4,
          ...payload,
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: action })
      ).not.toBeInTheDocument()
    )
    await waitFor(() =>
      expect(manager.contains(document.activeElement)).toBe(true)
    )
    expect(onSubmit).not.toHaveBeenCalled()
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: /Multi-Key Management/ })
      ).not.toBeInTheDocument()
    )
    expect(screen.getByRole('dialog', { name: 'Edit Channel' })).toBeVisible()
  }
)

test('resetting usage from a key row inside a Sheet requires confirmation and preserves allocation identity', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const keys = [
    { ...editableAllocation, id: '9007199254740993', index: 0, rev: 2 },
    editableAllocation,
  ]
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'get_key_status') {
      return keyStatusResponse(keys)
    }
    return { data: { success: true } }
  })
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <ManageKeysInsideSheet
          channel={channelSchema.parse(multiKeyChannel)}
          onSubmit={onSubmit}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await user.click(screen.getByRole('button', { name: 'Manage Keys' }))
  const manager = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  const row = await within(manager).findByRole('row', {
    name: /^9007199254740995 /,
  })
  const reset = within(row).getByRole('button', { name: 'Reset used amount' })
  expect(reset).toBeEnabled()
  await user.click(reset)
  let confirmation = await screen.findByRole('alertdialog', {
    name: 'Reset used amount',
  })
  expect(
    within(confirmation).getByText(
      'Reset current-period usage without changing live holds, lifetime usage or user charges.'
    )
  ).toBeVisible()
  await user.click(within(confirmation).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(post).toHaveBeenCalledTimes(1)

  await user.click(reset)
  confirmation = await screen.findByRole('alertdialog', {
    name: 'Reset used amount',
  })
  await user.click(within(confirmation).getByRole('button', { name: 'Reset' }))
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(post).toHaveBeenNthCalledWith(
    2,
    '/api/channel/multi_key/manage',
    {
      action: 'reset_key_quota',
      channel_id: 7,
      key_entry_id: '9007199254740995',
      expected_rev: 4,
      expected_config_version: 8,
      operation_id: expect.stringMatching(/\S/),
    },
    expect.objectContaining({ singleUseAuthorization: true })
  )
  expect(post).toHaveBeenCalledTimes(3)
  expect(manager).toBeVisible()
  expect(onSubmit).not.toHaveBeenCalled()
})

test.each([false, true])(
  'mapping Save targets only the selected stable Key; restore inheritance is explicit (clear=%s)',
  async (clear) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const keys: KeyStatus[] = [
      {
        ...editableAllocation,
        id: '9007199254740993',
        index: 0,
        rev: 2,
        model_mapping: '{"alias":"First-Upstream"}',
      },
      {
        ...editableAllocation,
        scope_mode: 'allowlist',
        models: ['shared', 'Second-Upstream'],
        model_mapping: '{"alias":"Second-Upstream"}',
      },
    ]
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as {
          action: string
          model_mapping?: string
          mode?: 'inherit' | 'replace'
        }
        if (request.action === 'get_key_status') return keyStatusResponse(keys)
        keys[1] = {
          ...keys[1],
          rev: 5,
          models: clear
            ? ['shared', 'Second-Upstream']
            : ['shared', 'Second-Upstream', 'alias'],
          model_mapping: request.model_mapping,
          model_mapping_mode: request.mode,
        }
        return {
          data: {
            success: true,
            data: {
              revision: 11,
              key_entry_id: editableAllocation.id,
              rev: 5,
              model_mapping: request.model_mapping,
              model_mapping_mode: request.mode,
              effective_model_mapping: clear
                ? '{"alias":"Channel-Upstream"}'
                : request.model_mapping,
              models: keys[1].models,
              scope_mode: 'allowlist',
              channel_models: ['alias', 'shared', 'Second-Upstream'],
            },
          },
        }
      })
    const onSubmit = vi.fn()
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <ManageKeysInsideSheet
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 1,
              models: 'alias,shared',
              model_mapping: '{"alias":"Channel-Upstream"}',
            })}
            onSubmit={onSubmit}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )

    await user.click(screen.getByRole('button', { name: 'Manage Keys' }))
    const manager = await screen.findByRole('dialog', {
      name: /Multi-Key Management/,
    })
    const row = await within(manager).findByRole('row', {
      name: /^9007199254740995 /,
    })
    await selectKeyMenuAction(user, 'Model Mapping', row)
    const editor = await screen.findByRole('dialog', { name: 'Model Mapping' })
    expect(
      within(editor).getByRole('combobox', { name: 'Upstream Model Name' })
    ).toHaveValue('Second-Upstream')
    expect(
      within(editor).queryByDisplayValue('Channel-Upstream')
    ).not.toBeInTheDocument()
    expect(
      within(editor).queryByDisplayValue('First-Upstream')
    ).not.toBeInTheDocument()
    expect(post).toHaveBeenCalledTimes(1)
    if (clear) {
      await user.click(
        within(editor).getByRole('button', { name: 'Restore inheritance' })
      )
    } else {
      const target = within(editor).getByRole('combobox', {
        name: 'Upstream Model Name',
      })
      await user.clear(target)
      await user.type(target, 'Updated-Upstream')
      await user.tab()
      expect(post).toHaveBeenCalledTimes(1)
      await user.click(within(editor).getByRole('button', { name: 'Save' }))
    }
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_model_mapping',
          key_entry_id: '9007199254740995',
          expected_rev: 4,
          model_mapping: clear ? '' : '{\n  "alias": "Updated-Upstream"\n}',
          mode: clear ? 'inherit' : 'replace',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Model Mapping' })
      ).not.toBeInTheDocument()
    )
    const savedRow = within(manager).getByRole('row', {
      name: /^9007199254740995 /,
    })
    const summary = within(savedRow).getByRole('button', {
      name: 'View models for Key 9007199254740995',
    })
    expect(summary).toHaveTextContent('shared, Second-Upstream')
    if (!clear) expect(summary).toHaveTextContent('+1 more')
    expect(summary).not.toHaveTextContent('alias')
    expect(savedRow).not.toHaveTextContent('Updated-Upstream')
    expect(keys[0].rev).toBe(2)
    expect(keys[0].model_mapping).toBe('{"alias":"First-Upstream"}')
    expect(
      post.mock.calls.filter(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_model_mapping'
      )
    ).toHaveLength(1)
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_configuration'
      )
    ).toBe(false)
    expect(onSubmit).not.toHaveBeenCalled()
  }
)

test.each([
  { entryPoint: 'menu', scopeMode: 'allowlist' },
  { entryPoint: 'menu', scopeMode: 'all' },
  { entryPoint: 'unsaved model draft', scopeMode: 'allowlist' },
] as const)(
  'prefix preview from $entryPoint with $scopeMode scope writes the current selected stable Key drafts only on normal Save',
  async ({ entryPoint, scopeMode }) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    let allocation: KeyStatus = {
      ...editableAllocation,
      models: ['google/gemma-3-12b-it', 'manual'],
      scope_mode: scopeMode,
      model_mapping: '',
      model_mapping_mode: 'inherit',
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as {
          action: string
          models?: string[]
          model_mapping?: string
        }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([allocation])
        }
        allocation = {
          ...allocation,
          rev: 5,
          models: [
            'gemma-3-12b-it',
            entryPoint === 'menu' ? 'manual' : 'draft-only',
          ],
          scope_mode: 'allowlist',
          model_mapping: request.model_mapping,
          model_mapping_mode: 'replace',
          effective_model_mapping: request.model_mapping,
        }
        return {
          data: {
            success: true,
            data: {
              revision: 11,
              key_entry_id: editableAllocation.id,
              rev: 5,
              model_mapping: request.model_mapping,
              model_mapping_mode: 'replace',
              effective_model_mapping: request.model_mapping,
              models: allocation.models,
              scope_mode: 'allowlist',
              channel_models: [
                'google/gemma-3-12b-it',
                'manual',
                'gemma-3-12b-it',
              ],
            },
          },
        }
      })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 1,
              models: 'google/gemma-3-12b-it,manual,draft-only',
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    if (entryPoint === 'menu') {
      await selectKeyMenuAction(user, 'Model Mapping')
    } else {
      await selectKeyMenuAction(user, 'Edit')
      const scope = within(
        await screen.findByRole('dialog', { name: 'Edit Key' })
      )
      const chip = scope
        .getByRole('button', { name: 'manual' })
        .closest('[data-slot="combobox-chip"]')
      const remove = chip?.querySelector<HTMLButtonElement>(
        '[data-slot="combobox-chip-remove"]'
      )
      if (!remove) throw new Error('Manual model removal is unavailable')
      await user.click(remove)
      await user.click(
        scope.getByRole('button', { name: 'Fetch from channel' })
      )
      const input = scope.getByRole('combobox', { name: 'Select models' })
      await user.click(input)
      await user.click(
        await screen.findByRole('option', { name: 'draft-only' })
      )
      if (input.getAttribute('aria-expanded') === 'true') {
        await user.keyboard('{Escape}')
      }
      await user.click(scope.getByRole('button', { name: 'Model Mapping' }))
    }
    let editor = within(
      await screen.findByRole('dialog', { name: 'Model Mapping' })
    )
    await user.click(
      editor.getByRole('button', { name: 'Map without vendor prefix' })
    )
    await user.click(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Apply to draft',
      })
    )
    expect(
      post.mock.calls.filter(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_model_mapping'
      )
    ).toHaveLength(0)
    if (entryPoint === 'menu') {
      await user.click(editor.getByRole('button', { name: 'Cancel' }))
      await selectKeyMenuAction(user, 'Model Mapping')
      editor = within(
        await screen.findByRole('dialog', { name: 'Model Mapping' })
      )
      expect(
        editor.queryByDisplayValue('gemma-3-12b-it')
      ).not.toBeInTheDocument()
      await user.click(
        editor.getByRole('button', { name: 'Map without vendor prefix' })
      )
      await user.click(
        within(screen.getByRole('alertdialog')).getByRole('button', {
          name: 'Apply to draft',
        })
      )
    }
    await user.click(editor.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_model_mapping',
          key_entry_id: editableAllocation.id,
          expected_rev: 4,
          model_mapping: '{\n  "gemma-3-12b-it": "google/gemma-3-12b-it"\n}',
          mode: 'replace',
          models: [
            'gemma-3-12b-it',
            entryPoint === 'menu' ? 'manual' : 'draft-only',
          ],
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_configuration'
      )
    ).toBe(false)
    if (entryPoint !== 'menu') {
      const scope = within(
        await screen.findByRole('dialog', { name: 'Edit Key' })
      )
      expect(
        scope.getByRole('button', { name: 'gemma-3-12b-it' })
      ).toBeVisible()
      expect(scope.getByRole('button', { name: 'draft-only' })).toBeVisible()
      expect(
        scope.queryByRole('button', { name: 'google/gemma-3-12b-it' })
      ).not.toBeInTheDocument()
      expect(
        scope.queryByRole('button', { name: 'manual' })
      ).not.toBeInTheDocument()
    }
  }
)

test.each(['conflict', 'success'] as const)(
  'switching channels discards a mapping draft and ignores its late %s',
  async (outcome) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    let resolveSave!: (value: {
      data: {
        success: boolean
        error_code?: string
        data?: {
          revision: number
          key_entry_id: string
          rev: number
          model_mapping: string
          models: string[]
          scope_mode: 'allowlist'
          channel_models: string[]
        }
      }
    }) => void
    const save = new Promise<Parameters<typeof resolveSave>[0]>((resolve) => {
      resolveSave = resolve
    })
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as { action: string; channel_id: number }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([
            {
              ...editableAllocation,
              model_mapping:
                request.channel_id === 7 ? '{"alias":"Old-Upstream"}' : '',
            },
          ])
        }
        return save
      })
    const client = new QueryClient()
    const view = (id: number, name: string) => (
      <QueryClientProvider client={client}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              id,
              name,
              type: 1,
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const { rerender } = render(view(7, 'Old Channel'))
    const user = userEvent.setup()
    await selectKeyMenuAction(user, 'Model Mapping')
    const editor = await screen.findByRole('dialog', { name: 'Model Mapping' })
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          action: 'set_key_model_mapping',
          channel_id: 7,
        }),
        expect.anything()
      )
    )
    rerender(view(8, 'Next Channel'))
    await screen.findByRole('dialog', { name: /Next Channel/ })
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Model Mapping' })
      ).not.toBeInTheDocument()
    )
    await act(async () => {
      resolveSave({
        data:
          outcome === 'conflict'
            ? { success: false, error_code: 'channel_key_revision_conflict' }
            : {
                success: true,
                data: {
                  revision: 11,
                  key_entry_id: '9007199254740995',
                  rev: 5,
                  model_mapping: '{"old-alias":"Old-Upstream"}',
                  models: ['old-alias'],
                  scope_mode: 'allowlist',
                  channel_models: ['old-alias'],
                },
              },
      })
      await save
    })
    expect(screen.getByRole('dialog', { name: /Next Channel/ })).toBeVisible()
    expect(post).toHaveBeenCalledTimes(3)
    await selectKeyMenuAction(user, 'Model Mapping')
    const nextEditor = await screen.findByRole('dialog', {
      name: 'Model Mapping',
    })
    expect(
      within(nextEditor).queryByDisplayValue('Old-Upstream')
    ).not.toBeInTheDocument()
    expect(
      within(nextEditor).getByRole('button', { name: 'Save' })
    ).toBeEnabled()
    expect(screen.queryByText('old-alias')).not.toBeInTheDocument()
  }
)

test('saving a mapping from a list-free all-model draft keeps all channel models on the next scope Save', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [{ id: 'alias' }] },
  })
  let allocation: KeyStatus = {
    ...editableAllocation,
    scope_mode: 'all',
    models: [],
    model_mapping: '',
  }
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string; model_mapping?: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([allocation])
    }
    if (request.action === 'set_key_model_mapping') {
      allocation = {
        ...allocation,
        rev: 5,
        model_mapping: request.model_mapping,
      }
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: allocation.id,
            rev: 5,
            model_mapping: request.model_mapping,
            models: [],
            scope_mode: 'all',
            channel_models: ['alias', 'unrelated'],
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { channel_models: ['alias', 'unrelated'], revision: 12 },
      },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            type: 1,
            models: 'alias,unrelated',
            model_mapping: '{"alias":"Inherited-Upstream"}',
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await selectKeyMenuAction(user, 'Edit')
  const scope = await screen.findByRole('dialog', { name: 'Edit Key' })
  expect(
    within(scope).getByRole('switch', { name: 'All models' })
  ).toBeChecked()
  expect(
    within(scope).getByText('This key can use every channel model.')
  ).toBeVisible()
  await user.click(within(scope).getByRole('button', { name: 'Model Mapping' }))
  const mapping = await screen.findByRole('dialog', { name: 'Model Mapping' })
  const target = await within(mapping).findByRole('combobox', {
    name: 'Upstream Model Name',
  })
  await user.clear(target)
  await user.type(target, 'Key-Upstream')
  await user.tab()
  await user.click(within(mapping).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Model Mapping' })
    ).not.toBeInTheDocument()
  )
  const returned = screen.getByRole('dialog', { name: 'Edit Key' })
  expect(
    within(returned).getByRole('switch', { name: 'All models' })
  ).toBeChecked()
  await user.click(within(returned).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_configuration',
        key_entry_id: editableAllocation.id,
        expected_rev: 5,
        models: [],
        scope_mode: 'all',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test.each(['all', 'allowlist'] as const)(
  'fetching channel candidates preserves the unsaved %s draft until Add all and Save',
  async (scopeMode) => {
    const onSave = vi.fn()
    const user = userEvent.setup()
    render(
      <MultiKeyModelsEditor
        channelId={7}
        keyIndex={1}
        keyEntryId={editableAllocation.id}
        expectedRev={4}
        initialScopeMode='allowlist'
        initialModels={['key-only']}
        channelModels={['shared', 'channel-only', 'draft-only', 'shared']}
        isSaving={false}
        onCancel={vi.fn()}
        onConflict={vi.fn()}
        onSave={onSave}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    const input = screen.getByRole('combobox', { name: 'Select models' })
    await user.click(input)
    await user.click(await screen.findByRole('option', { name: 'draft-only' }))
    if (input.getAttribute('aria-expanded') === 'true') {
      await user.keyboard('{Escape}')
    }
    if (scopeMode === 'all') {
      await user.click(screen.getByRole('switch', { name: 'All models' }))
    }
    const chips = () =>
      [...document.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(chips()).toEqual(['key-only', 'draft-only'])
    expect(screen.getByRole('switch', { name: 'All models' })).toHaveAttribute(
      'aria-checked',
      String(scopeMode === 'all')
    )
    const add = screen.getByRole('button', { name: 'Add all' })
    await user.click(add)
    expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
    expect(chips()).toEqual([
      'key-only',
      'draft-only',
      'shared',
      'channel-only',
    ])
    expect(add).toBeDisabled()
    expect(onSave).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledWith(
      ['key-only', 'draft-only', 'shared', 'channel-only'],
      'allowlist'
    )
  }
)

test.each([
  { mode: 'inherit', expected: ['shared', 'gpt-6-astra'] },
  { mode: 'overlay', expected: ['shared', 'gpt-6-astra', 'key-alias'] },
  { mode: 'replace', expected: ['shared', 'key-alias'] },
] as const)(
  'adding missing models uses the effective $mode mapping sources and materializes the inherited scope only on invocation',
  async ({ mode, expected }) => {
    const onSave = vi.fn()
    const user = userEvent.setup()
    render(
      <MultiKeyModelsEditor
        channelId={7}
        keyIndex={1}
        initialScopeMode='all'
        initialModels={[]}
        channelModels={['shared']}
        channelModelMapping='{"gpt-6-astra":"gpt-6.2-astra","shared":"shared-target"}'
        keyModelMapping='{"key-alias":"key-target"}'
        keyModelMappingMode={mode}
        isSaving={false}
        onCancel={vi.fn()}
        onConflict={vi.fn()}
        onSave={onSave}
      />
    )
    expect(screen.getByRole('switch', { name: 'All models' })).toBeChecked()
    expect(onSave).not.toHaveBeenCalled()
    const add = screen.getByRole('button', { name: 'Add missing models' })
    await user.click(add)
    expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
    for (const name of expected) {
      expect(screen.getAllByRole('button', { name })).toHaveLength(1)
    }
    for (const target of ['gpt-6.2-astra', 'shared-target', 'key-target']) {
      expect(
        screen.queryByRole('button', { name: target })
      ).not.toBeInTheDocument()
    }
    expect(add).toBeDisabled()
    expect(onSave).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledWith([...expected], 'allowlist')
  }
)

test.each(['', '{invalid', '{"alias":5}', '{"shared":"target"}'])(
  'an empty channel produces no candidates and the effective mapping has no applicable sources (%s)',
  async (mapping) => {
    render(
      <MultiKeyModelsEditor
        channelId={7}
        keyIndex={1}
        initialScopeMode='allowlist'
        initialModels={['shared']}
        channelModels={[]}
        effectiveModelMapping={mapping}
        isSaving={false}
        onCancel={vi.fn()}
        onConflict={vi.fn()}
        onSave={vi.fn()}
      />
    )
    expect(
      screen.getByRole('button', { name: 'Fetch from channel' })
    ).toBeEnabled()
    expect(
      screen.queryByRole('button', { name: 'Add all' })
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Add missing models' })
    ).toBeDisabled()
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(screen.getByText('No channel models yet')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Add all' })
    ).not.toBeInTheDocument()
  }
)

test('model addition actions stay disabled while saving or discovering upstream models', async () => {
  const user = userEvent.setup()
  let resolveDiscovery!: (value: {
    data: { success: boolean; data: { models: string[] } }
  }) => void
  const discovery = new Promise<Parameters<typeof resolveDiscovery>[0]>(
    (resolve) => {
      resolveDiscovery = resolve
    }
  )
  vi.spyOn(api, 'post').mockImplementation(async () => discovery)
  const props = {
    channelId: 7,
    keyIndex: 1,
    initialModels: ['key-only'],
    channelModels: ['channel-only'],
    channelModelMapping: '{"alias":"target"}',
    onCancel: vi.fn(),
    onConflict: vi.fn(),
    onSave: vi.fn(),
  }
  const { rerender } = render(<MultiKeyModelsEditor {...props} isSaving />)
  for (const name of ['Fetch from channel', 'Add missing models']) {
    expect(screen.getByRole('button', { name })).toBeDisabled()
  }
  rerender(<MultiKeyModelsEditor {...props} isSaving={false} />)
  await user.click(screen.getByRole('button', { name: 'Fetch from upstream' }))
  for (const name of ['Fetch from channel', 'Add missing models']) {
    expect(screen.getByRole('button', { name })).toBeDisabled()
  }
  await act(async () => {
    resolveDiscovery({ data: { success: true, data: { models: [] } } })
    await discovery
  })
  for (const name of ['Fetch from channel', 'Add missing models']) {
    expect(screen.getByRole('button', { name })).toBeEnabled()
  }
})

test('canceling channel and mapping model additions discards the draft and a later save targets only the selected Key', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const keys: KeyStatus[] = [
    {
      ...editableAllocation,
      id: '9007199254740993',
      index: 0,
      models: ['sibling-only'],
    },
    { ...editableAllocation, scope_mode: 'allowlist', models: ['key-only'] },
  ]
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'get_key_status') {
      return keyStatusResponse(keys)
    }
    return { data: { success: true, data: { revision: 11 } } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            type: 1,
            models: 'channel-only',
            model_mapping: '{"gpt-6-astra":"gpt-6.2-astra"}',
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', { name: /^9007199254740995 / })
  await selectKeyMenuAction(user, 'Edit', row)
  let editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.click(
    within(editor).getByRole('button', { name: 'Fetch from channel' })
  )
  await user.click(within(editor).getByRole('button', { name: 'Add all' }))
  await user.click(
    within(editor).getByRole('button', { name: 'Add missing models' })
  )
  expect(post).toHaveBeenCalledTimes(1)
  await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  await selectKeyMenuAction(user, 'Edit', row)
  editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  expect(within(editor).getByRole('button', { name: 'key-only' })).toBeVisible()
  for (const name of ['channel-only', 'gpt-6-astra']) {
    expect(
      within(editor).queryByRole('button', { name })
    ).not.toBeInTheDocument()
  }
  await user.click(
    within(editor).getByRole('button', { name: 'Add missing models' })
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: editableAllocation.id,
        expected_rev: 4,
        models: ['key-only', 'gpt-6-astra'],
        scope_mode: 'allowlist',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  expect(keys[0].models).toEqual(['sibling-only'])
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(1)
})

test.each(['all', 'allowlist'] as const)(
  'the direct mapping shortcut retains the unsaved %s scope, selected models and incomplete mapping rows without changing allocation identity',
  async (scopeMode) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse([
            {
              ...editableAllocation,
              scope_mode: scopeMode,
              models: ['alias', 'kept'],
              model_mapping: '{"alias":"Saved-Upstream"}',
            },
          ])
        }
        return { data: { success: true } }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 1,
              models: 'alias,kept,draft-only,Saved-Upstream',
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await selectKeyMenuAction(user, 'Edit')
    const scope = await screen.findByRole('dialog', { name: 'Edit Key' })
    expect(
      within(scope).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    const keptChip = within(scope)
      .getByRole('button', { name: 'kept' })
      .closest('[data-slot="combobox-chip"]')
    const remove = keptChip?.querySelector<HTMLButtonElement>(
      '[data-slot="combobox-chip-remove"]'
    )
    if (!remove) throw new Error('kept model remove action missing')
    await user.click(remove)
    await user.click(
      within(scope).getByRole('button', { name: 'Fetch from channel' })
    )
    const input = within(scope).getByRole('combobox', { name: 'Select models' })
    await user.click(input)
    await user.click(await screen.findByRole('option', { name: 'draft-only' }))
    if (input.getAttribute('aria-expanded') === 'true') {
      await user.keyboard('{Escape}')
    }
    if (scopeMode === 'all') {
      await user.click(
        within(scope).getByRole('switch', { name: 'All models' })
      )
    }
    await user.click(
      within(scope).getByRole('button', { name: 'Model Mapping' })
    )
    const mapping = await screen.findByRole('dialog', { name: 'Model Mapping' })
    const target = within(mapping).getByRole('combobox', {
      name: 'Upstream Model Name',
    })
    await user.clear(target)
    await user.type(target, 'Draft-Upstream')
    await user.tab()
    await waitFor(() =>
      expect(target).toHaveAttribute('aria-expanded', 'false')
    )
    await user.click(
      within(mapping).getByRole('button', { name: 'Add Mapping' })
    )
    const targets = within(mapping).getAllByRole('combobox', {
      name: 'Upstream Model Name',
    })
    await user.type(targets[1], 'target-only-draft')
    await user.tab()
    await waitFor(() =>
      expect(targets[1]).toHaveAttribute('aria-expanded', 'false')
    )
    await user.click(within(mapping).getByRole('button', { name: 'Cancel' }))
    const returned = screen.getByRole('dialog', { name: 'Edit Key' })
    expect(
      [...returned.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    ).toEqual(['alias', 'draft-only'])
    expect(
      within(returned).getByRole('switch', { name: 'All models' })
    ).toHaveAttribute('aria-checked', String(scopeMode === 'all'))
    await user.click(
      within(returned).getByRole('button', { name: 'Model Mapping' })
    )
    const reopened = screen.getByRole('dialog', { name: 'Model Mapping' })
    expect(within(reopened).getByDisplayValue('Draft-Upstream')).toBeVisible()
    expect(
      within(reopened).getByDisplayValue('target-only-draft')
    ).toBeVisible()
    expect(
      within(reopened).getAllByRole('combobox', { name: 'Request Model Name' })
    ).toHaveLength(2)
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(within(reopened).getByRole('button', { name: 'Cancel' }))
    await user.click(
      within(screen.getByRole('dialog', { name: 'Edit Key' })).getByRole(
        'button',
        { name: 'Save' }
      )
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          action: 'set_key_configuration',
          key_entry_id: editableAllocation.id,
          expected_rev: 4,
          scope_mode: scopeMode,
          models: scopeMode === 'all' ? [] : ['alias', 'draft-only'],
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_model_mapping'
      )
    ).toBe(false)
  }
)

test('editing an inherited mapping hint merges new aliases once without restoring removed models or losing unsaved selections', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [{ id: 'alias' }] },
  })
  let allocation: KeyStatus = {
    ...editableAllocation,
    scope_mode: 'allowlist',
    models: ['alias', 'shared', 'other'],
    model_mapping: '',
  }
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string; model_mapping?: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([allocation])
    }
    if (request.action === 'set_key_model_mapping') {
      allocation = {
        ...allocation,
        rev: 5,
        models: ['alias', 'shared', 'other', 'new-alias'],
        model_mapping: request.model_mapping,
      }
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: allocation.id,
            rev: 5,
            model_mapping: request.model_mapping,
            models: allocation.models,
            scope_mode: 'allowlist',
            channel_models: [
              'alias',
              'shared',
              'other',
              'draft-only',
              'new-alias',
            ],
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { channel_models: ['alias', 'shared'], revision: 12 },
      },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            type: 1,
            models: 'alias,shared,other,draft-only',
            model_mapping: '{"alias":"Inherited-Upstream"}',
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await selectKeyMenuAction(user, 'Edit')
  const scopeEditor = await screen.findByRole('dialog', {
    name: 'Edit Key',
  })
  const sharedChip = within(scopeEditor)
    .getByRole('button', { name: 'shared' })
    .closest('[data-slot="combobox-chip"]')
  const remove = sharedChip?.querySelector<HTMLButtonElement>(
    '[data-slot="combobox-chip-remove"]'
  )
  if (!remove) throw new Error('shared model chip remove action missing')
  await user.click(remove)
  await user.click(
    within(scopeEditor).getByRole('button', { name: 'Fetch from channel' })
  )
  const scopeInput = within(scopeEditor).getByRole('combobox', {
    name: 'Select models',
  })
  await user.click(scopeInput)
  await user.click(await screen.findByRole('option', { name: 'draft-only' }))
  if (scopeInput.getAttribute('aria-expanded') === 'true') {
    await user.keyboard('{Escape}')
  }
  await user.click(
    within(scopeEditor).getByRole('button', { name: 'Model Mapping' })
  )
  const mappingEditor = await screen.findByRole('dialog', {
    name: 'Model Mapping',
  })
  const target = await within(mappingEditor).findByRole('combobox', {
    name: 'Upstream Model Name',
  })
  expect(target).toHaveValue('Inherited-Upstream')
  await user.clear(target)
  await user.type(target, 'Key-Upstream')
  await user.tab()
  await user.click(
    within(mappingEditor).getByRole('button', { name: 'Add Mapping' })
  )
  const sources = within(mappingEditor).getAllByRole('combobox', {
    name: 'Request Model Name',
  })
  const targets = within(mappingEditor).getAllByRole('combobox', {
    name: 'Upstream Model Name',
  })
  await user.type(sources[1], 'new-alias')
  await user.type(targets[1], 'New-Upstream')
  await user.tab()
  await user.click(within(mappingEditor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Model Mapping' })
    ).not.toBeInTheDocument()
  )
  const preservedScope = screen.getByRole('dialog', { name: 'Edit Key' })
  expect(
    within(preservedScope).getByRole('button', { name: 'alias' })
  ).toBeVisible()
  expect(
    within(preservedScope).queryByRole('button', { name: 'shared' })
  ).not.toBeInTheDocument()
  expect(
    within(preservedScope).getByRole('button', { name: 'other' })
  ).toBeVisible()
  expect(
    within(preservedScope).getByRole('button', { name: 'draft-only' })
  ).toBeVisible()
  expect(
    within(preservedScope).getAllByRole('button', { name: 'new-alias' })
  ).toHaveLength(1)
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_model_mapping'
    )
  ).toHaveLength(1)
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toBe(false)
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      action: 'set_key_model_mapping',
      key_entry_id: editableAllocation.id,
      expected_rev: 4,
      model_mapping:
        '{\n  "alias": "Key-Upstream",\n  "new-alias": "New-Upstream"\n}',
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
  await user.click(within(preservedScope).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_configuration',
        key_entry_id: editableAllocation.id,
        expected_rev: 5,
        models: ['alias', 'other', 'draft-only', 'new-alias'],
        scope_mode: 'allowlist',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test.each(['all', 'allowlist'] as const)(
  'mapping Save retains the saved aliases as an allowlist after an initially empty %s scope',
  async (scopeMode) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    let allocation: KeyStatus = {
      ...editableAllocation,
      scope_mode: scopeMode,
      models: [],
      model_mapping: '{"new-alias":"Vendor-ID"}',
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse([allocation])
        }
        allocation = { ...allocation, rev: 5, models: ['new-alias'] }
        return {
          data: {
            success: true,
            data: {
              revision: 11,
              key_entry_id: allocation.id,
              rev: 5,
              model_mapping: allocation.model_mapping,
              models: ['new-alias'],
              scope_mode: scopeMode,
              channel_models: ['unrelated', 'new-alias'],
            },
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 1,
              models: 'unrelated',
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await selectKeyMenuAction(user, 'Model Mapping')
    const mapping = await screen.findByRole('dialog', { name: 'Model Mapping' })
    await user.click(within(mapping).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Model Mapping' })
      ).not.toBeInTheDocument()
    )
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_model_mapping',
        key_entry_id: allocation.id,
        expected_rev: 4,
        model_mapping: '{\n  "new-alias": "Vendor-ID"\n}',
        mode: 'replace',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_configuration'
      )
    ).toBe(false)
    await selectKeyMenuAction(user, 'Edit')
    const scope = await screen.findByRole('dialog', { name: 'Edit Key' })
    expect(
      within(scope).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    expect(
      within(scope).getAllByRole('button', { name: 'new-alias' })
    ).toHaveLength(1)
    expect(
      within(scope).queryByRole('button', { name: 'Vendor-ID' })
    ).not.toBeInTheDocument()
    await user.click(
      within(scope).getByRole('button', { name: 'Fetch from channel' })
    )
    const input = within(scope).getByRole('combobox', {
      name: 'Select models',
    })
    await user.click(input)
    expect(
      await screen.findByRole('option', { name: 'unrelated' })
    ).toBeVisible()
    if (input.getAttribute('aria-expanded') === 'true') {
      await user.keyboard('{Escape}')
    }
  }
)

test.each(['all', 'allowlist', 'legacy'] as const)(
  'Remove mapped targets from %s scope materializes only on invocation and preserves effective request sources and unrelated names',
  async (scope) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const keyMapping =
      '{"alias":"Key-Target","chain":"middle","middle":"Final-Target","self":"self"}'
    const models = [
      'alias',
      'chain',
      'channel-alias',
      'unrelated',
      'Channel-Target',
      'Key-Target',
      'middle',
      'Final-Target',
      'self',
      'Channel-Only',
    ]
    let allocation: KeyStatus = {
      ...editableAllocation,
      scope_mode: scope === 'legacy' ? undefined : scope,
      models: scope === 'all' ? [] : models,
      model_mapping: keyMapping,
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as { action: string; models?: string[] }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([allocation])
        }
        allocation = {
          ...allocation,
          rev: 5,
          scope_mode: 'allowlist',
          models: request.models,
        }
        return {
          data: {
            success: true,
            data: { revision: 11, channel_models: models },
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 1,
              models: models.join(','),
              model_mapping:
                '{"alias":"Channel-Target","channel-alias":"Channel-Only"}',
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await selectKeyMenuAction(user, 'Edit')
    const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    const remove = within(editor).getByRole('button', {
      name: 'Remove mapped targets',
    })
    expect(remove).toBeEnabled()
    expect(
      within(editor).getByRole('switch', { name: 'All models' })
    ).toHaveAttribute('aria-checked', String(scope === 'all'))
    if (scope === 'all') {
      expect(
        editor.querySelectorAll('[data-slot="combobox-chip"]')
      ).toHaveLength(0)
    }
    expect(post).toHaveBeenCalledTimes(1)
    expect(remove.closest('[data-slot="scroll-area-viewport"]')).toBeNull()
    await user.click(remove)
    for (const name of ['Key-Target', 'Final-Target', 'Channel-Only']) {
      expect(
        within(editor).queryByRole('button', { name })
      ).not.toBeInTheDocument()
    }
    for (const name of [
      'alias',
      'chain',
      'channel-alias',
      'unrelated',
      'Channel-Target',
      'middle',
      'self',
    ]) {
      expect(within(editor).getByRole('button', { name })).toBeVisible()
    }
    expect(
      within(editor).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: allocation.id,
          expected_rev: 4,
          scope_mode: 'allowlist',
          models: [
            'alias',
            'chain',
            'channel-alias',
            'unrelated',
            'Channel-Target',
            'middle',
            'self',
          ],
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    expect(allocation.model_mapping).toBe(keyMapping)
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_model_mapping'
      )
    ).toBe(false)
  }
)

test.each(['all', 'allowlist'] as const)(
  'removing the only mapped target from %s scope saves an explicit empty allowlist without clearing its mapping',
  async (scopeMode) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const allocation: KeyStatus = {
      ...editableAllocation,
      scope_mode: scopeMode,
      models: scopeMode === 'all' ? [] : ['Vendor-ID'],
      model_mapping: '{"alias":"Vendor-ID"}',
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse([allocation])
        }
        return {
          data: {
            success: true,
            data: { revision: 11, channel_models: ['alias', 'Vendor-ID'] },
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 1,
              models: scopeMode === 'all' ? 'Vendor-ID' : 'alias,Vendor-ID',
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await selectKeyMenuAction(user, 'Edit')
    const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    await user.click(
      within(editor).getByRole('button', { name: 'Remove mapped targets' })
    )
    expect(
      within(editor).queryByRole('button', { name: 'Vendor-ID' })
    ).not.toBeInTheDocument()
    expect(
      within(editor).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    expect(
      within(editor).getByRole('button', { name: 'Remove mapped targets' })
    ).toBeDisabled()
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: allocation.id,
          expected_rev: 4,
          scope_mode: 'allowlist',
          models: [],
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    expect(
      post.mock.calls.filter(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_configuration'
      )
    ).toHaveLength(1)
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_model_mapping'
      )
    ).toBe(false)
  }
)

test('mapping candidates separate the request catalog from channel upstream models and keep actions outside the scroll area', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [{ id: 'public-catalog-model' }] },
  })
  vi.spyOn(api, 'post').mockResolvedValue(
    keyStatusResponse([
      {
        ...editableAllocation,
        scope_mode: 'allowlist',
        models: ['key-scope-only'],
        model_mapping: '{"saved-custom-alias":"saved-custom-target"}',
      },
    ])
  )
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            type: 1,
            models: 'channel-upstream-model',
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await selectKeyMenuAction(user, 'Model Mapping')
  const editor = await screen.findByRole('dialog', { name: 'Model Mapping' })
  await waitFor(() => expect(get).toHaveBeenCalledWith('/api/channel/models'))
  const source = within(editor).getByRole('combobox', {
    name: 'Request Model Name',
  })
  const target = within(editor).getByRole('combobox', {
    name: 'Upstream Model Name',
  })
  expect(source).toHaveValue('saved-custom-alias')
  expect(target).toHaveValue('saved-custom-target')
  const viewport = source.closest('[data-slot="scroll-area-viewport"]')
  expect(viewport).not.toBeNull()
  expect(viewport).toContainElement(target)
  expect(viewport).not.toContainElement(
    within(editor).getByRole('button', { name: 'Save' })
  )
  expect(viewport).not.toContainElement(
    within(editor).getByRole('button', { name: 'Cancel' })
  )
  await user.click(source)
  expect(
    await screen.findByRole('option', { name: 'public-catalog-model' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'channel-upstream-model' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('option', { name: 'public-catalog-model' }))
  await user.click(target)
  expect(
    await screen.findByRole('option', { name: 'channel-upstream-model' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'public-catalog-model' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('option', { name: 'key-scope-only' })
  ).not.toBeInTheDocument()
})

test('large Key model selections scroll separately from Save and preserve every selected model', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const models = [
    'gpt-4o',
    'gpt-4o-mini',
    'gpt-4.1',
    'gpt-4.1-mini',
    'o3',
    'o4-mini',
    'claude-sonnet-4',
    'gemini-2.5-pro',
  ]
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'get_key_status') {
      return keyStatusResponse([
        { ...editableAllocation, models, scope_mode: 'allowlist' },
      ])
    }
    return {
      data: { success: true, data: { channel_models: models, revision: 11 } },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            type: 1,
            models: models.join(','),
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await selectKeyMenuAction(user, 'Edit')
  const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  const viewport = within(editor)
    .getByRole('combobox', { name: 'Select models' })
    .closest('[data-slot="scroll-area-viewport"]')
  expect(viewport).not.toBeNull()
  const save = within(editor).getByRole('button', { name: 'Save' })
  expect(viewport).not.toContainElement(save)
  expect(viewport).not.toContainElement(
    within(editor).getByRole('button', { name: 'Cancel' })
  )
  await user.click(save)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_configuration',
        key_entry_id: editableAllocation.id,
        expected_rev: 4,
        models,
        scope_mode: 'allowlist',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
})

test('changing channels discards an open binding draft and ignores its late save result', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let resolveSave!: (value: {
    data: { success: boolean; data: { channel_models: string[] } }
  }) => void
  const save = new Promise<{
    data: { success: boolean; data: { channel_models: string[] } }
  }>((resolve) => {
    resolveSave = resolve
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'get_key_status') {
      return keyStatusResponse([editableAllocation])
    }
    return save
  })
  const client = new QueryClient()
  const firstChannel = channelSchema.parse(multiKeyChannel)
  const nextChannel = channelSchema.parse({
    ...multiKeyChannel,
    id: 8,
    name: 'Next Channel',
  })
  const view = (channel: Channel) => (
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <OpenDialog channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(view(firstChannel))
  const user = userEvent.setup()
  await selectKeyMenuAction(user, 'Bind User')
  const editor = await screen.findByRole('dialog', { name: 'Bind User' })
  await user.type(
    within(editor).getByRole('spinbutton', { name: 'User ID' }),
    '12'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({ action: 'set_key_user', channel_id: 7 }),
      expect.anything()
    )
  )

  rerender(view(nextChannel))
  await screen.findByRole('dialog', { name: /Next Channel/ })
  expect(
    screen.queryByRole('dialog', { name: 'Bind User' })
  ).not.toBeInTheDocument()
  await act(async () => {
    resolveSave({
      data: { success: true, data: { channel_models: ['old-channel-model'] } },
    })
    await save
  })
  expect(screen.getByRole('dialog', { name: /Next Channel/ })).toBeVisible()
  await selectKeyMenuAction(user, 'Bind User')
  const nextEditor = await screen.findByRole('dialog', { name: 'Bind User' })
  expect(
    within(nextEditor).getByRole('spinbutton', { name: 'User ID' })
  ).toHaveValue(null)
  expect(
    within(nextEditor).getByRole('button', { name: 'Save' })
  ).toBeDisabled()
  await user.click(within(nextEditor).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Bind User' })
    ).not.toBeInTheDocument()
  )
})

test.each([
  {
    gate: 'sensitive-write permission',
    key: editableAllocation,
    permitted: false,
  },
  {
    gate: 'missing allocation ID',
    key: { ...editableAllocation, id: undefined },
    permitted: true,
  },
  {
    gate: 'missing allocation revision',
    key: { ...editableAllocation, rev: undefined },
    permitted: true,
  },
])('the $gate still disables the quota action', async ({ key, permitted }) => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'operator',
    role: ROLE.ADMIN,
    permissions: {
      admin_permissions: {
        channel: { operate: true, sensitive_write: permitted },
      },
    },
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue(keyStatusResponse([key]))
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const quotaAction = await screen.findByRole('button', { name: 'Set Quota' })
  expect(quotaAction).toHaveAttribute('aria-disabled', 'true')
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  const bindAction = await screen.findByRole('menuitem', { name: 'Bind User' })
  if (permitted) {
    expect(bindAction).not.toHaveAttribute('aria-disabled', 'true')
  } else {
    expect(bindAction).toHaveAttribute('aria-disabled', 'true')
  }
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  )
  await user.click(quotaAction)
  expect(
    screen.queryByRole('dialog', { name: 'Set Quota' })
  ).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(1)
})

test('an inactive ledger explains both quota icons without allowing a budget mutation', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi.spyOn(api, 'post').mockResolvedValue(
    keyStatusResponse([
      {
        ...editableAllocation,
        quota: { ...allocationQuota, ledger_enabled: false },
      },
    ])
  )
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <ManageKeysInsideSheet
          channel={channelSchema.parse(multiKeyChannel)}
          onSubmit={onSubmit}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await user.click(screen.getByRole('button', { name: 'Manage Keys' }))
  const manager = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  expect(
    await within(manager).findByText('Channel budget accounting is not enabled')
  ).toBeVisible()
  const quota = within(manager).getByRole('button', { name: 'Set Quota' })
  expect(quota).toBeEnabled()
  await user.click(quota)
  const editor = await screen.findByRole('dialog', { name: 'Set Quota' })
  expect(
    within(editor).getByText('Per-key budget is not available yet')
  ).toBeVisible()
  expect(
    within(editor).getByText('Channel budget accounting is not enabled')
  ).toBeVisible()
  expect(within(editor).queryByRole('button', { name: 'Save' })).toBeNull()
  expect(within(editor).queryByRole('textbox')).toBeNull()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Set Quota' })
    ).not.toBeInTheDocument()
  )

  await waitFor(() =>
    expect(manager.contains(document.activeElement)).toBe(true)
  )
  const reset = within(manager).getByRole('button', {
    name: 'Reset used amount',
  })
  expect(reset).toHaveAttribute('aria-disabled', 'true')
  expect(reset).toHaveAttribute(
    'title',
    'Channel budget accounting is not enabled'
  )
  act(() => quota.focus())
  await user.tab()
  expect(reset).toHaveFocus()
  const tooltip = await screen.findByRole('tooltip')
  expect(tooltip).toHaveTextContent('Channel budget accounting is not enabled')
  await user.keyboard('{Enter}')
  await user.click(reset)
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(1)
  expect(onSubmit).not.toHaveBeenCalled()
})

test('an active budget with no current-period usage explains why reset is unavailable', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi.spyOn(api, 'post').mockResolvedValue(
    keyStatusResponse([
      {
        ...editableAllocation,
        quota: { ...allocationQuota, period_used_quota: 0 },
      },
    ])
  )
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const quota = await screen.findByRole('button', { name: 'Set Quota' })
  const reset = screen.getByRole('button', { name: 'Reset used amount' })
  act(() => quota.focus())
  await user.tab()
  expect(reset).toHaveFocus()
  expect(reset).toHaveAttribute('aria-disabled', 'true')
  expect(await screen.findByRole('tooltip')).toHaveTextContent(
    'No used amount to reset'
  )
  await user.keyboard('{Enter}')
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(1)
})

test('Key concurrency blocks edits, cancel and repeated saves while a write is pending', async () => {
  const onSave = vi.fn()
  const onCancel = vi.fn()
  const user = userEvent.setup()
  const props = {
    keyStatus: { ...editableAllocation, max_concurrent_requests: null },
    onSave,
    onCancel,
  }
  const { rerender } = render(
    <MultiKeyConcurrencyEditor {...props} isSaving={false} />
  )
  await user.click(
    screen.getByRole('switch', { name: 'Inherit channel concurrency' })
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(onSave).toHaveBeenCalledExactlyOnceWith(0)
  rerender(<MultiKeyConcurrencyEditor {...props} isSaving />)
  const inherit = screen.getByRole('switch', {
    name: 'Inherit channel concurrency',
  })
  expect(inherit).toHaveAttribute('aria-disabled', 'true')
  for (const control of [
    screen.getByRole('textbox', { name: 'Concurrency limit' }),
    screen.getByRole('button', { name: 'Save' }),
    screen.getByRole('button', { name: 'Cancel' }),
  ]) {
    expect(control).toBeDisabled()
  }
  await user.click(inherit)
  expect(inherit).toHaveAttribute('aria-checked', 'false')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(onSave).toHaveBeenCalledTimes(1)
  expect(onCancel).not.toHaveBeenCalled()
})

test.each([0, 3, null])(
  'Key concurrency saves %s with stable identity and preserves sibling policy',
  async (limit) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let selected: KeyStatus = {
      ...editableAllocation,
      max_concurrent_requests: limit === null ? 3 : null,
    }
    const sibling: KeyStatus = {
      ...editableAllocation,
      id: '9007199254740993',
      index: 0,
      max_concurrent_requests: 9,
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as {
          action: string
          max_concurrent_requests: number | null
        }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([sibling, selected])
        }
        selected = {
          ...selected,
          max_concurrent_requests: request.max_concurrent_requests,
          rev: 5,
        }
        return {
          data: {
            success: true,
            data: {
              revision: 11,
              key_entry_id: selected.id,
              rev: 5,
              max_concurrent_requests: request.max_concurrent_requests,
            },
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const row = await screen.findByRole('row', { name: /^9007199254740995 / })
    await selectKeyMenuAction(user, 'Edit', row)
    const editor = await screen.findByRole('dialog', {
      name: 'Edit Key',
    })
    const inherit = within(editor).getByRole('switch', {
      name: 'Inherit channel concurrency',
    })
    await user.click(inherit)
    if (limit !== null) {
      const input = within(editor).getByRole('textbox', {
        name: 'Concurrency limit',
      })
      await user.clear(input)
      await user.type(input, String(limit))
    }
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: editableAllocation.id,
          expected_rev: 4,
          max_concurrent_requests: limit,
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(sibling.max_concurrent_requests).toBe(9)
    await selectKeyMenuAction(user, 'Edit', row)
    const reopened = await screen.findByRole('dialog', {
      name: 'Edit Key',
    })
    expect(
      within(reopened).getByRole('switch', {
        name: 'Inherit channel concurrency',
      })
    ).toHaveAttribute('aria-checked', String(limit === null))
    if (limit !== null) {
      expect(
        within(reopened).getByRole('textbox', { name: 'Concurrency limit' })
      ).toHaveValue(String(limit))
    }
  }
)

test('Key concurrency rejects invalid drafts and cancel leaves the inherited policy unchanged', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(
      keyStatusResponse([
        { ...editableAllocation, max_concurrent_requests: null },
      ])
    )
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', { name: /^9007199254740995 / })
  await selectKeyMenuAction(user, 'Edit', row)
  let editor = await screen.findByRole('dialog', {
    name: 'Edit Key',
  })
  await user.click(
    within(editor).getByRole('switch', { name: 'Inherit channel concurrency' })
  )
  const input = within(editor).getByRole('textbox', {
    name: 'Concurrency limit',
  })
  for (const invalid of ['', '-1', '1.5', '1000001', 'not a number']) {
    await user.clear(input)
    if (invalid) {
      await user.type(input, invalid)
    }
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(within(editor).getByRole('button', { name: 'Save' })).toBeDisabled()
  }
  await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  expect(post).toHaveBeenCalledTimes(1)
  await selectKeyMenuAction(user, 'Edit', row)
  editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  expect(
    within(editor).getByRole('switch', { name: 'Inherit channel concurrency' })
  ).toBeChecked()
})

test('a stale Key concurrency write closes the draft and reloads the authoritative policy', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let conflicted = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'get_key_status') {
      return keyStatusResponse([
        {
          ...editableAllocation,
          rev: conflicted ? 6 : 4,
          max_concurrent_requests: conflicted ? 9 : null,
        },
      ])
    }
    conflicted = true
    return {
      data: {
        success: false,
        error_code: 'channel_key_revision_conflict',
        message: 'Channel key configuration changed, reload and retry',
      },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', { name: /^9007199254740995 / })
  await selectKeyMenuAction(user, 'Edit', row)
  const editor = await screen.findByRole('dialog', {
    name: 'Edit Key',
  })
  await user.click(
    within(editor).getByRole('switch', { name: 'Inherit channel concurrency' })
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  await selectKeyMenuAction(user, 'Edit', row)
  const reopened = await screen.findByRole('dialog', {
    name: 'Edit Key',
  })
  expect(
    within(reopened).getByRole('textbox', { name: 'Concurrency limit' })
  ).toHaveValue('9')
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(1)
})

test.each([1, 57])(
  'a single-Key channel of provider type %s edits its saved allocation limit through the existing manager',
  async (type) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let selected: KeyStatus & { id: string; rev: number } = {
      ...editableAllocation,
      id: '9007199254740993',
      rev: 5,
      index: 0,
      max_concurrent_requests: null,
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as {
          action: string
          max_concurrent_requests?: number | null
          expected_rev?: number
        }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([selected])
        }
        if (request.action === 'set_key_configuration') {
          const limit = request.max_concurrent_requests ?? null
          selected = {
            ...selected,
            rev: selected.rev + 1,
            max_concurrent_requests: limit,
          }
          return {
            data: {
              success: true,
              data: {
                revision: 10 + selected.rev,
                key_entry_id: selected.id,
                rev: selected.rev,
                max_concurrent_requests: limit,
              },
            },
          }
        }
        throw new Error(`Unexpected allocation action: ${request.action}`)
      })
    const user = userEvent.setup()
    const singleChannel = channelSchema.parse({
      ...multiKeyChannel,
      type,
      channel_info: {
        ...multiKeyChannel.channel_info,
        is_multi_key: false,
        multi_key_size: 1,
      },
    })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={singleChannel} />
        </ChannelsProvider>
      </QueryClientProvider>
    )

    expect(await screen.findByText(selected.id)).toBeVisible()
    expect(
      screen.queryByRole('combobox', { name: /Upstream protocol for Key/ })
    ).not.toBeInTheDocument()
    if (type === 1) {
      expect(screen.getByRole('button', { name: /^Add key$/ })).toBeVisible()
    } else {
      expect(
        screen.queryByRole('button', { name: /^Add key$/ })
      ).not.toBeInTheDocument()
    }
    const openEditor = async () => {
      await user.click(
        screen.getByRole('button', { name: 'Key concurrency limit' })
      )
      return screen.findByRole('dialog', { name: 'Edit Key' })
    }
    let editor = await openEditor()
    await user.click(
      within(editor).getByRole('switch', {
        name: 'Inherit channel concurrency',
      })
    )
    await user.clear(
      within(editor).getByRole('textbox', { name: 'Concurrency limit' })
    )
    await user.type(
      within(editor).getByRole('textbox', { name: 'Concurrency limit' }),
      '3'
    )
    await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(
      post.mock.calls.filter(
        ([, request]) =>
          (request as { action: string }).action === 'set_key_configuration'
      )
    ).toHaveLength(0)
    expect(selected.max_concurrent_requests).toBeNull()

    for (const limit of [3, 0, null] as const) {
      editor = await openEditor()
      const inherit = within(editor).getByRole('switch', {
        name: 'Inherit channel concurrency',
      })
      if (limit === null) {
        if (
          !inherit.getAttribute('aria-checked') ||
          inherit.getAttribute('aria-checked') === 'false'
        ) {
          await user.click(inherit)
        }
      } else {
        if (inherit.getAttribute('aria-checked') === 'true') {
          await user.click(inherit)
        }
        const input = within(editor).getByRole('textbox', {
          name: 'Concurrency limit',
        })
        await user.clear(input)
        await user.type(input, String(limit))
      }
      const expectedRevision = selected.rev
      await user.click(within(editor).getByRole('button', { name: 'Save' }))
      await waitFor(() =>
        expect(post).toHaveBeenCalledWith(
          '/api/channel/multi_key/manage',
          expect.objectContaining({
            channel_id: 7,
            action: 'set_key_configuration',
            key_entry_id: '9007199254740993',
            expected_rev: expectedRevision,
            max_concurrent_requests: limit,
          }),
          expect.objectContaining({ singleUseAuthorization: true })
        )
      )
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', { name: 'Edit Key' })
        ).not.toBeInTheDocument()
      )
      expect(selected.max_concurrent_requests).toBe(limit)
      expect(await screen.findByText(selected.id)).toBeVisible()

      editor = await openEditor()
      expect(
        within(editor).getByRole('switch', {
          name: 'Inherit channel concurrency',
        })
      ).toHaveAttribute('aria-checked', String(limit === null))
      if (limit !== null) {
        expect(
          within(editor).getByRole('textbox', { name: 'Concurrency limit' })
        ).toHaveValue(String(limit))
      }
      await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', { name: 'Edit Key' })
        ).not.toBeInTheDocument()
      )
    }

    expect(
      post.mock.calls.filter(
        ([, request]) =>
          (request as { action: string }).action === 'set_key_configuration'
      )
    ).toHaveLength(3)
  }
)

test('single-Key concurrency requires sensitive permission and a canonical positive allocation ID and revision', async () => {
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'operator',
    role: ROLE.ADMIN,
    permissions: {
      admin_permissions: { channel: { operate: true, sensitive_write: false } },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(keyStatusResponse([{ ...editableAllocation, index: 0 }]))
  const view = render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            type: 57,
            channel_info: {
              ...multiKeyChannel.channel_info,
              is_multi_key: false,
              multi_key_size: 1,
            },
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  expect(
    await screen.findByText('No permission to perform this action')
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Key concurrency limit' })
  ).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(1)

  await act(async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  })
  for (const keyStatus of [
    { ...editableAllocation, id: '001', index: 0 },
    { ...editableAllocation, id: '31', rev: 0, index: 0 },
    { ...editableAllocation, id: undefined, index: 0 },
  ]) {
    post.mockResolvedValue(keyStatusResponse([keyStatus]))
    view.rerender(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider key={keyStatus.id ?? 'missing'}>
          <OpenDialog
            channel={channelSchema.parse({
              ...multiKeyChannel,
              type: 57,
              channel_info: {
                ...multiKeyChannel.channel_info,
                is_multi_key: false,
                multi_key_size: 1,
              },
            })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const control = await screen.findByRole('button', {
      name: 'Key concurrency limit',
    })
    expect(control).toBeDisabled()
  }
  expect(
    post.mock.calls.filter(
      ([, request]) =>
        (request as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(0)
})

test('key name save, clear, independent remark, validation and cancel use the stable allocation identity and revision', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let currentKey: KeyStatus = {
    ...editableAllocation,
    id: '1001',
    rev: 4,
    name: 'Primary account',
    remark: 'Initial note',
  }
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      key_entry_id?: string
      expected_rev?: number
      name?: string
      remark?: string
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([currentKey])
    }
    if (request.action === 'set_key_configuration') {
      currentKey = {
        ...currentKey,
        rev: (currentKey.rev ?? 4) + 1,
        name: request.name ?? currentKey.name,
        remark: request.remark ?? currentKey.remark,
      }
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: request.key_entry_id,
            rev: currentKey.rev,
            name: currentKey.name,
            remark: currentKey.remark,
          },
        },
      }
    }
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = (await screen.findByText('1001')).closest('tr')
  expect(row).not.toBeNull()
  expect(
    within(row as HTMLElement).getByRole('cell', { name: 'Primary account' })
  ).toBeVisible()
  expect(
    within(row as HTMLElement).getByRole('cell', { name: 'Initial note' })
  ).toBeVisible()

  await selectKeyMenuAction(user, 'Edit', row as HTMLElement)
  let editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  const nameInput = within(editor).getByRole('textbox', { name: 'Name' })
  expect(nameInput).toHaveValue('Primary account')
  await user.clear(nameInput)
  await user.type(nameInput, 'Discarded name')
  await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toBe(false)

  await selectKeyMenuAction(user, 'Edit', row as HTMLElement)
  editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  const reopened = within(editor).getByRole('textbox', { name: 'Name' })
  await user.clear(reopened)
  await user.type(reopened, `${'界'.repeat(256)}`)
  expect(reopened).toHaveAttribute('aria-invalid', 'true')
  expect(within(editor).getByRole('button', { name: 'Save' })).toBeDisabled()
  await user.clear(reopened)
  await user.type(reopened, 'Renamed account')
  expect(within(editor).getByRole('button', { name: 'Save' })).toBeEnabled()
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 4,
        name: 'Renamed account',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() =>
    expect(screen.getByRole('cell', { name: 'Renamed account' })).toBeVisible()
  )
  expect(screen.getByRole('cell', { name: 'Initial note' })).toBeVisible()
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(1)

  const renamedRow = screen.getByText('1001').closest('tr')
  await selectKeyMenuAction(user, 'Edit', renamedRow as HTMLElement)
  editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.clear(within(editor).getByRole('textbox', { name: 'Name' }))
  expect(within(editor).getByRole('textbox', { name: 'Name' })).toHaveValue('')
  expect(within(editor).getByRole('button', { name: 'Save' })).toBeEnabled()
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 5,
        name: '',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('cell', { name: 'Renamed account' })
    ).not.toBeInTheDocument()
  )
  expect(screen.getByRole('cell', { name: 'Initial note' })).toBeVisible()
})

test('a conflicting key name save reloads the authoritative Name and Remark instead of keeping the rejected draft', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let conflicted = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string; name?: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([
        {
          ...editableAllocation,
          id: '1001',
          rev: conflicted ? 6 : 4,
          name: conflicted ? 'Authoritative account' : 'Rejected draft',
          remark: 'Kept note',
        },
      ])
    }
    conflicted = true
    if (request.action === 'set_key_configuration') {
      return {
        data: {
          success: false,
          error_code: 'channel_key_revision_conflict',
          message: 'Channel key configuration changed, reload and retry',
        },
      }
    }
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = (await screen.findByText('1001')).closest('tr')
  await selectKeyMenuAction(user, 'Edit', row as HTMLElement)
  const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.clear(within(editor).getByRole('textbox', { name: 'Name' }))
  await user.type(
    within(editor).getByRole('textbox', { name: 'Name' }),
    'Stale rename'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  expect(
    await screen.findByRole('cell', { name: 'Authoritative account' })
  ).toBeVisible()
  expect(screen.getByRole('cell', { name: 'Kept note' })).toBeVisible()
  expect(screen.queryByText('Stale rename')).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'set_key_configuration',
      key_entry_id: '1001',
      expected_rev: 4,
      name: 'Stale rename',
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test('remark save, clear, and cancel use the stable allocation identity and revision', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const key: KeyStatus = {
    ...editableAllocation,
    id: '1001',
    rev: 4,
    remark: 'Initial note',
  }
  let currentKey = key
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      key_entry_id?: string
      expected_rev?: number
      remark?: string
      reason?: string
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([currentKey])
    }
    if (request.action === 'set_key_configuration') {
      currentKey = {
        ...currentKey,
        rev: (currentKey.rev ?? 4) + 1,
        remark: request.remark,
      }
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: request.key_entry_id,
            rev: currentKey.rev,
            remark: currentKey.remark,
            reason: request.reason ?? '',
          },
        },
      }
    }
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = (await screen.findByText('1001')).closest('tr')
  expect(row).not.toBeNull()

  await selectKeyMenuAction(user, 'Edit', row as HTMLElement)
  let editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  const remarkInput = within(editor).getByRole('textbox', { name: 'Remark' })
  expect(remarkInput).toHaveValue('Initial note')
  expect(
    within(editor).getByRole('textbox', { name: 'Disabled Reason' })
  ).toBeDisabled()
  expect(
    within(editor).getByText(
      'Disable this key before editing its disabled reason.'
    )
  ).toBeVisible()
  await user.clear(remarkInput)
  await user.type(remarkInput, 'Discarded note')
  await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toBe(false)

  await selectKeyMenuAction(user, 'Edit', row as HTMLElement)
  editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.clear(within(editor).getByRole('textbox', { name: 'Remark' }))
  await user.type(
    within(editor).getByRole('textbox', { name: 'Remark' }),
    'Saved note'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 4,
        remark: 'Saved note',
        reason: '',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() => expect(screen.getByText('Saved note')).toBeVisible())

  const updatedRow = screen.getByText('1001').closest('tr')
  await selectKeyMenuAction(user, 'Edit', updatedRow as HTMLElement)
  editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.clear(within(editor).getByRole('textbox', { name: 'Remark' }))
  expect(within(editor).getByRole('textbox', { name: 'Remark' })).toHaveValue(
    ''
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 5,
        remark: '',
        reason: '',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(2)
})

test.each([2, 3])(
  'R35 remark editing saves and clears a disable reason at status %s without enabling the selected Key or touching its sibling',
  async (status) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const sibling: KeyStatus = {
      ...editableAllocation,
      id: '1000',
      index: 0,
      remark: 'Sibling note',
      reason: 'Sibling reason',
      status: 3,
    }
    let currentKey: KeyStatus = {
      ...editableAllocation,
      id: '1001',
      status,
      remark: 'Initial note',
      reason: 'Paused for review',
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as {
          action: string
          remark: string
          reason: string
        }
        if (request.action === 'get_key_status') {
          return keyStatusResponse([sibling, currentKey])
        }
        currentKey = {
          ...currentKey,
          remark: request.remark,
          reason: request.reason,
          rev: (currentKey.rev ?? 4) + 1,
        }
        return {
          data: {
            success: true,
            data: {
              revision: 11,
              key_entry_id: currentKey.id,
              rev: currentKey.rev,
              remark: currentKey.remark,
              reason: currentKey.reason,
            },
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    let row = await screen.findByRole('row', { name: /^1001 / })
    await selectKeyMenuAction(user, 'Edit', row)
    let editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    const discardedReason = within(editor).getByRole('textbox', {
      name: 'Disabled Reason',
    })
    expect(discardedReason).toHaveValue('Paused for review')
    await user.clear(discardedReason)
    await user.type(discardedReason, 'Discarded reason')
    await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(post).toHaveBeenCalledTimes(1)
    await selectKeyMenuAction(user, 'Edit', row)
    editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    const note = within(editor).getByRole('textbox', { name: 'Remark' })
    await user.clear(note)
    await user.type(note, 'Updated note')
    const reason = within(editor).getByRole('textbox', {
      name: 'Disabled Reason',
    })
    expect(reason).toHaveValue('Paused for review')
    expect(reason).toBeEnabled()
    await user.clear(reason)
    await user.click(reason)
    await user.paste('\0')
    expect(reason).toHaveAttribute('aria-invalid', 'true')
    expect(within(editor).getByRole('button', { name: 'Save' })).toBeDisabled()
    await user.clear(reason)
    await user.click(reason)
    await user.paste('界'.repeat(21845))
    expect(reason).toHaveValue('界'.repeat(21845))
    expect(within(editor).getByRole('button', { name: 'Save' })).toBeEnabled()
    await user.paste('a')
    expect(reason).toHaveValue(`${'界'.repeat(21845)}a`)
    expect(reason).toHaveAttribute('aria-invalid', 'true')
    expect(within(editor).getByRole('button', { name: 'Save' })).toBeDisabled()
    await user.clear(reason)
    await user.type(reason, 'Awaiting manual review')
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: '1001',
          expected_rev: 4,
          remark: 'Updated note',
          reason: 'Awaiting manual review',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    row = await screen.findByRole('row', { name: /^1001 / })
    expect(within(row).getByText('Awaiting manual review')).toBeVisible()
    expect(within(row).getByRole('button', { name: 'Enable' })).toBeEnabled()
    expect(screen.getByRole('row', { name: /^1000 / })).toHaveTextContent(
      'Sibling reason'
    )
    await selectKeyMenuAction(user, 'Edit', row)
    editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    await user.clear(
      within(editor).getByRole('textbox', { name: 'Disabled Reason' })
    )
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 7,
          action: 'set_key_configuration',
          key_entry_id: '1001',
          expected_rev: 5,
          remark: 'Updated note',
          reason: '',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    row = await screen.findByRole('row', { name: /^1001 / })
    expect(
      within(row).queryByText('Awaiting manual review')
    ).not.toBeInTheDocument()
    expect(within(row).getByText('Updated note')).toBeVisible()
    expect(within(row).getByRole('button', { name: 'Enable' })).toBeEnabled()
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action !== 'get_key_status'
      )
    ).toHaveLength(2)
  }
)

test.each(['failure', 'conflict'] as const)(
  'R35 a %s remark/reason save never changes status or replays the stale metadata',
  async (outcome) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let rejected = false
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        if ((body as { action: string }).action === 'get_key_status') {
          return keyStatusResponse([
            {
              ...editableAllocation,
              id: '1001',
              status: 3,
              rev: rejected ? 6 : 4,
              remark: 'Server note',
              reason: rejected ? 'Authoritative reason' : 'Initial reason',
            },
          ])
        }
        rejected = true
        return {
          data: {
            success: false,
            message: 'Metadata rejected',
            error_code:
              outcome === 'conflict'
                ? 'channel_key_revision_conflict'
                : undefined,
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const row = await screen.findByRole('row', { name: /^1001 / })
    await selectKeyMenuAction(user, 'Edit', row)
    const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    const reason = within(editor).getByRole('textbox', {
      name: 'Disabled Reason',
    })
    await user.clear(reason)
    await user.type(reason, 'Rejected reason')
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          action: 'set_key_configuration',
          key_entry_id: '1001',
          expected_rev: 4,
          reason: 'Rejected reason',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    if (outcome === 'conflict') {
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', { name: 'Edit Key' })
        ).not.toBeInTheDocument()
      )
      expect(await screen.findByText('Authoritative reason')).toBeVisible()
    } else {
      await waitFor(() =>
        expect(
          within(editor).getByRole('button', { name: 'Save' })
        ).toBeEnabled()
      )
      expect(reason).toHaveValue('Rejected reason')
      await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', { name: 'Edit Key' })
        ).not.toBeInTheDocument()
      )
    }
    expect(screen.getByRole('button', { name: 'Enable' })).toBeEnabled()
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action !== 'get_key_status'
      )
    ).toHaveLength(1)
  }
)

test('a late remark result from a previous channel does not update the new channel', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let resolveSave!: (value: {
    data: {
      success: boolean
      data: {
        revision: number
        key_entry_id: string
        rev: number
        remark: string
      }
    }
  }) => void
  const save = new Promise<{
    data: {
      success: boolean
      data: {
        revision: number
        key_entry_id: string
        rev: number
        remark: string
      }
    }
  }>((resolve) => {
    resolveSave = resolve
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string; channel_id: number }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([
        {
          ...editableAllocation,
          id: request.channel_id === 7 ? '1001' : '2001',
          rev: 4,
          remark: request.channel_id === 7 ? 'Old note' : 'Next note',
        },
      ])
    }
    return save
  })
  const client = new QueryClient()
  const view = (row: Channel) => (
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <OpenDialog channel={row} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const firstChannel = channelSchema.parse(multiKeyChannel)
  const nextChannel = channelSchema.parse({
    ...multiKeyChannel,
    id: 8,
    name: 'Next Channel',
  })
  const { rerender } = render(view(firstChannel))
  const user = userEvent.setup()

  const firstRow = await screen.findByText('1001')
  await selectKeyMenuAction(user, 'Edit', firstRow.closest('tr') as HTMLElement)
  const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.clear(within(editor).getByRole('textbox', { name: 'Remark' }))
  await user.type(
    within(editor).getByRole('textbox', { name: 'Remark' }),
    'Stale note'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_configuration',
        channel_id: 7,
        key_entry_id: '1001',
        expected_rev: 4,
        remark: 'Stale note',
      }),
      expect.anything()
    )
  )

  rerender(view(nextChannel))
  expect(
    await screen.findByRole('dialog', { name: /Next Channel/ })
  ).toBeVisible()
  expect(await screen.findByText('Next note')).toBeVisible()
  await act(async () => {
    resolveSave({
      data: {
        success: true,
        data: {
          revision: 11,
          key_entry_id: '1001',
          rev: 5,
          remark: 'Stale note',
        },
      },
    })
    await save
  })
  expect(screen.getByText('Next note')).toBeVisible()
  expect(screen.queryByText('Stale note')).not.toBeInTheDocument()
})

test('a plugin channel shows each key its own balance', async () => {
  vi.spyOn(api, 'post').mockResolvedValue(
    keyStatusResponse([
      { index: 0, status: 1 },
      { index: 1, status: 1 },
      { index: 2, status: 1 },
    ])
  )
  const channel = channelSchema.parse({
    ...multiKeyChannel,
    channel_info: { ...multiKeyChannel.channel_info, multi_key_size: 3 },
    balance_detail: {
      amount: null,
      currency: 'USD',
      unlimited: false,
      windows: [],
      keys: {
        '0': { amount: 42, currency: 'CNY', unlimited: false, windows: [] },
        '1': {
          amount: null,
          currency: 'USD',
          unlimited: false,
          windows: [{ name: 'Daily', used: 30, limit: 40 }],
          error: 'Key rejected by upstream',
        },
      },
    },
  })

  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const first = await screen.findByRole('row', { name: /\b1\.\s*-/ })
  expect(within(first).getByText('CN¥42')).toBeInTheDocument()
  const second = screen.getByRole('row', { name: /\b2\.\s*-/ })
  expect(within(second).getByText('75% used')).toBeInTheDocument()
  expect(within(second).getByText('Daily: 30 / 40')).toBeInTheDocument()
  expect(
    within(second).getByText('Last error: Key rejected by upstream')
  ).toBeInTheDocument()
  const balanceColumn = screen
    .getAllByRole('columnheader')
    .findIndex((header) => header.textContent === 'Balance')
  const third = screen.getByRole('row', { name: /\b3\.\s*-/ })
  expect(within(third).getAllByRole('cell')[balanceColumn]).toHaveTextContent(
    /^-$/
  )
})

test('adding a named Key on a full second page preserves page, size and the remembered Enabled filter', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let records: KeyStatus[] = Array.from({ length: 20 }, (_, index) => ({
    id: String(index + 101),
    rev: 1,
    index,
    status: 1,
    name: `Account ${index + 1}`,
    remark: '',
  }))
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      page?: number
      page_size?: number
      status?: number
      append_keys?: { key: string; name: string; remark: string }[]
    }
    if (request.action === 'append_keys') {
      records = [
        ...records,
        {
          id: '121',
          rev: 1,
          index: 20,
          status: 1,
          name: request.append_keys?.[0]?.name,
          remark: request.append_keys?.[0]?.remark,
        },
      ]
      return { data: { success: true, data: { revision: 11 } } }
    }
    const size = request.page_size ?? 10
    const page = request.page ?? 1
    const visible = records.filter(
      (key) => request.status === undefined || key.status === request.status
    )
    return {
      data: {
        success: true,
        data: {
          ...keyStatusResponse(records).data.data,
          keys: visible.slice((page - 1) * size, page * size),
          revision: records.length === 20 ? 10 : 11,
          total: visible.length,
          page,
          page_size: size,
          total_pages: Math.ceil(visible.length / size),
        },
      },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await screen.findByText('Account 1')
  await user.click(screen.getAllByRole('combobox')[0])
  await user.click(await screen.findByRole('option', { name: 'Enabled' }))
  await user.click(screen.getByRole('button', { name: 'Next page' }))
  await screen.findByText('Account 11')
  await user.click(screen.getByRole('button', { name: 'Add key' }))
  const addition = await screen.findByRole('alertdialog', {
    name: 'Add key',
  })
  await user.type(
    within(addition).getByLabelText('Upstream Key'),
    'new-key-secret'
  )
  await user.type(within(addition).getByLabelText(/Name/), 'New account')
  await user.type(within(addition).getByLabelText(/Remark/), 'New note')
  await user.click(within(addition).getByRole('button', { name: 'Add key' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('alertdialog', { name: 'Add key' })
    ).not.toBeInTheDocument()
  )
  expect(screen.getByText('Page 2 of 3')).toBeVisible()
  expect(screen.getByText('Account 11')).toBeVisible()
  expect(screen.queryByText('Account 1')).not.toBeInTheDocument()
  expect(post).toHaveBeenLastCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      action: 'get_key_status',
      page: 2,
      page_size: 10,
      status: 1,
    }),
    expect.anything()
  )
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      action: 'append_keys',
      channel_id: 7,
      expected_revision: 10,
      append_keys: [
        { key: 'new-key-secret', name: 'New account', remark: 'New note' },
      ],
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
  expect(localStorage.getItem('newapi:key-manager:v1:status')).toBe('1')
  await user.click(screen.getByRole('combobox', { name: 'Keys per page' }))
  await user.click(await screen.findByRole('option', { name: '20' }))
  await screen.findByText('Page 1 of 2')
  expect(post).toHaveBeenLastCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      action: 'get_key_status',
      page: 1,
      page_size: 20,
      status: 1,
    }),
    expect.anything()
  )
  for (const size of [30, 40, 50, 100, 10]) {
    await user.click(screen.getByRole('combobox', { name: 'Keys per page' }))
    await user.click(await screen.findByRole('option', { name: String(size) }))
    await waitFor(() =>
      expect(post).toHaveBeenLastCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          action: 'get_key_status',
          page: 1,
          page_size: size,
          status: 1,
        }),
        expect.anything()
      )
    )
    expect(
      await screen.findByText(size === 10 ? 'Page 1 of 3' : 'Page 1 of 1')
    ).toBeVisible()
  }
})

test('status preference applies to the first request after reopening and switching channels even when storage writes fail', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(keyStatusResponse([editableAllocation]))
  const client = new QueryClient()
  const first = channelSchema.parse({ ...multiKeyChannel, type: 1 })
  const second = channelSchema.parse({
    ...multiKeyChannel,
    id: 8,
    name: 'Second channel',
    type: 1,
  })
  const view = (channel: Channel, open: boolean) => (
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <OpenDialog channel={channel} open={open} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(view(first, true))
  await screen.findByText('9007199254740995')
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new Error('Storage blocked')
  })
  const user = userEvent.setup()
  await user.click(screen.getAllByRole('combobox')[0])
  await user.click(await screen.findByRole('option', { name: 'Enabled' }))
  await waitFor(() =>
    expect(useKeyManagerPreferencesStore.getState().statusFilter).toBe(1)
  )
  rerender(view(first, false))
  rerender(view(first, true))
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'get_key_status',
        page: 1,
        status: 1,
      }),
      expect.anything()
    )
  )
  rerender(view(second, true))
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 8,
        action: 'get_key_status',
        page: 1,
        status: 1,
      }),
      expect.anything()
    )
  )
  useKeyManagerPreferencesStore.getState().setStatusFilter(Number.NaN)
  expect(useKeyManagerPreferencesStore.getState().statusFilter).toBe(1)
})

test('Batch Add sends separate metadata atomically and Cancel sends no mutation', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(keyStatusResponse([editableAllocation]))
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await screen.findByText('9007199254740995')
  await user.click(screen.getByRole('button', { name: 'Batch Add' }))
  let batch = await screen.findByRole('alertdialog', { name: 'Batch Add' })
  await user.type(within(batch).getByLabelText('Upstream Key'), 'discarded')
  await user.click(within(batch).getByRole('button', { name: 'Cancel' }))
  expect(
    post.mock.calls.every(
      ([, body]) => (body as { action: string }).action === 'get_key_status'
    )
  ).toBe(true)
  await user.click(screen.getByRole('button', { name: 'Batch Add' }))
  batch = await screen.findByRole('alertdialog', { name: 'Batch Add' })
  expect(within(batch).getByLabelText('Upstream Key')).toHaveValue('')
  await user.type(within(batch).getByLabelText('Upstream Key'), 'same-secret')
  await user.type(within(batch).getByLabelText(/Name/), 'First name')
  await user.click(within(batch).getByRole('button', { name: 'Add Row' }))
  await user.type(
    within(batch).getAllByLabelText('Upstream Key')[1],
    'same-secret'
  )
  await user.type(within(batch).getAllByLabelText(/Remark/)[1], 'Second note')
  await user.click(within(batch).getByRole('button', { name: 'Add' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'append_keys',
        expected_revision: 10,
        append_keys: [
          { key: 'same-secret', name: 'First name', remark: '' },
          { key: 'same-secret', name: '', remark: 'Second note' },
        ],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test('a late append result cannot close the new channel addition or reload its page', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let finish!: (value: {
    data: { success: boolean; data: { revision: number } }
  }) => void
  const pending = new Promise<{
    data: { success: boolean; data: { revision: number } }
  }>((resolve) => {
    finish = resolve
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    if ((body as { action: string }).action === 'append_keys') return pending
    return keyStatusResponse([editableAllocation])
  })
  const client = new QueryClient()
  const view = (id: number) => (
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({
            ...multiKeyChannel,
            id,
            type: 1,
            name: `Channel ${id}`,
          })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(view(7))
  const user = userEvent.setup()
  await screen.findByText('9007199254740995')
  await user.click(screen.getByRole('button', { name: 'Add key' }))
  let addition = await screen.findByRole('alertdialog', {
    name: 'Add key',
  })
  await user.type(within(addition).getByLabelText('Upstream Key'), 'old-secret')
  await user.type(within(addition).getByLabelText(/Name/), 'Old account')
  await user.click(within(addition).getByRole('button', { name: 'Add key' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({ channel_id: 7, action: 'append_keys' }),
      expect.anything()
    )
  )
  rerender(view(8))
  await screen.findByRole('dialog', { name: /Channel 8/ })
  await waitFor(() =>
    expect(
      screen.queryByRole('alertdialog', { name: 'Add key' })
    ).not.toBeInTheDocument()
  )
  await user.click(screen.getByRole('button', { name: 'Add key' }))
  addition = await screen.findByRole('alertdialog', { name: 'Add key' })
  await user.type(within(addition).getByLabelText('Upstream Key'), 'new-secret')
  const callsBeforeCompletion = post.mock.calls.length
  await act(async () =>
    finish({ data: { success: true, data: { revision: 11 } } })
  )
  expect(addition).toBeVisible()
  expect(within(addition).getByLabelText('Upstream Key')).toHaveValue(
    'new-secret'
  )
  expect(post).toHaveBeenCalledTimes(callsBeforeCompletion)
})

test('Key routing defaults preserve null inheritance, explicit zero, safe priority bounds and cancel', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let key: KeyStatus = {
    ...editableAllocation,
    priority: null,
    weight: null,
  }
  const sibling: KeyStatus = {
    ...editableAllocation,
    id: '9007199254740993',
    rev: 2,
    index: 0,
    priority: 8,
    weight: 3,
  }
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      priority?: number | null
      weight?: number | null
      expected_rev?: number
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([sibling, key])
    }
    if (request.action === 'set_key_routing') {
      key = {
        ...key,
        rev: (key.rev ?? 4) + 1,
        priority: request.priority,
        weight: request.weight,
      }
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: key.id,
            rev: key.rev,
            priority: key.priority,
            weight: key.weight,
          },
        },
      }
    }
    throw new Error(`Unexpected allocation action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', { name: /^9007199254740995 / })
  const headers = screen.getAllByRole('columnheader')
  const priorityColumn = headers.findIndex(
    (header) => header.textContent === 'Priority'
  )
  const weightColumn = headers.findIndex(
    (header) => header.textContent === 'Weight'
  )
  expect(priorityColumn).toBeGreaterThanOrEqual(0)
  expect(weightColumn).toBeGreaterThanOrEqual(0)
  expect(within(row).getAllByRole('cell')[priorityColumn]).toHaveTextContent(
    '0 · Default'
  )
  expect(within(row).getAllByRole('cell')[weightColumn]).toHaveTextContent(
    '1 · Default'
  )
  await selectKeyMenuAction(user, 'Edit Key routing', row)
  let editor = await screen.findByRole('dialog', { name: 'Edit Key routing' })
  let priority = within(editor).getByRole('textbox', { name: 'Priority' })
  let weight = within(editor).getByRole('textbox', { name: 'Weight' })
  expect(priority).toHaveValue('')
  expect(weight).toHaveValue('')
  await user.type(priority, '-9007199254740992')
  expect(priority).toHaveAttribute('aria-invalid', 'true')
  expect(within(editor).getByRole('button', { name: 'Save' })).toBeDisabled()
  await user.clear(priority)
  await user.type(priority, '9')
  await user.type(weight, '0')
  await user.click(within(editor).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key routing' })
    ).not.toBeInTheDocument()
  )
  expect(
    post.mock.calls.filter(
      ([, body]) => (body as { action: string }).action === 'set_key_routing'
    )
  ).toHaveLength(0)

  await selectKeyMenuAction(user, 'Edit Key routing', row)
  editor = await screen.findByRole('dialog', { name: 'Edit Key routing' })
  priority = within(editor).getByRole('textbox', { name: 'Priority' })
  weight = within(editor).getByRole('textbox', { name: 'Weight' })
  await user.type(priority, '-9007199254740991')
  await user.type(weight, '0')
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      {
        channel_id: 7,
        action: 'set_key_routing',
        key_entry_id: editableAllocation.id,
        expected_rev: 4,
        priority: -9007199254740991,
        weight: 0,
      },
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key routing' })
    ).not.toBeInTheDocument()
  )
  expect(key).toMatchObject({ priority: -9007199254740991, weight: 0, rev: 5 })
  expect(sibling).toMatchObject({ priority: 8, weight: 3, rev: 2 })

  await selectKeyMenuAction(user, 'Edit Key routing', row)
  editor = await screen.findByRole('dialog', { name: 'Edit Key routing' })
  priority = within(editor).getByRole('textbox', { name: 'Priority' })
  weight = within(editor).getByRole('textbox', { name: 'Weight' })
  expect(priority).toHaveValue('-9007199254740991')
  expect(weight).toHaveValue('0')
  await user.clear(priority)
  await user.clear(weight)
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/multi_key/manage',
      {
        channel_id: 7,
        action: 'set_key_routing',
        key_entry_id: editableAllocation.id,
        expected_rev: 5,
        priority: null,
        weight: null,
      },
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test('a stale Key routing revision returns the authoritative values', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const error = vi.spyOn(toast, 'error')
  let conflicted = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const action = (body as { action: string }).action
    if (action === 'get_key_status') {
      return keyStatusResponse([
        {
          ...editableAllocation,
          rev: conflicted ? 8 : 4,
          priority: conflicted ? 17 : null,
          weight: conflicted ? 6 : null,
        },
      ])
    }
    conflicted = true
    return {
      data: {
        success: false,
        error_code: 'channel_key_revision_conflict',
        message: 'Channel key configuration changed, reload and retry',
      },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', { name: /^9007199254740995 / })
  await selectKeyMenuAction(user, 'Edit Key routing', row)
  const editor = await screen.findByRole('dialog', { name: 'Edit Key routing' })
  await user.type(
    within(editor).getByRole('textbox', { name: 'Priority' }),
    '12'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key routing' })
    ).not.toBeInTheDocument()
  )
  await waitFor(() =>
    expect(error).toHaveBeenCalledWith(
      'Channel key configuration changed, reload and retry'
    )
  )
  expect(within(row).getByRole('cell', { name: '17' })).toBeVisible()
  expect(within(row).getByRole('cell', { name: '6' })).toBeVisible()
  expect(
    post.mock.calls.filter(
      ([, request]) =>
        (request as { action: string }).action === 'set_key_routing'
    )
  ).toHaveLength(1)
})

test.each(['rejected', 'conflict'] as const)(
  'invalid metadata blocks writes and a %s append retains its draft and full second page',
  async (failure) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let rejected = false
    const records: KeyStatus[] = Array.from({ length: 20 }, (_, index) => ({
      ...editableAllocation,
      id: String(index + 101),
      index,
      name: `Account ${index + 1}`,
    }))
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as {
          action: string
          page?: number
          page_size?: number
        }
        if (request.action === 'append_keys') {
          rejected = true
          return {
            data: {
              success: false,
              message: 'Addition rejected',
              error_code:
                failure === 'conflict'
                  ? 'channel_key_revision_conflict'
                  : undefined,
            },
          }
        }
        const page = request.page ?? 1
        return {
          data: {
            success: true,
            data: {
              ...keyStatusResponse(records).data.data,
              keys: records.slice((page - 1) * 10, page * 10),
              revision: rejected ? 11 : 10,
              total: 20,
              page,
              page_size: 10,
              total_pages: 2,
            },
          },
        }
      })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog
            channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
          />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await screen.findByText('Account 1')
    await user.click(screen.getByRole('button', { name: 'Next page' }))
    await screen.findByText('Account 11')
    await user.click(screen.getByRole('button', { name: 'Add key' }))
    const addition = await screen.findByRole('alertdialog', {
      name: 'Add key',
    })
    await user.type(
      within(addition).getByLabelText('Upstream Key'),
      'draft-secret'
    )
    await user.click(within(addition).getByLabelText(/Name/))
    await user.paste('a'.repeat(256))
    expect(within(addition).getByLabelText(/Name/)).toHaveValue('a'.repeat(256))
    expect(
      within(addition).getByRole('button', { name: 'Add key' })
    ).toBeDisabled()
    expect(
      post.mock.calls.every(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      )
    ).toBe(true)
    await user.clear(within(addition).getByLabelText(/Name/))
    await user.type(within(addition).getByLabelText(/Name/), 'Valid name')
    await user.type(within(addition).getByLabelText(/Remark/), 'Kept note')
    await user.click(within(addition).getByRole('button', { name: 'Add key' }))
    await waitFor(() =>
      expect(
        within(addition).getByRole('button', { name: 'Add key' })
      ).toBeEnabled()
    )
    expect(addition).toBeVisible()
    expect(within(addition).getByLabelText('Upstream Key')).toHaveValue(
      'draft-secret'
    )
    expect(within(addition).getByLabelText(/Name/)).toHaveValue('Valid name')
    expect(within(addition).getByLabelText(/Remark/)).toHaveValue('Kept note')
    expect(screen.getByText('Page 2 of 2')).toBeVisible()
    expect(screen.getByText('Account 11')).toBeVisible()
    expect(screen.queryByText('Account 1')).not.toBeInTheDocument()
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      )
    ).toHaveLength(failure === 'conflict' ? 3 : 2)
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action === 'append_keys'
      )
    ).toHaveLength(1)
  }
)

test('R80 one Save submits the whole Key configuration once and keeps the editor open on a field error', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const allocation: KeyStatus = {
    ...editableAllocation,
    id: '9007199254740995',
    rev: 4,
    index: 1,
    status: 1,
    upstream_protocol: 'inherit',
    max_concurrent_requests: null,
    scope_mode: 'all',
    models: [],
  }
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string; secret?: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([allocation])
    }
    if (request.secret === 'sk-bad') {
      // The real API answers HTTP 400, which the Axios interceptor rejects.
      throw new AxiosError(
        'Request failed with status code 400',
        'ERR_BAD_REQUEST',
        undefined,
        undefined,
        {
          status: 400,
          statusText: 'Bad Request',
          headers: {},
          config: { headers: {} } as never,
          data: {
            success: false,
            error_code: 'channel_key_configuration_invalid',
            error_field: 'secret',
            message: 'Invalid parameters',
          },
        }
      )
    }
    return {
      data: {
        success: true,
        data: {
          revision: 11,
          key_entry_id: allocation.id,
          rev: 5,
          channel_models: ['gpt-6-astra'],
        },
      },
    }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', { name: /^9007199254740995 / })
  await selectKeyMenuAction(user, 'Edit', row)
  const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  await user.type(
    within(editor).getByRole('textbox', { name: 'Name' }),
    'Renamed key'
  )
  await user.type(
    within(editor).getByRole('textbox', { name: 'Remark' }),
    'Updated remark'
  )
  await user.type(within(editor).getByLabelText('Key'), 'sk-bad')
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(within(editor).getByRole('alert')).toBeVisible())
  expect(post).toHaveBeenCalledTimes(2)
  expect(within(editor).getByRole('button', { name: 'Save' })).toBeEnabled()

  await user.clear(within(editor).getByLabelText('Key'))
  await user.type(within(editor).getByLabelText('Key'), 'sk-upstream-secret')
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '9007199254740995',
        expected_rev: 4,
        expected_revision: 10,
        name: 'Renamed key',
        remark: 'Updated remark',
        secret: 'sk-upstream-secret',
        reason: '',
        max_concurrent_requests: null,
        models: [],
        scope_mode: 'all',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(2)
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
})

function concurrencyGroup(
  overrides: Partial<KeyConcurrencyGroup> = {}
): KeyConcurrencyGroup {
  return {
    id: '1',
    name: 'Shared pool',
    max_concurrent_requests: 20,
    assigned_keys: 2,
    current: 3,
    scope: 'instance',
    sample_time: 1,
    ...overrides,
  }
}

function groupsResponse(
  revision: number,
  groups: KeyConcurrencyGroup[]
): {
  data: {
    success: boolean
    data: { revision: number; concurrency_groups: KeyConcurrencyGroup[] }
  }
} {
  return {
    data: {
      success: true,
      data: { revision, concurrency_groups: groups },
    },
  }
}

test('concurrency groups: list renders with edit/delete and an assigned delete asks for confirmation', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups = [concurrencyGroup({ assigned_keys: 2 })]
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      group_id?: string
      confirm_assigned?: boolean
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([{ ...editableAllocation, index: 0 }])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    if (request.action === 'delete_concurrency_group') {
      expect(request.group_id).toBe('1')
      expect(request.confirm_assigned).toBe(true)
      groups.length = 0
      return { data: { success: true, data: { revision: 11, group_id: '1' } } }
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  expect(await within(manager).findByText('Shared pool')).toBeVisible()
  expect(within(manager).getByText('3 / 20')).toBeVisible()
  const groupMeta = within(manager).getAllByText((_content, node) =>
    (node?.textContent ?? '').includes('2 assigned Keys')
  )[0]
  expect(groupMeta).toBeVisible()
  expect(groupMeta.textContent).toContain('2 assigned Keys')
  expect(groupMeta.textContent).toContain('Instance')
  expect(within(manager).getByRole('button', { name: 'Edit' })).toBeEnabled()
  await user.click(within(manager).getByRole('button', { name: 'Delete' }))
  const confirmation = await screen.findByRole('alertdialog', {
    name: 'Delete concurrency group',
  })
  expect(
    within(confirmation).getByText(
      'Assigned Keys return to their saved channel or independent concurrency policy.'
    )
  ).toBeVisible()
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'delete_concurrency_group'
    )
  ).toBe(false)
  await user.click(within(confirmation).getByRole('button', { name: 'Delete' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'delete_concurrency_group',
        group_id: '1',
        confirm_assigned: true,
        expected_revision: 10,
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() =>
    expect(within(manager).queryByText('Shared pool')).not.toBeInTheDocument()
  )
})

test('concurrency groups: create validates name and limit, then edits the existing group', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups: KeyConcurrencyGroup[] = []
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      name?: string
      max_concurrent_requests?: number
      group_id?: string
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([{ ...editableAllocation, index: 0 }])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    if (request.action === 'create_concurrency_group') {
      groups.push(
        concurrencyGroup({
          id: '2',
          name: request.name ?? '',
          max_concurrent_requests: request.max_concurrent_requests ?? 0,
          assigned_keys: 0,
          current: 0,
        })
      )
      return { data: { success: true, data: { revision: 11, group_id: '2' } } }
    }
    if (request.action === 'update_concurrency_group') {
      expect(request.group_id).toBe('2')
      return { data: { success: true, data: { revision: 12, group_id: '2' } } }
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  await user.click(
    within(manager).getByRole('button', { name: 'Create concurrency group' })
  )
  const createDialog = await screen.findByRole('dialog', {
    name: 'Create concurrency group',
  })
  // Defaults are valid: the dialog's initial name is empty, so Save is disabled.
  const save = within(createDialog).getByRole('button', { name: 'Save' })
  expect(save).toBeDisabled()
  const nameInput = within(createDialog).getByLabelText('Group name')
  const limitInput = within(createDialog).getByLabelText('Concurrency limit')
  await user.type(nameInput, 'Pool A')
  await user.clear(limitInput)
  await user.type(limitInput, '1000001')
  expect(save).toBeDisabled()
  expect(within(createDialog).queryByRole('alert')).not.toBeInTheDocument()
  await user.clear(limitInput)
  await user.type(limitInput, '25')
  expect(save).toBeEnabled()
  await user.click(save)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'create_concurrency_group',
        name: 'Pool A',
        max_concurrent_requests: 25,
        expected_revision: 10,
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() => expect(within(manager).getByText('Pool A')).toBeVisible())
  // Edit the created group's limit and save it back.
  await user.click(within(manager).getByRole('button', { name: 'Edit' }))
  const editDialog = await screen.findByRole('dialog', {
    name: 'Edit concurrency group',
  })
  const editLimit = within(editDialog).getByLabelText('Concurrency limit')
  await user.clear(editLimit)
  await user.type(editLimit, '40')
  await user.click(within(editDialog).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'update_concurrency_group',
        group_id: '2',
        name: 'Pool A',
        max_concurrent_requests: 40,
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test('concurrency groups: assigning a group disables the independent limit, and removing it restores it', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups = [concurrencyGroup({ id: '1', name: 'Shared pool' })]
  let allocation: KeyStatus = {
    ...editableAllocation,
    index: 0,
    max_concurrent_requests: 5,
  }
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      concurrency_group_id?: string
      max_concurrent_requests?: number | null
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([allocation])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    if (request.action === 'set_key_configuration') {
      allocation = {
        ...allocation,
        rev: 5,
        concurrency_group_id: request.concurrency_group_id,
        max_concurrent_requests: request.concurrency_group_id
          ? null
          : (request.max_concurrent_requests ?? null),
      }
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: allocation.id,
            rev: 5,
          },
        },
      }
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole('row', { name: /^9007199254740995 / })
  // The manager entry point loads the group list; the editor then shares it.
  await user.click(screen.getByRole('button', { name: 'Concurrency groups' }))
  const groupManager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  await within(groupManager).findByText('Shared pool')
  await user.click(within(groupManager).getByRole('button', { name: 'Close' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Concurrency groups' })
    ).not.toBeInTheDocument()
  )
  await selectKeyMenuAction(user, 'Edit', row)
  let editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  const groupSelect = within(editor).getByRole('combobox', {
    name: 'Concurrency group',
  })
  expect(groupSelect).toHaveTextContent('No concurrency group')
  const limitInput = within(editor).getByRole('textbox', {
    name: 'Concurrency limit',
  })
  expect(limitInput).toHaveValue('5')
  await user.click(groupSelect)
  await user.click(await screen.findByRole('option', { name: 'Shared pool' }))
  expect(groupSelect).toHaveTextContent('Shared pool')
  expect(limitInput).toBeDisabled()
  expect(
    within(editor).getByRole('switch', {
      name: 'Inherit channel concurrency',
    })
  ).toHaveAttribute('aria-disabled', 'true')
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '9007199254740995',
        concurrency_group_id: '1',
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  const savedCall = post.mock.calls.find(
    ([, body]) =>
      (body as { action: string }).action === 'set_key_configuration'
  )
  expect(savedCall?.[1]).not.toHaveProperty('max_concurrent_requests')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  await selectKeyMenuAction(user, 'Edit', row)
  editor = await screen.findByRole('dialog', { name: 'Edit Key' })
  const reopenedGroups = within(editor).getByRole('combobox', {
    name: 'Concurrency group',
  })
  expect(reopenedGroups).toHaveTextContent('Shared pool')
  await user.click(reopenedGroups)
  await user.click(
    await screen.findByRole('option', { name: 'No concurrency group' })
  )
  // The Key saved under a group has no independent limit, so leaving the group
  // returns it to the inherited policy instead of inventing a limit.
  const inheritSwitch = within(editor).getByRole('switch', {
    name: 'Inherit channel concurrency',
  })
  expect(inheritSwitch).not.toHaveAttribute('aria-disabled', 'true')
  expect(inheritSwitch).toBeChecked()
  await user.click(inheritSwitch)
  expect(
    within(editor).getByRole('textbox', { name: 'Concurrency limit' })
  ).toBeEnabled()
  await user.click(inheritSwitch)
  await user.click(within(editor).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string; concurrency_group_id?: string }).action ===
            'set_key_configuration' &&
          (body as { concurrency_group_id?: string }).concurrency_group_id ===
            ''
      )
    ).toBe(true)
  )
  const leaveCall = post.mock.calls.find(
    ([, body]) =>
      (body as { action: string; concurrency_group_id?: string }).action ===
        'set_key_configuration' &&
      (body as { concurrency_group_id?: string }).concurrency_group_id === ''
  )
  expect(leaveCall?.[1]).toEqual(
    expect.objectContaining({
      channel_id: 7,
      action: 'set_key_configuration',
      key_entry_id: '9007199254740995',
      concurrency_group_id: '',
      max_concurrent_requests: null,
    })
  )
  expect(leaveCall?.[2]).toEqual(
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test('concurrency groups: a stale revision reloads the list and closes the manager', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups = [concurrencyGroup({ id: '1', name: 'Shared pool' })]
  let conflicted = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([{ ...editableAllocation, index: 0 }])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(conflicted ? 11 : 10, groups)
    }
    if (request.action === 'update_concurrency_group') {
      conflicted = true
      return {
        data: {
          success: false,
          error_code: 'channel_key_revision_conflict',
          message: 'Channel key configuration changed, reload and retry',
        },
      }
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  await within(manager).findByText('Shared pool')
  await user.click(within(manager).getByRole('button', { name: 'Edit' }))
  const editDialog = await screen.findByRole('dialog', {
    name: 'Edit concurrency group',
  })
  await user.click(within(editDialog).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Concurrency groups' })
    ).not.toBeInTheDocument()
  )
  await waitFor(() =>
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      ).length
    ).toBeGreaterThanOrEqual(2)
  )
})

test('concurrency groups: the toolbar keeps the total and create actions outside the scrolling list', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups = [
    concurrencyGroup({ id: '1', name: 'Shared pool', assigned_keys: 2 }),
    concurrencyGroup({ id: '2', name: 'Burst pool', assigned_keys: 0 }),
  ]
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([{ ...editableAllocation, index: 0 }])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  expect(await within(manager).findByText('2 concurrency groups')).toBeVisible()
  const list = within(manager).getByTestId('concurrency-group-list')
  const toolbarTotal = within(manager).getByText('2 concurrency groups')
  const toolbar = within(manager).getByTestId('concurrency-group-toolbar')
  const create = within(manager).getByRole('button', {
    name: 'Create concurrency group',
  })
  const batch = within(manager).getByRole('button', {
    name: 'Batch create concurrency groups',
  })
  expect(list).not.toContainElement(toolbarTotal)
  expect(list).not.toContainElement(create)
  expect(list).not.toContainElement(batch)
  expect(toolbar).toHaveClass('shrink-0')
  expect(toolbar).toContainElement(toolbarTotal)
  expect(toolbar).toContainElement(create)
  expect(toolbar).toContainElement(batch)
  expect(list).toHaveClass('overflow-y-auto')
  expect(within(list).getByText('Shared pool')).toBeVisible()
  expect(within(list).getByText('2 assigned Keys')).toBeVisible()
  expect(within(list).getAllByText('3 / 20')).toHaveLength(2)
})

test('concurrency groups: editing a group adds existing Keys explicitly and appends new Keys in one save', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups: KeyConcurrencyGroup[] = [
    concurrencyGroup({
      id: '1',
      name: 'Shared pool',
      assigned_keys: 1,
      member_key_ids: ['9007199254740995'],
    }),
  ]
  const allocations: KeyStatus[] = [
    {
      ...editableAllocation,
      id: '9007199254740995',
      index: 0,
      name: 'first-key',
      concurrency_group_id: '1',
    },
    {
      ...editableAllocation,
      id: '9007199254740996',
      index: 1,
      name: 'second-key',
      concurrency_group_id: '',
    },
  ]
  let savedAppend: unknown
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      key_entry_ids?: string[]
      append_keys?: { key: string }[]
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse(allocations)
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    if (request.action === 'update_concurrency_group') {
      savedAppend = request.append_keys
      const members = request.key_entry_ids ?? []
      allocations.push({
        ...editableAllocation,
        id: '9007199254740997',
        index: 2,
        name: 'appended-key',
      })
      groups[0] = concurrencyGroup({
        id: '1',
        name: 'Shared pool',
        assigned_keys: members.length + (request.append_keys?.length ?? 0),
        member_key_ids: members,
      })
      return { data: { success: true, data: { revision: 11, group_id: '1' } } }
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  await user.click(within(manager).getByRole('button', { name: 'Edit' }))
  const editDialog = await screen.findByRole('dialog', {
    name: 'Edit concurrency group',
  })
  // Only this group's members are listed; another channel Key is not a
  // checkbox until the operator explicitly opens the picker.
  expect(await within(editDialog).findByText('first-key')).toBeVisible()
  expect(within(editDialog).getByText('Keys in this group')).toBeVisible()
  expect(within(editDialog).queryByText('second-key')).not.toBeInTheDocument()
  expect(within(editDialog).queryByRole('checkbox')).not.toBeInTheDocument()

  await user.click(
    within(editDialog).getByRole('button', { name: 'Add existing Keys' })
  )
  // The picker offers the channel's other Keys only, never an existing member.
  const picker = await within(editDialog).findByText('Select existing Keys')
  expect(picker).toBeVisible()
  expect(await within(editDialog).findByText('second-key')).toBeVisible()
  expect(
    within(editDialog).queryByRole('checkbox', { name: /first-key/ })
  ).not.toBeInTheDocument()
  await user.click(
    within(editDialog).getByRole('checkbox', { name: /second-key/ })
  )
  await user.click(
    within(editDialog).getByRole('button', { name: 'Add 1 Keys' })
  )
  expect(within(editDialog).getByText('second-key')).toBeVisible()
  expect(
    within(editDialog).getByRole('button', { name: 'Add existing Keys' })
  ).toBeVisible()

  const appendInput = within(editDialog).getByLabelText('Append new Keys')
  await user.click(appendInput)
  await user.paste('sk-new-1\nsk-new-2\n')
  await user.click(within(editDialog).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'update_concurrency_group',
        group_id: '1',
        name: 'Shared pool',
        expected_revision: 10,
        key_entry_ids: ['9007199254740995', '9007199254740996'],
        append_keys: [{ key: 'sk-new-1' }, { key: 'sk-new-2' }],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  expect(savedAppend).toEqual([{ key: 'sk-new-1' }, { key: 'sk-new-2' }])
  // The list and the key table both refresh after the save.
  await waitFor(() =>
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      ).length
    ).toBeGreaterThanOrEqual(2)
  )
})

test('concurrency groups: batch create submits every row and the shared appended Keys', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups: KeyConcurrencyGroup[] = []
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      concurrency_groups?: {
        name: string
        max_concurrent_requests: number
        key_entry_ids?: string[]
      }[]
    }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([
        { ...editableAllocation, id: '9007199254740995', index: 0 },
      ])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    if (request.action === 'batch_create_concurrency_groups') {
      for (const item of request.concurrency_groups ?? []) {
        groups.push(
          concurrencyGroup({
            id: String(groups.length + 1),
            name: item.name,
            max_concurrent_requests: item.max_concurrent_requests,
            assigned_keys: item.key_entry_ids?.length ?? 0,
          })
        )
      }
      return {
        data: { success: true, data: { revision: 11, group_ids: ['1', '2'] } },
      }
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  await user.click(
    within(manager).getByRole('button', {
      name: 'Batch create concurrency groups',
    })
  )
  const batchDialog = await screen.findByRole('dialog', {
    name: 'Batch create concurrency groups',
  })
  const names = within(batchDialog).getAllByLabelText('Group name')
  const limits = within(batchDialog).getAllByLabelText('Concurrency limit')
  expect(names).toHaveLength(2)
  await user.type(names[0], 'Batch A')
  await user.clear(limits[0])
  await user.type(limits[0], '30')
  await user.type(names[1], 'Batch B')
  await user.click(
    within(batchDialog).getAllByLabelText('Append new Keys', {
      selector: 'textarea',
    })[0]
  )
  await user.paste('sk-batch-1')
  await user.click(within(batchDialog).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'batch_create_concurrency_groups',
        expected_revision: 10,
        concurrency_groups: [
          {
            name: 'Batch A',
            max_concurrent_requests: 30,
            key_entry_ids: [],
            append_keys: [{ key: 'sk-batch-1' }],
          },
          { name: 'Batch B', max_concurrent_requests: 10, key_entry_ids: [] },
        ],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() =>
    expect(within(manager).getByText('Batch A')).toBeVisible()
  )
  expect(within(manager).getByText('2 concurrency groups')).toBeVisible()
})

test('concurrency groups: the zh locale translates the assigned-Keys count', async () => {
  const translated = createInstance()
  await translated.init({
    lng: 'zh',
    fallbackLng: 'en',
    resources: {
      en: { translation: enLocale.translation },
      zh: { translation: zhLocale.translation },
    },
    initAsync: false,
  })
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups = [
    concurrencyGroup({ id: '1', name: '共享池', assigned_keys: 2 }),
  ]
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([{ ...editableAllocation, index: 0 }])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <I18nextProvider i18n={translated}>
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <OpenDialog channel={channelSchema.parse(multiKeyChannel)} />
        </ChannelsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  await user.click(
    await screen.findByRole('button', {
      name: translated.t('Concurrency groups'),
    })
  )
  const manager = await screen.findByRole('dialog', {
    name: translated.t('Concurrency groups'),
  })
  expect(
    await within(manager).findByText(
      translated.t('{{count}} assigned Keys', { count: 2 })
    )
  ).toBeVisible()
  expect(manager).not.toHaveTextContent('assigned Keys')
  expect(zhLocale.translation['{{count}} assigned Keys']).toBe(
    '{{count}} 个密钥'
  )
})

test('concurrency groups: created and batch rows keep the direct existing-Key picker', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups: KeyConcurrencyGroup[] = []
  const allocations: KeyStatus[] = [
    { ...editableAllocation, id: '9007199254740995', index: 0, name: 'alpha' },
    { ...editableAllocation, id: '9007199254740996', index: 1, name: 'beta' },
  ]
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse(allocations)
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })

  // Create: every channel Key is a checkbox right away, with no member list.
  await user.click(
    within(manager).getByRole('button', { name: 'Create concurrency group' })
  )
  const createDialog = await screen.findByRole('dialog', {
    name: 'Create concurrency group',
  })
  expect(within(createDialog).getByText('Select existing Keys')).toBeVisible()
  expect(await within(createDialog).findByText('alpha')).toBeVisible()
  expect(within(createDialog).getByText('beta')).toBeVisible()
  expect(
    within(createDialog).queryByTestId('concurrency-group-members')
  ).not.toBeInTheDocument()
  await user.click(within(createDialog).getByRole('button', { name: 'Cancel' }))

  // Batch create keeps the same direct picker for every row.
  await user.click(
    within(manager).getByRole('button', {
      name: 'Batch create concurrency groups',
    })
  )
  const batchDialog = await screen.findByRole('dialog', {
    name: 'Batch create concurrency groups',
  })
  expect(within(batchDialog).getAllByText('Select existing Keys')).toHaveLength(
    2
  )
  expect(within(batchDialog).getAllByRole('checkbox')).toHaveLength(4)
  expect(
    within(batchDialog).queryByTestId('concurrency-group-members')
  ).not.toBeInTheDocument()
})

test('concurrency groups: cancelling the add step keeps the saved members and removes only what was asked', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups: KeyConcurrencyGroup[] = [
    concurrencyGroup({
      id: '1',
      name: 'Shared pool',
      assigned_keys: 2,
      member_key_ids: ['9007199254740995', '9007199254740996'],
    }),
    concurrencyGroup({
      id: '2',
      name: 'Other pool',
      assigned_keys: 1,
      member_key_ids: ['9007199254740997'],
    }),
  ]
  const allocations: KeyStatus[] = [
    {
      ...editableAllocation,
      id: '9007199254740995',
      index: 0,
      name: 'member-one',
      concurrency_group_id: '1',
    },
    {
      ...editableAllocation,
      id: '9007199254740996',
      index: 1,
      name: 'member-two',
      concurrency_group_id: '1',
    },
    {
      ...editableAllocation,
      id: '9007199254740997',
      index: 2,
      name: 'other-group-key',
      concurrency_group_id: '2',
    },
  ]
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse(allocations)
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  const pool = within(manager).getByText('Shared pool').closest('li')
  if (!pool) throw new Error('Missing group row')
  await user.click(within(pool).getByRole('button', { name: 'Edit' }))
  const editDialog = await screen.findByRole('dialog', {
    name: 'Edit concurrency group',
  })
  expect(await within(editDialog).findByText('member-one')).toBeVisible()
  expect(within(editDialog).getByText('member-two')).toBeVisible()
  // A Key of another group is not listed until the operator asks for it.
  expect(
    within(editDialog).queryByText('other-group-key')
  ).not.toBeInTheDocument()

  await user.click(
    within(editDialog).getByRole('button', { name: 'Add existing Keys' })
  )
  // The picker shows only the non-member Key, and its ownership hint stays.
  expect(await within(editDialog).findByText('other-group-key')).toBeVisible()
  expect(within(editDialog).getByText('Other pool')).toBeVisible()
  expect(
    within(editDialog).queryByRole('checkbox', { name: /member-one/ })
  ).not.toBeInTheDocument()
  await user.click(
    within(editDialog).getByRole('checkbox', { name: /other-group-key/ })
  )
  // Cancelling drops the unconfirmed selection and leaves the members intact.
  await user.click(
    within(
      within(editDialog).getByTestId('concurrency-group-members')
    ).getByRole('button', { name: 'Cancel' })
  )
  expect(within(editDialog).getByText('member-one')).toBeVisible()
  expect(within(editDialog).getByText('member-two')).toBeVisible()
  expect(
    within(editDialog).queryByText('other-group-key')
  ).not.toBeInTheDocument()
  expect(
    within(editDialog).getByRole('button', { name: 'Add existing Keys' })
  ).toBeVisible()
})

test('concurrency groups: a failed Key load keeps the saved members and still saves the group', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const groups: KeyConcurrencyGroup[] = [
    concurrencyGroup({
      id: '1',
      name: 'Shared pool',
      assigned_keys: 1,
      member_key_ids: ['9007199254740995'],
    }),
  ]
  let failStatus = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'get_key_status') {
      if (failStatus) throw new Error('network down')
      return keyStatusResponse([
        {
          ...editableAllocation,
          id: '9007199254740995',
          index: 0,
          name: 'saved-member',
          concurrency_group_id: '1',
        },
      ])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    if (request.action === 'update_concurrency_group') {
      return { data: { success: true, data: { revision: 11, group_id: '1' } } }
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  await user.click(within(manager).getByRole('button', { name: 'Edit' }))
  const editDialog = await screen.findByRole('dialog', {
    name: 'Edit concurrency group',
  })
  expect(await within(editDialog).findByText('saved-member')).toBeVisible()

  // A failed Key reload leaves the saved membership in place: the member row
  // keeps its label, the add step cannot fold it away, and a save still sends
  // exactly that membership.
  failStatus = true
  await user.click(
    within(editDialog).getByRole('button', { name: 'Add existing Keys' })
  )
  expect(
    within(editDialog).getByTestId('concurrency-group-member-list')
  ).toHaveTextContent('saved-member')
  await user.click(within(editDialog).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'update_concurrency_group',
        group_id: '1',
        key_entry_ids: ['9007199254740995'],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test('concurrency groups: a group without a member echo keeps an empty draft and sends no stale membership', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  // An older server omits member_key_ids. The editor starts empty because there
  // is nothing to echo, and the list is the source of truth the operator sees.
  const groups = [
    concurrencyGroup({
      id: '1',
      name: 'Shared pool',
      assigned_keys: 2,
      member_key_ids: undefined,
    }),
  ]
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'get_key_status') {
      return keyStatusResponse([
        { ...editableAllocation, id: '9007199254740995', index: 0 },
      ])
    }
    if (request.action === 'get_concurrency_groups') {
      return groupsResponse(10, groups)
    }
    throw new Error(`Unexpected action: ${request.action}`)
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog
          channel={channelSchema.parse({ ...multiKeyChannel, type: 1 })}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Concurrency groups' })
  )
  const manager = await screen.findByRole('dialog', {
    name: 'Concurrency groups',
  })
  await user.click(within(manager).getByRole('button', { name: 'Edit' }))
  const editDialog = await screen.findByRole('dialog', {
    name: 'Edit concurrency group',
  })
  expect(within(editDialog).getByText('No Keys in this group')).toBeVisible()
  expect(within(editDialog).getByRole('button', { name: 'Save' })).toBeEnabled()
})
