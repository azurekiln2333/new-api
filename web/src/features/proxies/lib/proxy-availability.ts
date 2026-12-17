import type { ProxyView } from '../types'

export function proxyAvailabilityLabel(proxy: ProxyView): string {
  switch (proxy.availability) {
    case 'mihomo_not_enabled':
      return 'Proxy engine is not enabled'
    case 'node_unsupported':
      return 'Unsupported node'
    case 'node_pending':
      return 'Synchronization pending'
    case 'node_failed':
      return 'Synchronization failed'
    case 'expired':
      return 'Expired'
    case 'unavailable':
      return 'Unavailable'
    case 'disabled':
      return 'Disabled'
    case 'ready':
      return 'Ready'
    default:
      return 'Unavailable'
  }
}
