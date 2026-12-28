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
import { formatNumber } from '@/lib/format'

/** What the last test of a proxy or a subscription node tells its row. */
export interface ProxyProbe {
  /** Milliseconds; null while there is no successful connection to report. */
  latency: number | null
  /** Exit country; empty when it is unknown. */
  country: string
  /** English key of why the last test failed; empty when it did not fail. */
  failure: string
}

const FAILURE_KEYS: Record<string, string> = {
  timeout: 'Connection timed out',
  dns: 'DNS failed',
  tls: 'TLS failed',
  network: 'Connection failed',
  response: 'The exit check returned no result',
  configuration: 'Proxy configuration is invalid',
}

/**
 * Reads the stored result. The server keeps the previous latency when a test
 * fails, so the latency only counts after a test that connected. `fail` is a
 * quality check that missed a target through a working connection.
 * `unavailable` means the test could not run at all: the row status already
 * says why.
 */
export function proxyProbe(row: {
  last_probe_status?: string
  last_latency_ms?: number | null
  last_country?: string
}): ProxyProbe {
  const status = row.last_probe_status ?? ''
  if (status === 'pass' || status === 'fail') {
    return {
      latency: row.last_latency_ms || null,
      country: row.last_country ?? '',
      failure: '',
    }
  }
  return { latency: null, country: '', failure: FAILURE_KEYS[status] ?? '' }
}

/** "128 ms · Japan"; empty without a successful connection. */
export function probeText(probe: ProxyProbe, locale?: string): string {
  return [
    probe.latency === null ? '' : `${formatNumber(probe.latency, locale)} ms`,
    probe.country,
  ]
    .filter(Boolean)
    .join(' · ')
}

/** Full exit location for the details, e.g. "Japan, Tokyo". */
export function exitLocation(row: {
  last_country?: string
  last_region?: string
  last_city?: string
}): string {
  return [row.last_country, row.last_region, row.last_city]
    .filter(Boolean)
    .join(', ')
}
