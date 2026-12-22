import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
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
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TFunction } from 'i18next'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  EGRESS_PROOF_ACTIONS,
  EgressIdError,
  type EgressEndpoint,
  type EgressGroup,
  createEgressGroup,
  deleteEgressGroup,
  getEgressEndpoints,
  getEgressGroups,
  proofIds,
  testEgressEndpoint,
  updateEgressEndpointDomain,
  updateEgressGroup,
} from '../../egress-api'
import {
  ProxySessionContext,
  type ProxySession,
} from '../../hooks/use-proxy-session'
import {
  clusterEndpointDomain,
  clusterNodeStatusLabel,
  validateClusterDomain,
} from '../../lib/proxy-display'
import {
  buildEgressRefOptions,
  egressRefsToOptions,
  egressUnavailableReasonLabel,
  useEgressCatalogKey,
} from '../egress-catalog-select'
import { EgressEndpointsPanel } from '../egress-endpoints'
import { EgressManagement } from '../egress-panels'

const endpoint: EgressEndpoint = {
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
}

const panelSession: ProxySession = {
  queryKey: ['managed-proxies', 'stub'],
  beginRequest: () => ({
    signal: new AbortController().signal,
    finish: () => undefined,
  }),
  isCurrent: () => true,
  authorize: vi.fn(),
  cancelVerification: () => undefined,
}

const group: EgressGroup = {
  id: '7',
  name: 'Hong Kong',
  description: '',
  enabled: true,
  revision: 3,
  endpoint_ids: ['12'],
  eligible_count: 1,
  bound_channel_count: 1,
}

test('proof context IDs are exact positive safe integers only', () => {
  expect(proofIds([])).toEqual([])
  expect(proofIds(['12', '9007199254740991'])).toEqual([12, 9007199254740991])
  for (const bad of [
    '0',
    '01',
    ' 12',
    '-1',
    'abc',
    '9007199254740992',
    '99999999999999999',
  ]) {
    expect(() => proofIds([bad])).toThrow(EgressIdError)
  }
  expect(() => proofIds(['1', '9007199254740992'])).toThrow(EgressIdError)
  expect(new EgressIdError('9007199254740992').message).toBe(
    'Egress ID exceeds the safe integer range'
  )
})

test('EGRESS_PROOF_ACTIONS keeps only the delete contract', () => {
  expect(EGRESS_PROOF_ACTIONS).toEqual({
    deleteGroup: 'egress_group_delete',
  })
})

test('catalog options describe groups and cluster nodes only', () => {
  const t = ((key: string) => key) as unknown as TFunction
  const options = buildEgressRefOptions(
    [group],
    [endpoint, { ...endpoint, id: '13', kind: 'proxy', name: 'external' }],
    t,
    'en'
  )
  expect(options).toEqual([
    {
      value: 'group:7',
      label: 'Hong Kong',
      hint: 'Region group · {{eligible}} / {{total}} nodes available · {{count}} channels bound',
    },
    { value: 'member:12', label: 'hk-1', hint: 'HK · Online' },
  ])
})

test('ineligible nodes show their offline reason and disabled groups show disabled', () => {
  const t = ((key: string) => key) as unknown as TFunction
  const options = buildEgressRefOptions(
    [{ ...group, enabled: false }],
    [
      {
        ...endpoint,
        eligible: false,
        online: false,
        unavailable_reason: 'stale',
      },
      {
        ...endpoint,
        id: '15',
        eligible: false,
        online: true,
        unavailable_reason: 'unhealthy',
      },
      {
        ...endpoint,
        id: '16',
        eligible: false,
        online: false,
        unavailable_reason: 'missing_relay_url',
      },
    ],
    t,
    'en'
  )
  expect(options[0]?.hint).toContain('Disabled')
  expect(options[1]?.hint).toBe('Offline · HK')
  expect(options[2]?.hint).toBe('Probe failed · HK')
  expect(options[3]?.hint).toBe('No relay address · HK')
  expect(egressUnavailableReasonLabel('unknown', t)).toBe('Unknown state')
})

test('saved refs absent from the directory stay visible and removable', () => {
  const t = ((key: string) => key) as unknown as TFunction
  const directory = buildEgressRefOptions([group], [endpoint], t, 'en')
  const options = egressRefsToOptions(
    ['group:7', 'member:12', 'member:99', 'bogus', ' member:12'],
    directory,
    t
  )
  expect(options.map((option) => option.value)).toEqual([
    'group:7',
    'member:12',
    'member:99',
    'bogus',
    ' member:12',
  ])
  expect(options[2]?.label).toBe('member:99 (Reference not found)')
  expect(options[3]?.label).toBe('bogus (Unknown reference)')
  expect(options[4]?.label).toBe(' member:12 (Unknown reference)')
})

test('cluster relay domains accept a host and a host with port while still rejecting schemes and paths', () => {
  for (const value of [
    'hk-1.example.invalid',
    'EXAMPLE.com',
    'a.b-c.d',
    'hk-1.example.invalid:8443',
  ]) {
    expect(validateClusterDomain(value)).toEqual({ ok: true, domain: value })
  }
  for (const value of [
    'https://hk-1.example.invalid',
    'hk-1.example.invalid/path',
    'hk-1.example.invalid:0',
    'hk-1.example.invalid:70000',
    'hk-1.example.invalid:',
    ':8443',
    'hk-1.example.invalid:8443:1',
    '.example.invalid',
    'example.invalid.',
    'a..b',
    '*.example.invalid',
    'https://hk-1.example.invalid/path',
  ]) {
    expect(validateClusterDomain(value).ok).toBe(false)
  }
  // Clearing the domain is a valid edit: it removes the relay address.
  expect(validateClusterDomain('')).toEqual({ ok: true, domain: '' })
  expect(validateClusterDomain('   ')).toEqual({ ok: true, domain: '' })
  expect(validateClusterDomain('  hk-1.example.invalid  ')).toEqual({
    ok: true,
    domain: 'hk-1.example.invalid',
  })
  expect(validateClusterDomain('https://example.invalid').error).toBe(
    'Enter a domain without a protocol or path'
  )
  expect(validateClusterDomain('a..b').error).toBe('Invalid domain')
})

test('cluster endpoint domain draft comes from the relay host name', () => {
  // A published port is part of the domain: dropping it would silently
  // rewrite https://hk-1.example.invalid:8443 on the next save.
  expect(
    clusterEndpointDomain({ relay_url: 'https://hk-1.example.invalid:8443/x' })
  ).toBe('hk-1.example.invalid:8443')
  expect(clusterEndpointDomain({ relay_url: 'https://hk-1.example.invalid' })).toBe(
    'hk-1.example.invalid'
  )
  expect(clusterEndpointDomain({ relay_url: '' })).toBe('')
  expect(clusterEndpointDomain({ relay_url: 'not a url' })).toBe('')
})

test('cluster node statuses use the five stable deployment states', () => {
  expect(
    (['ready', 'pending', 'failed', 'disabled', 'unavailable'] as const).map(
      clusterNodeStatusLabel
    )
  ).toEqual(['Ready', 'Pending', 'Failed', 'Disabled', 'Unavailable'])
})

test('a reserved managed-engine endpoint kind uses the neutral node label', () => {
  render(
    <ProxySessionContext.Provider value={panelSession}>
      <EgressEndpointsPanel
        endpoints={[
          { ...endpoint, id: '21', kind: 'mihomo_node', name: 'engine-21' },
        ]}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
      />
    </ProxySessionContext.Provider>
  )
  try {
    expect(screen.getByText('Managed engine node')).toBeVisible()
    expect(screen.queryByText('Mihomo node')).not.toBeInTheDocument()
  } finally {
    cleanup()
  }
})

test('the node table edits a domain in place, saves on Enter and clears it', async () => {
  const user = userEvent.setup()
  const signal = new AbortController().signal
  const session: ProxySession = {
    queryKey: ['managed-proxies', 'stub'],
    beginRequest: () => ({ signal, finish: () => undefined }),
    isCurrent: () => true,
    authorize: vi.fn(),
    cancelVerification: () => undefined,
  }
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  const onDomainSaved = vi.fn()
  render(
    <ProxySessionContext.Provider value={session}>
      <EgressEndpointsPanel
        endpoints={[endpoint]}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
        onDomainSaved={onDomainSaved}
      />
    </ProxySessionContext.Provider>
  )
  try {
    await user.click(
      screen.getByRole('button', { name: 'Edit domain hk-1' })
    )
    const input = screen.getByLabelText('Domain')
    expect(input).toHaveValue('hk-1.example.invalid')
    await user.clear(input)
    await user.type(input, 'hk-2.example.invalid:8443{Enter}')
    await waitFor(() =>
      expect(onDomainSaved).toHaveBeenCalledWith(
        expect.objectContaining({ id: '12' }),
        'hk-2.example.invalid:8443',
        'inline'
      )
    )
    // Saving a domain is a session-scoped action: no step-up proof is asked.
    expect(session.authorize).not.toHaveBeenCalled()
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/egress/endpoints/12/domain',
      { domain: 'hk-2.example.invalid:8443' },
      expect.objectContaining({ signal, singleUseAuthorization: false })
    )
    expect(put.mock.calls[0]?.[2]).not.toHaveProperty('headers')

    // Clearing the domain submits an empty value instead of a validation error.
    await user.click(
      screen.getByRole('button', { name: 'Edit domain hk-1' })
    )
    await user.clear(screen.getByLabelText('Domain'))
    await user.keyboard('{Enter}')
    await waitFor(() =>
      expect(put).toHaveBeenLastCalledWith(
        '/api/proxy/egress/endpoints/12/domain',
        { domain: '' },
        expect.objectContaining({ signal })
      )
    )
  } finally {
    cleanup()
    vi.restoreAllMocks()
  }
})

test('an empty domain shows the set-domain action instead of an input', () => {
  render(
    <ProxySessionContext.Provider value={panelSession}>
      <EgressEndpointsPanel
        endpoints={[{ ...endpoint, relay_url: '' }]}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
      />
    </ProxySessionContext.Provider>
  )
  try {
    expect(
      screen.getByRole('button', { name: 'Set domain' })
    ).toBeVisible()
    expect(screen.queryByLabelText('Domain')).not.toBeInTheDocument()
  } finally {
    cleanup()
  }
})

test('Esc keeps the stored domain when a draft is cancelled', async () => {
  const user = userEvent.setup()
  const signal = new AbortController().signal
  const session: ProxySession = {
    queryKey: ['managed-proxies', 'stub'],
    beginRequest: () => ({ signal, finish: () => undefined }),
    isCurrent: () => true,
    authorize: vi.fn(),
    cancelVerification: () => undefined,
  }
  const put = vi.spyOn(api, 'put')
  render(
    <ProxySessionContext.Provider value={session}>
      <EgressEndpointsPanel
        endpoints={[endpoint]}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
      />
    </ProxySessionContext.Provider>
  )
  try {
    await user.click(
      screen.getByRole('button', { name: 'Edit domain hk-1' })
    )
    const input = screen.getByLabelText('Domain')
    await user.clear(input)
    await user.type(input, 'discarded.example.invalid{Escape}')
    expect(screen.queryByLabelText('Domain')).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Edit domain hk-1' })
    ).toHaveTextContent('hk-1.example.invalid')
    expect(put).not.toHaveBeenCalled()
  } finally {
    cleanup()
    vi.restoreAllMocks()
  }
})

test('a failed endpoint test reports the specific probe reason instead of a generic outcome', async () => {
  const originalAuth = useAuthStore.getState().auth
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role: 100 },
    session: {
      sid: 'sid-test',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2100000000,
    },
  })
  const user = userEvent.setup()
  const signal = new AbortController().signal
  const session: ProxySession = {
    queryKey: ['managed-proxies', 'stub'],
    beginRequest: () => ({ signal, finish: () => undefined }),
    isCurrent: () => true,
    authorize: vi.fn(),
    cancelVerification: () => undefined,
  }
  const get = vi.spyOn(api, 'get')
  get.mockImplementation(async (url: string) => {
    if (url.includes('/endpoints')) {
      return {
        data: {
          success: true,
          data: { items: [endpoint], total: 1, page: 1, page_size: 100 },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { items: [], total: 0, page: 1, page_size: 100 },
      },
    }
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        eligible: false,
        latency_ms: null,
        checked_at: 1700000000,
        unavailable_reason: 'timeout',
        probe_state: 'failed',
        failure_reason: 'timeout',
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ProxySessionContext.Provider value={session}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  try {
    await user.click(await screen.findByRole('button', { name: /Test hk-1/ }))
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        'Test failed: Timed out'
      )
    )
    expect(session.authorize).not.toHaveBeenCalled()
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/egress/endpoints/12/test',
      undefined,
      expect.objectContaining({ singleUseAuthorization: false })
    )
  } finally {
    cleanup()
    client.clear()
    vi.restoreAllMocks()
    useAuthStore.setState({ auth: originalAuth })
  }
})

describe('catalog cache key', () => {
  const original = useAuthStore.getState().auth
  function signIn(role: number, sid: string | null) {
    useAuthStore.getState().auth.setBundle({
      access_token: 'synthetic-browser-access',
      token_type: 'Bearer',
      access_expires_at: 2100000000,
      user: { id: 1, username: 'root', role },
      session: {
        sid: sid ?? '',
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
  beforeEach(() => {
    useAuthStore.setState({ auth: original })
  })

  test('is derived only for a root browser session', async () => {
    signIn(100, 'sid-1')
    const { result } = renderHook(() => useEgressCatalogKey())
    await waitFor(() =>
      expect(result.current).toEqual(['egress', '1:100:sid-1'])
    )
    signIn(10, 'sid-1')
    await waitFor(() => expect(result.current).toBeNull())
    signIn(100, null)
    await waitFor(() => expect(result.current).toBeNull())
  })
})

describe('egress wire contract', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  test('GET routes, query fields and envelope data match the fixed contract', async () => {
    const get = vi.spyOn(api, 'get')
    get
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: {
            items: [endpoint],
            total: 1,
            page: 2,
            page_size: 100,
          },
        },
      })
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: {
            items: [group],
            total: 1,
            page: 1,
            page_size: 100,
          },
        },
      })
    const signal = new AbortController().signal
    await expect(
      getEgressEndpoints(
        {
          p: 2,
          page_size: 100,
          kind: 'cluster_node',
          group_id: '7',
          keyword: 'hk',
        },
        signal
      )
    ).resolves.toEqual({
      items: [endpoint],
      total: 1,
      page: 2,
      page_size: 100,
    })
    expect(get).toHaveBeenNthCalledWith(1, '/api/proxy/egress/endpoints', {
      params: {
        p: 2,
        page_size: 100,
        kind: 'cluster_node',
        group_id: '7',
        keyword: 'hk',
      },
      signal,
      disableDuplicate: true,
    })
    await expect(
      getEgressGroups({ p: 1, page_size: 100 }, signal)
    ).resolves.toEqual({ items: [group], total: 1, page: 1, page_size: 100 })
    expect(get).toHaveBeenNthCalledWith(2, '/api/proxy/egress/groups', {
      params: { p: 1, page_size: 100 },
      signal,
      disableDuplicate: true,
    })
  })

  test('POST /groups sends the create body with the browser session only', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: group },
    })
    const signal = new AbortController().signal
    await expect(
      createEgressGroup(
        {
          name: 'Hong Kong',
          description: 'HK nodes',
          enabled: true,
          endpoint_ids: ['12'],
        },
        '',
        signal
      )
    ).resolves.toEqual(group)
    expect(post).toHaveBeenCalledWith(
      '/api/proxy/egress/groups',
      {
        name: 'Hong Kong',
        description: 'HK nodes',
        enabled: true,
        endpoint_ids: ['12'],
      },
      { signal, singleUseAuthorization: false }
    )
    expect(post.mock.calls[0]?.[2]).not.toHaveProperty('headers')
  })

  test('PUT /groups/:id sends body fields plus expected_revision without a proof', async () => {
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { ...group, revision: 4 } },
    })
    const signal = new AbortController().signal
    await expect(
      updateEgressGroup(
        '7',
        3,
        {
          name: 'Hong Kong',
          description: 'HK nodes',
          enabled: false,
          endpoint_ids: ['12'],
        },
        '',
        signal
      )
    ).resolves.toEqual({ ...group, revision: 4 })
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/egress/groups/7',
      {
        name: 'Hong Kong',
        description: 'HK nodes',
        enabled: false,
        endpoint_ids: ['12'],
        expected_revision: 3,
      },
      { signal, singleUseAuthorization: false }
    )
  })

  test('PUT /endpoints/:id/domain sends only the domain and accepts an empty success envelope', async () => {
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true },
    })
    const signal = new AbortController().signal
    await expect(
      updateEgressEndpointDomain('12', 'hk-1.example.invalid', undefined, signal)
    ).resolves.toBeUndefined()
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/egress/endpoints/12/domain',
      { domain: 'hk-1.example.invalid' },
      { signal, singleUseAuthorization: false }
    )
    vi.mocked(api.put).mockResolvedValueOnce({
      data: { success: false, message: 'invalid domain' },
    })
    await expect(
      updateEgressEndpointDomain('12', 'bad', undefined, signal)
    ).rejects.toThrow('invalid domain')
  })

  test('DELETE /groups/:id keeps its single-use proof and requires deleted=true', async () => {
    const del = vi.spyOn(api, 'delete')
    del
      .mockResolvedValueOnce({
        data: { success: true, data: { deleted: true } },
      })
      .mockResolvedValueOnce({
        data: { success: true, data: { deleted: false } },
      })
    const signal = new AbortController().signal
    await expect(
      deleteEgressGroup('7', 3, 'proof-delete', signal)
    ).resolves.toBeUndefined()
    expect(del).toHaveBeenNthCalledWith(
      1,
      '/api/proxy/egress/groups/7?expected_revision=3',
      {
        signal,
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'proof-delete' },
      }
    )
    await expect(
      deleteEgressGroup('7', 3, 'proof-delete', signal)
    ).rejects.toThrow()
  })

  test('a partial update omits untouched fields so the server keeps them', async () => {
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: group },
    })
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          eligible: false,
          latency_ms: null,
          checked_at: null,
          unavailable_reason: 'disabled',
        },
      },
    })
    const signal = new AbortController().signal
    await updateEgressGroup('7', 3, {}, '', signal)
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/egress/groups/7',
      { expected_revision: 3 },
      { signal, singleUseAuthorization: false }
    )
    await testEgressEndpoint('12', undefined, signal)
    expect(post).toHaveBeenCalledWith(
      '/api/proxy/egress/endpoints/12/test',
      undefined,
      { signal, singleUseAuthorization: false }
    )
  })

  test('POST /endpoints/:id/test sends an empty body and returns probe fields', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          eligible: false,
          latency_ms: 23,
          checked_at: 1700000000,
          unavailable_reason: 'http_status',
          probe_state: 'failed',
          failure_reason: 'http_status',
          failure_detail: '502',
          observed_by: 'hk-1',
        },
      },
    })
    const signal = new AbortController().signal
    await expect(testEgressEndpoint('12', undefined, signal)).resolves.toEqual({
      eligible: false,
      latency_ms: 23,
      checked_at: 1700000000,
      unavailable_reason: 'http_status',
      probe_state: 'failed',
      failure_reason: 'http_status',
      failure_detail: '502',
      observed_by: 'hk-1',
    })
    expect(post).toHaveBeenCalledWith(
      '/api/proxy/egress/endpoints/12/test',
      undefined,
      { signal, singleUseAuthorization: false }
    )
  })
})
