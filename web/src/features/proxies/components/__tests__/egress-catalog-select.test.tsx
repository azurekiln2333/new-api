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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TFunction } from 'i18next'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { EgressNodePolicyFields } from '@/features/channels/components/egress-node-policy-fields'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { EgressEndpoint, EgressGroup } from '../../egress-api'
import {
  ProxySessionContext,
  type ProxySession,
} from '../../hooks/use-proxy-session'
import {
  EgressCatalogMultiSelect,
  buildEgressRefOptions,
  egressRefsToOptions,
} from '../egress-catalog-select'
import {
  type EgressConflictState,
  EgressGroupMutateDialog,
} from '../egress-group-mutate-dialog'

const endpoint = (overrides: Partial<EgressEndpoint> = {}): EgressEndpoint => ({
  id: '12',
  kind: 'cluster_node',
  source_key: 'hk-1',
  name: 'hk-1',
  group_ids: ['7'],
  enabled: true,
  online: true,
  eligible: true,
  unavailable_reason: '',
  relay_url: 'https://hk-1.example.invalid',
  exit_ip: null,
  region: 'HK',
  latency_ms: null,
  checked_at: null,
  bound_channel_count: 1,
  ...overrides,
})

const group: EgressGroup = {
  id: '7',
  name: 'Hong Kong group',
  description: '',
  enabled: true,
  revision: 3,
  endpoint_ids: ['12'],
  eligible_count: 1,
  bound_channel_count: 1,
}

function signIn(role = 100, sid = 'egress-ui-session') {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role },
    session: {
      sid,
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2100000000,
    },
  })
}

const clients: QueryClient[] = []
beforeEach(() => {
  signIn()
})
afterEach(() => {
  cleanup()
  for (const client of clients.splice(0)) client.clear()
  vi.restoreAllMocks()
})

function mockGet(handlers: Record<string, unknown>) {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const path = String(url)
    for (const [key, value] of Object.entries(handlers)) {
      if (path.includes(key)) {
        return { data: { success: true, data: value } }
      }
    }
    throw new Error(`Unexpected GET ${path}`)
  })
}

function client(): QueryClient {
  const value = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(value)
  return value
}

test('a fresh channel can pick the directory candidates from an empty selection', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  const t = ((key: string) => key) as unknown as TFunction
  const options = buildEgressRefOptions([group], [endpoint()], t, 'en')
  render(
    <EgressCatalogMultiSelect
      id='refs'
      ariaLabel='Egress nodes or region groups'
      options={options}
      selected={[]}
      onChange={onChange}
      placeholder='Select egress nodes or groups'
      emptyText='No egress nodes or groups available'
    />
  )
  await user.click(screen.getByRole('combobox'))
  const offered = [...document.querySelectorAll('[role="option"]')].map(
    (item) => item.textContent
  )
  expect(offered.join(' ')).toContain('Hong Kong group')
  expect(offered.join(' ')).toContain('hk-1')
  await user.click(
    [...document.querySelectorAll('[role="option"]')].find((item) =>
      item.textContent?.includes('hk-1')
    ) as HTMLElement
  )
  expect(onChange).toHaveBeenCalledWith(['member:12'])
})

test('an existing selection still offers the rest of the directory and unknown refs remain removable', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  const t = ((key: string) => key) as unknown as TFunction
  const options = buildEgressRefOptions([group], [endpoint()], t, 'en')
  render(
    <EgressCatalogMultiSelect
      id='refs'
      ariaLabel='Egress nodes or region groups'
      options={options}
      selected={['member:99']}
      onChange={onChange}
      placeholder='Select egress nodes or groups'
      emptyText='No egress nodes or groups available'
    />
  )
  await user.click(screen.getByRole('combobox'))
  const names = [...document.querySelectorAll('[role="option"]')].map(
    (item) => item.textContent
  )
  expect(names.join(' ')).toContain('Hong Kong group')
  expect(names.join(' ')).toContain('hk-1')
  expect(names.join(' ')).toContain('member:99 (Reference not found)')
  await user.click(
    [...document.querySelectorAll('[role="option"]')].find((item) =>
      item.textContent?.includes('Hong Kong group')
    ) as HTMLElement
  )
  expect(onChange).toHaveBeenCalledWith(['member:99', 'group:7'])
})

test('a missing directory lets the user start from unknown refs and keep what they pick', () => {
  const t = ((key: string) => key) as unknown as TFunction
  const options = egressRefsToOptions(['member:99'], [], t)
  expect(options).toEqual([
    {
      value: 'member:99',
      label: 'member:99 (Reference not found)',
      hint: 'Egress option',
    },
  ])
})

test('channel policy fields start empty with every directory candidate and show offline reasons', async () => {
  const user = userEvent.setup()
  mockGet({
    '/api/proxy/egress/endpoints': {
      items: [
        endpoint(),
        endpoint({
          id: '13',
          source_key: 'us-1',
          name: 'us-1',
          eligible: false,
          online: false,
          unavailable_reason: 'stale',
        }),
      ],
      total: 2,
      page: 1,
      page_size: 100,
    },
    '/api/proxy/egress/groups': {
      items: [group],
      total: 1,
      page: 1,
      page_size: 100,
    },
  })
  const onRefsChange = vi.fn()
  function Harness() {
    const [mode, setMode] = useState<'direct' | 'include' | 'exclude'>('direct')
    const [refs, setRefs] = useState<string[]>([])
    return (
      <EgressNodePolicyFields
        idPrefix='channel-new'
        modeValue={mode}
        refsValue={refs}
        onModeChange={setMode}
        onRefsChange={(next) => {
          onRefsChange(next)
          setRefs(next)
        }}
        onTouched={() => undefined}
      />
    )
  }
  render(
    <QueryClientProvider client={client()}>
      <Harness />
    </QueryClientProvider>
  )
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Egress node policy' })
    ).toBeVisible()
  )
  const modeTrigger = screen.getByRole('combobox', {
    name: 'Egress node policy',
  })
  await user.click(modeTrigger)
  const modeOptions = [...document.querySelectorAll('[role="option"]')]
  expect(modeOptions.map((item) => item.textContent).join(' ')).toContain(
    'Avoid selected nodes or groups'
  )
  await user.click(
    modeOptions.find((item) =>
      item.textContent?.includes('Avoid selected nodes or groups')
    ) as HTMLElement
  )
  const input = screen.getByRole('combobox', {
    name: 'Egress nodes or region groups',
  })
  await waitFor(() => expect(input).toBeVisible())
  await user.click(input)
  await waitFor(() => {
    const names = [...document.querySelectorAll('[role="option"]')].map(
      (item) => item.textContent
    )
    expect(names.join(' ')).toContain('Hong Kong group')
    expect(names.join(' ')).toContain('hk-1')
    expect(names.join(' ')).toContain('us-1')
    expect(names.join(' ')).toContain('Offline')
  })
})

function sessionStub(overrides: Partial<ProxySession> = {}): ProxySession {
  return {
    queryKey: ['managed-proxies', 'stub'],
    beginRequest: () => ({
      signal: new AbortController().signal,
      finish: () => undefined,
    }),
    isCurrent: () => true,
    authorize: async () => ({
      proof: 'proof-token',
      request: {
        signal: new AbortController().signal,
        finish: () => undefined,
      },
    }),
    cancelVerification: () => undefined,
    ...overrides,
  }
}

test('a 409 keeps the draft, waits for the reload, and retries with the freshly loaded revision', async () => {
  const user = userEvent.setup()
  const onSaved = vi.fn()
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
    const payload = body as { expected_revision?: number }
    if (payload.expected_revision === 3) {
      throw {
        response: {
          status: 409,
          data: { success: false, message: 'revision conflict' },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { ...group, revision: 4, name: 'Renamed group' },
      },
    }
  })
  const latest = { ...group, revision: 4, eligible_count: 0 }
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  let conflictCalls = 0
  // Same controlled flow as EgressManagement: the parent supplies the conflict
  // state and the accepted revision, and clears its conflict when accepted.
  function Harness() {
    const [conflict, setConflict] = useState<EgressConflictState>({
      status: 'idle',
    })
    const [accepted, setAccepted] = useState<number | undefined>(undefined)
    const [groups, setGroups] = useState<EgressGroup[]>([group])
    return (
      <QueryClientProvider client={client}>
        <ProxySessionContext.Provider value={sessionStub()}>
          <EgressGroupMutateDialog
            group={group}
            groups={groups}
            expectedRevision={accepted}
            conflict={conflict}
            onExpectedRevisionChange={(revision) => {
              setAccepted(revision)
              setConflict({ status: 'idle' })
            }}
            endpoints={[endpoint()]}
            onClose={vi.fn()}
            onSaved={onSaved}
            onConflict={async () => {
              conflictCalls += 1
              setGroups([latest])
              const outcome = { status: 'ready' as const, seq: 1 }
              setConflict(outcome)
              return outcome
            }}
          />
        </ProxySessionContext.Provider>
      </QueryClientProvider>
    )
  }
  render(<Harness />)
  const nameInput = screen.getByLabelText('Name')
  await user.clear(nameInput)
  await user.type(nameInput, 'Renamed group')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      expect.stringContaining('/api/proxy/egress/groups/7'),
      expect.objectContaining({ expected_revision: 3, name: 'Renamed group' }),
      expect.anything()
    )
  )
  await waitFor(() => expect(conflictCalls).toBe(1))
  // A newer revision was refreshed: the old revision stays locked until the
  // admin explicitly accepts it, and the draft is kept.
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  )
  expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe(
    'Renamed group'
  )
  const retry = await screen.findByRole('button', {
    name: /Use the latest revision 4 and retry/,
  })
  await user.click(retry)
  expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe(
    'Renamed group'
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(onSaved).toHaveBeenCalled())
  expect(put).toHaveBeenLastCalledWith(
    expect.stringContaining('/api/proxy/egress/groups/7'),
    expect.objectContaining({ expected_revision: 4, name: 'Renamed group' }),
    expect.anything()
  )
})

test('an unchanged refreshed revision rejects the input without locking the draft', async () => {
  const user = userEvent.setup()
  const onSaved = vi.fn()
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
    const payload = body as { expected_revision?: number; enabled?: boolean }
    if (payload.enabled === false) {
      throw {
        response: {
          status: 409,
          data: { success: false, message: 'group has bound channels' },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { ...group, revision: 4, name: 'Fixed group' },
      },
    }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  function Harness() {
    // Same-revision rejection: the reload still reports revision 3.
    const [conflict, setConflict] = useState<EgressConflictState>({
      status: 'idle',
    })
    return (
      <QueryClientProvider client={client}>
        <ProxySessionContext.Provider value={sessionStub()}>
          <EgressGroupMutateDialog
            group={group}
            groups={[group]}
            conflict={conflict}
            endpoints={[endpoint()]}
            onClose={vi.fn()}
            onSaved={onSaved}
            onConflict={async () => {
              const outcome = {
                status: 'rejected' as const,
                seq: 1,
                revision: 3,
              }
              setConflict(outcome)
              return outcome
            }}
          />
        </ProxySessionContext.Provider>
      </QueryClientProvider>
    )
  }
  render(<Harness />)
  await user.click(screen.getByRole('switch', { name: 'Enabled' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByText(
    'This revision is still the latest. Correct the input and save again.'
  )
  // Same-revision business rejection: the draft is kept and Save is enabled
  // again so the admin can correct the input and retry.
  expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  expect(
    screen.queryByRole('button', { name: /Use the latest revision/ })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('switch', { name: 'Enabled' }))
  await user.clear(screen.getByLabelText('Name'))
  await user.type(screen.getByLabelText('Name'), 'Fixed group')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(onSaved).toHaveBeenCalled())
  expect(put).toHaveBeenLastCalledWith(
    expect.stringContaining('/api/proxy/egress/groups/7'),
    expect.objectContaining({ expected_revision: 3, name: 'Fixed group' }),
    expect.anything()
  )
})

test('the directory is searchable by entity name, keeps raw IDs, and keeps same-name refs distinct', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  const t = ((key: string) => key) as unknown as TFunction
  const duplicate: EgressEndpoint = endpoint({
    id: '13',
    source_key: 'hk-2',
    name: 'hk-1',
  })
  const options = buildEgressRefOptions(
    [group],
    [endpoint(), duplicate],
    t,
    'en'
  )
  render(
    <EgressCatalogMultiSelect
      id='refs'
      ariaLabel='Egress nodes or region groups'
      options={options}
      selected={[]}
      onChange={onChange}
      placeholder='Select egress nodes or groups'
      emptyText='No egress nodes or groups available'
    />
  )
  const input = screen.getByRole('combobox')
  await user.click(input)
  await user.type(input, 'Hong Kong')
  const match = await waitFor(() => {
    const offered = [...document.querySelectorAll('[role="option"]')]
    expect(offered.length).toBe(1)
    return offered[0] as HTMLElement
  })
  expect(match.textContent).toContain('Hong Kong group')
  await user.click(match)
  expect(onChange).toHaveBeenCalledWith(['group:7'])

  // Same display name ("hk-1") for two different IDs: both stay visible, and
  // picking each commits its own raw ID rather than the name.
  onChange.mockClear()
  await user.type(input, 'hk-1')
  const sameName = await waitFor(() => {
    const offered = [...document.querySelectorAll('[role="option"]')]
    expect(offered.length).toBe(2)
    return offered
  })
  expect(sameName.map((item) => item.textContent).join(' ')).toContain('hk-1')
  await user.click(sameName[0] as HTMLElement)
  expect(onChange).toHaveBeenCalledWith(['member:12'])
  onChange.mockClear()
  await user.clear(input)
  await user.type(input, 'hk-1')
  const again = await waitFor(() => {
    const offered = [...document.querySelectorAll('[role="option"]')]
    expect(offered.length).toBe(2)
    return offered
  })
  await user.click(again[1] as HTMLElement)
  expect(onChange).toHaveBeenCalledWith(['member:13'])
})

test('the real EgressManagement parent waits for the reload on 409 and discards stale outcomes', async () => {
  const user = userEvent.setup()
  const latest = { ...group, revision: 4, eligible_count: 0 }
  let serverGroups = [group]
  let groupFetches = 0
  let groupFetchGate: Promise<void> | null = null
  let releaseGroupFetch = (): void => {}
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const path = String(url)
    if (path.includes('/api/proxy/egress/groups')) {
      groupFetches += 1
      const gate = groupFetchGate
      if (gate) await gate
      return {
        data: {
          success: true,
          data: {
            items: serverGroups,
            total: serverGroups.length,
            page: 1,
            page_size: 100,
          },
        },
      }
    }
    if (path.includes('/api/proxy/egress/endpoints')) {
      return {
        data: {
          success: true,
          data: {
            items: [endpoint()],
            total: 1,
            page: 1,
            page_size: 100,
          },
        },
      }
    }
    throw new Error(`Unexpected GET ${path}`)
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
    const payload = body as { expected_revision?: number }
    if (payload.expected_revision === 3) {
      throw {
        response: {
          status: 409,
          data: { success: false, message: 'revision conflict' },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { ...group, revision: 5, name: 'Renamed group' },
      },
    }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const { EgressManagement } = await import('../egress-panels')
  render(
    <QueryClientProvider client={client}>
      <ProxySessionContext.Provider value={sessionStub()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  await screen.findByRole('button', {
    name: 'Edit group Hong Kong group',
  })
  await user.click(
    screen.getByRole('button', { name: 'Edit group Hong Kong group' })
  )
  const nameInput = await screen.findByLabelText('Name')
  await user.clear(nameInput)
  await user.type(nameInput, 'Renamed group')
  // Hold the group reload that the 409 triggers with an explicit gate.
  let release = (): void => {}
  groupFetchGate = new Promise<void>((resolve) => {
    release = resolve
  })
  releaseGroupFetch = release
  const fetchesBeforeReload = groupFetches
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      expect.stringContaining('/api/proxy/egress/groups/7'),
      expect.objectContaining({ expected_revision: 3, name: 'Renamed group' }),
      expect.anything()
    )
  )
  await waitFor(() => expect(groupFetches).toBeGreaterThan(fetchesBeforeReload))
  // While the reload is in flight the dialog shows it and keeps Save locked;
  // Cancel stays available and a second submit is not sent.
  expect(
    await screen.findByText('Reloading the latest revision...')
  ).toBeVisible()
  const save = screen.getByRole('button', { name: /^(Save|Saving\.\.\.)$/ })
  expect(save).toBeDisabled()
  expect(
    screen.queryByRole('button', { name: /Use the latest revision/ })
  ).not.toBeInTheDocument()
  await user.click(save)
  expect(put).toHaveBeenCalledTimes(1)
  // Close the dialog before the reload returns, then release the old reload.
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByLabelText('Name')).not.toBeInTheDocument()
  serverGroups = [latest]
  groupFetchGate = null
  releaseGroupFetch()
  // The abandoned reload must not reopen a conflict later.
  await waitFor(() => expect(groupFetches).toBeGreaterThan(fetchesBeforeReload))
  await user.click(
    screen.getByRole('button', { name: 'Edit group Hong Kong group' })
  )
  expect(await screen.findByLabelText('Name')).toHaveValue('Hong Kong group')
  expect(
    screen.queryByRole('button', { name: /Use the latest revision/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText('Reloading the latest revision...')
  ).not.toBeInTheDocument()
  // Normal save uses the freshly loaded revision (4) directly, without conflict.
  await user.clear(screen.getByLabelText('Name'))
  await user.type(screen.getByLabelText('Name'), 'Renamed group')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenLastCalledWith(
      expect.stringContaining('/api/proxy/egress/groups/7'),
      expect.objectContaining({ expected_revision: 4, name: 'Renamed group' }),
      expect.anything()
    )
  )
})

test('a controlled delete keeps the refreshed binding count after accepting a new revision', async () => {
  const user = userEvent.setup()
  const onDeleted = vi.fn()
  const removedRevisions: number[] = []
  const del = vi.spyOn(api, 'delete').mockImplementation(async (url) => {
    const revision = Number(
      String(url).match(/expected_revision=(\d+)/)?.[1] ?? 0
    )
    if (revision === 3) {
      throw {
        response: {
          status: 409,
          data: { success: false, message: 'revision conflict' },
        },
      }
    }
    removedRevisions.push(revision)
    return { data: { success: true, data: { deleted: true } } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const { DeleteEgressGroupDialog } = await import('../egress-delete-dialog')
  // The opened group is unbound (revision 3).
  const opened: EgressGroup = { ...group, bound_channel_count: 0 }
  // The refreshed version (revision 4) is unbound as well, so deletion would
  // be allowed if the refreshed binding count were kept.
  const refreshed: EgressGroup = {
    ...group,
    revision: 4,
    bound_channel_count: 0,
  }
  function Harness() {
    const [conflict, setConflict] = useState<EgressConflictState>({
      status: 'idle',
    })
    const [rev, setRev] = useState<number | undefined>(undefined)
    const [conflicted, setConflicted] = useState(false)
    return (
      <QueryClientProvider client={client}>
        <ProxySessionContext.Provider value={sessionStub()}>
          <DeleteEgressGroupDialog
            group={opened}
            groups={[refreshed]}
            expectedRevision={rev}
            onExpectedRevisionChange={(next) => {
              setRev(next)
              setConflict({ status: 'idle' })
            }}
            conflict={conflict}
            onConflict={async () => {
              const outcome = { status: 'ready' as const, seq: 1 }
              setConflict(outcome)
              setConflicted(true)
              return outcome
            }}
            onClose={vi.fn()}
            onDeleted={onDeleted}
          />
          <output data-testid='conflicted'>{String(conflicted)}</output>
        </ProxySessionContext.Provider>
      </QueryClientProvider>
    )
  }
  render(<Harness />)
  await user.click(screen.getByRole('button', { name: 'Delete' }))
  await waitFor(() =>
    expect(screen.getByTestId('conflicted')).toHaveTextContent('true')
  )
  // Before accepting, the old revision is locked.
  const retry = await screen.findByRole('button', {
    name: /Use the latest revision 4 and retry/,
  })
  expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled()
  // The refreshed version became bound while the dialog was open. Accepting
  // the newer revision carries the refreshed binding count, so the delete
  // action is still blocked even though the parent conflict is idle again.
  refreshed.bound_channel_count = 1
  await user.click(retry)
  await waitFor(() =>
    expect(screen.getByText(/This group is used by 1 channels/)).toBeVisible()
  )
  expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Delete' }))
  expect(del).toHaveBeenCalledTimes(1)
  expect(removedRevisions).toEqual([])
  expect(onDeleted).not.toHaveBeenCalled()
})
