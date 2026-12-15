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
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { usageLogSchema, type UsageLog } from '../../data/schema'
import {
  MOBILE_LOG_VIEW_MODES,
  MOBILE_LOG_VIEW_STORAGE_KEY,
} from '../../lib/mobile-log-view'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { UsageLogsMobileList } from '../usage-logs-mobile-card'
import { UsageLogsProvider } from '../usage-logs-provider'
import { UsageLogsTable } from '../usage-logs-table'

const log = usageLogSchema.parse({
  id: 1,
  user_id: 2,
  created_at: 1788840000,
  type: 2,
  content: '',
  model_name: 'gpt-4o-mini',
  username: 'production-admin',
  channel: 7,
  channel_name: 'primary',
  group: 'default',
  quota: 100,
  use_time: 1,
  prompt_tokens: 10,
  completion_tokens: 5,
  ip: '203.0.113.9',
  other: '{}',
})

function ColumnFixture(props: {
  admin: boolean
  visibility?: VisibilityState
  records?: UsageLog[]
}) {
  const columns = useCommonLogsColumns(props.admin, false)
  const table = useReactTable({
    data: props.records ?? [log],
    columns,
    getCoreRowModel: getCoreRowModel(),
    state: { columnVisibility: props.visibility ?? {} },
  })
  return (
    <table>
      <tbody>
        {table.getRowModel().rows.map((row) => (
          <tr key={row.id}>
            {row.getAllCells().map((cell) => (
              <td key={cell.id}>
                {flexRender(cell.column.columnDef.cell, cell.getContext())}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function renderColumn(props: Parameters<typeof ColumnFixture>[0]) {
  return render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <UsageLogsProvider>
        <ColumnFixture {...props} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
}

function renderMobileCard(props: {
  view: 'card' | 'compact'
  admin?: boolean
  records?: UsageLog[]
}) {
  window.localStorage.setItem(
    MOBILE_LOG_VIEW_STORAGE_KEY,
    props.view === 'card'
      ? MOBILE_LOG_VIEW_MODES.CARD
      : MOBILE_LOG_VIEW_MODES.COMPACT
  )
  function Fixture() {
    const columns = useCommonLogsColumns(props.admin ?? true, false)
    const table = useReactTable({
      data: props.records ?? [log],
      columns,
      getCoreRowModel: getCoreRowModel(),
    })
    return <UsageLogsMobileList table={table} logCategory='common' />
  }
  return render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <UsageLogsProvider>
        <Fixture />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
}

const clients: QueryClient[] = []

async function renderLogTable(records: UsageLog[] = [log]) {
  const matchMedia = window.matchMedia.bind(window)
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query === '(max-width: 640px)' ? false : matchMedia(query).matches,
  }))
  vi.spyOn(window, 'matchMedia').mockImplementation(() => ({
    ...matchMedia(''),
    matches: false,
  }))
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { quota: 0, rpm: 0, tpm: 0 }
    if (url.startsWith('/api/log?')) {
      data = { items: records, total: records.length, page: 1, page_size: 20 }
    } else if (url === '/api/group/') {
      data = []
    }
    return { data: { success: true, data } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: () => <UsageLogsTable logCategory='common' />,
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
  return screen.findByRole('row', { name: 'Log Details #1' })
}

beforeEach(() => {
  window.localStorage.clear()
  useAuthStore.getState().auth.setUser({ id: 2, username: 'root', role: 100 })
})

afterEach(() => {
  cleanup()
  for (const client of clients.splice(0)) client.clear()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

describe('D7 IP in the general usage log list', () => {
  it('shows the recorded IP in the desktop table', async () => {
    const row = await renderLogTable()
    expect(within(row).getByText('203.0.113.9')).toBeVisible()
  })

  it('shows an empty placeholder instead of a fabricated IP', async () => {
    await renderLogTable([{ ...log, ip: '' }])
    const row = screen.getByRole('row', { name: 'Log Details #1' })
    const ipColumn = screen.getByRole('columnheader', { name: /^IP$/ })
    const cellIndex = [...(ipColumn.parentElement?.children ?? [])].indexOf(
      ipColumn
    )
    expect(within(row).getAllByRole('cell')[cellIndex]).toHaveTextContent('—')
    expect(within(row).queryByText('203.0.113.9')).not.toBeInTheDocument()
  })

  it('shows the IP in the 375px card view', () => {
    renderMobileCard({ view: 'card' })
    const field = screen.getByText('IP').parentElement
    expect(within(field as HTMLElement).getByText('203.0.113.9')).toBeVisible()
  })

  it('shows the IP in the compact row summary without expanding it', () => {
    renderMobileCard({ view: 'compact' })
    expect(screen.getByText('203.0.113.9')).toBeVisible()
  })

  it('shows an empty placeholder in the compact row instead of a fabricated IP', () => {
    renderMobileCard({ view: 'compact', records: [{ ...log, ip: '' }] })
    expect(screen.getByText('Not recorded')).toBeVisible()
  })

  it('states that no IP was recorded in the card view', () => {
    renderMobileCard({ view: 'card', records: [{ ...log, ip: '' }] })
    const field = screen.getByText('IP').parentElement
    expect(within(field as HTMLElement).getByText('Not recorded')).toBeVisible()
  })

  it('keeps the IP column first-class without replacing the details entry', async () => {
    const row = await renderLogTable()
    expect(within(row).getByText('203.0.113.9')).toBeVisible()
    expect(within(row).getByTitle('Click to view full details')).toBeVisible()
  })
})

describe('R67 model review markers', () => {
  const reviewedLog = (verdict: string, failure?: string) => ({
    ...log,
    other: JSON.stringify({
      admin_info: {
        request_plugins: [
          {
            instance: 'rp_review',
            plugin: 'request-filter',
            stage: 'ingress',
            action: failure ? 'reject' : 'continue',
            review: { model: 'review-model', verdict, failure },
          },
        ],
      },
    }),
  })

  it.each([
    ['allowed', undefined, 'Passed'],
    ['violates', undefined, 'Flagged'],
    ['', 'invalid_verdict', 'Review failed'],
  ] as const)(
    'marks an administrator review result as %s',
    async (verdict, failure, label) => {
      const row = await renderLogTable([reviewedLog(verdict, failure)])
      expect(within(row).getByText('Model reviewed', { exact: true })).toBeVisible()
      expect(within(row).getByText(label, { exact: true })).toBeVisible()
    }
  )

  it('keeps failed open reviews marked in details but excludes them from the flagged status', async () => {
    const openFailure = reviewedLog('', 'timeout')
    openFailure.other = JSON.stringify({
      admin_info: {
        request_plugins: [
          {
            instance: 'rp_review',
            plugin: 'request-filter',
            stage: 'ingress',
            action: 'continue',
            review: { model: 'review-model', failure: 'timeout' },
          },
        ],
      },
    })
    const row = await renderLogTable([openFailure])
    expect(within(row).getByText('Model reviewed', { exact: true })).toBeVisible()
    expect(within(row).getByText('Review failed', { exact: true })).toBeVisible()
  })

  it('never exposes a review marker or model to an ordinary user', async () => {
    useAuthStore.getState().auth.setUser({ id: 3, username: 'user', role: 1 })
    const row = await renderLogTable([reviewedLog('violates')])
    expect(within(row).queryByText('Model reviewed')).not.toBeInTheDocument()
    expect(within(row).queryByText('Flagged')).not.toBeInTheDocument()
    expect(within(row).queryByText('review-model')).not.toBeInTheDocument()
  })

  it.each(['card', 'compact'] as const)(
    'shows the administrator review outcome in the mobile %s list',
    (view) => {
      renderMobileCard({ view, records: [reviewedLog('violates')] })
      expect(screen.getByText('Model reviewed', { exact: true })).toBeVisible()
      expect(screen.getByText('Flagged', { exact: true })).toBeVisible()
    }
  )
})

describe('D9 observe hit markers', () => {
  const observeRecord = JSON.stringify({
    // An observe hit has no public effect, so the public record stays empty;
    // only the admin projection carries the step and its retained findings.
    admin_info: {
      request_plugins: [
        {
          instance: 'rp_filter',
          name: 'Keyword filter',
          plugin: 'request-filter',
          stage: 'ingress',
          action: 'continue',
          hit_action: 'observe',
          findings: [
            { rule: 'keywords', category: 'forbidden-term', count: 2 },
          ],
          duration_ms: 3,
        },
      ],
    },
  })

  it.each(['desktop', 'card', 'compact'] as const)(
    'marks an administrator %s row as a suspect hit without hiding the log',
    async (view) => {
      const record = { ...log, other: observeRecord }
      if (view === 'desktop') {
        const row = await renderLogTable([record])
        expect(within(row).getByText('Suspect hit')).toBeVisible()
        expect(within(row).getByText('203.0.113.9')).toBeVisible()
        expect(within(row).getByText('gpt-4o-mini')).toBeVisible()
        return
      }
      renderMobileCard({
        view: view === 'card' ? 'card' : 'compact',
        records: [record],
      })
      // Both mobile modes show the marker and recorded IP before expanding.
      expect(screen.getByText('Suspect hit')).toBeVisible()
      expect(screen.getByText('203.0.113.9')).toBeVisible()
      if (view === 'compact') {
        expect(screen.getByRole('button', { expanded: false })).toBeVisible()
      }
    }
  )

  it('never shows the suspect marker to a non-administrator', () => {
    useAuthStore.getState().auth.setUser({ id: 3, username: 'user', role: 1 })
    const result = renderColumn({
      admin: false,
      records: [{ ...log, other: observeRecord }],
    })
    expect(screen.queryByText('Suspect hit')).not.toBeInTheDocument()
    expect(screen.queryByText('Request processing')).not.toBeInTheDocument()
    expect(result.container.textContent).not.toMatch(
      /forbidden-term|keywords|hit_action|rp_filter/
    )
  })

  it.each(['card', 'compact'] as const)(
    'never shows the suspect marker to a non-administrator in the %s view',
    (view) => {
      // The compact row and the card both read the authenticated role, so this
      // is the same privacy boundary the server enforces by omitting admin_info.
      useAuthStore.getState().auth.setUser({ id: 3, username: 'user', role: 1 })
      renderMobileCard({
        view,
        admin: false,
        records: [{ ...log, other: observeRecord }],
      })

      expect(screen.queryByText('Suspect hit')).not.toBeInTheDocument()
      for (const privateValue of [
        'forbidden-term',
        'keywords',
        'hit_action',
        'rp_filter',
      ]) {
        expect(screen.queryByText(privateValue)).not.toBeInTheDocument()
      }
    }
  )

  it('does not mark an ordinary record without an observe hit', () => {
    renderColumn({ admin: true })
    expect(screen.queryByText('Suspect hit')).not.toBeInTheDocument()
  })

  it('does not derive an observe hit from the public request processing record', () => {
    renderColumn({
      admin: true,
      records: [
        {
          ...log,
          other: JSON.stringify({
            request_plugins: [
              {
                plugin: 'request-filter',
                stage: 'ingress',
                hit_action: 'observe',
              },
            ],
          }),
        },
      ],
    })

    expect(screen.queryByText('Suspect hit')).not.toBeInTheDocument()
    expect(screen.queryByText('Processed')).not.toBeInTheDocument()
  })

  it('keeps matched words out of the collapsed administrator list', () => {
    renderColumn({ admin: true, records: [{ ...log, other: observeRecord }] })
    // The collapsed list keeps private rule evidence in the admin details,
    // rather than rendering the matched word beside the suspect-hit badge.
    expect(screen.queryByText('forbidden-term')).not.toBeInTheDocument()
  })
})
