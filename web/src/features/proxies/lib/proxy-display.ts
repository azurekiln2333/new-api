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
import type { ClusterNode, ProxyView } from '../types'

/** A managed engine listener is a proxy row generated from an enabled node
 * subscription (`node_id` is set). Its stored name and host come from the
 * engine defaults and are never edited here, so the console shows them by
 * their neutral role instead of the stored defaults. The stored host stays
 * available where the real connection address is needed. User-created proxies
 * and subscription names are never rewritten. */
export function isManagedEngineListener(
  proxy: Pick<ProxyView, 'node_id'>
): boolean {
  return proxy.node_id !== null && proxy.node_id !== undefined
}

/** Neutral listener name used for user-visible labels; the stored row name is
 * never echoed for generated listeners. */
export function proxyDisplayTitle(
  proxy: Pick<ProxyView, 'node_id' | 'name'>
): string {
  return isManagedEngineListener(proxy)
    ? `Engine listener #${proxy.node_id}`
    : proxy.name
}

/** Set the managed engine listener host for user-visible labels. The stored
 * value is returned unchanged: an instance behind a container network keeps
 * its real service host instead of being shown as loopback. */
export function engineHostLabel(host: string): string {
  return host
}

/** Domain draft for a cluster node endpoint: the published relay host. */
export function clusterEndpointDomain(
  endpoint: Pick<EgressEndpointDomainSource, 'relay_url'>
): string {
  if (!endpoint.relay_url) return ''
  try {
    return new URL(endpoint.relay_url).hostname
  } catch {
    return ''
  }
}

interface EgressEndpointDomainSource {
  relay_url: string
}

export interface ProxyDomainValidation {
  ok: boolean
  domain: string
  error?: string
}

/**
 * Validates a cluster relay domain entered by the admin. An empty value clears
 * the domain; a bare host name (`hk.example.com`) or host with a port
 * (`hk.example.com:8443`) is accepted. Scheme, path, whitespace and wildcard
 * prefixes are rejected so the stored value is always a host name.
 */
export function validateClusterDomain(value: string): ProxyDomainValidation {
  const domain = value.trim()
  if (!domain) return { ok: true, domain: '' }
  if (domain.length > 253) {
    return { ok: false, domain, error: 'Invalid domain' }
  }
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(domain)) {
    return {
      ok: false,
      domain,
      error: 'Enter a domain without a protocol or path',
    }
  }
  if (/[\s/\\?#]/.test(domain)) {
    return {
      ok: false,
      domain,
      error: 'Enter a domain without a protocol or path',
    }
  }
  let host = domain
  if (domain.includes(':')) {
    const [hostPart, portPart, extra] = domain.split(':')
    if (extra !== undefined || !hostPart || !portPart) {
      return { ok: false, domain, error: 'Invalid domain' }
    }
    const port = Number(portPart)
    if (!/^\d+$/.test(portPart) || port < 1 || port > 65535) {
      return { ok: false, domain, error: 'Invalid domain' }
    }
    host = hostPart
  }
  if (host.length > 1 && (host.startsWith('.') || host.endsWith('.'))) {
    return { ok: false, domain, error: 'Invalid domain' }
  }
  const labels = host.split('.')
  for (const label of labels) {
    if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/i.test(label)) {
      return { ok: false, domain, error: 'Invalid domain' }
    }
  }
  return { ok: true, domain }
}

/** Display label for the cluster deployment status of a node. */
export function clusterNodeStatusLabel(status: ClusterNode['status']): string {
  switch (status) {
    case 'ready':
      return 'Ready'
    case 'pending':
      return 'Pending'
    case 'failed':
      return 'Failed'
    case 'disabled':
      return 'Disabled'
    default:
      return 'Unavailable'
  }
}

export function proxyEndpointLabel(
  proxy: Pick<ProxyView, 'node_id' | 'host' | 'port'>
): string {
  const host = isManagedEngineListener(proxy)
    ? engineHostLabel(proxy.host)
    : proxy.host
  return `${host}:${proxy.port}`
}
