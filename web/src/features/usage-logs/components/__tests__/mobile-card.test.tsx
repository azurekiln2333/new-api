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
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
  type VisibilityState,
} from '@tanstack/react-table'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { CacheStatsDialog } from '@/features/system-settings/general/channel-affinity/cache-stats-dialog'
import { api } from '@/lib/api'
import { formatLogQuota, formatNumber } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { usageLogSchema, type UsageLog } from '../../data/schema'
import { formatLogTokenSummary } from '../../lib/format'
import {
  MOBILE_LOG_VIEW_MODES,
  MOBILE_LOG_VIEW_STORAGE_KEY,
  readMobileLogViewMode,
  writeMobileLogViewMode,
} from '../../lib/mobile-log-view'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { UsageLogsMobileList } from '../usage-logs-mobile-card'
import { UsageLogsProvider, useUsageLogsContext } from '../usage-logs-provider'
import { UsageLogsTable } from '../usage-logs-table'

const longName = 'enterprise-production-failover-2026-without-any-short-alias'
const log = usageLogSchema.parse({
  id: 1,
  user_id: 2,
  created_at: 1788840000,
  type: 2,
  content: '',
  model_name: longName,
  username: 'production-admin',
  channel: 372,
  channel_name: longName,
  token_name: 'backend-production-token',
  group: 'enterprise-production',
  quota: 123456789,
  use_time: 1.5,
  prompt_tokens: 1200,
  completion_tokens: 800,
  other: JSON.stringify({
    cache_tokens: 300,
    cache_creation_tokens_5m: 200,
    model_ratio: 1,
  }),
})

function Fixture(props: {
  admin?: boolean
  visibility?: VisibilityState
  logs?: UsageLog[]
  loading?: boolean
  columnId?: 'prompt_tokens' | 'channel' | 'model_name'
}) {
  const columns = useCommonLogsColumns(props.admin ?? true, false)
  const context = useUsageLogsContext()
  const table = useReactTable({
    data: props.logs ?? [log],
    columns,
    getCoreRowModel: getCoreRowModel(),
    state: { columnVisibility: props.visibility ?? {} },
  })
  if (props.columnId) {
    const cell = table
      .getRowModel()
      .rows[0].getAllCells()
      .find((item) => item.column.id === props.columnId)
    if (!cell) throw new Error('The requested log column must exist')
    return flexRender(cell.column.columnDef.cell, cell.getContext())
  }
  return (
    <>
      <button type='button' onClick={() => context.setSensitiveVisible(false)}>
        Hide sensitive data
      </button>
      <UsageLogsMobileList
        table={table}
        logCategory='common'
        isLoading={props.loading}
      />
    </>
  )
}

function renderWithViewMode(
  props: Parameters<typeof Fixture>[0],
  viewMode?: (typeof MOBILE_LOG_VIEW_MODES)[keyof typeof MOBILE_LOG_VIEW_MODES]
) {
  if (viewMode) {
    window.localStorage.setItem(MOBILE_LOG_VIEW_STORAGE_KEY, viewMode)
  }
  return render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <UsageLogsProvider>
        <Fixture {...props} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
}

// The cases below describe the expanded card, which the list now renders only
// in card view. Compact-view behaviour has its own cases further down.
function renderLogs(props: Parameters<typeof Fixture>[0] = {}) {
  return renderWithViewMode(props, MOBILE_LOG_VIEW_MODES.CARD)
}

// No stored preference: the list must fall back to its compact default.
function renderCompactLogs(props: Parameters<typeof Fixture>[0] = {}) {
  return renderWithViewMode(props)
}

const tableClients: QueryClient[] = []

function AffinityLogTableFixture() {
  const context = useUsageLogsContext()
  const affinity = context.affinityTarget
  return (
    <>
      <UsageLogsTable logCategory='common' />
      <CacheStatsDialog
        open={context.affinityDialogOpen}
        onOpenChange={context.setAffinityDialogOpen}
        target={
          affinity
            ? {
                rule_name: affinity.rule_name || '',
                using_group:
                  affinity.using_group || affinity.selected_group || '',
                key_hint: affinity.key_hint || '',
                key_fp: affinity.key_fp || '',
              }
            : null
        }
      />
    </>
  )
}

async function renderLogTable(
  view: 'desktop' | 'compact' | 'card',
  records: UsageLog[] = [{ ...log, request_id: 'req-row-one' }]
) {
  if (vi.isMockFunction(window.matchMedia)) {
    vi.mocked(window.matchMedia).mockRestore()
  }
  const matchMedia = window.matchMedia.bind(window)
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches:
      query === '(max-width: 640px)'
        ? view !== 'desktop'
        : matchMedia(query).matches,
  }))
  window.localStorage.setItem(
    MOBILE_LOG_VIEW_STORAGE_KEY,
    view === 'card' ? MOBILE_LOG_VIEW_MODES.CARD : MOBILE_LOG_VIEW_MODES.COMPACT
  )
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'production-admin',
    role: 10,
  })
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    let data: unknown = { quota: 0, rpm: 0, tpm: 0 }
    if (url === '/api/log/channel_affinity_usage_cache') {
      const params = (config?.params ?? {}) as Record<string, string>
      data = { ...params, hit: 1, total: 2, window_seconds: 300 }
    }
    if (url.startsWith('/api/log?')) {
      data = {
        items: records.map((record) => ({ ...record })),
        total: records.length,
      }
    } else if (
      url === '/api/group/' ||
      url === '/api/subscription/admin/plans'
    ) {
      data = []
    }
    return { data: { success: true, data } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  tableClients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: AffinityLogTableFixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: ['/usage-logs/common'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <RouterProvider router={router} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  const row = await screen.findByRole(view === 'desktop' ? 'row' : 'group', {
    name: 'Log Details #1',
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  return { row, client }
}

beforeEach(() => {
  window.localStorage.clear()
})

afterEach(() => {
  cleanup()
  tableClients.splice(0).forEach((client) => client.clear())
  window.getSelection()?.removeAllRanges()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

it.each(['desktop', 'compact', 'card'] as const)(
  'clicking the %s row opens that log even with the details column hidden',
  async (view) => {
    const user = userEvent.setup()
    window.localStorage.setItem(
      'usage-logs:common:admin:column-visibility',
      JSON.stringify({ content: false })
    )
    await renderLogTable(view, [
      { ...log, request_id: 'req-row-one' },
      { ...log, id: 2, model_name: 'second-model', request_id: 'req-row-two' },
    ])
    const row = screen.getByRole(view === 'desktop' ? 'row' : 'group', {
      name: 'Log Details #2',
    })
    await user.click(row)
    const dialog = await screen.findByRole('dialog', { name: /^Log Details/ })
    expect(within(dialog).getByText('req-row-two')).toBeVisible()
    expect(within(dialog).queryByText('req-row-one')).not.toBeInTheDocument()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  }
)

it.each(['desktop', 'compact', 'card'] as const)(
  'Enter on the focused %s row opens details without a nested row button',
  async (view) => {
    const user = userEvent.setup()
    const { row } = await renderLogTable(view)
    expect(row).toHaveAttribute('tabindex', '0')
    expect(row).toHaveAttribute('aria-haspopup', 'dialog')
    expect(row.tagName).toBe(view === 'desktop' ? 'TR' : 'DIV')
    act(() => row.focus())
    expect(row).toHaveFocus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: /^Log Details/ })
    expect(within(dialog).getByText('req-row-one')).toBeVisible()
    await user.keyboard('{Escape}')
    await waitFor(() => {
      expect(dialog).not.toBeInTheDocument()
      expect(row).toHaveFocus()
    })
  }
)

it('the row-opened dialog follows refreshed records and closes when the row disappears', async () => {
  const user = userEvent.setup()
  const records = [{ ...log, request_id: 'req-before-refresh' }]
  const { row, client } = await renderLogTable('desktop', records)
  await user.click(row)
  const dialog = await screen.findByRole('dialog', { name: /^Log Details/ })
  expect(within(dialog).getByText('req-before-refresh')).toBeVisible()

  records[0] = { ...log, request_id: 'req-after-refresh' }
  await act(async () => {
    await client.invalidateQueries({ queryKey: ['logs'] })
  })
  expect(await within(dialog).findByText('req-after-refresh')).toBeVisible()
  expect(
    within(dialog).queryByText('req-before-refresh')
  ).not.toBeInTheDocument()

  records.splice(0)
  await act(async () => {
    await client.invalidateQueries({ queryKey: ['logs'] })
  })
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  records.push({ ...log, request_id: 'req-returned-row' })
  await act(async () => {
    await client.invalidateQueries({ queryKey: ['logs'] })
  })
  expect(
    await screen.findByRole('row', { name: 'Log Details #1' })
  ).toBeVisible()
  expect(
    screen.queryByRole('dialog', { name: /^Log Details/ })
  ).not.toBeInTheDocument()
})

it.each(['desktop', 'compact', 'card'] as const)(
  'nested actions in a %s row keep their own click and Enter behavior',
  async (view) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const { row } = await renderLogTable(view)
    if (view === 'compact') {
      const expand = within(row).getByRole('button', { expanded: false })
      await user.click(expand)
      expect(expand).toHaveAttribute('aria-expanded', 'true')
      expect(
        screen.queryByRole('dialog', { name: /^Log Details/ })
      ).not.toBeInTheDocument()
      act(() => expand.focus())
      await user.keyboard('{Enter}')
      expect(expand).toHaveAttribute('aria-expanded', 'false')
    } else {
      const model =
        view === 'card'
          ? within(row).getByRole('button', { name: `Model: ${longName}` })
          : within(row).getByTitle(`Click to copy: ${longName}`)
      await user.click(model)
      expect(copy).toHaveBeenCalledWith(longName)
      if (view === 'card') {
        const time = within(row).getByRole('button', { name: /^Time:/ })
        act(() => time.focus())
        await user.keyboard('{Enter}')
        expect(
          await screen.findByRole('dialog', { name: 'Time' })
        ).toBeVisible()
      }
    }
    expect(
      screen.queryByRole('dialog', { name: /^Log Details/ })
    ).not.toBeInTheDocument()
  }
)

it.each(['desktop', 'compact', 'card'] as const)(
  'selecting text in the %s row does not open details on the selection click',
  async (view) => {
    const { row } = await renderLogTable(view)
    const text = within(row).getByText(view === 'card' ? 'Input' : 'Consume')
    const selection = window.getSelection()
    if (!selection) throw new Error('The text-selection API must be available')
    selection.selectAllChildren(text)
    expect(selection.toString()).not.toBe('')
    fireEvent.click(text)
    expect(
      screen.queryByRole('dialog', { name: /^Log Details/ })
    ).not.toBeInTheDocument()
    selection.removeAllRanges()
    fireEvent.click(text)
    expect(
      await screen.findByRole('dialog', { name: /^Log Details/ })
    ).toBeVisible()
  }
)

it('clicking mobile field-dialog text does not bubble into log-row activation', async () => {
  const user = userEvent.setup()
  const { row } = await renderLogTable('card')
  const time = within(row).getByRole('button', { name: /^Time:/ })
  const value = time.getAttribute('aria-label')?.slice('Time: '.length)
  if (!value) throw new Error('The time action must name its full value')
  await user.click(time)
  const dialog = await screen.findByRole('dialog', { name: 'Time' })
  await user.click(within(dialog).getByText(value))
  expect(dialog).toBeVisible()
  expect(
    screen.queryByRole('dialog', { name: /^Log Details/ })
  ).not.toBeInTheDocument()
})

it('desktop model popovers keep their trigger and portaled content independent', async () => {
  const user = userEvent.setup()
  const { row } = await renderLogTable('desktop', [
    {
      ...log,
      other: JSON.stringify({
        is_model_mapped: true,
        upstream_model_name: 'mapped-model-for-this-row',
      }),
    },
  ])
  await user.click(
    within(row).getByRole('button', { name: `Model: ${longName}` })
  )
  const mapped = await screen.findByText('mapped-model-for-this-row')
  await user.click(mapped)
  expect(mapped).toBeVisible()
  expect(
    screen.queryByRole('dialog', { name: /^Log Details/ })
  ).not.toBeInTheDocument()
})

it.each(['desktop', 'compact', 'card'] as const)(
  'clicking the %s stream tooltip keeps the tooltip independent of log details',
  async (view) => {
    const user = userEvent.setup()
    const { row } = await renderLogTable(view, [
      {
        ...log,
        is_stream: true,
        other: JSON.stringify({
          stream_status: {
            status: 'upstream_closed',
            end_reason: 'upstream_closed',
            error_count: 2,
          },
        }),
      },
    ])
    const indicator = within(row)
      .getByText('Stream')
      .querySelector('[data-slot="tooltip-trigger"]')
    if (!indicator) throw new Error('The stream error must expose its tooltip')
    await user.hover(indicator)
    expect(await screen.findByText('Stream Status: Error')).toBeVisible()
    await user.click(indicator)
    expect(
      screen.queryByRole('dialog', { name: /^Log Details/ })
    ).not.toBeInTheDocument()
  }
)

it.each(['desktop', 'card'] as const)(
  'the existing %s details-preview button still opens only one log dialog',
  async (view) => {
    const user = userEvent.setup()
    const { row } = await renderLogTable(view)
    await user.click(within(row).getByTitle('Click to view full details'))
    const dialog = await screen.findByRole('dialog', { name: /^Log Details/ })
    expect(within(dialog).getByText('req-row-one')).toBeVisible()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  }
)

it('shows the processing node in compact and expanded cards without showing the submit node', async () => {
  const user = userEvent.setup()
  renderCompactLogs({
    logs: [
      {
        ...log,
        other: JSON.stringify({
          admin_info: {
            node_name: 'processor-us',
            submit_node_name: 'submit-hk',
          },
          root_info: { node_name: 'historical-node' },
        }),
      },
    ],
  })
  const compact = screen.getByRole('button', { expanded: false })
  expect(within(compact).queryByText('processor-us')).toBeNull()
  await user.click(compact)
  expect(screen.getByText(`Processing Node processor-us`)).toBeVisible()
  expect(
    screen.queryByText(/submit-hk|historical-node/)
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Hide sensitive data' }))
  expect(screen.queryByText(/processor-us/)).not.toBeInTheDocument()
})

it.each(['compact', 'card'] as const)(
  'shows an administrator a review with an unknown verdict in the %s view',
  (view) => {
    // Both mobile views read the authenticated role: sign in as an
    // administrator so the marker is rendered instead of the guest branch.
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'root',
      role: 100,
    })
    const other = JSON.stringify({
      admin_info: {
        request_plugins: [
          {
            instance: 'rp_unknown',
            plugin: 'request-filter',
            stage: 'ingress',
            review: { model: 'gpt-judge', verdict: 'custom-verdict' },
          },
        ],
      },
    })
    const records = [{ ...log, other }]
    if (view === 'card') renderLogs({ admin: true, logs: records })
    else renderCompactLogs({ admin: true, logs: records })
    // The unknown verdict is the only step outcome; the marker must not vanish.
    expect(
      screen.getByText('AI: custom-verdict', { exact: true })
    ).toBeVisible()
    expect(screen.queryByText('Processed')).not.toBeInTheDocument()
  }
)

it('shows model mismatch evidence when tapping the mobile model badge', async () => {
  const user = userEvent.setup()
  renderLogs({
    logs: [
      {
        ...log,
        other: JSON.stringify({
          response_model: {
            requested_model: longName,
            upstream_model: 'mapped-model',
            returned_model: 'unexpected-model',
          },
        }),
      },
    ],
  })
  await user.click(
    screen.getByRole('button', {
      name: `Model: ${longName}, Response model: unexpected-model`,
    })
  )
  const dialog = await screen.findByRole('dialog', { name: 'Model' })
  expect(
    within(dialog).getByText('Response model: unexpected-model')
  ).toBeVisible()
  expect(within(dialog).getByText('mapped-model')).toBeVisible()
  expect(within(dialog).getByText('unexpected-model')).toBeVisible()
})

it('hovering a desktop channel keeps the channel name and retry chain readable', async () => {
  const user = userEvent.setup()
  renderLogs({
    columnId: 'channel',
    logs: [
      {
        ...log,
        channel: 38,
        channel_name: 'CNBNew',
        other: JSON.stringify({
          admin_info: { use_channel: [118, 82, 38] },
        }),
      },
    ],
  })

  await user.hover(screen.getByText('CNBNew'))

  const channel = await screen.findByText('CNBNew #38')
  const tooltip = channel.closest('[data-slot="tooltip-content"]')
  expect(tooltip).toHaveClass('bg-popover', 'text-popover-foreground')
  expect(channel).toBeVisible()
  expect(
    within(tooltip as HTMLElement).getByText('Chain: 118 → 82 → 38')
  ).toBeVisible()
})

it.each(['desktop', 'compact', 'card'] as const)(
  'R25 uses Name then Remark then the recorded index in the %s view',
  async (view) => {
    const testCases = [
      {
        keyName: 'Selected account',
        remark: 'Do not replace Name',
        expected: 'Selected account',
      },
      { keyName: '', remark: 'Selected remark', expected: 'Selected remark' },
      { keyName: '', remark: '', expected: '3' },
      {
        keyName: ' \t ',
        remark: 'Whitespace is intentional',
        expected: ' \t ',
      },
      { keyName: '', remark: ' \t ', expected: ' \t ' },
      { expected: '3' },
    ]
    // These independent records share one real table so each precedence case
    // does not repeat router, query, filter and column-sizing initialization.
    await renderLogTable(
      view,
      testCases.map((testCase, index) => ({
        ...log,
        id: index + 1,
        other: JSON.stringify({
          admin_info: {
            is_multi_key: true,
            multi_key_index: 3,
            ...(testCase.keyName !== undefined
              ? {
                  key_entry_id: '9007199254740993',
                  key_name: testCase.keyName,
                  key_remark: testCase.remark,
                }
              : {}),
          },
        }),
      }))
    )
    const rows = screen.getAllByRole(view === 'desktop' ? 'row' : 'group', {
      name: /^Log Details #/,
    })
    expect(rows).toHaveLength(testCases.length)
    for (const [index, testCase] of testCases.entries()) {
      const row = rows[index]
      expect(row).toHaveAttribute('aria-label', `Log Details #${index + 1}`)
      const key = within(row).getByLabelText(`Key ${testCase.expected}`, {
        normalizer: (value) => value,
      })
      expect(key).toBeVisible()
      expect(key.textContent).toContain(testCase.expected)
      if (testCase.keyName !== undefined && testCase.keyName !== '') {
        expect(row).not.toHaveTextContent(testCase.remark ?? '')
      }
      // A stable ID is an attribution fence, not an alternative display label.
      expect(row).not.toHaveTextContent('9007199254740993')
    }
  }
)

it.each(['desktop', 'compact', 'card'] as const)(
  'R25 shows metadata for a single Key and keeps an unnamed single Key unchanged in %s',
  async (view) => {
    for (const metadata of [
      {
        key_name: 'Single account',
        key_remark: 'Unused single remark',
        expected: 'Single account',
      },
      {
        key_name: '',
        key_remark: 'Single fallback note',
        expected: 'Single fallback note',
      },
      { key_name: '', key_remark: '', expected: null },
    ]) {
      const { row } = await renderLogTable(view, [
        {
          ...log,
          other: JSON.stringify({
            admin_info: {
              key_entry_id: '9007199254740993',
              key_name: metadata.key_name,
              key_remark: metadata.key_remark,
            },
          }),
        },
      ])
      if (metadata.expected !== null) {
        expect(
          within(row).getByLabelText(`Key ${metadata.expected}`)
        ).toBeVisible()
      } else {
        expect(within(row).queryByLabelText(/^Key /)).not.toBeInTheDocument()
        expect(row).not.toHaveTextContent(/Key[: ]+0/)
      }
      cleanup()
    }
  }
)

it.each(['desktop', 'compact', 'card'] as const)(
  'R25 masks Key labels and full-value inspection together with channel names in %s',
  async (view) => {
    const user = userEvent.setup()
    const { row } = await renderLogTable(view, [
      {
        ...log,
        other: JSON.stringify({
          admin_info: {
            is_multi_key: true,
            multi_key_index: 3,
            key_entry_id: '9007199254740993',
            key_name: 'Private allocation name',
            key_remark: 'Private allocation note',
          },
        }),
      },
    ])
    expect(
      within(row).getByLabelText('Key Private allocation name')
    ).toBeVisible()

    await user.click(screen.getByRole('button', { name: /^Hide$/ }))

    expect(row.outerHTML).not.toMatch(/Private allocation (?:name|note)/)
    expect(within(row).queryByLabelText(/Key Private/)).not.toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    if (view === 'desktop') {
      await user.hover(within(row).getByText('#372'))
      const channel = await screen.findByText('#372', {
        selector: '[data-slot="tooltip-content"] p',
      })
      const tooltip = channel.closest('[data-slot="tooltip-content"]')
      if (!tooltip) {
        throw new Error('The hovered channel must expose its tooltip')
      }
      expect(tooltip).toBeVisible()
      expect(tooltip.outerHTML).not.toMatch(/Private allocation (?:name|note)/)
    } else if (view === 'compact') {
      await user.click(within(row).getByRole('button', { expanded: false }))
      await user.click(within(row).getByText('Full details'))
      expect(row.outerHTML).not.toMatch(/Private allocation (?:name|note)/)
      expect(
        within(row).queryByRole('button', { name: /^Channel:/ })
      ).not.toBeInTheDocument()
    } else {
      expect(
        within(row).queryByRole('button', { name: /^Channel:/ })
      ).not.toBeInTheDocument()
    }
  }
)

it.each([MOBILE_LOG_VIEW_MODES.CARD, MOBILE_LOG_VIEW_MODES.COMPACT])(
  'R25 hides injected administrator Key metadata from the ordinary %s view',
  async (viewMode) => {
    renderWithViewMode(
      {
        admin: false,
        logs: [
          {
            ...log,
            other: JSON.stringify({
              admin_info: {
                key_entry_id: '9007199254740993',
                key_name: 'Administrator-only allocation',
                key_remark: 'Administrator-only note',
                channel_affinity: {
                  rule_name: 'Administrator-only rule',
                  key_fp: 'private-fp',
                },
                is_multi_key: true,
                multi_key_index: 3,
              },
            }),
          },
        ],
      },
      viewMode
    )
    if (viewMode === MOBILE_LOG_VIEW_MODES.COMPACT) {
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { expanded: false }))
      await user.click(screen.getByText('Full details'))
    }
    expect(screen.queryByLabelText(/^Key /)).not.toBeInTheDocument()
    expect(document.body.outerHTML).not.toMatch(
      /Administrator-only|9007199254740993/
    )
    expect(
      screen.queryByRole('button', { name: /^Channel:/ })
    ).not.toBeInTheDocument()
  }
)

it.each([
  { name: 'Chinese', value: '界'.repeat(255), field: 'key_name' },
  {
    name: 'Latin words',
    value: 'long account '.repeat(20).slice(0, 255),
    field: 'key_name',
  },
  {
    name: 'unbroken Latin remark',
    value: 'X'.repeat(255),
    field: 'key_remark',
  },
])(
  'R25 keeps the complete 255-character $name value inspectable on desktop and copyable in both mobile views',
  async (testCase) => {
    const record = {
      ...log,
      other: JSON.stringify({
        admin_info: {
          is_multi_key: true,
          multi_key_index: 3,
          key_entry_id: '9007199254740993',
          key_name: '',
          key_remark: '',
          [testCase.field]: testCase.value,
          node_name: 'processor-us',
        },
        cache_tokens: 300,
        model_ratio: 1,
      }),
    }
    const user = userEvent.setup()
    const { row } = await renderLogTable('desktop', [record])
    const key = within(row).getByLabelText(`Key ${testCase.value}`, {
      normalizer: (value) => value,
    })
    const trigger = key.closest<HTMLElement>('[data-slot="tooltip-trigger"]')
    if (!trigger) {
      throw new Error('The channel must expose its existing full-value tooltip')
    }
    act(() => trigger.focus())
    expect(trigger).toHaveFocus()
    const channelText = await screen.findByText(`${longName} #372`)
    const tooltip = channelText.closest('[data-slot="tooltip-content"]')
    if (!tooltip) {
      throw new Error('The focused channel must expose its full-value tooltip')
    }
    expect(tooltip).toBeVisible()
    expect(tooltip.textContent).toContain(testCase.value)
    cleanup()

    for (const view of [
      MOBILE_LOG_VIEW_MODES.CARD,
      MOBILE_LOG_VIEW_MODES.COMPACT,
    ]) {
      const copy = vi
        .spyOn(navigator.clipboard, 'writeText')
        .mockResolvedValue()
      renderWithViewMode({ logs: [record] }, view)
      expect(
        screen.getByLabelText(`Key ${testCase.value}`, {
          normalizer: (value) => value,
        })
      ).toBeVisible()
      if (view === MOBILE_LOG_VIEW_MODES.COMPACT) {
        await user.click(screen.getByRole('button', { expanded: false }))
        await user.click(screen.getByText('Full details'))
      }
      const channel = screen.getByRole('button', { name: /^Channel:/ })
      await user.click(channel)
      const dialog = await screen.findByRole('dialog', { name: 'Channel' })
      expect(dialog.textContent).toContain(testCase.value)
      expect(dialog.textContent).toContain(`${longName} #372`)
      await user.click(
        within(dialog).getByRole('button', { name: 'Copy to clipboard' })
      )
      expect(copy).toHaveBeenCalled()
      const copied = copy.mock.calls.at(-1)?.[0]
      expect(copied).toContain(testCase.value)
      expect(copied).toContain(`${longName} #372`)
      await user.keyboard('{Escape}')
      await waitFor(() => expect(dialog).not.toBeInTheDocument())
      expect(channel).toHaveFocus()
      const card = channel.closest(
        '[data-slot="mobile-log-card"]'
      ) as HTMLElement
      expect(within(card).getByText('Input')).toBeVisible()
      expect(within(card).getByText('Output')).toBeVisible()
      expect(within(card).getByText('processor-us')).toBeVisible()
      expect(within(card).getByText('production-admin')).toBeVisible()
      expect(within(card).getByText('backend-production-token')).toBeVisible()
      expect(within(card).getByText('enterprise-production')).toBeVisible()
      expect(within(card).getByRole('button', { name: /^Time:/ })).toBeVisible()
      cleanup()
      copy.mockRestore()
    }
  }
)

it('R25 retains desktop channel copying, retry inspection and log-row details with a named Key', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  const { row } = await renderLogTable('desktop', [
    {
      ...log,
      request_id: 'r25-retained-actions',
      other: JSON.stringify({
        admin_info: {
          use_channel: [118, 82, 372],
          is_multi_key: true,
          multi_key_index: 3,
          key_entry_id: '9007199254740993',
          key_name: 'Named final attempt',
        },
      }),
    },
  ])
  expect(within(row).getByLabelText('Key Named final attempt')).toBeVisible()
  await user.click(within(row).getByTitle('Click to copy: 372'))
  expect(copy).toHaveBeenCalledWith('372')
  await user.click(within(row).getByRole('button', { name: 'Retry Chain' }))
  expect(await screen.findByText('118 → 82 → 372')).toBeVisible()
  expect(
    screen.queryByRole('dialog', { name: /^Log Details/ })
  ).not.toBeInTheDocument()
  await user.keyboard('{Escape}')
  act(() => row.focus())
  await user.keyboard('{Enter}')
  const dialog = await screen.findByRole('dialog', { name: /^Log Details/ })
  expect(within(dialog).getByText('r25-retained-actions')).toBeVisible()
})

it.each([
  {
    view: 'desktop',
    field: 'Chinese Name',
    name: '界'.repeat(255),
    remark: 'Unused note',
    label: '界'.repeat(255),
  },
  {
    view: 'desktop',
    field: 'Latin Remark',
    name: '',
    remark: 'X'.repeat(255),
    label: 'X'.repeat(255),
  },
  { view: 'desktop', field: 'index', name: '', remark: '', label: '3' },
  {
    view: 'compact',
    field: 'Chinese Name',
    name: '界'.repeat(255),
    remark: '',
    label: '界'.repeat(255),
  },
  {
    view: 'card',
    field: 'Chinese Name',
    name: '界'.repeat(255),
    remark: '',
    label: '界'.repeat(255),
  },
] as const)(
  'R47 places affinity before the recorded $field label in $view',
  async (testCase) => {
    const user = userEvent.setup()
    const affinity = {
      rule_name: 'R47 session rule',
      selected_group: 'enterprise-production',
      key_hint: 'safe-hint',
      key_fp: 'r47-fingerprint',
    }
    const { row } = await renderLogTable(testCase.view, [
      {
        ...log,
        other: JSON.stringify({
          admin_info: {
            key_entry_id: '9007199254740993',
            key_name: testCase.name,
            key_remark: testCase.remark,
            is_multi_key: true,
            multi_key_index: 3,
            channel_affinity: affinity,
            use_channel: [118, 82, 372],
          },
        }),
      },
    ])
    let display = row
    if (testCase.view === 'compact') {
      await user.click(within(row).getByRole('button', { expanded: false }))
      await user.click(within(row).getByText('Full details'))
    }
    if (testCase.view !== 'desktop') {
      await user.click(within(row).getByRole('button', { name: /^Channel:/ }))
      display = await screen.findByRole('dialog', { name: 'Channel' })
      expect(display.textContent).toContain(testCase.label)
    }
    const key = within(display).getByLabelText(`Key ${testCase.label}`)
    const icon = display.querySelector('svg.lucide-sparkles')
    const indicator = icon?.closest('button')
    if (!indicator) {
      throw new Error('The recorded affinity must expose its action')
    }
    expect(
      Boolean(
        indicator.compareDocumentPosition(key) &
        Node.DOCUMENT_POSITION_FOLLOWING
      ),
      'The affinity action must precede the Key name, including long-name and fallback labels'
    ).toBe(true)
    expect(indicator).toHaveClass('shrink-0')
    expect(indicator).not.toHaveClass('absolute')
    expect(indicator).toHaveAccessibleName('Channel Affinity')
    expect(key).toBeVisible()
    expect(within(key).getByText(testCase.label)).toHaveClass('truncate')
    expect(key).toHaveAttribute('title', testCase.label)

    await user.click(indicator)
    const stats = await screen.findByRole('dialog', {
      name: 'Channel Affinity: Upstream Cache Hit',
    })
    expect(await within(stats).findByText(affinity.rule_name)).toBeVisible()
    expect(within(stats).getByText(affinity.selected_group)).toBeVisible()
    expect(within(stats).getByText(affinity.key_fp)).toBeVisible()
    expect(api.get).toHaveBeenCalledWith(
      '/api/log/channel_affinity_usage_cache',
      {
        params: {
          rule_name: affinity.rule_name,
          using_group: affinity.selected_group,
          key_hint: affinity.key_hint,
          key_fp: affinity.key_fp,
        },
        disableDuplicate: true,
      }
    )
    expect(
      screen.queryByRole('dialog', { name: /^Log Details/ })
    ).not.toBeInTheDocument()
  }
)

it('R47 keeps affinity keyboard activation, channel copying and retry inspection independent of row details', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  const { row } = await renderLogTable('desktop', [
    {
      ...log,
      other: JSON.stringify({
        admin_info: {
          key_name: 'Named account',
          channel_affinity: {
            rule_name: 'Keyboard rule',
            using_group: 'default',
            key_fp: 'keyboard-fp',
          },
          use_channel: [118, 82, 372],
        },
      }),
    },
  ])
  const indicator = within(row).getByRole('button', {
    name: 'Channel Affinity',
  })
  act(() => indicator.focus())
  await user.keyboard('{Enter}')
  const stats = await screen.findByRole('dialog', {
    name: 'Channel Affinity: Upstream Cache Hit',
  })
  expect(await within(stats).findByText('Keyboard rule')).toBeVisible()
  expect(
    screen.queryByRole('dialog', { name: /^Log Details/ })
  ).not.toBeInTheDocument()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(stats).not.toBeInTheDocument())
  await user.click(within(row).getByTitle('Click to copy: 372'))
  expect(copy).toHaveBeenCalledWith('372')
  await user.click(within(row).getByRole('button', { name: 'Retry Chain' }))
  expect(await screen.findByText('118 → 82 → 372')).toBeVisible()
  expect(
    screen.queryByRole('dialog', { name: /^Log Details/ })
  ).not.toBeInTheDocument()
})

it.each([false, true])(
  'R47 retains a channel affinity action without inventing an unnamed single-Key label (affinity=%s)',
  (hasAffinity) => {
    renderLogs({
      columnId: 'channel',
      logs: [
        {
          ...log,
          other: JSON.stringify({
            admin_info: hasAffinity
              ? {
                  channel_affinity: {
                    rule_name: 'Single-Key rule',
                    key_fp: 'single-fp',
                  },
                }
              : {},
          }),
        },
      ],
    })
    expect(screen.queryByLabelText(/^Key /)).not.toBeInTheDocument()
    expect(document.querySelectorAll('svg.lucide-sparkles')).toHaveLength(
      hasAffinity ? 1 : 0
    )
    expect(screen.getByText('#372')).toBeVisible()
  }
)

it('opens long channel text on tap and copies the complete value', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  renderLogs()
  await user.click(
    screen.getByRole('button', { name: `Channel: ${longName} #372` })
  )
  const dialog = await screen.findByRole('dialog', { name: 'Channel' })
  expect(within(dialog).getByText(`${longName} #372`)).toHaveClass(
    '[overflow-wrap:anywhere]'
  )
  await user.click(
    within(dialog).getByRole('button', { name: 'Copy to clipboard' })
  )
  expect(copy).toHaveBeenCalledWith(`${longName} #372`)
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('button', { name: `Channel: ${longName} #372` })
  ).toHaveFocus()
})

it.each([false, true])(
  'copies the full mobile model name with the keyboard without opening details when there is no mapping or difference (response observed: %s)',
  async (observed) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    renderLogs({
      logs: [
        {
          ...log,
          other: observed
            ? JSON.stringify({
                response_model: {
                  requested_model: longName,
                  upstream_model: longName,
                  returned_model: longName,
                },
              })
            : log.other,
        },
      ],
    })
    const button = screen.getByRole('button', { name: `Model: ${longName}` })
    const modelText = within(button).getByText(longName)
    expect(modelText).toHaveClass(
      'line-clamp-2',
      'leading-5',
      '[overflow-wrap:anywhere]'
    )
    expect(modelText.closest('[data-slot="status-badge"]')).toHaveClass(
      'max-w-full',
      'min-h-6',
      'py-px'
    )
    button.focus()
    await user.keyboard('{Enter}')
    expect(copy).toHaveBeenCalledWith(longName)
    expect(
      screen.queryByRole('dialog', { name: 'Model' })
    ).not.toBeInTheDocument()
  }
)

it.each([MOBILE_LOG_VIEW_MODES.CARD, MOBILE_LOG_VIEW_MODES.COMPACT])(
  'hides sensitive names and full-text inspection in the %s view when privacy is enabled',
  async (viewMode) => {
    const user = userEvent.setup()
    renderWithViewMode({}, viewMode)
    await user.click(
      screen.getByRole('button', { name: 'Hide sensitive data' })
    )
    expect(screen.queryByText('production-admin')).not.toBeInTheDocument()
    expect(
      screen.queryByText('backend-production-token')
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /Channel:/ })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /Token:/ })
    ).not.toBeInTheDocument()
  }
)

it.each([MOBILE_LOG_VIEW_MODES.CARD, MOBILE_LOG_VIEW_MODES.COMPACT])(
  'respects hidden model and metric columns and omits admin fields in the %s self view',
  (viewMode) => {
    renderWithViewMode(
      {
        admin: false,
        visibility: {
          token_name: false,
          model_name: false,
          is_stream: false,
          prompt_tokens: false,
          use_time: false,
        },
      },
      viewMode
    )
    expect(
      screen.queryByRole('button', {
        name: /Channel:|User:|Token:|Group:|Model:/,
      })
    ).not.toBeInTheDocument()
    expect(screen.queryByText(longName)).not.toBeInTheDocument()
    expect(screen.queryByText('enterprise-production')).not.toBeInTheDocument()
    expect(screen.queryByText('production-admin')).not.toBeInTheDocument()
    expect(screen.queryByText(/t\/s/)).not.toBeInTheDocument()
    expect(screen.queryByText('Non-stream')).not.toBeInTheDocument()
    expect(screen.queryByText('Input')).not.toBeInTheDocument()
  }
)

it('keeps input, output and cache quantities readable without empty metric cells', () => {
  renderLogs()
  expect(screen.getByText('Input')).toBeVisible()
  expect(screen.getByText('Output')).toBeVisible()
  expect(screen.getByText(/300/)).toBeVisible()
  expect(screen.getByText('Cache ↑ 200')).toBeVisible()
})

it('shows the established empty state when no logs exist', () => {
  renderLogs({ logs: [] })
  expect(screen.getByText('No Logs Found')).toBeVisible()
})

it.each([false, true])(
  'keeps timing in the right column for streaming=%s',
  (streaming) => {
    renderLogs({
      logs: [
        {
          ...log,
          is_stream: streaming,
          use_time: 58,
          other: JSON.stringify({ frt: 58000 }),
        },
      ],
    })
    const row = screen
      .getByRole('button', { name: /^Time:/ })
      .closest('[data-slot="log-time-and-timing"]')
    expect(row).toHaveClass('grid', 'grid-cols-2')
    expect(
      screen.getByRole('button', { name: /^Time:/ }).parentElement
    ).toHaveClass('flex-col', 'justify-between')
    expect(
      within(row as HTMLElement)
        .getByText('Duration')
        .closest('.col-start-2')
    ).not.toBeNull()
    if (streaming) {
      expect(within(row as HTMLElement).getByText('First token')).toBeVisible()
    }
  }
)

it.each([false, true])(
  'prioritises the model badge, mode and measured throughput in cards for streaming=%s',
  (streaming) => {
    renderLogs({ logs: [{ ...log, is_stream: streaming }] })
    expect(screen.getByText('P')).toBeVisible()
    const modelButton = screen.getByRole('button', {
      name: `Model: ${longName}`,
    })
    expect(
      modelButton.querySelector('[data-slot="status-badge"]')
    ).not.toBeNull()
    const primary = modelButton.closest('[data-slot="mobile-log-primary"]')
    expect(primary).not.toBeNull()
    expect(
      within(primary as HTMLElement).getByText(
        streaming ? 'Stream' : 'Non-stream'
      )
    ).toBeVisible()
    expect(within(primary as HTMLElement).getByText('533 t/s')).toBeVisible()
    expect(within(primary as HTMLElement).queryByText('Cost')).toBeNull()
    expect(within(primary as HTMLElement).queryByText('Input')).toBeNull()
    expect(
      within(primary as HTMLElement).queryByRole('button', { name: /^Time:/ })
    ).toBeNull()
  }
)

it.each([
  { columnId: 'channel' as const, value: '-' },
  { columnId: 'model_name' as const, value: '-' },
])(
  'shows an absent $columnId in a rejected desktop log',
  ({ columnId, value }) => {
    renderLogs({
      columnId,
      logs: [{ ...log, type: 5, channel: 0, channel_name: '', model_name: '' }],
    })
    expect(screen.getByText(value)).toBeVisible()
    expect(screen.queryByText('#0')).not.toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  }
)

it.each([
  { columnId: 'channel' as const, value: '#372' },
  { columnId: 'model_name' as const, value: longName },
])(
  'preserves a recorded $columnId in a rejected desktop log',
  ({ columnId, value }) => {
    renderLogs({ columnId, logs: [{ ...log, type: 5 }] })
    expect(screen.getByText(value)).toBeVisible()
  }
)

it('shows absent routing fields in rejected mobile cards without a channel action', () => {
  renderLogs({
    logs: [{ ...log, type: 5, channel: 0, channel_name: '', model_name: '' }],
  })
  expect(screen.getByLabelText('Model: -')).toBeVisible()
  const channel = screen.getByText('Channel').parentElement
  expect(within(channel as HTMLElement).getByText('-')).toBeVisible()
  expect(screen.queryByText('#0')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /^Channel:/ })
  ).not.toBeInTheDocument()
})

it('keeps an absent model readable in an expanded rejected row', async () => {
  renderCompactLogs({
    logs: [
      {
        ...log,
        type: 5,
        channel: 0,
        channel_name: '',
        model_name: '',
        group: '',
        other: '{}',
      },
    ],
  })
  const row = screen.getByRole('button', { expanded: false })
  const model = screen.getByText('-')
  expect(model).toBeVisible()
  await userEvent.setup().click(row)
  expect(model).toBeVisible()
  expect(
    within(
      row.closest('[data-slot="mobile-log-row"]') as HTMLElement
    ).getByText('No additional details recorded')
  ).toBeVisible()
  expect(screen.queryByText('#0')).not.toBeInTheDocument()
})

it('omits unused token and throughput placeholders for async jobs', () => {
  renderLogs({
    logs: [
      {
        ...log,
        prompt_tokens: 0,
        completion_tokens: 0,
        other: JSON.stringify({ is_task: true }),
      },
    ],
  })
  expect(screen.getByText('Async')).toBeVisible()
  expect(screen.queryByText('Input')).not.toBeInTheDocument()
  const timing = screen
    .getByRole('button', { name: /^Time:/ })
    .closest('[data-slot="log-time-and-timing"]')
  expect(within(timing as HTMLElement).queryByText('—')).not.toBeInTheDocument()
})

it('labels a task whose result was returned in the response as synchronous', () => {
  renderLogs({
    logs: [
      {
        ...log,
        prompt_tokens: 0,
        completion_tokens: 0,
        other: JSON.stringify({ is_task: true, task_sync: true }),
      },
    ],
  })
  expect(screen.getByText('Sync')).toBeVisible()
  expect(screen.queryByText('Async')).not.toBeInTheDocument()
})

it('shows mapped model names in full when inspecting a mobile model badge', async () => {
  const user = userEvent.setup()
  renderLogs({
    logs: [
      {
        ...log,
        other: JSON.stringify({
          is_model_mapped: true,
          upstream_model_name:
            'provider-production-mapped-model-with-a-long-name',
        }),
      },
    ],
  })
  await user.click(screen.getByRole('button', { name: `Model: ${longName}` }))
  const dialog = await screen.findByRole('dialog', { name: 'Model' })
  expect(within(dialog).getByText('Actual Model')).toBeVisible()
  expect(
    within(dialog).getByText(
      'provider-production-mapped-model-with-a-long-name'
    )
  ).toBeVisible()
})

it('shows loading placeholders without displaying stale log fields', () => {
  renderLogs({ loading: true })
  expect(screen.getByRole('status', { name: 'Loading' })).toHaveAttribute(
    'aria-busy',
    'true'
  )
  expect(
    screen.queryByRole('button', { name: /^Model:/ })
  ).not.toBeInTheDocument()
})

it.each([false, true])(
  'keeps time, model and cost above dense row metrics for streaming=%s',
  (streaming) => {
    renderCompactLogs({ logs: [{ ...log, is_stream: streaming }] })
    const row = screen.getByRole('button', { expanded: false })
    const container = row.closest('[data-slot="mobile-log-row"]')
    expect(container).not.toBeNull()
    const primary = container?.querySelector('[data-slot="mobile-log-primary"]')
    expect(primary).not.toBeNull()
    const header = primary as HTMLElement
    // Time, status, model and cost share the first line, so every row keeps its
    // identity visible without expanding.
    expect(
      within(header).getByText(/^\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)
    ).toBeVisible()
    expect(within(header).getByText(longName)).toBeVisible()
    expect(within(header).getByText(formatLogQuota(log.quota))).toBeVisible()
    expect(row).not.toContainElement(within(header).getByText(longName))
    const mode = within(container as HTMLElement).getByText(
      streaming ? 'Stream' : 'Non-stream'
    )
    expect(mode).toBeVisible()
    expect(header).not.toContainElement(mode)
    expect(row).not.toContainElement(mode)
    // The second line keeps token, channel, token name, user and duration.
    expect(
      within(row).getByText(
        `↑${formatLogTokenSummary(1200)} ↓${formatLogTokenSummary(800)}`
      )
    ).toBeVisible()
    expect(within(row).getByText(`${longName} #372`)).toBeVisible()
    expect(within(row).getByText('backend-production-token')).toBeVisible()
    expect(within(row).getByText('production-admin')).toBeVisible()
    expect(within(row).getByText('1.5s')).toBeVisible()
    expect(within(row).queryByText('Input')).toBeNull()
    expect(within(row).queryByText(`Channel: ${longName} #372`)).toBeNull()
  }
)

it.each([
  { use_time: 0, completion_tokens: 800 },
  { use_time: 1.5, completion_tokens: 0 },
])(
  'does not invent compact throughput from missing measurements: %j',
  (metrics) => {
    renderCompactLogs({ logs: [{ ...log, ...metrics, is_stream: true }] })
    const row = screen
      .getByRole('button', { expanded: false })
      .closest('[data-slot="mobile-log-row"]')
    expect(row).not.toBeNull()
    expect(within(row as HTMLElement).getByText('Stream')).toBeVisible()
    expect(within(row as HTMLElement).queryByText(/t\/s|—/)).toBeNull()
  }
)

it.each([false, true])(
  'keeps task mode clear without fake TPS in compact rows for synchronous=%s',
  (synchronous) => {
    renderCompactLogs({
      logs: [
        {
          ...log,
          prompt_tokens: 0,
          completion_tokens: 0,
          other: JSON.stringify({ is_task: true, task_sync: synchronous }),
        },
      ],
    })
    const row = screen
      .getByRole('button', { expanded: false })
      .closest('[data-slot="mobile-log-row"]')
    expect(row).not.toBeNull()
    expect(
      within(row as HTMLElement).getByText(synchronous ? 'Sync' : 'Async')
    ).toBeVisible()
    expect(within(row as HTMLElement).queryByText(/t\/s|—/)).toBeNull()
    expect(screen.queryByText('Input')).not.toBeInTheDocument()
  }
)

it('keeps stream failure evidence outside the expand button', async () => {
  const user = userEvent.setup()
  renderCompactLogs({
    logs: [
      {
        ...log,
        is_stream: true,
        other: JSON.stringify({
          stream_status: {
            status: 'upstream_closed',
            end_reason: 'upstream_closed',
            error_count: 2,
          },
        }),
      },
    ],
  })
  const expand = screen.getByRole('button', { expanded: false })
  const row = expand.closest('[data-slot="mobile-log-row"]')
  expect(row).not.toBeNull()
  const indicator = row?.querySelector('[data-slot="tooltip-trigger"]')
  expect(indicator).not.toBeNull()
  expect(expand).not.toContainElement(indicator as HTMLElement)
  const mode = within(row as HTMLElement).getByText('Stream')
  expect(mode.parentElement).not.toHaveClass('hidden')
  await user.hover(indicator as HTMLElement)
  expect(await screen.findByText('Stream Status: Error')).toBeVisible()
  expect(screen.getByText('upstream_closed')).toBeVisible()
  expect(screen.getByText('Soft Errors: 2')).toBeVisible()
  await user.click(indicator as HTMLElement)
  expect(expand).toHaveAttribute('aria-expanded', 'false')
  // The dense row states the failure in words, so it cannot be mistaken for an
  // HTTP status field.
  expect(
    screen.queryByText('Stream Status upstream_closed')
  ).not.toBeInTheDocument()
})

it('states a stream failure in the expanded summary, not as a raw identifier', async () => {
  const user = userEvent.setup()
  renderCompactLogs({
    logs: [
      {
        ...log,
        is_stream: true,
        other: JSON.stringify({
          stream_status: {
            status: 'upstream_closed',
            end_reason: 'upstream_closed',
            error_count: 2,
          },
        }),
      },
    ],
  })
  await user.click(screen.getByRole('button', { expanded: false }))
  const summary = screen
    .getByRole('button', { expanded: true })
    .closest('[data-slot="mobile-log-row"]')
    ?.querySelector('[data-slot="mobile-log-expanded"]')
  expect(summary).not.toBeNull()
  expect(
    within(summary as HTMLElement).getByText(
      'Stream Status Error · Soft Errors 2'
    )
  ).toBeVisible()
  expect(
    within(summary as HTMLElement).queryByText('upstream_closed')
  ).toBeNull()
})

it('keeps a whole list of logs compact until one row is expanded', () => {
  renderCompactLogs({
    logs: [
      { ...log, id: 1 },
      { ...log, id: 2, model_name: 'second-model' },
      { ...log, id: 3, model_name: 'third-model' },
    ],
  })
  const expanders = screen.getAllByRole('button', { expanded: false })
  expect(expanders).toHaveLength(3)
  for (const expander of expanders) {
    expect(within(expander).queryByText('Input')).not.toBeInTheDocument()
    expect(expander.closest('[data-slot="mobile-log-expanded"]')).toBeNull()
  }
})

it('expands a dense row into a bounded missing-facts summary', async () => {
  const user = userEvent.setup()
  renderCompactLogs({
    logs: [
      {
        ...log,
        other: JSON.stringify({
          cache_tokens: 300,
          group_ratio: 1,
          admin_info: { node_name: 'processor-us' },
        }),
      },
    ],
  })
  const row = screen
    .getByRole('button', { expanded: false })
    .closest('[data-slot="mobile-log-row"]')
  expect(row).not.toBeNull()
  await user.click(screen.getByRole('button', { expanded: false }))
  const expanded = screen
    .getByRole('button', { expanded: true })
    .closest('[data-slot="mobile-log-row"]')
    ?.querySelector('[data-slot="mobile-log-expanded"]')
  expect(expanded).not.toBeNull()
  const summary = expanded as HTMLElement
  // Bounded so a long log cannot push the next row off the screen.
  expect(summary).toHaveClass('max-h-40')
  expect(summary).toHaveClass('overflow-y-auto')
  // Cache, group and node are absent from the row, so they belong here.
  // The closed full card also contains these values, but is not the summary.
  const facts = within(summary).getByRole('list')
  expect(within(facts).getByText('Cache ↓ 300')).toBeVisible()
  expect(within(facts).getByText('Group enterprise-production')).toBeVisible()
  expect(within(facts).getByText('Processing Node processor-us')).toBeVisible()
  // Facts already shown in the row must not be repeated.
  expect(within(facts).queryByText(`↑` + '1.2K' + ` ↓` + '800')).toBeNull()
  expect(within(facts).queryByText('1.5s')).toBeNull()
})

it('keeps the full card one tap away inside the expanded summary', async () => {
  const user = userEvent.setup()
  renderCompactLogs()

  screen.getByRole('button', { expanded: false }).focus()
  await user.keyboard('{Enter}')

  expect(screen.getByRole('button', { expanded: true })).toBeVisible()
  const details = screen.getByText('Full details').closest('details')
  expect(details).not.toBeNull()
  await user.click(within(details as HTMLElement).getByText('Full details'))
  const channel = screen.getByRole('button', {
    name: `Channel: ${longName} #372`,
  })
  expect(channel).toBeVisible()
  const card = channel.closest('[data-slot="mobile-log-card"]')
  expect(card).not.toBeNull()
  expect(within(card as HTMLElement).getByText('Input')).toBeVisible()
})

it('keeps large token quantities exact in the expanded summary', async () => {
  const user = userEvent.setup()
  renderCompactLogs({
    logs: [{ ...log, prompt_tokens: 318574217, completion_tokens: 0 }],
  })
  // The dense row keeps the compact summary the list is sized around.
  const row = screen.getByRole('button', { expanded: false })
  const compact = within(row).getByText(
    `↑${formatLogTokenSummary(318574217)} ↓-`
  )
  expect(compact).toBeVisible()
  await user.click(row)
  await user.click(screen.getByText('Full details'))
  const input = screen.getByText('318,574,217')
  expect(input).toBeVisible()
  const tokens = screen.getByText('Input').parentElement
  expect(tokens).toHaveClass('flex-wrap', '[overflow-wrap:anywhere]')
  expect(input).not.toHaveClass('truncate')
  expect(input).not.toHaveClass('whitespace-nowrap')
  expect(within(tokens as HTMLElement).getByText('Output')).toBeVisible()
  expect(within(tokens as HTMLElement).getByText('0')).toBeVisible()
  expect(compact).toBeVisible()
})

it('updates exact card counts across locales and fallback', async () => {
  const user = userEvent.setup()
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    fallbackLng: false,
    resources: {},
    initAsync: false,
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider
        client={
          new QueryClient({ defaultOptions: { queries: { retry: false } } })
        }
      >
        <UsageLogsProvider>
          <Fixture logs={[{ ...log, prompt_tokens: 41258 }]} />
        </UsageLogsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  await user.click(screen.getByRole('button', { expanded: false }))
  await user.click(screen.getByText('Full details'))
  for (const [language, value] of [
    ['en', '41,258'],
    ['zhCN', '41,258'],
    ['zhTW', '41,258'],
    ['fr', '41\u202f258'],
    ['ru', '41\u00a0258'],
    ['ja', '41,258'],
    ['vi', '41.258'],
    ['invalid_locale', formatNumber(41258)],
  ]) {
    await act(() => i18n.changeLanguage(language))
    const input = screen.getByText('Input')
    expect(input.textContent).toBe(`Input ${value}`)
  }
})

it('switches to card view from the toggle and remembers the choice', async () => {
  const user = userEvent.setup()
  renderCompactLogs()

  await user.click(screen.getByRole('button', { name: 'Card view' }))

  expect(
    screen.getByRole('button', { name: `Model: ${longName}` })
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { expanded: false })
  ).not.toBeInTheDocument()
  expect(window.localStorage.getItem(MOBILE_LOG_VIEW_STORAGE_KEY)).toBe(
    MOBILE_LOG_VIEW_MODES.CARD
  )

  await user.click(screen.getByRole('button', { name: 'Compact view' }))
  expect(screen.getByRole('button', { expanded: false })).toBeVisible()
  expect(window.localStorage.getItem(MOBILE_LOG_VIEW_STORAGE_KEY)).toBe(
    MOBILE_LOG_VIEW_MODES.COMPACT
  )
})

it('summarises an operation log with its content instead of token metrics', () => {
  renderCompactLogs({
    logs: [
      {
        ...log,
        type: 1,
        content: 'Top-up granted by an administrator',
        prompt_tokens: 0,
        completion_tokens: 0,
      },
    ],
  })

  expect(screen.getByText('Top-up granted by an administrator')).toBeVisible()
  expect(screen.queryByText('Input')).not.toBeInTheDocument()
  expect(screen.queryByText(/t\/s/)).not.toBeInTheDocument()
})

it('reads the stored mobile list preference and ignores unknown values', () => {
  expect(readMobileLogViewMode()).toBe(MOBILE_LOG_VIEW_MODES.COMPACT)

  writeMobileLogViewMode(MOBILE_LOG_VIEW_MODES.CARD)
  expect(readMobileLogViewMode()).toBe(MOBILE_LOG_VIEW_MODES.CARD)

  window.localStorage.setItem(MOBILE_LOG_VIEW_STORAGE_KEY, 'sideways')
  expect(readMobileLogViewMode()).toBe(MOBILE_LOG_VIEW_MODES.COMPACT)

  const throwingStorage = {
    getItem: () => {
      throw new Error('blocked')
    },
    setItem: () => {
      throw new Error('blocked')
    },
  }
  expect(readMobileLogViewMode(throwingStorage)).toBe(
    MOBILE_LOG_VIEW_MODES.COMPACT
  )
  expect(() =>
    writeMobileLogViewMode(MOBILE_LOG_VIEW_MODES.CARD, throwingStorage)
  ).not.toThrow()
})

it('keeps desktop input, output and cache counts plain without widening the token cell', () => {
  renderLogs({
    columnId: 'prompt_tokens',
    logs: [
      {
        ...log,
        prompt_tokens: 41258,
        completion_tokens: 115,
        other: JSON.stringify({ cache_tokens: 41088 }),
      },
    ],
  })
  const tokens = screen.getByText('41,258 / 115')
  expect(tokens).toBeVisible()
  expect(tokens.parentElement).toHaveClass('whitespace-nowrap')
  expect(screen.getByText('Cache↓ 41,088')).toBeVisible()
  expect(screen.queryByText(/41\.3K|41\.1K|万/)).not.toBeInTheDocument()
})
