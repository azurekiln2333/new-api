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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useEffect } from 'react'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatNumber, formatTimestampToDate, formatTokens } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { channelsQueryKeys } from '../../../lib/channel-actions'
import type {
  Channel,
  ChannelConcurrencyEntry,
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
  resources: { en: { translation: {} } },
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

function renderDrawer(props: DrawerTestProps) {
  const router = createRouter({
    routeTree: createRootRoute(),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  const tree = (next: DrawerTestProps) => (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterContextProvider router={router}>
          <ChannelsProvider>
            <TooltipProvider>
              <ChannelConcurrencyContext.Provider
                value={
                  next.concurrency ?? {
                    entriesById: {},
                    isPending: false,
                    stale: false,
                    refreshFailed: false,
                  }
                }
              >
                <ChannelConfiguredGroupsContext.Provider
                  value={next.configuredGroups}
                >
                  <DrawerHarness {...next} />
                </ChannelConfiguredGroupsContext.Provider>
              </ChannelConcurrencyContext.Provider>
            </TooltipProvider>
          </ChannelsProvider>
        </RouterContextProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  const result = render(tree(props))
  return {
    ...result,
    rerender: (next: DrawerTestProps) => result.rerender(tree(next)),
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

  it('settles to unavailable instead of waiting forever when no sample arrives', async () => {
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
    expect(within(concurrency).getByText('Unavailable')).toBeVisible()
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

  it('shows an unavailable sample and stale warning instead of a false zero', async () => {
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
    expect(within(concurrency).getByText('Unavailable')).toBeVisible()
    expect(
      within(concurrency).getByText(
        'Last known sample; the latest refresh failed'
      )
    ).toBeVisible()
    expect(within(concurrency).queryByText('0 / 8')).not.toBeInTheDocument()
  })

  it.each([
    { current: 5, limit: 8, label: '5 / 8' },
    { current: 4, limit: null, label: '4 / ∞' },
    { current: null, limit: 8, label: 'Unavailable' },
  ])(
    'an overdue $label reading keeps warning colour and an accessible name without inline Stale',
    async ({ current, limit, label }) => {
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
      const reading = within(concurrency).getByLabelText(`${label}: Stale`)
      expect(reading).toHaveTextContent(label)
      expect(reading).toHaveClass('text-warning')
      expect(reading).toHaveAttribute('title', 'Stale')
      expect(within(concurrency).queryByText('Stale')).not.toBeInTheDocument()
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
    view.rerender({ channel: activeChannel })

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
