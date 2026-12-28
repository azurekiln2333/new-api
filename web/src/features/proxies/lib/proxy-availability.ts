import type { ProxyView } from '../types'
import { proxyProbe } from './proxy-probe'

/** Sort and filter order of the status column. */
export const PROXY_STATUSES = [
  'available',
  'test_failed',
  'expired',
  'disabled',
] as const
export type ProxyStatus = (typeof PROXY_STATUSES)[number]

export const PROXY_STATUS_KEYS: Record<ProxyStatus, string> = {
  available: 'Available',
  test_failed: 'Test failed',
  expired: 'Expired',
  disabled: 'Disabled',
}

/** A proxy that can be used is available until its last test says otherwise. */
export function proxyStatus(proxy: ProxyView): ProxyStatus {
  if (proxy.availability === 'expired') return 'expired'
  if (!proxy.selectable) return 'disabled'
  return proxyProbe(proxy).failure ? 'test_failed' : 'available'
}
