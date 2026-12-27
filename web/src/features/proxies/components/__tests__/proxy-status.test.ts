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

import { proxyStatus } from '../../lib/proxy-availability'
import { proxyDisplayTitle, proxyEndpointLabel } from '../../lib/proxy-display'
import { exitLocation, probeText, proxyProbe } from '../../lib/proxy-probe'
import { compareNames } from '../../lib/subscription-nodes'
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

test('only a test that connected tells the latency and the country', () => {
  const tested = { last_latency_ms: 128, last_country: 'Hong Kong' }
  const passed = proxyProbe({ ...tested, last_probe_status: 'pass' })
  expect(probeText(passed, 'en')).toBe('128 ms · Hong Kong')

  // A quality check that missed a target still went through the proxy.
  const missed = proxyProbe({ ...tested, last_probe_status: 'fail' })
  expect(missed.failure).toBe('')
  expect(probeText(missed, 'en')).toBe('128 ms · Hong Kong')

  // The server keeps the latency of the last connection when a test fails.
  const failed = proxyProbe({ ...tested, last_probe_status: 'timeout' })
  expect(failed.failure).toBe('Connection timed out')
  expect(probeText(failed, 'en')).toBe('')

  // Older checks stored 0 when they did not measure anything.
  expect(
    proxyProbe({ last_probe_status: 'pass', last_latency_ms: 0 }).latency
  ).toBeNull()
  expect(probeText(proxyProbe({}), 'en')).toBe('')
})

test('a proxy is available until its state or its last test says otherwise', () => {
  expect(proxyStatus(makeProxy({}))).toBe('available')
  expect(proxyStatus(makeProxy({ last_probe_status: 'dns' }))).toBe(
    'test_failed'
  )
  expect(proxyStatus(makeProxy({ last_probe_status: 'unavailable' }))).toBe(
    'available'
  )
  expect(
    proxyStatus(makeProxy({ selectable: false, availability: 'disabled' }))
  ).toBe('disabled')
  expect(
    proxyStatus(
      makeProxy({
        selectable: false,
        availability: 'expired',
        last_probe_status: 'dns',
      })
    )
  ).toBe('expired')
})

test('names compare naturally and without regard to case', () => {
  expect(['Proxy 10', 'proxy 2', 'Proxy 3'].sort(compareNames)).toEqual([
    'proxy 2',
    'Proxy 3',
    'Proxy 10',
  ])
})

test('display helpers show the exit location and the stored endpoint', () => {
  const proxy = makeProxy({
    node_id: 11,
    host: '127.0.0.1',
    port: 17890,
    last_country: 'Japan',
    last_city: 'Tokyo',
  })
  expect(exitLocation(proxy)).toBe('Japan, Tokyo')
  expect(proxyEndpointLabel(proxy)).toBe('127.0.0.1:17890')
  expect(proxyDisplayTitle(proxy)).toBe('Engine listener #11')
  expect(proxyDisplayTitle(proxy, 'Hong Kong 01')).toBe('Hong Kong 01')
  expect(proxyDisplayTitle(makeProxy({ name: 'Primary' }), 'ignored')).toBe(
    'Primary'
  )
})
