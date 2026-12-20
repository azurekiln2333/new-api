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
  updateEgressGroup,
} from '../../egress-api'
import {
  buildEgressRefOptions,
  egressRefsToOptions,
  egressUnavailableReasonLabel,
  useEgressCatalogKey,
} from '../egress-catalog-select'
import { EgressEndpointsPanel } from '../egress-panels'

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

test('proof actions match the fixed management contract', () => {
  expect(EGRESS_PROOF_ACTIONS).toEqual({
    createGroup: 'egress_group_create',
    updateGroup: 'egress_group_update',
    deleteGroup: 'egress_group_delete',
    testEndpoint: 'egress_endpoint_test',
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

test('a reserved managed-engine endpoint kind uses the neutral node label', () => {
  const t = ((key: string) => key) as unknown as TFunction
  expect(t('Managed engine node')).not.toMatch(/mihomo/i)
  render(
    <EgressEndpointsPanel
      endpoints={[
        { ...endpoint, id: '21', kind: 'mihomo_node', name: 'engine-21' },
      ]}
      isPending={false}
      isError={false}
      loaded
      onRetry={() => undefined}
    />
  )
  try {
    expect(screen.getByText('Managed engine node')).toBeVisible()
    expect(screen.queryByText('Mihomo node')).not.toBeInTheDocument()
  } finally {
    cleanup()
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

  test('POST /groups sends the create proof contract', async () => {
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
        'proof-create',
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
      {
        signal,
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'proof-create' },
      }
    )
  })

  test('PUT /groups/:id sends body fields plus expected_revision', async () => {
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
        'proof-update',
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
      {
        signal,
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'proof-update' },
      }
    )
  })

  test('DELETE /groups/:id sends expected_revision as a query and requires deleted=true', async () => {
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
    await updateEgressGroup('7', 3, {}, 'proof-update', signal)
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/egress/groups/7',
      { expected_revision: 3 },
      {
        signal,
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'proof-update' },
      }
    )
    await testEgressEndpoint('12', 'proof-test', signal)
    expect(post).toHaveBeenCalledWith(
      '/api/proxy/egress/endpoints/12/test',
      undefined,
      {
        signal,
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'proof-test' },
      }
    )
  })

  test('POST /endpoints/:id/test sends an empty body and returns probe fields', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          eligible: true,
          latency_ms: 23,
          checked_at: 1700000000,
          unavailable_reason: '',
        },
      },
    })
    const signal = new AbortController().signal
    await expect(
      testEgressEndpoint('12', 'proof-test', signal)
    ).resolves.toEqual({
      eligible: true,
      latency_ms: 23,
      checked_at: 1700000000,
      unavailable_reason: '',
    })
    expect(post).toHaveBeenCalledWith(
      '/api/proxy/egress/endpoints/12/test',
      undefined,
      {
        signal,
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'proof-test' },
      }
    )
  })
})
