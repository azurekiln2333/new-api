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
  QueryClient,
  QueryClientProvider,
  useQuery,
} from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useEffect, useState, type ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { formatQuotaWithCurrency } from '@/lib/currency'
import {
  formatCurrencyUSD,
  formatNumber,
  formatTimestampToDate,
  formatTokens,
} from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { channelsQueryKeys } from '../../../lib/channel-actions'
import type {
  Channel,
  ChannelConcurrencyEntry,
  ChannelCheckinSummary,
  ChannelUsageDetail,
} from '../../../types'
import { ChannelConcurrencyContext } from '../../channel-concurrency-context'
import { ChannelConfiguredGroupsContext } from '../../channel-group-warning'
import { ChannelsProvider, useChannels } from '../../channels-provider'
import { ChannelDetailsDrawer } from '../channel-details-drawer'
import { ChannelMutateDrawer } from '../channel-mutate-drawer'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: {
    en: { translation: {} },
    zh: {
      translation: {
        'Site type': '站点类型',
        'New API': 'New API',
        None: '无',
        'Select an account': '选择账号',
        'Bind account and continue': '绑定账号并继续',
      },
    },
  },
  initAsync: false,
})

let client: QueryClient

const channel: Channel = {
  id: 7,
  type: 1,
  key: '',
  status: 1,
  name: 'prod-openai',
  created_time: 0,
  test_time: 0,
  response_time: 0,
  other: '',
  balance: 0,
  balance_updated_time: 0,
  models: 'gpt-4o,gpt-4o-mini',
  group: 'default',
  used_quota: 0,
  other_info: '',
  remark: '',
  max_input_tokens: 0,
  channel_info: {
    is_multi_key: false,
    multi_key_size: 0,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
  settings: '{}',
}

function detail(
  overrides: Partial<ChannelUsageDetail> = {}
): ChannelUsageDetail {
  return {
    channel_id: 7,
    request_count: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    total_tokens: 0,
    quota: 0,
    models: [],
    ...overrides,
  }
}

const usageWithModels = detail({
  request_count: 42,
  prompt_tokens: 1_200_000,
  completion_tokens: 300_000,
  total_tokens: 1_500_000,
  models: [
    {
      model_name: 'gpt-4o',
      enabled: true,
      request_count: 30,
      prompt_tokens: 900_000,
      completion_tokens: 200_000,
      total_tokens: 1_100_000,
      quota: 0,
      last_used_at: 1_700_000_000,
    },
    {
      model_name: 'gpt-4o-mini',
      enabled: false,
      request_count: 12,
      prompt_tokens: 300_000,
      completion_tokens: 100_000,
      total_tokens: 400_000,
      quota: 0,
      last_used_at: 0,
    },
  ],
})

type ChannelFingerprintSnapshot = {
  model_name: string
  effective_upstream_model: string
  requested_match_percent: number | null
  top_matched_model: string
  top_match_percent: number | null
  is_routed_mismatch: boolean
  sampled_at: number
  status: string
  error_code: string
  fresh: boolean
  revision: string
}

const mismatchedFingerprint: ChannelFingerprintSnapshot = {
  model_name: 'gpt-4o',
  effective_upstream_model: 'gpt-4o',
  requested_match_percent: 61.5,
  top_matched_model: 'gpt-4.1',
  top_match_percent: 92,
  is_routed_mismatch: true,
  sampled_at: 1_700_000_000,
  status: 'completed',
  error_code: '',
  fresh: true,
  revision: 'fingerprint-run-7',
}

function mockDetailApi(
  payload: ChannelUsageDetail,
  currentChannel: () => Channel = () => channel,
  checkin?:
    | ChannelCheckinSummary
    | { status: number }
    | (() => ChannelCheckinSummary | { status: number }),
  fingerprints: (channelId: number) => ChannelFingerprintSnapshot[] = () => [],
  fingerprintJobs: (channelId: number) => {
    id: string
    state: string
    model: string
  } = () => ({
    id: 'job-7',
    state: 'completed',
    model: 'gpt-4o',
  })
) {
  const { coverage, ...data } = payload
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (/^\/api\/channel\/\d+$/.test(url)) {
      return { data: { success: true, data: currentChannel() } }
    }
    if (/^\/api\/channel\/\d+\/usage$/.test(url)) {
      return { data: { success: true, data, coverage } }
    }
    const snapshotMatch =
      /^\/api\/channel\/(\d+)\/fingerprint\/snapshots$/.exec(url)
    if (snapshotMatch) {
      return {
        data: {
          success: true,
          data: { items: fingerprints(Number(snapshotMatch[1])) },
        },
      }
    }
    const jobMatch = /^\/api\/channel\/(\d+)\/fingerprint\/([^/]+)$/.exec(url)
    if (jobMatch) {
      return {
        data: { success: true, data: fingerprintJobs(Number(jobMatch[1])) },
      }
    }
    if (url === '/api/channel/7/checkin' && checkin) {
      const summary = typeof checkin === 'function' ? checkin() : checkin
      if ('status' in summary) {
        throw Object.assign(new Error('Channel check-in is not configured'), {
          response: { status: summary.status },
        })
      }
      return { data: { success: true, data: summary } }
    }
    if (url === '/api/verify/methods') {
      // Binding an account asks for a step-up proof. A live root session in
      // these fixtures answers it without an interactive dialog.
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.account.manage',
            methods: [{ method: 'session', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    if (url === '/api/channel/test/7') {
      return { data: { success: true, data: { response_time: 24 } } }
    }
    if (url === '/api/channel/default_base_urls') {
      return { data: { success: true, data: {} } }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default'] } }
    }
    if (url === '/api/channel/models') {
      return {
        data: {
          success: true,
          data: [{ id: 'gpt-4o' }, { id: 'gpt-4o-mini' }],
        },
      }
    }
    if (url === '/api/task_plugin_options') {
      return {
        data: {
          success: true,
          data: [
            {
              key: 'no-balance',
              name: 'No balance',
              models: [],
              balance: false,
              provider: false,
            },
          ],
        },
      }
    }
    if (url === '/api/prefill_group') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/request_plugin/instances') {
      return { data: { success: true, data: { instances: [] } } }
    }
    throw new Error(`unexpected request: ${url}`)
  })
}

type DrawerTestProps = {
  channel: Channel | null
  sibling?: ReactNode
  open?: boolean
  onOpenChange?: (open: boolean) => void
  showEditor?: boolean
  configuredGroups?: ReadonlySet<string>
  sensitiveVisible?: boolean
  concurrency?: {
    entriesById: Record<number, ChannelConcurrencyEntry>
    isPending: boolean
    stale: boolean
    refreshFailed: boolean
  }
}

function DrawerHarness(props: DrawerTestProps) {
  const { open, setOpen, currentRow, setSensitiveVisible } = useChannels()
  useEffect(() => {
    if (props.sensitiveVisible !== undefined) {
      setSensitiveVisible(props.sensitiveVisible)
    }
  }, [props.sensitiveVisible, setSensitiveVisible])
  if (props.showEditor && open === 'update-channel') {
    return (
      <ChannelMutateDrawer
        open
        onOpenChange={(value) => !value && setOpen(null)}
        currentRow={currentRow}
      />
    )
  }
  return (
    <ChannelDetailsDrawer
      channel={currentRow ?? props.channel}
      open={props.open ?? true}
      onOpenChange={props.onOpenChange ?? (() => {})}
    />
  )
}

function DrawerTestView(props: DrawerTestProps) {
  const [router] = useState(() =>
    createRouter({
      routeTree: createRootRoute(),
      history: createMemoryHistory({ initialEntries: ['/'] }),
    })
  )
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterContextProvider router={router}>
          <ChannelsProvider>
            <TooltipProvider>
              <ChannelConcurrencyContext.Provider
                value={
                  props.concurrency ?? {
                    entriesById: {},
                    isPending: false,
                    stale: false,
                    refreshFailed: false,
                  }
                }
              >
                <ChannelConfiguredGroupsContext.Provider
                  value={props.configuredGroups}
                >
                  <DrawerHarness {...props} />
                  {props.sibling}
                </ChannelConfiguredGroupsContext.Provider>
              </ChannelConcurrencyContext.Provider>
            </TooltipProvider>
          </ChannelsProvider>
        </RouterContextProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

function renderDrawer(props: DrawerTestProps) {
  const view = render(<DrawerTestView {...props} />)
  return {
    ...view,
    rerenderDrawer: (next: DrawerTestProps) =>
      view.rerender(<DrawerTestView {...next} />),
  }
}

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(channelsQueryKeys.defaultBaseURLs(), {})
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
  localStorage.clear()
  if (i18n.language !== 'en') void i18n.changeLanguage('en')
})

describe('ChannelDetailsDrawer actions', () => {
  beforeEach(() => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  })

  it('shows every applicable card and overflow action as a labeled tooltip button in the wrapping header', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        type: 4,
        base_url: 'https://ollama.example',
        channel_info: { ...channel.channel_info, is_multi_key: true },
      },
    })

    const actions = screen.getByRole('group', { name: 'Actions' })
    expect(actions).toHaveClass('flex-wrap')
    expect(actions.closest('[data-slot="sheet-header"]')).toHaveClass(
      'shrink-0'
    )
    const labels = [
      'Edit',
      'Test Connection',
      'Test Channel Connection',
      'Open Channel Address',
      'Disable',
      'Hide',
      'Query Balance',
      'Local Budget',
      'Fetch Models',
      'Upstream Updates',
      'Manage Ollama Models',
      'Copy Channel',
      'Manage Keys',
      'Delete',
      'Refresh',
    ]
    expect(within(actions).getAllByRole('button')).toHaveLength(labels.length)
    for (const label of labels) {
      const button = within(actions).getByRole('button', { name: label })
      expect(button).toBeVisible()
      expect(button.querySelector('svg')).toHaveAttribute('aria-hidden', 'true')
    }
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Open menu' })
    ).not.toBeInTheDocument()

    await userEvent
      .setup()
      .hover(within(actions).getByRole('button', { name: 'Edit' }))
    // Base UI tooltip popups carry no tooltip role; match the shared slot.
    const tooltip = await waitFor(() => {
      const content = document.querySelector('[data-slot="tooltip-content"]')
      expect(content).not.toBeNull()
      return content
    })
    expect(tooltip).toHaveTextContent('Edit')
  })

  it('opens the existing editor for the selected channel with the Edit shortcut', async () => {
    const get = mockDetailApi(usageWithModels)
    renderDrawer({ channel, showEditor: true })
    const user = userEvent.setup()
    screen.getByRole('button', { name: 'Edit' }).focus()
    await user.keyboard('{Enter}')

    const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
    expect(await within(editor).findByDisplayValue(channel.name)).toBeVisible()
    expect(get).toHaveBeenCalledWith('/api/channel/7', expect.any(Object))
    expect(screen.queryByRole('dialog', { name: channel.name })).toBeNull()
  })

  it.each([
    {
      type: 3,
      multi: false,
      keys: true,
      allocation: false,
      ollama: false,
      updates: false,
    },
    {
      type: 3,
      multi: true,
      keys: true,
      allocation: false,
      ollama: false,
      updates: false,
    },
    {
      type: 4,
      multi: false,
      keys: true,
      allocation: false,
      ollama: true,
      updates: true,
    },
    {
      type: 1,
      multi: false,
      keys: true,
      allocation: false,
      ollama: false,
      updates: true,
    },
    {
      type: 57,
      multi: false,
      keys: true,
      allocation: false,
      ollama: false,
      updates: true,
    },
  ])(
    'matches row action conditions for provider $type with multi-key $multi',
    async (item) => {
      mockDetailApi(usageWithModels)
      renderDrawer({
        channel: {
          ...channel,
          type: item.type,
          channel_info: { ...channel.channel_info, is_multi_key: item.multi },
        },
      })
      const actions = within(screen.getByRole('group', { name: 'Actions' }))
      expect(
        Boolean(actions.queryByRole('button', { name: 'Manage Keys' }))
      ).toBe(item.keys)
      expect(
        Boolean(actions.queryByRole('button', { name: 'Add allocation' }))
      ).toBe(item.allocation)
      expect(
        Boolean(actions.queryByRole('button', { name: 'Manage Ollama Models' }))
      ).toBe(item.ollama)
      expect(
        Boolean(actions.queryByRole('button', { name: 'Upstream Updates' }))
      ).toBe(item.updates)
      await screen.findByRole('list', { name: 'Model status' })
    }
  )

  it('hides balance and update detection for a plugin without those capabilities', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        type: 61,
        setting: JSON.stringify({ task_plugin_key: 'no-balance' }),
      },
    })
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith('/api/task_plugin_options')
    )
    const actions = within(screen.getByRole('group', { name: 'Actions' }))
    expect(actions.queryByRole('button', { name: 'Query Balance' })).toBeNull()
    expect(
      actions.queryByRole('button', { name: 'Upstream Updates' })
    ).toBeNull()
    expect(actions.getByRole('button', { name: 'Manage Keys' })).toBeVisible()
    expect(actions.queryByRole('button', { name: 'Add allocation' })).toBeNull()
    expect(actions.getByRole('button', { name: 'Local Budget' })).toBeVisible()
    expect(actions.getByRole('button', { name: 'Fetch Models' })).toBeVisible()
  })

  it.each([false, true])(
    'keeps sensitive actions disabled and follows operate permission for keys: %s',
    async (operate) => {
      useAuthStore.getState().auth.setUser({
        id: 8,
        username: 'limited-admin',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: { channel: { read: true, operate } },
        },
      })
      mockDetailApi(usageWithModels)
      const remove = vi.spyOn(api, 'delete')
      renderDrawer({
        channel: {
          ...channel,
          channel_info: { ...channel.channel_info, is_multi_key: true },
        },
      })
      const actions = within(screen.getByRole('group', { name: 'Actions' }))
      const copy = actions.getByRole('button', { name: 'Copy Channel' })
      expect(copy).toBeDisabled()
      // Without channel:delete the destructive action is withheld entirely rather
      // than rendered as a disabled button.
      expect(
        actions.queryByRole('button', { name: 'Delete' })
      ).not.toBeInTheDocument()
      expect(
        Boolean(actions.queryByRole('button', { name: 'Manage Keys' }))
      ).toBe(operate)
      const user = userEvent.setup()
      await user.click(copy)
      expect(remove).not.toHaveBeenCalled()
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    }
  )

  it('uses the existing quick-test and status endpoints and updates the drawer status after toggling', async () => {
    const get = mockDetailApi(usageWithModels)
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true },
    })
    renderDrawer({ channel })
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Test Connection' }))
    expect(get).toHaveBeenCalledWith('/api/channel/test/7', expect.any(Object))
    await user.click(screen.getByRole('button', { name: 'Disable' }))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/7/status',
      { status: 2 },
      expect.any(Object)
    )
    expect(await screen.findByRole('button', { name: 'Enable' })).toBeVisible()
  })

  it('keeps the current status when the server rejects a status change', async () => {
    mockDetailApi(usageWithModels)
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: false, message: 'Channel is read-only' },
    })
    renderDrawer({ channel })
    const disable = screen.getByRole('button', { name: 'Disable' })
    await userEvent.setup().click(disable)
    await waitFor(() => expect(disable).toBeEnabled())
    expect(disable).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Enable' })
    ).not.toBeInTheDocument()
  })

  it('opens the safe address and detects upstream updates through the existing actions', async () => {
    mockDetailApi(usageWithModels)
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { add_models: [], remove_models: [] } },
    })
    renderDrawer({
      channel: { ...channel, base_url: 'https://upstream.example/v1' },
    })
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', { name: 'Open Channel Address' })
    )
    expect(open).toHaveBeenCalledWith(
      'https://upstream.example/v1',
      '_blank',
      'noopener,noreferrer'
    )
    await user.click(screen.getByRole('button', { name: 'Upstream Updates' }))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/upstream_updates/detect',
      { id: channel.id },
      expect.any(Object)
    )
  })

  it('requires the existing confirmation before deleting the selected channel', async () => {
    mockDetailApi(usageWithModels)
    const remove = vi.spyOn(api, 'delete').mockResolvedValue({
      data: { success: true },
    })
    renderDrawer({ channel })
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Delete' }))
    const confirmation = screen.getByRole('alertdialog', {
      name: 'Delete Channel',
    })
    expect(confirmation).toHaveTextContent(channel.name)
    expect(remove).not.toHaveBeenCalled()
    await user.click(
      within(confirmation).getByRole('button', { name: 'Cancel' })
    )
    expect(remove).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Delete' }))
    await user.click(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Delete',
      })
    )
    await waitFor(() =>
      expect(remove).toHaveBeenCalledExactlyOnceWith(
        '/api/channel/7',
        expect.any(Object)
      )
    )
  })
})

describe('ChannelDetailsDrawer', () => {
  beforeEach(() => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'root',
      role: ROLE.SUPER_ADMIN,
    })
  })

  function checkinSummary(
    overrides: Partial<ChannelCheckinSummary> = {}
  ): ChannelCheckinSummary {
    return {
      channel_id: channel.id,
      pending_action: '',
      request_id: 'checkin-request-fixture',
      result: 'eligible',
      last_checked_at: 1_700_000_100,
      last_confirmed_at: 0,
      next_run_at: 1_700_100_000,
      ...overrides,
    }
  }

  function deferred<T>() {
    let resolve!: (value: T) => void
    let reject!: (reason: unknown) => void
    const promise = new Promise<T>((res, rej) => {
      resolve = res
      reject = rej
    })
    return { promise, resolve, reject }
  }

  function checkinReceipt(summary: ChannelCheckinSummary, pending: boolean) {
    return {
      data: {
        success: true,
        data: { request_id: summary.request_id, pending, summary },
      },
    }
  }

  function httpError(status: number, message: string) {
    return Object.assign(new Error(message), { response: { status } })
  }

  // The channel list entry the details drawer reads after a check-in settles.
  const listKey = channelsQueryKeys.list({ p: 1 })

  type AccountPage = {
    items: { id: number; name: string; platform: string; status: string }[]
    total: number
  }

  function mockAccounts(
    items: { id: number; name: string; platform: string; status: string }[],
    total = items.length,
    options: {
      paged?: (params: Record<string, unknown>) => AccountPage
    } = {}
  ) {
    const baseGet = vi.mocked(api.get).getMockImplementation()
    if (!baseGet) throw new Error('mockDetailApi must be installed first')
    const accountCalls: Record<string, unknown>[] = []
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url === '/api/account/') {
        const params = (config?.params ?? {}) as Record<string, unknown>
        accountCalls.push(params)
        if (options.paged) {
          return { data: { success: true, data: options.paged(params) } }
        }
        return { data: { success: true, data: { items, total } } }
      }
      if (url.startsWith('/api/account/')) {
        return {
          data: { success: false, message: 'account directory is root only' },
        }
      }
      return baseGet(url, config)
    })
    return accountCalls
  }

  it('polls the GET summary while a queued status check is pending and unlocks the actions once it settles', async () => {
    let summary = checkinSummary()
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi.spyOn(api, 'post').mockImplementation(async () => {
      summary = checkinSummary({ pending_action: 'check' })
      return checkinReceipt(summary, true)
    })
    client.setQueryData(listKey, { items: [channel], total: 1 })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    const status = within(panel).getByRole('button', { name: 'Check status' })
    const submit = within(panel).getByRole('button', { name: 'Check in' })
    expect(status).toBeEnabled()
    expect(submit).toBeEnabled()

    await userEvent.setup().click(status)
    await waitFor(() =>
      expect(within(panel).getByText('Check-in pending')).toBeVisible()
    )
    expect(post).toHaveBeenCalledExactlyOnceWith(
      '/api/channel/7/checkin/status',
      {},
      expect.any(Object)
    )
    expect(status).toBeDisabled()
    expect(submit).toBeDisabled()

    // While the worker is pending, the stored eligible result is not offered
    // as ready and the actions stay locked.
    expect(
      within(panel).queryByText('Ready to check in')
    ).not.toBeInTheDocument()
    expect(status).toBeDisabled()
    expect(submit).toBeDisabled()

    // The durable worker result only arrives through the GET polling.
    summary = checkinSummary({
      pending_action: '',
      result: 'checked_in',
      last_confirmed_at: 1_700_000_200,
      next_run_at: 1_700_200_000,
    })
    await waitFor(
      () => expect(within(panel).getByText('Already checked in')).toBeVisible(),
      { timeout: 8_000 }
    )
    expect(
      get.mock.calls.filter(([url]) => url === '/api/channel/7/checkin')
    ).toHaveLength(2)
    expect(post).toHaveBeenCalledTimes(1)
    expect(
      within(panel).queryByText('Check-in pending')
    ).not.toBeInTheDocument()
    expect(status).toBeEnabled()
    expect(submit).toBeDisabled()
    await userEvent.setup().click(submit)
    expect(post).toHaveBeenCalledTimes(1)
  }, 15_000)

  it('shows a safe setup message for an unbound site without offering check-in', async () => {
    mockDetailApi(usageWithModels, () => channel, { status: 409 })
    mockAccounts([])
    const post = vi.spyOn(api, 'post')
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })

    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(panel).findByText(
        'This site check-in is not configured. Bind an authorized account before using it.'
      )
    ).toBeVisible()
    expect(
      await within(panel).findByText(
        'No active account is available for this site type.'
      )
    ).toBeVisible()
    expect(
      within(panel).queryByRole('button', { name: 'Check status' })
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', { name: 'Bind account and continue' })
    ).not.toBeInTheDocument()
    expect(post).not.toHaveBeenCalled()
  })

  it('shows an account loading error with a working retry', async () => {
    mockDetailApi(usageWithModels, () => channel, { status: 409 })
    let failed = 0
    const baseGetImpl = vi.mocked(api.get).getMockImplementation()
    if (!baseGetImpl) throw new Error('detail mock is not installed')
    const baseGet = baseGetImpl
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url === '/api/account/') {
        if (failed === 0) {
          failed += 1
          throw httpError(500, 'account store is unavailable')
        }
        return {
          data: {
            success: true,
            data: {
              items: [
                {
                  id: 41,
                  name: 'site-account',
                  platform: 'newapi',
                  status: 'active',
                },
              ],
              total: 1,
            },
          },
        }
      }
      return baseGet(url, config)
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(panel).findByText(
        'Accounts could not be loaded. Retry after checking the account store.'
      )
    ).toBeVisible()
    const user = userEvent.setup()
    await user.click(within(panel).getByRole('button', { name: 'Retry' }))
    expect(
      await within(panel).findByRole('button', {
        name: 'Bind account and continue',
      })
    ).toBeVisible()
    expect(failed).toBe(1)
  })

  it('lets a root operator bind the matching site account from the drawer and then finish a check-in', async () => {
    let bound = false
    let summary = checkinSummary({ result: 'eligible' })
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      () => (bound ? summary : { status: 409 })
    )
    mockAccounts([
      { id: 41, name: 'sub2api-primary', platform: 'newapi', status: 'active' },
      { id: 42, name: 'other-site', platform: 'sub2api', status: 'active' },
      { id: 43, name: 'disabled-site', platform: 'newapi', status: 'disabled' },
    ])
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        throw new Error('bind must not ask for a second verification')
      }
      bound = true
      summary = checkinSummary({ pending_action: 'check', result: '' })
      return checkinReceipt(summary, true)
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const setup = await within(panel).findByText(
      'This site check-in is not configured. Bind an authorized account before using it.'
    )
    expect(setup).toBeVisible()
    const bind = await within(panel).findByRole('button', {
      name: 'Bind account and continue',
    })
    expect(bind).toBeDisabled()
    const user = userEvent.setup()
    await user.click(
      within(panel).getByRole('combobox', { name: 'Select an account' })
    )
    const options = await screen.findAllByRole('option')
    expect(options.map((option) => option.textContent)).toEqual([
      'sub2api-primary',
    ])
    await user.click(options[0])
    expect(bind).toBeEnabled()
    await user.click(bind)
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/7/checkin/status?account_id=41',
        {},
        expect.not.objectContaining({
          headers: expect.objectContaining({
            'X-Security-Proof': expect.anything(),
          }),
        })
      )
    )
    expect(post).toHaveBeenCalledTimes(1)
    expect(
      screen.queryByRole('dialog', { name: 'Verify to bind the site account' })
    ).not.toBeInTheDocument()
    expect(await within(panel).findByText('Check-in pending')).toBeVisible()

    // The bound summary (queued) replaced the binder; the actions stay locked
    // until the worker's GET settles.
    await waitFor(
      () =>
        expect(
          get.mock.calls.filter(([url]) => url === '/api/channel/7/checkin')
        ).toHaveLength(2),
      { timeout: 8_000 }
    )
    expect(post).toHaveBeenCalledTimes(1)
    expect(await within(panel).findByText('Check-in pending')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(
      within(panel).queryByRole('combobox', { name: 'Select an account' })
    ).not.toBeInTheDocument()

    // The worker settles the read-only check; the stored binding is now live.
    summary = checkinSummary({ result: 'eligible', pending_action: '' })
    await waitFor(
      () => expect(within(panel).getByText('Ready to check in')).toBeVisible(),
      { timeout: 8_000 }
    )
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()
    const submit = within(panel).getByRole('button', { name: 'Check in' })
    expect(submit).toBeEnabled()

    // Complete a manual check-in from the same drawer without rebinding.
    let submitted = false
    post.mockImplementation(async () => {
      submitted = true
      summary = checkinSummary({ pending_action: 'checkin' })
      return checkinReceipt(summary, true)
    })
    await user.click(submit)
    await waitFor(() => expect(submitted).toBe(true))
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/7/checkin',
      {},
      expect.any(Object)
    )
    summary = checkinSummary({
      result: 'checked_in',
      last_confirmed_at: 1_700_000_200,
    })
    await waitFor(
      () => expect(within(panel).getByText('Already checked in')).toBeVisible(),
      { timeout: 8_000 }
    )
    const statusPosts = post.mock.calls.filter(
      ([url]) => url === '/api/channel/7/checkin/status?account_id=41'
    )
    const submitPosts = post.mock.calls.filter(
      ([url]) => url === '/api/channel/7/checkin'
    )
    expect(statusPosts).toHaveLength(1)
    expect(submitPosts).toHaveLength(1)
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
  }, 20_000)

  it('does not list accounts or offer binding to an operator without root and keeps the panel read-only', async () => {
    mockDetailApi(usageWithModels, () => channel, { status: 409 })
    mockAccounts([
      { id: 41, name: 'site-account', platform: 'newapi', status: 'active' },
    ])
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'limited-admin',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: { channel: { read: true, operate: true } },
      },
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(panel).findByText(
        'This site check-in is not configured. Bind an authorized account before using it.'
      )
    ).toBeVisible()
    expect(
      within(panel).queryByRole('button', { name: 'Bind account and continue' })
    ).not.toBeInTheDocument()
    expect(within(panel).queryByRole('combobox')).not.toBeInTheDocument()
    expect(api.get).not.toHaveBeenCalledWith('/api/account/', expect.anything())
  })

  it('reports a rejected bind without offering check-in', async () => {
    mockDetailApi(usageWithModels, () => channel, { status: 409 })
    mockAccounts([
      { id: 41, name: 'site-account', platform: 'sub2api', status: 'active' },
    ])
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        throw new Error('bind must not ask for a second verification')
      }
      throw httpError(409, 'Channel check-in binding is invalid')
    })
    renderDrawer({ channel: { ...channel, site_type: 'sub2api' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    // The root bind button is the only active submit; check-in stays absent.
    const bind = await within(panel).findByRole('button', {
      name: 'Bind account and continue',
    })
    const user = userEvent.setup()
    await user.click(
      within(panel).getByRole('combobox', { name: 'Select an account' })
    )
    await user.click(
      await screen.findByRole('option', { name: 'site-account' })
    )
    await user.click(bind)
    await waitFor(() =>
      expect(
        post.mock.calls.some(
          ([url]) => url === '/api/channel/7/checkin/status?account_id=41'
        )
      ).toBe(true)
    )
    expect(post).toHaveBeenCalledWith(
      '/api/channel/7/checkin/status?account_id=41',
      {},
      expect.not.objectContaining({
        headers: expect.objectContaining({
          'X-Security-Proof': expect.anything(),
        }),
      })
    )
    expect(post).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(
        within(panel).getByText(
          'This site check-in is not configured. Bind an authorized account before using it.'
        )
      ).toBeVisible()
    )
    expect(
      within(panel).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', { name: 'Check status' })
    ).not.toBeInTheDocument()
    expect(
      await within(panel).findByRole('button', {
        name: 'Bind account and continue',
      })
    ).toBeVisible()
  })

  it('shows the account name in the trigger after selection and disables binding when the choice is cleared', async () => {
    mockDetailApi(usageWithModels, () => channel, { status: 409 })
    mockAccounts([
      { id: 41, name: 'Site Primary', platform: 'newapi', status: 'active' },
      { id: 42, name: 'Site Secondary', platform: 'newapi', status: 'active' },
    ])
    const post = vi.spyOn(api, 'post')
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const bind = await within(panel).findByRole('button', {
      name: 'Bind account and continue',
    })
    const trigger = within(panel).getByRole('combobox', {
      name: 'Select an account',
    })
    const user = userEvent.setup()
    expect(bind).toBeDisabled()
    await user.click(trigger)
    await user.click(
      await screen.findByRole('option', { name: 'Site Primary' })
    )
    // The collapsed trigger shows the account name, not the numeric id.
    expect(trigger).toHaveTextContent('Site Primary')
    expect(trigger).not.toHaveTextContent('41')
    expect(bind).toBeEnabled()

    // Changing the search resets the selected account and disables binding.
    await user.type(
      within(panel).getByRole('searchbox', { name: 'Search accounts' }),
      'x'
    )
    await waitFor(() => expect(bind).toBeDisabled())
    expect(post).not.toHaveBeenCalled()
  })

  it('finds an account beyond the first 100 through search and pagination', async () => {
    const all = Array.from({ length: 101 }, (_, index) => ({
      id: index + 1,
      name: `site-account-${String(index + 1).padStart(3, '0')}`,
      platform: 'newapi',
      status: 'active',
    }))
    const paged = (params: Record<string, unknown>) => {
      const page = Number(params.p ?? 1)
      const keyword = String(params.keyword ?? '')
      const filtered = all.filter((account) => account.name.includes(keyword))
      const start = (page - 1) * 100
      return {
        items: filtered.slice(start, start + 100),
        total: filtered.length,
      }
    }
    mockDetailApi(usageWithModels, () => channel, { status: 409 })
    const calls = mockAccounts([], all.length, { paged })
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        throw new Error('bind must not ask for a second verification')
      }
      const summary = checkinSummary({ pending_action: 'check', result: '' })
      return checkinReceipt(summary, true)
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const user = userEvent.setup()
    // Confirm the bounded first page requests exactly 100 accounts.
    await waitFor(() =>
      expect(
        calls.some((params) => params.p === 1 && params.page_size === 100)
      ).toBe(true)
    )

    // The list is bounded to 100 per page; the 101st account is on page 2.
    expect(await within(panel).findByText('1 / 2')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Previous page' })
    ).toBeDisabled()
    await user.click(within(panel).getByRole('button', { name: 'Next page' }))
    await waitFor(() =>
      expect(
        calls.some((params) => params.p === 2 && params.page_size === 100)
      ).toBe(true)
    )
    expect(await within(panel).findByText('2 / 2')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Next page' })
    ).toBeDisabled()
    await user.click(
      within(panel).getByRole('combobox', { name: 'Select an account' })
    )
    const nextOptions = await screen.findAllByRole('option')
    expect(nextOptions.map((option) => option.textContent)).toEqual([
      'site-account-101',
    ])
    await user.click(nextOptions[0])
    expect(
      within(panel).getByRole('combobox', { name: 'Select an account' })
    ).toHaveTextContent('site-account-101')
    await user.click(
      within(panel).getByRole('button', { name: 'Bind account and continue' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/7/checkin/status?account_id=101',
        {},
        expect.not.objectContaining({
          headers: expect.objectContaining({
            'X-Security-Proof': expect.anything(),
          }),
        })
      )
    )
    expect(
      post.mock.calls.filter(
        ([url]) => url === '/api/channel/7/checkin/status?account_id=101'
      )
    ).toHaveLength(1)

    // The server-side keyword filter reaches accounts on any page without
    // manual paging; page 2 of the unfiltered list is not reachable.
    cleanup()
    vi.restoreAllMocks()
    mockDetailApi(usageWithModels, () => channel, { status: 409 })
    const searchCalls = mockAccounts([], all.length, { paged })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const searchPanel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(await within(searchPanel).findByText('1 / 2')).toBeVisible()
    await user.type(
      within(searchPanel).getByRole('searchbox', { name: 'Search accounts' }),
      '101'
    )
    await waitFor(() =>
      expect(
        searchCalls.some((params) => params.keyword === '101' && params.p === 1)
      ).toBe(true)
    )
    expect(
      await within(searchPanel).findByRole('combobox', {
        name: 'Select an account',
      })
    ).toBeVisible()
    expect(within(searchPanel).queryByText('1 / 2')).not.toBeInTheDocument()
    await user.click(
      within(searchPanel).getByRole('combobox', { name: 'Select an account' })
    )
    const hitOptions = await screen.findAllByRole('option')
    expect(hitOptions.map((option) => option.textContent)).toEqual([
      'site-account-101',
    ])
    await user.click(hitOptions[0])
    expect(
      within(searchPanel).getByRole('combobox', { name: 'Select an account' })
    ).toHaveTextContent('site-account-101')
    expect(
      within(searchPanel).getByRole('button', {
        name: 'Bind account and continue',
      })
    ).toBeEnabled()
  }, 15_000)

  it('shows unavailable without binding when a POST answers 403 or 404', async () => {
    for (const status of [403, 404]) {
      let calls = 0
      let accountCalls = 0
      vi.spyOn(api, 'get').mockImplementation(async (url) => {
        if (url === '/api/channel/7') {
          return { data: { success: true, data: channel } }
        }
        if (url === '/api/channel/7/usage') {
          return { data: { success: true, data: usageWithModels } }
        }
        if (url === '/api/channel/7/checkin') {
          calls += 1
          if (calls === 1) {
            return {
              data: {
                success: true,
                data: checkinSummary({ result: 'eligible' }),
              },
            }
          }
          throw httpError(status, 'Channel is unavailable')
        }
        if (url === '/api/account/') {
          accountCalls += 1
          return { data: { success: true, data: { items: [], total: 0 } } }
        }
        throw new Error(`unexpected request: ${url}`)
      })
      const post = vi
        .spyOn(api, 'post')
        .mockRejectedValue(httpError(status, 'Channel is unavailable'))
      renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
      const panel = await screen.findByRole('region', {
        name: 'Channel check-in',
      })
      await within(panel).findByText('Ready to check in')
      await userEvent
        .setup()
        .click(within(panel).getByRole('button', { name: 'Check status' }))
      expect(
        await within(panel).findByText('Check-in status unavailable')
      ).toBeVisible()
      expect(post).toHaveBeenCalledTimes(1)
      expect(
        within(panel).queryByText('Ready to check in')
      ).not.toBeInTheDocument()
      expect(
        within(panel).queryByText('Check-in pending')
      ).not.toBeInTheDocument()
      expect(
        within(panel).queryByRole('button', { name: 'Bind account' })
      ).not.toBeInTheDocument()
      expect(within(panel).queryByRole('combobox')).not.toBeInTheDocument()
      expect(
        within(panel).queryByRole('button', { name: 'Check in' })
      ).not.toBeInTheDocument()
      expect(
        within(panel).queryByRole('button', { name: 'Check status' })
      ).not.toBeInTheDocument()
      expect(calls).toBeGreaterThanOrEqual(2)
      expect(accountCalls).toBe(0)
      cleanup()
      vi.restoreAllMocks()
    }
  })

  it('shows the unconfirmed result for the backend result value "pending" while clearing pending_action', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ result: 'pending', pending_action: '' })
    )
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(panel).findByText('Check-in result unconfirmed')
    ).toBeVisible()
    expect(
      within(panel).queryByText('Check-in pending')
    ).not.toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
  })

  it('unlocks submit immediately when the explicit status after a timed-out submit reports eligible', async () => {
    let summary = checkinSummary()
    mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('timeout of 30000ms exceeded'))
      .mockImplementationOnce(async () => {
        summary = checkinSummary({ result: 'eligible' })
        return checkinReceipt(summary, false)
      })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    const user = userEvent.setup()
    await user.click(within(panel).getByRole('button', { name: 'Check in' }))
    expect(
      await within(panel).findByText(
        'Check-in request could not be confirmed. Check status before submitting again.'
      )
    ).toBeVisible()
    expect(post).toHaveBeenCalledTimes(1)
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()

    await user.click(
      within(panel).getByRole('button', { name: 'Check status' })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post).toHaveBeenNthCalledWith(
      2,
      '/api/channel/7/checkin/status',
      {},
      expect.any(Object)
    )
    await waitFor(() =>
      expect(
        within(panel).getByRole('button', { name: 'Check in' })
      ).toBeEnabled()
    )
    expect(within(panel).queryByRole('alert')).not.toBeInTheDocument()
    expect(post).toHaveBeenCalledTimes(2)
  })

  it('re-opens submit only after a queued status check settles as eligible', async () => {
    let summary = checkinSummary()
    mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('timeout of 30000ms exceeded'))
      .mockImplementationOnce(async () => {
        summary = checkinSummary({ pending_action: 'check', result: '' })
        return checkinReceipt(summary, true)
      })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    const user = userEvent.setup()
    await user.click(within(panel).getByRole('button', { name: 'Check in' }))
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(
      within(panel).getByRole('button', { name: 'Check status' })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(await within(panel).findByText('Check-in pending')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()

    // The queued status read is itself unconfirmed, so the submit lock survives
    // the GET poll that reports eligible. Only a terminal status read settles it.
    summary = checkinSummary({ result: 'eligible', pending_action: '' })
    await waitFor(
      () => expect(within(panel).getByText('Ready to check in')).toBeVisible(),
      { timeout: 8_000 }
    )
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()
    post.mockImplementationOnce(async () => {
      summary = checkinSummary({ result: 'eligible', pending_action: '' })
      return checkinReceipt(summary, false)
    })
    await user.click(
      within(panel).getByRole('button', { name: 'Check status' })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(3))
    await waitFor(() =>
      expect(
        within(panel).getByRole('button', { name: 'Check in' })
      ).toBeEnabled()
    )
  }, 15_000)

  it('keeps a queued submit locked until the GET summary confirms it, then refreshes the channel list and balance', async () => {
    let summary = checkinSummary()
    let listBalance = 0
    const listFetches: number[] = []
    const listFetch = vi.fn(async () => {
      listFetches.push(listBalance)
      return {
        data: {
          success: true,
          data: {
            items: [{ ...channel, site_type: 'sub2api', balance: listBalance }],
            total: 1,
          },
        },
      }
    })
    const listObserverKey = channelsQueryKeys.list({ p: 1 })
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const baseGetImpl = vi.mocked(api.get).getMockImplementation()
    if (!baseGetImpl) throw new Error('detail mock is not installed')
    const baseGet = baseGetImpl
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url === '/api/channel/') return listFetch()
      return baseGet(url, config)
    })
    client.setQueryData(listObserverKey, {
      items: [{ ...channel, site_type: 'sub2api', balance: 0 }],
      total: 1,
    })
    function ListObserver() {
      const list = useQuery({
        queryKey: listObserverKey,
        queryFn: async () => {
          const response = await api.get('/api/channel/', {
            params: { p: 1 },
            skipErrorHandler: true,
          } as never)
          const payload = response.data as unknown as {
            data: { items: Channel[]; total: number }
          }
          return payload.data
        },
      })
      return (
        <span data-testid='list-balance'>
          {list.data?.items[0]?.balance ?? '-'}
        </span>
      )
    }
    const post = vi.spyOn(api, 'post').mockImplementation(async () => {
      // The queued POST returns before the worker has checked the site.
      summary = checkinSummary({ pending_action: 'checkin' })
      return checkinReceipt(summary, true)
    })
    renderDrawer({
      channel: { ...channel, site_type: 'sub2api' },
      sibling: <ListObserver />,
    })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    await waitFor(() =>
      expect(screen.getByTestId('list-balance')).toBeVisible()
    )
    expect(screen.getByTestId('list-balance')).toHaveTextContent('0')
    // A mounted active list query is what invalidateQueries(refetchType
    // 'active') refreshes; a bare setQueryData would not fetch.
    const fetchesBefore = listFetches.length

    await userEvent
      .setup()
      .click(within(panel).getByRole('button', { name: 'Check in' }))
    await waitFor(() =>
      expect(within(panel).getByText('Check-in pending')).toBeVisible()
    )
    expect(post).toHaveBeenCalledExactlyOnceWith(
      '/api/channel/7/checkin',
      {},
      expect.any(Object)
    )
    expect(
      within(panel).queryByText('Ready to check in')
    ).not.toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(listFetches.length).toBe(fetchesBefore)

    // A queued poll that still reports the pending action keeps the panel
    // locked and leaves the list balance unchanged.
    const checkinReads = () =>
      get.mock.calls.filter(([url]) => url === '/api/channel/7/checkin').length
    const readsAfterPost = checkinReads()
    await waitFor(
      () => expect(checkinReads()).toBeGreaterThanOrEqual(readsAfterPost + 1),
      { timeout: 6_500 }
    )
    // The poll returned a still-pending summary; the panel remains locked.
    expect(within(panel).getByText('Check-in pending')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(listFetches.length).toBe(fetchesBefore)
    expect(screen.getByTestId('list-balance')).toHaveTextContent('0')

    // The worker settles: the next GET returns the confirmed result and the
    // list refreshes to the new balance, without a second submit POST.
    summary = checkinSummary({
      pending_action: '',
      result: 'checked_in',
      last_confirmed_at: 1_700_000_200,
      next_run_at: 1_700_200_000,
      balance: 12.5,
      balance_unit: 'USD',
    })
    listBalance = 12.5
    await waitFor(
      () => expect(within(panel).getByText('Already checked in')).toBeVisible(),
      { timeout: 8_000 }
    )
    expect(post).toHaveBeenCalledTimes(1)
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(within(panel).getByText(formatCurrencyUSD(12.5))).toBeVisible()
    await waitFor(() =>
      expect(screen.getByTestId('list-balance')).toHaveTextContent('12.5')
    )
    expect(listFetches.length).toBeGreaterThan(fetchesBefore)
    expect(listFetch).toHaveBeenCalled()
  }, 25_000)

  it('keeps submit locked when a queued submit settles as still eligible and only Check status re-opens it', async () => {
    let summary = checkinSummary()
    mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi
      .spyOn(api, 'post')
      .mockImplementationOnce(async () => {
        summary = checkinSummary({ pending_action: 'checkin' })
        return checkinReceipt(summary, true)
      })
      .mockImplementationOnce(async () => {
        summary = checkinSummary({ result: 'eligible' })
        return checkinReceipt(summary, false)
      })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    const user = userEvent.setup()
    await user.click(within(panel).getByRole('button', { name: 'Check in' }))
    await waitFor(() =>
      expect(within(panel).getByText('Check-in pending')).toBeVisible()
    )
    // The worker finished without confirming; the GET poll reports eligible.
    summary = checkinSummary({ result: 'eligible' })
    await waitFor(
      () => expect(within(panel).getByText('Ready to check in')).toBeVisible(),
      { timeout: 8_000 }
    )
    expect(
      within(panel).queryByText('Check-in pending')
    ).not.toBeInTheDocument()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(post).toHaveBeenCalledTimes(1)
    // The lock survives a plain GET refetch.
    await act(async () => {
      await client.invalidateQueries({
        queryKey: ['channels', 'detail', channel.id],
      })
    })
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(post).toHaveBeenCalledTimes(1)
    // Only the operator's explicit Check status re-opens submit.
    const status = within(panel).getByRole('button', { name: 'Check status' })
    expect(status).toBeEnabled()
    await user.click(status)
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post).toHaveBeenNthCalledWith(
      2,
      '/api/channel/7/checkin/status',
      {},
      expect.any(Object)
    )
    await waitFor(() =>
      expect(
        within(panel).getByRole('button', { name: 'Check in' })
      ).toBeEnabled()
    )
    expect(post).toHaveBeenCalledTimes(2)
  }, 15_000)

  it('keeps eligible actions locked after an unconfirmed submit result until check status reports', async () => {
    let summary = checkinSummary()
    mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi.spyOn(api, 'post').mockImplementation(async () => {
      summary = checkinSummary({ result: 'pending' })
      return checkinReceipt(summary, false)
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    await userEvent
      .setup()
      .click(within(panel).getByRole('button', { name: 'Check in' }))
    expect(
      await within(panel).findByText('Check-in result unconfirmed')
    ).toBeVisible()
    expect(post).toHaveBeenCalledTimes(1)

    // A later poll or refetch that reports eligible without a status check
    // must not re-offer submit.
    summary = checkinSummary({ result: 'eligible' })
    await act(async () => {
      await client.invalidateQueries({
        queryKey: ['channels', 'detail', channel.id],
      })
    })
    expect(await within(panel).findByText('Ready to check in')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()

    post.mockImplementation(async () => {
      summary = checkinSummary({
        result: 'checked_in',
        last_confirmed_at: 1_700_000_200,
      })
      return checkinReceipt(summary, false)
    })
    await userEvent
      .setup()
      .click(within(panel).getByRole('button', { name: 'Check status' }))
    expect(await within(panel).findByText('Already checked in')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
  })

  it('saves a changed schedule, shows unsaved, saving and failure states, and keeps the last draft after a server rejection', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        daily_time: '08:00',
        time_zone: 'UTC',
        jitter_minutes: 0,
        paused: false,
        human_reason: '',
      })
    )
    let rejectSave = false
    let pendingSave: ReturnType<typeof deferred<unknown>> | null = null
    const put = vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
      if (url !== '/api/channel/7/checkin/schedule') {
        throw new Error(`unexpected put: ${url}`)
      }
      if (rejectSave) {
        return { data: { success: false, message: 'invalid time zone' } }
      }
      const input = body as {
        daily_time: string
        time_zone: string
        jitter_minutes: number
        paused: boolean
      }
      const response = {
        data: {
          success: true,
          data: checkinSummary({
            ...input,
            next_run_at: 1_700_300_000,
          }),
        },
      }
      if (pendingSave) {
        await pendingSave.promise
      }
      return response
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(panel).findByLabelText('Daily check-in time')
    ).toHaveValue('08:00')
    const timeInput = within(panel).getByLabelText('Daily check-in time')
    const zoneSelect = within(panel).getByLabelText('Time zone')
    const jitterInput = within(panel).getByLabelText('Random delay (minutes)')
    const pausedSwitch = within(panel).getByRole('switch', {
      name: 'Pause automatic check-ins',
    })
    expect(zoneSelect).toHaveValue('UTC')
    expect(jitterInput).toHaveValue(0)
    expect(pausedSwitch).toHaveAttribute('aria-checked', 'false')
    const saveButton = within(panel).getByRole('button', {
      name: 'Save schedule',
    })
    expect(saveButton).toBeDisabled()
    expect(within(panel).getByText('Schedule saved')).toBeVisible()

    const user = userEvent.setup()
    await user.clear(timeInput)
    await user.type(timeInput, '09:30')
    await user.clear(jitterInput)
    await user.type(jitterInput, '15')
    await user.selectOptions(zoneSelect, 'Asia/Shanghai')
    expect(within(panel).getByText('Unsaved changes')).toBeVisible()
    expect(saveButton).toBeEnabled()

    // A rejected save keeps the draft and shows the server reason.
    rejectSave = true
    await user.click(saveButton)
    expect(await within(panel).findByText('invalid time zone')).toBeVisible()
    expect(timeInput).toHaveValue('09:30')
    expect(jitterInput).toHaveValue(15)
    expect(zoneSelect).toHaveValue('Asia/Shanghai')
    expect(within(panel).getByText('Unsaved changes')).toBeVisible()

    rejectSave = false
    pendingSave = deferred<unknown>()
    await user.click(saveButton)
    // While the request is in flight the button and the status both say so and
    // the draft stays editable so the operator can still see what was sent.
    expect(await within(panel).findAllByText('Saving...')).not.toHaveLength(0)
    expect(saveButton).toBeDisabled()
    expect(timeInput).toBeDisabled()
    pendingSave.resolve(undefined)
    pendingSave = null
    await waitFor(() =>
      expect(put).toHaveBeenLastCalledWith(
        '/api/channel/7/checkin/schedule',
        {
          daily_time: '09:30',
          time_zone: 'Asia/Shanghai',
          jitter_minutes: 15,
          paused: false,
        },
        expect.any(Object)
      )
    )
    await waitFor(() =>
      expect(within(panel).getByText('Schedule saved')).toBeVisible()
    )
    expect(put).toHaveBeenCalledTimes(2)
    expect(saveButton).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()
  })

  it('shows the paused badge and sends paused when the operator pauses automatic check-ins', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        daily_time: '08:00',
        time_zone: 'UTC',
        jitter_minutes: 0,
        paused: true,
      })
    )
    const put = vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
      const input = body as {
        daily_time: string
        time_zone: string
        jitter_minutes: number
        paused: boolean
      }
      if (url !== '/api/channel/7/checkin/schedule') {
        throw new Error(`unexpected put: ${url}`)
      }
      return {
        data: {
          success: true,
          data: checkinSummary({ ...input, next_run_at: 0 }),
        },
      }
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(await within(panel).findByText('Check-in paused')).toBeVisible()
    const pausedSwitch = within(panel).getByRole('switch', {
      name: 'Pause automatic check-ins',
    })
    expect(pausedSwitch).toHaveAttribute('aria-checked', 'true')
    const user = userEvent.setup()
    await user.click(pausedSwitch)
    await user.click(
      within(panel).getByRole('button', { name: 'Save schedule' })
    )
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/channel/7/checkin/schedule',
        expect.objectContaining({ paused: false }),
        expect.any(Object)
      )
    )
  })

  it('saves the schedule while a manual check-in is still pending', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        pending_action: 'check',
        result: '',
        daily_time: '08:00',
        time_zone: 'UTC',
        jitter_minutes: 0,
        paused: false,
      })
    )
    const put = vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
      const input = body as {
        daily_time: string
        time_zone: string
        jitter_minutes: number
        paused: boolean
      }
      if (url !== '/api/channel/7/checkin/schedule') {
        throw new Error(`unexpected put: ${url}`)
      }
      return {
        data: {
          success: true,
          data: checkinSummary({
            ...input,
            pending_action: 'check',
            result: '',
          }),
        },
      }
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const timeInput = await within(panel).findByLabelText('Daily check-in time')
    const user = userEvent.setup()
    await user.clear(timeInput)
    await user.type(timeInput, '10:15')
    const saveButton = within(panel).getByRole('button', {
      name: 'Save schedule',
    })
    // The queued manual request locks Check status and Check in, not the plan:
    // a saved plan only recalculates the next run and leaves the running
    // check-in untouched.
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeDisabled()
    expect(saveButton).toBeEnabled()
    await user.click(saveButton)
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/channel/7/checkin/schedule',
        expect.objectContaining({ daily_time: '10:15' }),
        expect.any(Object)
      )
    )
  })

  it('keeps a saved schedule when a poll that left before the save answers late', async () => {
    const before = checkinSummary({
      pending_action: 'check',
      result: '',
      daily_time: '08:00',
      time_zone: 'UTC',
      jitter_minutes: 0,
      paused: false,
    })
    let stored = before
    let reads = 0
    const latePoll = deferred<unknown>()
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      () => stored
    )
    const detailGet = get.getMockImplementation()
    get.mockImplementation(async (url, config) => {
      if (url === '/api/channel/7/checkin') {
        reads += 1
        if (reads === 2) {
          await latePoll.promise
          return { data: { success: true, data: before } }
        }
      }
      return detailGet?.(url, config)
    })
    vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
      stored = checkinSummary({
        ...before,
        ...(body as { daily_time: string }),
      })
      return { data: { success: true, data: stored } }
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const timeInput = await within(panel).findByLabelText('Daily check-in time')
    const user = userEvent.setup()
    await user.clear(timeInput)
    await user.type(timeInput, '09:30')
    // The queued check polls every five seconds; this read is still on its way
    // when the operator saves.
    await waitFor(() => expect(reads).toBe(2), { timeout: 8_000 })
    await user.click(
      within(panel).getByRole('button', { name: 'Save schedule' })
    )
    await waitFor(() =>
      expect(within(panel).getByText('Schedule saved')).toBeVisible()
    )
    await act(async () => {
      latePoll.resolve(undefined)
      await latePoll.promise
    })
    await waitFor(() => expect(client.isFetching()).toBe(0))
    expect(timeInput).toHaveValue('09:30')
    expect(within(panel).getByText('Schedule saved')).toBeVisible()
  }, 15_000)

  it('validates the schedule fields locally before sending', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        daily_time: '08:00',
        time_zone: 'UTC',
        jitter_minutes: 0,
        paused: false,
      })
    )
    const put = vi.spyOn(api, 'put')
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const jitterInput = await within(panel).findByLabelText(
      'Random delay (minutes)'
    )
    const user = userEvent.setup()
    await user.clear(jitterInput)
    await user.type(jitterInput, '121')
    await user.click(
      within(panel).getByRole('button', { name: 'Save schedule' })
    )
    expect(
      await within(panel).findByText(
        'Enter a whole number of minutes from 0 to 120.'
      )
    ).toBeVisible()
    expect(jitterInput).toHaveAttribute('aria-invalid', 'true')
    expect(put).not.toHaveBeenCalled()
  })

  it('asks for a verification code and signs in again when the site requires a code', async () => {
    let summary = checkinSummary({
      result: 'requires_human',
      human_reason: 'code_required',
      daily_time: '08:00',
      time_zone: 'UTC',
      jitter_minutes: 0,
      paused: false,
    })
    mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
      if (url !== '/api/channel/7/checkin/login') {
        throw new Error(`unexpected post: ${url}`)
      }
      expect(body).toEqual({ code: '123456' })
      summary = checkinSummary({
        result: 'eligible',
        human_reason: '',
        daily_time: '08:00',
        time_zone: 'UTC',
        jitter_minutes: 0,
        paused: false,
      })
      return { data: { success: true, data: summary } }
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(panel).findByText(
        'This account needs a verification code to sign in again.'
      )
    ).toBeVisible()
    const codeInput = within(panel).getByLabelText('Verification code')
    const signIn = within(panel).getByRole('button', { name: 'Sign in again' })
    expect(signIn).toBeDisabled()
    const user = userEvent.setup()
    await user.type(codeInput, '123456')
    expect(signIn).toBeEnabled()
    await user.click(signIn)
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/7/checkin/login',
        { code: '123456' },
        expect.any(Object)
      )
    )
    await waitFor(() =>
      expect(within(panel).getByText('Ready to check in')).toBeVisible()
    )
    expect(
      within(panel).queryByRole('button', { name: 'Sign in again' })
    ).not.toBeInTheDocument()
    // A successful re-login returns the fresh summary; it must not leave the
    // previous lock notice up or keep Check in disabled for an eligible day.
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeEnabled()
    expect(
      within(panel).queryByText(
        'Check-in request could not be confirmed. Check status before submitting again.'
      )
    ).not.toBeInTheDocument()
  })

  it('shows the backend failure reason when the verification code is rejected', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        result: 'requires_human',
        human_reason: 'code_required',
      })
    )
    vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: false, message: 'verification code is incorrect' },
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const codeInput = await within(panel).findByLabelText('Verification code')
    const user = userEvent.setup()
    await user.type(codeInput, '000000')
    await user.click(
      within(panel).getByRole('button', { name: 'Sign in again' })
    )
    expect(
      await within(panel).findByText('verification code is incorrect')
    ).toBeVisible()
    expect(codeInput).toHaveValue('000000')
  })

  it('points a site challenge to the site link and offers the edit entry for invalid credentials', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        result: 'requires_human',
        human_reason: 'site_challenge',
        site_url: 'https://canonical.example.invalid',
      })
    )
    renderDrawer({
      channel: {
        ...channel,
        site_type: 'newapi',
        base_url: 'https://site.example.invalid',
      },
    })
    let panel = await screen.findByRole('region', { name: 'Channel check-in' })
    expect(
      await within(panel).findByText(
        'The site needs a person to complete its verification before check-in can continue.'
      )
    ).toBeVisible()
    // The server's canonical site URL is the one the challenge happened on,
    // so the link follows the summary rather than the raw channel base URL.
    expect(
      within(panel).getByRole('link', { name: 'Open site' })
    ).toHaveAttribute('href', 'https://canonical.example.invalid')
    expect(
      within(panel).queryByLabelText('Verification code')
    ).not.toBeInTheDocument()

    cleanup()
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        result: 'requires_human',
        human_reason: 'credentials_invalid',
        account_id: 41,
      })
    )
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    panel = await screen.findByRole('region', { name: 'Channel check-in' })
    expect(
      await within(panel).findByText(
        'The saved site account credentials are no longer valid. Update the credentials and try again.'
      )
    ).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Edit site account' })
    ).toBeEnabled()
  })

  it('opens the site account edit drawer from the channel panel without the accounts page mounted', async () => {
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        result: 'requires_human',
        human_reason: 'credentials_invalid',
        account_id: 41,
      })
    )
    const siteAccount = {
      id: 41,
      name: 'bound-site-account',
      platform: 'newapi',
      type: 'upstream',
      status: 'active',
      credentials_masked: { password: 'set' },
      site_account: {
        site_url: 'https://site.example.invalid',
        username: 'bound-user',
        auth_mode: 'password',
      },
    }
    let resolveAccount!: (value: unknown) => void
    const pending = new Promise((resolve) => {
      resolveAccount = resolve
    })
    const detailGet = get.getMockImplementation()
    get.mockImplementation(async (url, config) => {
      if (url === '/api/account/41') {
        await pending
        return { data: { success: true, data: siteAccount } }
      }
      return detailGet?.(url, config)
    })
    renderDrawer({
      channel: {
        ...channel,
        site_type: 'newapi',
        base_url: 'https://site.example.invalid',
      },
    })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const user = userEvent.setup()
    await user.click(
      await within(panel).findByRole('button', { name: 'Edit site account' })
    )
    // The account is loaded before the drawer opens: a loading state is shown
    // while the request is in flight, then the edit form once it resolves.
    expect(
      await screen.findByRole('status', { name: 'Loading account' })
    ).toBeVisible()
    resolveAccount(undefined)
    const drawer = await screen.findByRole('dialog', { name: 'Edit account' })
    expect(await within(drawer).findByLabelText('Site address')).toHaveValue(
      'https://site.example.invalid'
    )
    expect(
      get.mock.calls.filter(([url]) => url === '/api/account/41')
    ).toHaveLength(1)
  })

  it('shows the server reason when the bound site account cannot be loaded for editing', async () => {
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        result: 'requires_human',
        human_reason: 'credentials_invalid',
        account_id: 41,
      })
    )
    const detailGet = get.getMockImplementation()
    get.mockImplementation(async (url, config) => {
      if (url === '/api/account/41') {
        throw Object.assign(new Error('account not found'), {
          response: { status: 404 },
        })
      }
      return detailGet?.(url, config)
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    const user = userEvent.setup()
    await user.click(
      await within(panel).findByRole('button', { name: 'Edit site account' })
    )
    expect(await screen.findByText('account not found')).toBeVisible()
    expect(
      screen.queryByRole('dialog', { name: 'Edit account' })
    ).not.toBeInTheDocument()
  })

  it('shows requires-human and unavailable as states without offering a submit', async () => {
    const summary = checkinSummary({ result: 'requires_human' })
    mockDetailApi(usageWithModels, () => channel, summary)
    renderDrawer({ channel: { ...channel, site_type: 'sub2api' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(panel).findByText('Requires human verification')
    ).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()

    cleanup()
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ result: 'unavailable' })
    )
    renderDrawer({ channel: { ...channel, site_type: 'sub2api' } })
    const unavailable = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(unavailable).findByText('Check-in unavailable')
    ).toBeVisible()
    expect(
      within(unavailable).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
  })

  it('renders confirmed summary details for pending, checked-in, human and unavailable results', async () => {
    const cases = [
      { result: 'checked_in', label: 'Already checked in', pending: 'checkin' },
      {
        result: 'requires_human',
        label: 'Requires human verification',
        pending: '',
      },
      { result: 'unavailable', label: 'Check-in unavailable', pending: '' },
      {
        result: 'unsupported',
        label: 'Site does not support check-in',
        pending: '',
      },
    ] as const
    for (const item of cases) {
      mockDetailApi(
        usageWithModels,
        () => channel,
        checkinSummary({
          result: item.result,
          pending_action: item.pending,
          last_checked_at: 1_700_000_100,
          last_confirmed_at: 1_700_000_200,
          next_run_at: 1_700_100_000,
          request_id: 'req-42',
        })
      )
      renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
      const panel = await screen.findByRole('region', {
        name: 'Channel check-in',
      })
      if (item.pending) {
        expect(await within(panel).findByText('Check-in pending')).toBeVisible()
        expect(within(panel).queryByText(item.label)).not.toBeInTheDocument()
      } else {
        expect(await within(panel).findByText(item.label)).toBeVisible()
      }
      expect(
        within(panel).getAllByText(formatTimestampToDate(1_700_000_100)).length
      ).toBeGreaterThanOrEqual(1)
      expect(
        within(panel).getAllByText(formatTimestampToDate(1_700_000_200)).length
      ).toBeGreaterThanOrEqual(1)
      expect(
        within(panel).getByText(formatTimestampToDate(1_700_100_000))
      ).toBeVisible()
      expect(within(panel).getByText('req-42')).toBeVisible()
      expect(
        within(panel).getByRole('button', { name: 'Check in' })
      ).toBeDisabled()
      cleanup()
      vi.restoreAllMocks()
    }

    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({
        result: 'eligible',
        pending_action: '',
        last_checked_at: 0,
        last_confirmed_at: 0,
        next_run_at: 0,
        request_id: '',
      })
    )
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(await within(panel).findByText('Not checked')).toBeVisible()
    expect(within(panel).getByText('Not scheduled')).toBeVisible()
    // An empty confirmation time and an empty request id both render a dash.
    expect(
      within(panel).getByText('Last confirmed').parentElement?.textContent
    ).toContain('-')
    expect(
      within(panel).getByText('Request ID').parentElement?.textContent
    ).toContain('-')
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeEnabled()
  })

  it('shows a localized site type label in the editor and normalizes the closed select to none', async () => {
    await i18n.changeLanguage('zh')
    try {
      mockDetailApi(usageWithModels, () => ({
        ...channel,
        site_type: 'newapi',
      }))
      renderDrawer({
        channel: { ...channel, site_type: 'newapi' },
        showEditor: true,
      })
      const user = userEvent.setup()
      screen.getByRole('button', { name: 'Edit' }).focus()
      await user.keyboard('{Enter}')
      const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
      const trigger = within(editor).getByRole('combobox', { name: '站点类型' })
      // The closed trigger uses the translated label, not the internal value.
      expect(trigger).toHaveTextContent('New API')
      expect(trigger).not.toHaveTextContent('newapi')
      expect(trigger).not.toHaveTextContent('none')
      await user.click(trigger)
      await screen.findByRole('option', { name: '无' })
      await screen.findByRole('option', { name: 'New API' })
    } finally {
      await i18n.changeLanguage('en')
    }
  })

  it('keeps non-USD balances in their own unit and never fills a missing balance with zero', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ balance: 0, balance_unit: 'USD' })
    )
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    let panel = await screen.findByRole('region', { name: 'Channel check-in' })
    expect(await within(panel).findByText('Site balance')).toBeVisible()
    expect(within(panel).getByText(formatCurrencyUSD(0))).toBeVisible()

    cleanup()
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ balance: 1234.5, balance_unit: 'quota' })
    )
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    panel = await screen.findByRole('region', { name: 'Channel check-in' })
    expect(await within(panel).findByText('Site quota')).toBeVisible()
    expect(
      within(panel).getByText(`${formatNumber(1234.5, 'en')} quota`)
    ).toBeVisible()

    cleanup()
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ balance: null, balance_unit: '' })
    )
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    panel = await screen.findByRole('region', { name: 'Channel check-in' })
    expect(await within(panel).findByText('Ready to check in')).toBeVisible()
    expect(within(panel).queryByText('Site balance')).not.toBeInTheDocument()
    expect(within(panel).queryByText('Site quota')).not.toBeInTheDocument()
    expect(
      within(panel).queryByText(formatCurrencyUSD(0))
    ).not.toBeInTheDocument()
  })

  it('replaces the cached summary with the unconfigured state when a 409 arrives, even for the same scope', async () => {
    let status = 200
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      () =>
        status === 200
          ? checkinSummary({ result: 'eligible' })
          : { status: 409 }
    )
    mockAccounts([])
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(await within(panel).findByText('Ready to check in')).toBeVisible()
    const callsBefore = get.mock.calls.filter(
      ([url]) => url === '/api/channel/7/checkin'
    ).length

    status = 409
    await act(async () => {
      await client.invalidateQueries({
        queryKey: ['channels', 'detail', channel.id],
      })
    })
    expect(
      await within(panel).findByText(
        'This site check-in is not configured. Bind an authorized account before using it.'
      )
    ).toBeVisible()
    expect(
      get.mock.calls.filter(([url]) => url === '/api/channel/7/checkin').length
    ).toBe(callsBefore + 1)
    expect(
      within(panel).queryByText('Ready to check in')
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', { name: 'Check status' })
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
    expect(
      client.getQueryData([
        'channels',
        'detail',
        channel.id,
        'checkin',
        JSON.stringify([channel.id, 'newapi', '', 1, 'admin', '', true, true]),
      ])
    ).not.toBeInstanceOf(Object)
    const cached = client.getQueriesData({
      queryKey: ['channels', 'detail', channel.id, 'checkin'],
    })
    expect(cached.length).toBeGreaterThan(0)
    for (const [, data] of cached) expect(data).toBeNull()
  })

  it('drops a late check-in read from a stale actor and shows the successor its own 409 state', async () => {
    const first = deferred<{
      data: { success: boolean; data: ChannelCheckinSummary }
    }>()
    const second = deferred<{
      data: { success: boolean; data: ChannelCheckinSummary }
    }>()
    let checkinCalls = 0
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/channel/7') {
        return { data: { success: true, data: channel } }
      }
      if (url === '/api/channel/7/usage') {
        return { data: { success: true, data: usageWithModels } }
      }
      if (url === '/api/channel/7/checkin') {
        checkinCalls += 1
        if (checkinCalls === 1) return first.promise
        if (checkinCalls === 2) return second.promise
        throw httpError(409, 'Channel check-in is not configured')
      }
      throw new Error(`unexpected request: ${url}`)
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    await waitFor(() => expect(checkinCalls).toBe(1))

    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'second-admin',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: { channel: { read: true, operate: true } },
      },
    })
    await waitFor(() => expect(checkinCalls).toBe(2))
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })

    // The successor's own read reports 409: the unconfigured state shows
    // while the stale actor's read is still unresolved.
    await act(async () => {
      second.reject(httpError(409, 'Channel check-in is not configured'))
    })
    expect(
      await within(panel).findByText(
        'This site check-in is not configured. Bind an authorized account before using it.'
      )
    ).toBeVisible()

    // The stale actor's late eligible answer is discarded, not shown.
    await act(async () => {
      first.resolve({
        data: { success: true, data: checkinSummary({ result: 'eligible' }) },
      })
    })
    expect(
      within(panel).queryByText('Ready to check in')
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
    expect(
      within(panel).getByText(
        'This site check-in is not configured. Bind an authorized account before using it.'
      )
    ).toBeVisible()
  })

  it('shows an unavailable state for 403 and 404 summaries without stale actions', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ result: 'eligible' })
    )
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    cleanup()
    mockDetailApi(usageWithModels, () => channel, { status: 403 })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const forbidden = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(forbidden).findByText('Check-in status unavailable')
    ).toBeVisible()
    expect(
      within(forbidden).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
    expect(
      within(forbidden).queryByRole('button', {
        name: 'Bind account and continue',
      })
    ).not.toBeInTheDocument()
    expect(api.get).not.toHaveBeenCalledWith('/api/account/', expect.anything())
    cleanup()
    mockDetailApi(usageWithModels, () => channel, { status: 404 })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const missing = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      await within(missing).findByText('Check-in status unavailable')
    ).toBeVisible()
    expect(
      within(missing).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
    expect(
      within(missing).queryByRole('button', {
        name: 'Bind account and continue',
      })
    ).not.toBeInTheDocument()
    expect(api.get).not.toHaveBeenCalledWith('/api/account/', expect.anything())
  })

  it('clears cached actions when a POST answers 409 and reports the safe server message', async () => {
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ result: 'eligible' })
    )
    mockAccounts([])
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValue(httpError(409, 'Channel check-in is not configured'))
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    await userEvent
      .setup()
      .click(within(panel).getByRole('button', { name: 'Check status' }))
    expect(
      await within(panel).findByText(
        'This site check-in is not configured. Bind an authorized account before using it.'
      )
    ).toBeVisible()
    expect(post).toHaveBeenCalledTimes(1)
    expect(
      within(panel).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
  })

  it('never reuses a cached eligible summary from a previous actor or session', async () => {
    const post = vi.spyOn(api, 'post')
    mockDetailApi(
      usageWithModels,
      () => channel,
      checkinSummary({ result: 'eligible' })
    )
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'reader',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { channel: { read: true } } },
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(post).not.toHaveBeenCalled()
  })

  it('explains how to turn check-in on for a self-hosted channel with a none site type', async () => {
    const get = mockDetailApi(usageWithModels, () => channel, checkinSummary())
    renderDrawer({
      channel: {
        ...channel,
        site_type: 'none',
        base_url: 'https://self-hosted.example',
      },
    })
    await screen.findByRole('region', { name: 'Model usage' })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    expect(
      within(panel).getByText(
        'Check-in is off while Site type is None. Edit the channel and set Site type to Sub2API or New API to enable it.'
      )
    ).toBeVisible()
    expect(
      within(panel).queryByRole('button', { name: 'Check in' })
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('button', { name: 'Check status' })
    ).not.toBeInTheDocument()
    expect(
      within(panel).queryByRole('combobox', { name: 'Select an account' })
    ).not.toBeInTheDocument()
    expect(get).not.toHaveBeenCalledWith(
      '/api/channel/7/checkin',
      expect.anything()
    )
  })

  it('does not flag an official channel with a none site type and no custom base URL', async () => {
    const get = mockDetailApi(usageWithModels, () => channel, checkinSummary())
    renderDrawer({ channel: { ...channel, site_type: 'none' } })
    await screen.findByRole('region', { name: 'Model usage' })
    expect(
      screen.queryByRole('region', { name: 'Channel check-in' })
    ).not.toBeInTheDocument()
    expect(get).not.toHaveBeenCalledWith(
      '/api/channel/7/checkin',
      expect.anything()
    )
  })

  it('discards a late check-in read after the drawer closes', async () => {
    const pendingRead = deferred<{
      data: { success: boolean; data: ChannelCheckinSummary }
    }>()
    const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url === '/api/channel/7') {
        return { data: { success: true, data: channel } }
      }
      if (url === '/api/channel/7/usage') {
        return { data: { success: true, data: usageWithModels } }
      }
      if (url === '/api/channel/7/checkin') {
        return new Promise((resolve, reject) => {
          config?.signal?.addEventListener?.('abort', () =>
            reject(
              Object.assign(new Error('canceled'), { name: 'CanceledError' })
            )
          )
          void pendingRead.promise.then(resolve, reject)
        })
      }
      throw new Error(`unexpected request: ${url}`)
    })
    const view = renderDrawer({
      channel: { ...channel, site_type: 'newapi' },
      open: true,
    })
    await waitFor(() =>
      expect(
        get.mock.calls.some(([url]) => url === '/api/channel/7/checkin')
      ).toBe(true)
    )
    const signal = get.mock.calls.find(
      ([url]) => url === '/api/channel/7/checkin'
    )?.[1]?.signal
    view.rerenderDrawer({
      channel: { ...channel, site_type: 'newapi' },
      open: false,
    })
    expect(signal?.aborted).toBe(true)
    await act(async () => {
      pendingRead.resolve({ data: { success: true, data: checkinSummary() } })
    })
    // gcTime 0 drops the unmounted query on the next garbage-collection tick.
    await waitFor(() =>
      expect(
        client.getQueriesData({
          queryKey: ['channels', 'detail', channel.id, 'checkin'],
        })
      ).toHaveLength(0)
    )
  })

  it('queues a status read after a submit request times out and unlocks from its result', async () => {
    let summary = checkinSummary()
    mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('timeout of 30000ms exceeded'))
      .mockImplementationOnce(async () => {
        summary = checkinSummary({ pending_action: 'check' })
        return checkinReceipt(summary, true)
      })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    const user = userEvent.setup()
    await user.click(within(panel).getByRole('button', { name: 'Check in' }))
    expect(
      await within(panel).findByText(
        'Check-in request could not be confirmed. Check status before submitting again.'
      )
    ).toBeVisible()
    expect(post).toHaveBeenCalledTimes(1)
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    const status = within(panel).getByRole('button', { name: 'Check status' })
    expect(status).toBeEnabled()

    // A refetch of the GET summary alone does not confirm the uncertain submit.
    await act(async () => {
      await client.invalidateQueries({
        queryKey: ['channels', 'detail', channel.id],
      })
    })
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(post).toHaveBeenCalledTimes(1)

    await user.click(status)
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post).toHaveBeenNthCalledWith(
      2,
      '/api/channel/7/checkin/status',
      {},
      expect.any(Object)
    )
    expect(await within(panel).findByText('Check-in pending')).toBeVisible()
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeDisabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()

    summary = checkinSummary({ result: 'pending' })
    await waitFor(
      () =>
        expect(
          within(panel).getByText('Check-in result unconfirmed')
        ).toBeVisible(),
      { timeout: 8_000 }
    )
    expect(post).toHaveBeenCalledTimes(2)
    expect(
      within(panel).getByRole('button', { name: 'Check status' })
    ).toBeEnabled()
    expect(
      within(panel).getByRole('button', { name: 'Check in' })
    ).toBeDisabled()
    expect(within(panel).queryByRole('alert')).toBeInTheDocument()

    // The queued status settled unconfirmed; a follow-up explicit status that
    // reports eligible is what finally re-opens submit.
    post.mockImplementationOnce(async () => {
      summary = checkinSummary({ result: 'eligible' })
      return checkinReceipt(summary, false)
    })
    await user.click(
      within(panel).getByRole('button', { name: 'Check status' })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(3))
    expect(post).toHaveBeenNthCalledWith(
      3,
      '/api/channel/7/checkin/status',
      {},
      expect.any(Object)
    )
    await waitFor(() =>
      expect(
        within(panel).getByRole('button', { name: 'Check in' })
      ).toBeEnabled()
    )
    expect(within(panel).queryByRole('alert')).not.toBeInTheDocument()
    expect(post).toHaveBeenCalledTimes(3)
  }, 20_000)

  it('keeps check-in disabled after a queued submit finishes as already checked in', async () => {
    let summary = checkinSummary()
    mockDetailApi(
      usageWithModels,
      () => channel,
      () => summary
    )
    const post = vi.spyOn(api, 'post').mockImplementation(async () => {
      summary = checkinSummary({ pending_action: 'checkin' })
      return checkinReceipt(summary, true)
    })
    renderDrawer({ channel: { ...channel, site_type: 'newapi' } })
    const panel = await screen.findByRole('region', {
      name: 'Channel check-in',
    })
    await within(panel).findByText('Ready to check in')
    await userEvent
      .setup()
      .click(within(panel).getByRole('button', { name: 'Check in' }))
    await waitFor(() =>
      expect(within(panel).getByText('Check-in pending')).toBeVisible()
    )
    summary = checkinSummary({
      result: 'checked_in',
      last_confirmed_at: 1_700_000_200,
    })
    await waitFor(
      () => expect(within(panel).getByText('Already checked in')).toBeVisible(),
      { timeout: 8_000 }
    )
    expect(post).toHaveBeenCalledTimes(1)
    const submit = within(panel).getByRole('button', { name: 'Check in' })
    expect(submit).toBeDisabled()
    await userEvent.setup().click(submit)
    expect(post).toHaveBeenCalledTimes(1)
  }, 15_000)

  it('renders each model with its enabled status and labeled usage metrics', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({ channel })

    const list = await screen.findByRole('list', { name: 'Model status' })
    const modelRows = within(list).getAllByRole('listitem')
    expect(modelRows).toHaveLength(2)

    const enabledRow = within(modelRows[0])
    expect(enabledRow.getByRole('heading', { name: 'gpt-4o' })).toBeVisible()
    expect(enabledRow.getByText('Enabled')).toBeVisible()
    expect(
      enabledRow.getAllByRole('term').map((term) => term.textContent)
    ).toEqual([
      'Input tokens',
      'Output tokens',
      'Total tokens',
      'Requests',
      'Last used',
    ])
    expect(
      enabledRow.getAllByRole('definition').map((value) => value.textContent)
    ).toEqual([
      formatTokens(900_000, 'en'),
      formatTokens(200_000, 'en'),
      formatTokens(1_100_000, 'en'),
      formatNumber(30, 'en'),
      formatTimestampToDate(1_700_000_000),
    ])

    const disabledRow = within(modelRows[1])
    expect(
      disabledRow.getByRole('heading', { name: 'gpt-4o-mini' })
    ).toBeVisible()
    expect(disabledRow.getByText('Disabled')).toBeVisible()
    expect(disabledRow.getByText(formatTokens(400_000, 'en'))).toBeVisible()
    expect(disabledRow.queryByText(/\d{4}-\d{2}-\d{2}/)).not.toBeInTheDocument()
    expect(disabledRow.getByText('-')).toBeVisible()
  })

  it('keeps many model rows in the drawer scroller with the first model last-used field in a wrapping layout', async () => {
    const longModelName =
      'provider/gpt4oproductiondeployment0123456789abcdef0123456789abcdef'
    const models = [
      { ...usageWithModels.models[0], model_name: longModelName },
      usageWithModels.models[1],
      ...Array.from({ length: 24 }, (_, index) => ({
        model_name: `gpt-4o-mini-deployment-${index + 1}`,
        enabled: true,
        request_count: 0,
        prompt_tokens: 0,
        completion_tokens: 0,
        total_tokens: 0,
        quota: 0,
        last_used_at: 0,
      })),
    ]
    mockDetailApi({ ...usageWithModels, models })
    renderDrawer({ channel })

    const list = await screen.findByRole('list', { name: 'Model status' })
    const modelRows = within(list).getAllByRole('listitem')
    expect(modelRows).toHaveLength(models.length)

    const dialog = screen.getByRole('dialog', { name: channel.name })
    const drawerScroller = dialog.querySelector('.overflow-y-auto')
    expect(drawerScroller).toContainElement(list)
    expect(
      dialog.querySelectorAll(
        '.overflow-auto, .overflow-scroll, .overflow-y-auto, .overflow-y-scroll'
      )
    ).toHaveLength(1)
    const status = screen.getByRole('region', { name: 'Model status' })
    expect(
      status.querySelectorAll(
        '.overflow-auto, .overflow-scroll, .overflow-y-auto, .overflow-y-scroll, .overflow-x-auto, .overflow-x-scroll'
      )
    ).toHaveLength(0)

    const firstModel = within(modelRows[0])
    const modelHeading = firstModel.getByRole('heading', {
      name: longModelName,
    })
    expect(modelHeading).toHaveClass('min-w-0', 'wrap-anywhere')
    expect(modelHeading.parentElement).toHaveClass('flex-wrap')
    expect(modelRows[0].querySelector('dl')).toHaveClass(
      'grid',
      'grid-cols-2',
      'sm:grid-cols-3'
    )
    expect(firstModel.getByText('Total tokens')).toBeVisible()
    const lastUsed = firstModel.getByText('Last used').nextElementSibling
    expect(lastUsed).toBeVisible()
    expect(lastUsed).toHaveTextContent(formatTimestampToDate(1_700_000_000))
    expect(lastUsed).toHaveClass('whitespace-normal', 'wrap-anywhere')
    expect(
      within(list).getByRole('heading', {
        name: 'gpt-4o-mini-deployment-24',
      })
    ).toBeVisible()
  })

  it('summarises the channel totals above the model list', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({ channel })

    const overview = await screen.findByRole('region', {
      name: 'Model usage',
    })
    expect(within(overview).getByText('Total tokens')).toBeVisible()
    expect(
      within(overview).getByText(formatTokens(1_500_000, 'en'))
    ).toBeVisible()
    expect(
      within(overview).getByText(formatTokens(1_200_000, 'en'))
    ).toBeVisible()
    expect(
      within(overview).getByText(formatTokens(300_000, 'en'))
    ).toBeVisible()
    expect(within(overview).getByText(formatNumber(42, 'en'))).toBeVisible()
    expect(within(overview).getByText('Consumed quota')).toBeVisible()
  })

  it('shows the channel lifetime quota when usage facts are unavailable', async () => {
    const usedQuota = 3_500_000_000
    mockDetailApi(detail())
    renderDrawer({ channel: { ...channel, used_quota: usedQuota } })

    const overview = await screen.findByRole('region', {
      name: 'Model usage',
    })
    expect(
      within(overview).getByText(
        formatQuotaWithCurrency(usedQuota, {
          digitsLarge: 2,
          digitsSmall: 4,
          locale: 'en',
        })
      )
    ).toBeVisible()
    expect(within(overview).getAllByText('—')).toHaveLength(4)
  })

  it('keeps configured-only model values unknown under incomplete coverage', async () => {
    mockDetailApi(
      detail({
        coverage: {
          complete: false,
          coverage: 'unknown',
          historical_coverage: 'unknown',
          live_coverage: 'unknown',
          legacy_baseline_included: false,
          start_timestamp: 0,
          end_timestamp: 0,
        },
        models: [
          {
            model_name: 'gpt-4o',
            enabled: true,
            request_count: 0,
            prompt_tokens: 0,
            completion_tokens: 0,
            total_tokens: 0,
            quota: 0,
            last_used_at: 0,
          },
        ],
      })
    )
    renderDrawer({ channel })

    const overview = await screen.findByRole('region', {
      name: 'Model usage',
    })
    expect(within(overview).getAllByText('—')).toHaveLength(4)

    const list = await screen.findByRole('list', { name: 'Model status' })
    const [modelRow] = within(list).getAllByRole('listitem')
    expect(within(modelRow).getAllByText('—')).toHaveLength(5)
    expect(within(modelRow).getByText('gpt-4o')).toBeVisible()
  })

  it('shows a confirmed empty state when the channel has no recorded usage', async () => {
    mockDetailApi(
      detail({
        coverage: {
          complete: true,
          coverage: 'complete',
          historical_coverage: 'complete',
          live_coverage: 'complete',
          legacy_baseline_included: true,
          start_timestamp: 1_700_000_000,
          end_timestamp: 1_700_000_060,
        },
      })
    )
    renderDrawer({ channel })

    expect(await screen.findByText('No usage recorded yet')).toBeVisible()
    expect(
      screen.queryByRole('list', { name: 'Model status' })
    ).not.toBeInTheDocument()
  })

  it('shows zero for model usage when coverage is complete', async () => {
    mockDetailApi(
      detail({
        coverage: {
          complete: true,
          coverage: 'complete',
          historical_coverage: 'complete',
          live_coverage: 'complete',
          legacy_baseline_included: true,
          start_timestamp: 1_700_000_000,
          end_timestamp: 1_700_000_060,
        },
        models: [
          {
            model_name: 'gpt-4o',
            enabled: true,
            request_count: 0,
            prompt_tokens: 0,
            completion_tokens: 0,
            total_tokens: 0,
            quota: 0,
            last_used_at: 0,
          },
        ],
      })
    )
    renderDrawer({ channel })

    const overview = await screen.findByRole('region', {
      name: 'Model usage',
    })
    expect(within(overview).getAllByText('0').length).toBeGreaterThanOrEqual(4)

    const list = await screen.findByRole('list', { name: 'Model status' })
    const [modelRow] = within(list).getAllByRole('listitem')
    expect(
      within(modelRow)
        .getAllByRole('definition')
        .map((value) => value.textContent)
    ).toEqual(['0', '0', '0', '0', '-'])
  })

  it('shows the server error and retries when the usage request fails', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('usage backend down'))

    renderDrawer({ channel })

    expect(await screen.findByText('usage backend down')).toBeVisible()
    expect(screen.getByText('Failed to load channel usage')).toBeVisible()

    get.mockResolvedValue({ data: { success: true, data: usageWithModels } })
    await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))

    expect(
      await screen.findByRole('list', { name: 'Model status' })
    ).toBeVisible()
    expect(
      get.mock.calls.filter(([url]) => url === '/api/channel/7/usage')
    ).toHaveLength(2)
  })

  it('does not request usage while no channel is selected', () => {
    const get = vi.spyOn(api, 'get')
    renderDrawer({ channel: null })

    expect(get).not.toHaveBeenCalled()
    expect(
      screen.queryByRole('list', { name: 'Model status' })
    ).not.toBeInTheDocument()
  })

  it('does not request usage while the drawer is closed', () => {
    const get = vi.spyOn(api, 'get')
    renderDrawer({ channel, open: false })

    expect(get).not.toHaveBeenCalled()
  })

  it('reloads the usage when the refresh button is pressed', async () => {
    const get = mockDetailApi(usageWithModels)
    renderDrawer({ channel })

    await screen.findByRole('list', { name: 'Model status' })
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Refresh' }))

    expect(
      await screen.findByRole('list', { name: 'Model status' })
    ).toBeVisible()
    expect(
      get.mock.calls.filter(([url]) => url === '/api/channel/7/usage')
    ).toHaveLength(2)
  })

  it('settles to an en-dash numerator instead of waiting forever when no sample arrives', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel,
      concurrency: {
        entriesById: {},
        isPending: false,
        stale: false,
        refreshFailed: false,
      },
    })

    const concurrency = await screen.findByRole('region', {
      name: 'Concurrency',
    })
    const current = concurrency.querySelector('[data-concurrency-current]')
    // R60: a settled-but-missing sample shows an en-dash, never an Unavailable
    // text badge or the loading ellipsis.
    expect(current).toHaveTextContent('–')
    expect(current).not.toHaveTextContent('Unavailable')
    expect(within(concurrency).queryByText('…')).not.toBeInTheDocument()
  })

  it('shows the live concurrency sample shared with the cards', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel,
      concurrency: {
        entriesById: {
          7: {
            id: 7,
            current: 3,
            limit: 8,
            scope: 'cluster',
            sample_time: 1_700_000_000_000,
          },
        },
        isPending: false,
        stale: false,
        refreshFailed: false,
      },
    })

    const concurrency = await screen.findByRole('region', {
      name: 'Concurrency',
    })
    const current = concurrency.querySelector('[data-concurrency-current]')
    expect(current?.textContent).toContain('3')
    expect(within(concurrency).getByText('8')).toBeVisible()
    expect(within(concurrency).getByText('Cluster')).toBeVisible()
    expect(
      within(concurrency).getByText(
        formatTimestampToDate(1_700_000_000_000, 'milliseconds')
      )
    ).toBeVisible()
  })

  it('reports an unlimited channel without inventing a concurrency cap', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel,
      concurrency: {
        entriesById: {
          7: {
            id: 7,
            current: 4,
            limit: null,
            scope: 'instance',
            sample_time: 1_700_000_000_000,
          },
        },
        isPending: false,
        stale: false,
        refreshFailed: false,
      },
    })

    const concurrency = await screen.findByRole('region', {
      name: 'Concurrency',
    })
    expect(
      concurrency.querySelector('[data-concurrency-current]')?.textContent
    ).toContain('4')
    expect(within(concurrency).getByText('No limit')).toBeVisible()
    expect(within(concurrency).getByText('Instance')).toBeVisible()
  })

  it('shows a never-sampled numerator in blue-violet with the stale reason instead of a false zero', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel,
      concurrency: {
        entriesById: {
          7: {
            id: 7,
            current: null,
            limit: 8,
            scope: 'cluster',
            sample_time: 1_700_000_000_000,
          },
        },
        isPending: false,
        stale: true,
        refreshFailed: true,
      },
    })

    const concurrency = await screen.findByRole('region', {
      name: 'Concurrency',
    })
    const current = concurrency.querySelector('[data-concurrency-current]')
    // R60: the en-dash numerator keeps the known cap and the blue-violet
    // colour; the reason text stays, and no Unavailable badge or false zero
    // appears.
    expect(current).toHaveTextContent('– / 8')
    expect(current).not.toHaveTextContent('Unavailable')
    expect(
      within(concurrency).getByText(
        'Last known sample; the latest refresh failed'
      )
    ).toBeVisible()
    expect(within(concurrency).queryByText('0 / 8')).not.toBeInTheDocument()
  })

  it.each([
    { current: 5, limit: 8, label: '5 / 8', accessible: '5 / 8: Stale' },
    { current: 4, limit: null, label: '4 / ∞', accessible: '4 / ∞: Stale' },
    {
      current: null,
      limit: 8,
      label: '– / 8',
      accessible: 'Concurrency: – / 8: No live sample has been read yet',
    },
  ])(
    'an overdue $label reading keeps digits-only with an accessible name and no inline Stale',
    async ({ current, limit, label, accessible }) => {
      mockDetailApi(usageWithModels)
      renderDrawer({
        channel,
        concurrency: {
          entriesById: {
            7: {
              id: 7,
              current,
              limit,
              scope: 'cluster',
              sample_time: 1_700_000_000_000,
            },
          },
          isPending: false,
          stale: true,
          refreshFailed: false,
        },
      })

      const concurrency = await screen.findByRole('region', {
        name: 'Concurrency',
      })
      const currentCell = concurrency.querySelector(
        '[data-concurrency-current]'
      )
      const reading = within(currentCell as HTMLElement).getByLabelText(
        accessible
      )
      expect(reading).toHaveTextContent(label)
      // R60: the degraded state is blue-violet, never the old warning amber.
      expect(reading).toHaveClass('text-chart-4')
      expect(within(concurrency).queryByText('Stale')).not.toBeInTheDocument()
      expect(
        within(concurrency).queryByText('Unavailable')
      ).not.toBeInTheDocument()
      expect(
        within(concurrency).queryByText(
          'Last known sample; the latest refresh failed'
        )
      ).not.toBeInTheDocument()
    }
  )

  it('lists every channel group with the models it reaches', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        group: 'default,vip',
        models: 'gpt-4o,gpt-4o-mini',
        settings: JSON.stringify({
          group_models: { vip: ['gpt-4o-mini'] },
        }),
      },
    })

    const groups = await screen.findByRole('region', { name: 'Groups' })
    expect(within(groups).getByText('default')).toBeVisible()
    expect(within(groups).getByText('vip')).toBeVisible()

    // The unscoped group reaches both channel models; the scoped one only the
    // model it is restricted to.
    const rows = within(groups).getAllByRole('definition')
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByText('gpt-4o')).toBeVisible()
    expect(within(rows[0]).getByText('gpt-4o-mini')).toBeVisible()
    expect(within(rows[1]).queryByText('gpt-4o')).not.toBeInTheDocument()
    expect(within(rows[1]).getByText('gpt-4o-mini')).toBeVisible()
  })

  it.each([
    {
      name: 'all equal effective sets share All despite whitelist order and duplicates',
      group: 'vip,default,trial',
      groupModels: {
        vip: ['gpt-4o-mini', 'gpt-4o', 'gpt-4o-mini'],
        trial: ['gpt-4o', 'gpt-4o-mini'],
      },
      labels: [['All']],
      models: [['gpt-4o-mini', 'gpt-4o']],
    },
    {
      name: 'partly equal sets share their group names in first appearance order',
      group: 'vip,trial,default',
      groupModels: {
        trial: ['gpt-4o'],
        default: ['gpt-4o', 'gpt-4o-mini', 'gpt-4o'],
      },
      labels: [['vip', 'default'], ['trial']],
      models: [['gpt-4o-mini', 'gpt-4o'], ['gpt-4o']],
    },
    {
      name: 'distinct effective sets retain every group and a real empty result',
      group: 'default,vip,trial',
      groupModels: { vip: ['gpt-4o'], trial: ['retired-model'] },
      labels: [['default'], ['vip'], ['trial']],
      models: [['gpt-4o-mini', 'gpt-4o'], ['gpt-4o'], []],
    },
    {
      name: 'equal empty sets share All without widening to channel models',
      group: 'vip,trial',
      groupModels: { vip: ['retired-model'], trial: ['another-retired-model'] },
      labels: [['All']],
      models: [[]],
    },
    {
      name: 'single group retains its own name',
      group: 'vip',
      groupModels: {},
      labels: [['vip']],
      models: [['gpt-4o-mini', 'gpt-4o']],
    },
  ])('$name', async (fixture) => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        group: fixture.group,
        models: 'gpt-4o-mini,gpt-4o,gpt-4o-mini',
        settings: JSON.stringify({ group_models: fixture.groupModels }),
      },
    })
    const groups = await screen.findByRole('region', { name: 'Groups' })
    const labels = within(groups).getAllByRole('term')
    const lists = within(groups).getAllByRole('definition')
    expect(labels).toHaveLength(fixture.labels.length)
    for (const [index, names] of fixture.labels.entries()) {
      for (const name of names) {
        expect(
          within(labels[index]).getByText(name, { exact: true })
        ).toBeVisible()
      }
      expect(
        within(lists[index])
          .queryAllByRole('listitem')
          .map((item) => item.textContent)
      ).toEqual(fixture.models[index])
      if (!fixture.models[index].length) {
        expect(within(lists[index]).getByText('-')).toBeVisible()
      }
    }
  })

  it('buckets only public effective models for a read-only administrator and retains full long labels', async () => {
    const longGroup = '组'.repeat(255)
    const longModel = 'm'.repeat(255)
    const chineseModel = '模'.repeat(255)
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'reader',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { channel: { read: true } } },
    })
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        group: `${longGroup},vip,private`,
        models: `${longModel},${chineseModel},private-model`,
        settings: JSON.stringify({
          group_models: { private: ['private-model'] },
        }),
        channel_info: {
          ...channel.channel_info,
          is_multi_key: true,
          multi_key_size: 2,
          multi_key_models: {
            '0': [longModel, chineseModel],
            '1': ['private-model'],
          },
          multi_key_users: { '1': 8 },
        },
      },
    })
    const groups = await screen.findByRole('region', { name: 'Groups' })
    expect(within(groups).getAllByRole('definition')).toHaveLength(2)
    expect(within(groups).getByText(longGroup, { exact: true })).toBeVisible()
    expect(within(groups).getByText('vip', { exact: true })).toBeVisible()
    expect(within(groups).getByText(longModel, { exact: true })).toBeVisible()
    expect(
      within(groups).getByText(chineseModel, { exact: true })
    ).toBeVisible()
    expect(within(groups).queryByText('private-model')).not.toBeInTheDocument()
    expect(within(groups).queryByRole('button')).not.toBeInTheDocument()
  })

  it('does not list a model the restricted group cannot reach', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        group: 'vip',
        settings: JSON.stringify({
          group_models: { vip: ['gpt-4o', 'retired-model'] },
        }),
      },
    })

    const groups = await screen.findByRole('region', { name: 'Groups' })
    expect(within(groups).getByText('gpt-4o')).toBeVisible()
    expect(within(groups).queryByText('retired-model')).not.toBeInTheDocument()
    // The channel model that is not whitelisted stays hidden.
    expect(within(groups).queryByText('gpt-4o-mini')).not.toBeInTheDocument()
  })

  it('shows an empty model list instead of widening a group restricted to private keys', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        group: 'default',
        models: 'gpt-4o,gpt-4o-mini',
        // The group may only use the second model, but the channel's public key
        // serves the first one, so this group reaches nothing here.
        settings: JSON.stringify({
          group_models: { default: ['gpt-4o-mini'] },
        }),
        channel_info: {
          is_multi_key: true,
          multi_key_size: 2,
          multi_key_models: { '0': ['gpt-4o'], '1': ['gpt-4o-mini'] },
          multi_key_users: { '1': 7 },
          multi_key_polling_index: 0,
          multi_key_mode: 'random',
        },
      },
    })

    const groups = await screen.findByRole('region', { name: 'Groups' })
    expect(within(groups).getByText('default')).toBeVisible()
    const definition = within(groups).getByRole('definition')
    expect(within(definition).queryByText('gpt-4o')).not.toBeInTheDocument()
    expect(
      within(definition).queryByText('gpt-4o-mini')
    ).not.toBeInTheDocument()
    expect(within(definition).getByText('-')).toBeVisible()
  })

  it('shows the group section while the usage request is still loading', async () => {
    vi.spyOn(api, 'get').mockImplementation(
      () => new Promise(() => undefined) as never
    )
    renderDrawer({
      channel: { ...channel, group: 'vip', models: 'gpt-4o' },
    })

    const groups = screen.getByRole('region', { name: 'Groups' })
    expect(within(groups).getByText('vip')).toBeVisible()
    expect(within(groups).getByText('gpt-4o')).toBeVisible()
  })

  it('shows deleted-group warnings for missing configured groups and masks them when hidden', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: {
        ...channel,
        group: ' default, retired, vip, retired, VIP ',
      },
      configuredGroups: new Set(['default', 'vip']),
    })

    const warning = await screen.findByRole('note', {
      name: 'Group no longer exists',
    })
    expect(within(warning).getByText('retired', { exact: true })).toBeVisible()
    expect(within(warning).getByText('VIP', { exact: true })).toBeVisible()
    expect(
      within(warning).queryByText('default', { exact: true })
    ).not.toBeInTheDocument()
    expect(
      within(warning).queryByText('vip', { exact: true })
    ).not.toBeInTheDocument()

    cleanup()
    renderDrawer({
      channel: { ...channel, group: 'default,retired' },
      configuredGroups: new Set(['default']),
      sensitiveVisible: false,
    })

    const maskedWarning = await screen.findByRole('note', {
      name: 'Group no longer exists',
    })
    expect(within(maskedWarning).getByText('••••')).toBeVisible()
    expect(
      within(maskedWarning).queryByText('retired', { exact: true })
    ).not.toBeInTheDocument()
  })

  it('omits deleted-group warnings when all groups exist or the catalog is unavailable', async () => {
    mockDetailApi(usageWithModels)
    renderDrawer({
      channel: { ...channel, group: 'default,vip' },
      configuredGroups: new Set(['default', 'vip']),
    })
    await screen.findByRole('list', { name: 'Model status' })
    expect(
      screen.queryByRole('note', { name: 'Group no longer exists' })
    ).not.toBeInTheDocument()

    cleanup()
    renderDrawer({
      channel: { ...channel, group: 'default,retired' },
      configuredGroups: undefined,
    })
    await screen.findByRole('list', { name: 'Model status' })
    expect(
      screen.queryByRole('note', { name: 'Group no longer exists' })
    ).not.toBeInTheDocument()
  })
})

const unavailableChannel: Channel = {
  ...channel,
  channel_info: {
    ...channel.channel_info,
    model_unavailable: [
      {
        upstream_model: 'gpt-4o',
        key_fingerprint: 'a'.repeat(32),
        status_code: 404,
        evidence: 'error_code',
        observed_at: 1_700_000_000,
      },
    ],
  },
}

it('shows safe model observations without offering restore to a read-only administrator', async () => {
  mockDetailApi(usageWithModels, () => unavailableChannel)
  useAuthStore.getState().auth.setUser({
    id: 8,
    username: 'reader',
    role: ROLE.ADMIN,
    permissions: { admin_permissions: { channel: { read: true } } },
  })
  renderDrawer({ channel: unavailableChannel })
  const section = screen.getByRole('region', { name: 'Unavailable models' })
  expect(within(section).getByText('gpt-4o')).toBeVisible()
  expect(
    within(section).getByText(/Structured upstream model refusal.*404/)
  ).toBeVisible()
  expect(section).toHaveTextContent(formatTimestampToDate(1_700_000_000))
  expect(within(section).queryByRole('button')).not.toBeInTheDocument()
  expect(section).not.toHaveTextContent('a'.repeat(32))
})

it('confirms restoration and removes the stored observations after success', async () => {
  let restored = false
  mockDetailApi(usageWithModels, () =>
    restored ? channel : unavailableChannel
  )
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const post = vi.spyOn(api, 'post').mockImplementation(async () => {
    restored = true
    return { data: { success: true, data: true } }
  })
  renderDrawer({ channel: unavailableChannel })
  const section = screen.getByRole('region', { name: 'Unavailable models' })
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Restore model availability' })
  )
  expect(post).not.toHaveBeenCalled()
  const confirmation = screen.getByRole('alertdialog', {
    name: 'Restore model availability',
  })
  await user.click(
    within(confirmation).getByRole('button', { name: 'Restore' })
  )
  await waitFor(() => expect(section).not.toBeInTheDocument())
  expect(post).toHaveBeenCalledWith(
    '/api/channel/7/model_unavailable/restore',
    {},
    expect.any(Object)
  )
})

it('keeps observations visible when restoration fails', async () => {
  mockDetailApi(usageWithModels, () => unavailableChannel)
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  vi.spyOn(api, 'post').mockRejectedValue(new Error('restore failed'))
  renderDrawer({ channel: unavailableChannel })
  const section = screen.getByRole('region', { name: 'Unavailable models' })
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Restore model availability' })
  )
  const confirmation = screen.getByRole('alertdialog', {
    name: 'Restore model availability',
  })
  await user.click(
    within(confirmation).getByRole('button', { name: 'Restore' })
  )
  await waitFor(() =>
    expect(
      within(confirmation).getByRole('button', { name: 'Restore' })
    ).toBeEnabled()
  )
  expect(section).toHaveTextContent('gpt-4o')
})

describe('Channel fingerprint snapshots and mapping correction', () => {
  beforeEach(() => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  })

  it('shows measured scores, freshness and a detected routed mismatch', async () => {
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      undefined,
      () => [mismatchedFingerprint]
    )
    renderDrawer({ channel })

    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    const row = await within(section).findByRole('listitem', {
      name: 'gpt-4o',
    })
    expect(within(row).getByRole('heading', { name: 'gpt-4o' })).toBeVisible()
    expect(within(row).getByText('61.5%')).toBeVisible()
    // A detected reference model other than the requested one is stated with its
    // own score, so the operator sees the spoofing verdict and the number that
    // supports it in one sentence.
    expect(within(row).getByText('Detected as gpt-4.1 (92%)')).toBeVisible()
    // The exact check time lives on the title while the visible text is the
    // locale-formatted time.
    const checkedAt = within(row).getByTitle(
      formatTimestampToDate(1_700_000_000)
    )
    expect(checkedAt).toBeVisible()
    expect(checkedAt.textContent?.trim()).not.toBe('')
    expect(get).toHaveBeenCalledWith(
      '/api/channel/7/fingerprint/snapshots',
      expect.any(Object)
    )
    expect(
      within(row).getByRole('button', { name: 'Recheck gpt-4o fingerprint' })
    ).toBeVisible()
    expect(
      within(row).getByRole('button', { name: 'Set mapping' })
    ).toBeVisible()
  })

  it('previews the exact mapping and default model removal before applying it', async () => {
    let snapshots = [mismatchedFingerprint]
    const correction = {
      revision: 'mapping-revision-7',
      model_name: 'gpt-4o',
      detected_model: 'gpt-4.1',
      effective_upstream_model: 'gpt-4o',
      previous_target: null,
      overwrite_required: false,
      remove_requested: true,
      models: ['gpt-4o-mini', 'gpt-4.1'],
      model_mapping: { 'gpt-4.1': 'gpt-4o' },
    }
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      undefined,
      () => snapshots
    )
    const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
      if (url === '/api/channel/7/fingerprint/mapping/preview') {
        expect(body).toEqual({ model: 'gpt-4o', remove_requested: true })
        return { data: { success: true, data: correction } }
      }
      if (url === '/api/channel/7/fingerprint/mapping') {
        snapshots = []
        return { data: { success: true, data: correction } }
      }
      throw new Error(`unexpected POST request: ${url}`)
    })
    renderDrawer({ channel })
    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    const row = await within(section).findByRole('listitem', {
      name: 'gpt-4o',
    })
    const user = userEvent.setup()

    await user.click(within(row).getByRole('button', { name: 'Set mapping' }))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/7/fingerprint/mapping/preview',
      { model: 'gpt-4o', remove_requested: true },
      expect.any(Object)
    )
    const confirmation = await screen.findByRole('alertdialog', {
      name: 'Preview model mapping',
    })
    expect(confirmation).toHaveTextContent('gpt-4.1')
    expect(confirmation).toHaveTextContent('gpt-4o')
    expect(confirmation).toHaveTextContent('gpt-4o-mini')
    expect(
      within(confirmation).getByRole('checkbox', {
        name: 'Remove the requested model from this channel',
      })
    ).toBeChecked()
    expect(
      post.mock.calls.some(
        ([url]) => url === '/api/channel/7/fingerprint/mapping'
      )
    ).toBe(false)

    await user.click(
      within(confirmation).getByRole('button', { name: 'Apply mapping' })
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/7/fingerprint/mapping',
        {
          model: 'gpt-4o',
          revision: 'mapping-revision-7',
          remove_requested: true,
          confirm_overwrite: false,
        },
        expect.any(Object)
      )
    )
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/7/fingerprint/snapshots'
        )
      ).toHaveLength(2)
    )
    expect(
      await within(section).findByRole('button', {
        name: 'Recheck gpt-4.1 fingerprint',
      })
    ).toBeVisible()
    await waitFor(() =>
      expect(
        within(section).queryByRole('listitem', { name: 'gpt-4o' })
      ).not.toBeInTheDocument()
    )
  })

  it('requires explicit overwrite confirmation and surfaces a stale preview failure', async () => {
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      undefined,
      () => [mismatchedFingerprint]
    )
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/channel/7/fingerprint/mapping/preview') {
        return {
          data: {
            success: true,
            data: {
              revision: 'mapping-revision-old',
              model_name: 'gpt-4o',
              detected_model: 'gpt-4.1',
              effective_upstream_model: 'gpt-4o',
              previous_target: 'gpt-4o-mini',
              overwrite_required: true,
              remove_requested: true,
              models: ['gpt-4.1'],
              model_mapping: { 'gpt-4.1': 'gpt-4o' },
            },
          },
        }
      }
      if (url === '/api/channel/7/fingerprint/mapping') {
        return {
          data: {
            success: false,
            message: 'channel model fingerprint changed; recheck this model',
          },
        }
      }
      throw new Error(`unexpected POST request: ${url}`)
    })
    renderDrawer({ channel })
    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    const user = userEvent.setup()
    const mappingRow = await within(section).findByRole('listitem', {
      name: 'gpt-4o',
    })
    await user.click(
      within(mappingRow).getByRole('button', { name: 'Set mapping' })
    )
    const confirmation = await screen.findByRole('alertdialog', {
      name: 'Preview model mapping',
    })
    const overwrite = within(confirmation).getByRole('checkbox', {
      name: 'I understand this replaces the existing mapping',
    })
    const apply = within(confirmation).getByRole('button', {
      name: 'Apply mapping',
    })
    expect(confirmation).toHaveTextContent('gpt-4o-mini')
    expect(apply).toBeDisabled()
    await user.click(overwrite)
    expect(apply).toBeEnabled()
    await user.click(apply)
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/7/fingerprint/mapping',
        {
          model: 'gpt-4o',
          revision: 'mapping-revision-old',
          remove_requested: true,
          confirm_overwrite: true,
        },
        expect.any(Object)
      )
    )
    expect(
      await screen.findByText(
        'channel model fingerprint changed; recheck this model'
      )
    ).toBeVisible()
    // A refused apply is not a reason to re-read the snapshot: the previewed
    // revision is simply no longer current and the operator must reload it.
    const snapshotReads = () =>
      get.mock.calls.filter(
        ([url]) => url === '/api/channel/7/fingerprint/snapshots'
      ).length
    expect(snapshotReads()).toBe(1)
  })

  it('keeps fingerprint results visible to readers while hiding privileged recheck and mapping actions', async () => {
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'channel-reader',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { channel: { read: true } } },
    })
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      undefined,
      () => [mismatchedFingerprint]
    )
    const post = vi.spyOn(api, 'post')
    renderDrawer({ channel })

    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    const row = await within(section).findByRole('listitem', {
      name: 'gpt-4o',
    })
    expect(within(row).getByText('61.5%')).toBeVisible()
    expect(within(row).queryByRole('button')).not.toBeInTheDocument()
    expect(post).not.toHaveBeenCalled()
    expect(get).toHaveBeenCalledWith(
      '/api/channel/7/fingerprint/snapshots',
      expect.any(Object)
    )
  })

  it('shows a retryable snapshot error rather than hiding fingerprint status', async () => {
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/channel/7/fingerprint/snapshots') {
        throw new Error('fingerprint snapshots unavailable')
      }
      if (url === '/api/channel/7/usage') {
        const { coverage, ...data } = usageWithModels
        return { data: { success: true, data, coverage } }
      }
      throw new Error(`unexpected request: ${url}`)
    })
    renderDrawer({ channel })
    expect(
      await screen.findByText('fingerprint snapshots unavailable')
    ).toBeVisible()
    expect(
      screen.getByRole('region', { name: 'Model fingerprints' })
    ).toBeVisible()

    get.mockImplementation(async (url) => {
      if (url === '/api/channel/7/fingerprint/snapshots') {
        return {
          data: { success: true, data: { items: [mismatchedFingerprint] } },
        }
      }
      if (url === '/api/channel/7/usage') {
        const { coverage, ...data } = usageWithModels
        return { data: { success: true, data, coverage } }
      }
      throw new Error(`unexpected request: ${url}`)
    })
    await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('61.5%')).toBeVisible()
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/channel/7/fingerprint/snapshots'
      )
    ).toHaveLength(2)
  })

  it('lists an untested configured model and starts its first paid recheck from the drawer', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { job_id: 'job-7', model_name: 'gpt-4o-mini', status: 'queued' },
      },
    })
    const success = vi.spyOn(toast, 'success')
    mockDetailApi(
      usageWithModels,
      () => channel,
      undefined,
      () => [mismatchedFingerprint]
    )
    renderDrawer({ channel })

    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    // gpt-4o is measured; gpt-4o-mini is configured but has no snapshot yet.
    const untested = await within(section).findByRole('listitem', {
      name: 'gpt-4o-mini',
    })
    expect(within(untested).getByText('Not tested')).toBeVisible()
    expect(within(untested).queryByText('0%')).not.toBeInTheDocument()
    // No mapping correction is offered without a detected model.
    expect(
      within(untested).queryByRole('button', { name: 'Set mapping' })
    ).not.toBeInTheDocument()

    await userEvent.setup().click(
      within(untested).getByRole('button', {
        name: 'Recheck gpt-4o-mini fingerprint',
      })
    )
    expect(post).toHaveBeenCalledExactlyOnceWith(
      '/api/channel/7/fingerprint/recheck',
      { model: 'gpt-4o-mini' },
      expect.any(Object)
    )
    await waitFor(() =>
      expect(success).toHaveBeenCalledWith('Fingerprint recheck started')
    )
  })

  it('polls the accepted recheck job by GET and refreshes snapshots only after it settles', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { job_id: 'job-7', model_name: 'gpt-4o', status: 'queued' },
      },
    })
    let jobState = 'running'
    let snapshotReads = 0
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      undefined,
      () => {
        snapshotReads += 1
        // A job can become terminal just before its snapshot write commits.
        if (snapshotReads === 2) {
          return [{ ...mismatchedFingerprint, status: 'running' }]
        }
        return [
          {
            ...mismatchedFingerprint,
            requested_match_percent: snapshotReads === 1 ? 61.5 : 82,
          },
        ]
      },
      () => ({ id: 'job-7', state: jobState, model: 'gpt-4o' })
    )
    renderDrawer({ channel })
    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    const row = await within(section).findByRole('listitem', {
      name: 'gpt-4o',
    })
    const readsAfterMount = snapshotReads

    await userEvent
      .setup()
      .click(
        within(row).getByRole('button', { name: 'Recheck gpt-4o fingerprint' })
      )
    expect(post).toHaveBeenCalledExactlyOnceWith(
      '/api/channel/7/fingerprint/recheck',
      { model: 'gpt-4o' },
      expect.any(Object)
    )

    // While the run is in flight the drawer reads the job, never a second paid
    // recheck, and the snapshot list is re-read at most once by the accepted
    // mutation itself.
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/7/fingerprint/job-7'
        ).length
      ).toBeGreaterThan(0)
    )
    expect(post).toHaveBeenCalledTimes(1)
    // The accepted POST is a single write: neither the first poll nor the
    // settled job may re-read the snapshot list until the run finishes.
    expect(snapshotReads).toBe(readsAfterMount)

    jobState = 'completed'
    expect(
      await within(row).findByText('82%', {}, { timeout: 12_000 })
    ).toBeVisible()
    expect(snapshotReads).toBe(readsAfterMount + 2)
    // Still exactly one paid POST: the terminal job only triggers the read.
    expect(post).toHaveBeenCalledTimes(1)
    // The settled job must release the row, otherwise every recheck button on
    // the channel stays disabled after a single successful run.
    await waitFor(() =>
      expect(
        within(row).getByRole('button', { name: 'Recheck gpt-4o fingerprint' })
      ).toBeEnabled()
    )
    expect(
      within(section).getByRole('button', {
        name: 'Recheck gpt-4o fingerprint',
      })
    ).toBeEnabled()
  }, 20_000)

  it('stops polling a recheck job whose read fails and releases the pending row', async () => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { job_id: 'job-7', model_name: 'gpt-4o', status: 'queued' },
      },
    })
    let jobReads = 0
    const get = mockDetailApi(
      usageWithModels,
      () => channel,
      undefined,
      () => [mismatchedFingerprint]
    )
    const mockGet = get.getMockImplementation()
    if (!mockGet) throw new Error('the detail API mock is not installed')
    get.mockImplementation(async (url) => {
      if (url === '/api/channel/7/fingerprint/job-7') {
        jobReads += 1
        throw new Error('fingerprint job unavailable')
      }
      return mockGet(url)
    })
    renderDrawer({ channel })
    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    const row = await within(section).findByRole('listitem', {
      name: 'gpt-4o',
    })

    await userEvent
      .setup()
      .click(
        within(row).getByRole('button', { name: 'Recheck gpt-4o fingerprint' })
      )
    await waitFor(() => expect(jobReads).toBeGreaterThanOrEqual(1))
    // A failed read is not retried on a timer and never blocks the row forever.
    await waitFor(
      () =>
        expect(
          within(row).getByRole('button', {
            name: 'Recheck gpt-4o fingerprint',
          })
        ).toBeEnabled(),
      { timeout: 8_000 }
    )
    const readsWhenReleased = jobReads
    await new Promise((resolve) => setTimeout(resolve, 4_000))
    expect(jobReads).toBe(readsWhenReleased)
  }, 20_000)

  it('does not carry a pending recheck job into another channel', async () => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { job_id: 'job-7', model_name: 'gpt-4o', status: 'queued' },
      },
    })
    let activeChannel: Channel = channel
    const get = mockDetailApi(
      usageWithModels,
      () => activeChannel,
      undefined,
      (channelId) =>
        channelId === 7
          ? [mismatchedFingerprint]
          : [
              {
                ...mismatchedFingerprint,
                model_name: 'gpt-4o-mini',
                effective_upstream_model: 'gpt-4o-mini',
                requested_match_percent: 88,
                top_matched_model: 'gpt-4o-mini',
                top_match_percent: 88,
                is_routed_mismatch: false,
              },
            ],
      () => ({ id: 'job-7', state: 'running', model: 'gpt-4o' })
    )
    const view = renderDrawer({ channel })
    const section = await screen.findByRole('region', {
      name: 'Model fingerprints',
    })
    const row = await within(section).findByRole('listitem', {
      name: 'gpt-4o',
    })
    await userEvent.setup().click(
      within(row).getByRole('button', {
        name: 'Recheck gpt-4o fingerprint',
      })
    )
    await waitFor(() =>
      expect(
        within(section).getByRole('button', {
          name: 'Recheck gpt-4o fingerprint',
        })
      ).toBeDisabled()
    )

    activeChannel = { ...channel, id: 8, name: 'prod-openai-backup' }
    view.rerenderDrawer({ channel: activeChannel })

    // The other channel measures its own model and must not inherit the
    // in-flight run, so its recheck is available immediately.
    const otherRow = await screen.findByRole('listitem', {
      name: 'gpt-4o-mini',
    })
    expect(
      within(otherRow).getByRole('button', {
        name: 'Recheck gpt-4o-mini fingerprint',
      })
    ).toBeEnabled()
    expect(
      get.mock.calls.filter(([url]) =>
        String(url).startsWith('/api/channel/8/fingerprint/job-7')
      )
    ).toHaveLength(0)
  }, 20_000)
})
