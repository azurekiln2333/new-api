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
import { expect, test } from 'vitest'

import {
  proxyDisplayTitle,
  proxyEndpointLabel,
} from '../../lib/proxy-display'
import {
  proxyRegionLabel,
  sortProxies,
  visibleProxies,
  type ProxySortKey,
} from '../../lib/proxy-list'
import type { ProxyView } from '../../types'

function makeProxy(overrides: Partial<ProxyView>): ProxyView {
  return {
    id: 1,
    name: 'proxy',
    protocol: 'http',
    host: 'proxy.invalid',
    port: 8080,
    status: 'active',
    expires_at: 0,
    expiry_warn_days: 7,
    expiring_soon: false,
    fallback_mode: 'none',
    backup_proxy_id: null,
    node_id: null,
    bound_account_count: 0,
    username_configured: false,
    password_configured: false,
    credentials_masked: {},
    selectable: true,
    availability: 'ready',
    sync_status: '',
    last_latency_ms: null,
    last_exit_ip: '',
    last_country: '',
    last_country_code: '',
    last_region: '',
    last_city: '',
    last_checked_at: 0,
    last_probe_status: '',
    created_time: 1,
    updated_time: 1,
    ...overrides,
  }
}

test('engine listeners are hidden from the proxies tab while user proxies stay', () => {
  const items = [
    makeProxy({ id: 1, name: 'Primary' }),
    makeProxy({ id: 2, name: 'mihomo-node-11', node_id: 11 }),
  ]
  expect(visibleProxies(items).map((item) => item.name)).toEqual(['Primary'])
})

test('proxies sort by natural name, latency and bound accounts', () => {
  const items = [
    makeProxy({ id: 1, name: 'Proxy 10', last_latency_ms: 90 }),
    makeProxy({ id: 2, name: 'proxy 2', last_latency_ms: null }),
    makeProxy({
      id: 3,
      name: 'Proxy 3',
      last_latency_ms: 40,
      bound_account_count: 3,
    }),
    makeProxy({ id: 4, name: 'Proxy 4', last_latency_ms: 40 }),
  ]
  const order = (key: ProxySortKey) =>
    sortProxies(items, key).map((item) => item.id)
  expect(order('name')).toEqual([2, 3, 4, 1])
  expect(order('latency')).toEqual([3, 4, 1, 2])
  expect(order('bound_accounts')).toEqual([3, 2, 4, 1])
})

test('probe detail helpers show exit region and stored endpoint', () => {
  const proxy = makeProxy({
    node_id: 11,
    host: '127.0.0.1',
    port: 17890,
    last_country: 'Japan',
    last_city: 'Tokyo',
  })
  expect(proxyRegionLabel(proxy)).toBe('Japan · Tokyo')
  expect(proxyEndpointLabel(proxy)).toBe('127.0.0.1:17890')
  expect(proxyDisplayTitle(proxy)).toBe('Engine listener #11')
  expect(proxyDisplayTitle(proxy, 'Hong Kong 01')).toBe('Hong Kong 01')
  expect(proxyDisplayTitle(makeProxy({ name: 'Primary' }), 'ignored')).toBe(
    'Primary'
  )
})
