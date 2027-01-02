import type { TFunction } from 'i18next'

import type {
  ClusterEngineSummary,
  ClusterLocalMihomoReason,
  ClusterNode,
  ProxyCluster,
} from '../types'

/**
 * Derived summary for the cluster engine row: ready out of reported total,
 * whether a deployment is still settling (polling stays active), failure count
 * and the first failure reason.
 */
export function clusterEngineSummary(
  cluster: ProxyCluster | undefined,
  deploying: boolean
): ClusterEngineSummary {
  const nodes = cluster?.nodes ?? []
  const failed = nodes.filter((node) => node.online && node.status === 'failed')
  const pending = nodes.some(
    (node) =>
      node.online &&
      (node.status === 'pending' || node.status === 'unresponsive')
  )
  const summary: ClusterEngineSummary = {
    enabled: cluster?.local_enabled ?? false,
    ready: nodes.filter((node) => node.online && node.status === 'ready')
      .length,
    total: nodes.length,
    pending: pending || deploying,
    failed: failed.length,
    deploying,
  }
  const reason = failed.find((node) => node.reason)?.reason
  if (reason) summary.failure = reason
  return summary
}
/** Local storage key remembering whether unreachable instances are shown. */
export const CLUSTER_HIDDEN_STORAGE_KEY = 'proxies.cluster.showOffline'

export type ClusterNodeStatus =
  | 'disabled'
  | 'pending'
  | 'ready'
  | 'failed'
  | 'unavailable'
  | 'unresponsive'

/** Instances that are offline or never reported cannot be deployed to. */
export function isClusterNodeOffline(node: ClusterNode): boolean {
  return (
    !node.online ||
    node.status === 'unavailable' ||
    node.status === 'unresponsive'
  )
}

export function readClusterShowOffline(): boolean {
  try {
    return window.localStorage.getItem(CLUSTER_HIDDEN_STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

export function writeClusterShowOffline(value: boolean): void {
  try {
    window.localStorage.setItem(CLUSTER_HIDDEN_STORAGE_KEY, value ? '1' : '0')
  } catch {
    // Storage can be unavailable in private windows; the toggle still works.
  }
}

/** Status label shown in the per-instance table. */
export function clusterStatusText(node: ClusterNode, t: TFunction): string {
  if (!node.online) return t('Offline')
  switch (node.status) {
    case 'ready':
      return t('Ready')
    case 'pending':
      return t('Starting')
    case 'failed':
      return t('Failed')
    case 'disabled':
      return t('Disabled')
    case 'unresponsive':
      return t('Unresponsive')
    default:
      return t('Offline')
  }
}

/** Phase caption for a pending instance: waiting, starting, applying. */
export function clusterPhaseText(node: ClusterNode, t: TFunction): string {
  switch (node.phase) {
    case 'waiting':
      return t('Waiting')
    case 'starting':
      return t('Starting engine')
    case 'applying':
      return t('Syncing nodes')
    case 'checking':
      return t('Checking listeners')
    default:
      return t('Waiting')
  }
}

export function clusterStatusVariant(
  node: ClusterNode
): 'default' | 'secondary' | 'destructive' | 'outline' {
  if (!node.online) return 'outline'
  switch (node.status) {
    case 'ready':
      return 'default'
    case 'failed':
      return 'destructive'
    case 'disabled':
      return 'outline'
    default:
      return 'secondary'
  }
}

/** Reason code mapped to a bounded English key, then translated by the caller. */
export function clusterReasonKey(reason?: ClusterLocalMihomoReason): string {
  switch (reason?.code) {
    case 'binary_missing':
      return 'Engine binary is missing'
    case 'workdir_unwritable':
      return 'Engine work directory is not writable'
    case 'port_in_use':
      return 'Engine port is already in use'
    case 'config_rejected':
      return 'Engine rejected the configuration'
    case 'start_timeout':
      return 'Engine start timed out'
    case 'process_exited':
      return 'Engine process exited'
    case 'invalid_node':
    case 'node_invalid':
      return 'Node configuration is invalid'
    case 'chain_unavailable':
      return 'The front node or group is not usable'
    case 'listener_failed':
      return 'Listener failed to bind'
    case 'database_error':
      return 'Database error'
    case 'unresponsive':
      return 'Instance stopped reporting progress'
    default:
      return 'Engine failed to start'
  }
}

/** Detail suffix naming the failing node, port or exit code. */
export function clusterReasonDetail(
  reason: ClusterLocalMihomoReason | undefined,
  t: TFunction
): string {
  if (!reason) return ''
  const parts: string[] = []
  if (reason.node) parts.push(t('Node {{name}}', { name: reason.node }))
  if (reason.port) parts.push(t('Port {{port}}', { port: reason.port }))
  if (reason.exit !== undefined && reason.exit !== '') {
    parts.push(t('Exit code {{code}}', { code: reason.exit }))
  }
  if (reason.detail) parts.push(reason.detail)
  return parts.join(' · ')
}

/** One-line hint shown under the status of a failed instance. */
export function clusterReasonHint(
  reason: ClusterLocalMihomoReason | undefined,
  t: TFunction
): string {
  switch (reason?.code) {
    case 'binary_missing':
      return t('Restart the container so the bundled engine binary is present.')
    case 'workdir_unwritable':
      return t(
        'Grant the service account write access to the engine directory.'
      )
    case 'port_in_use':
      return t('Stop the process using the controller port, then retry.')
    case 'config_rejected':
      return t('Check the enabled nodes and retry.')
    case 'start_timeout':
      return t('Check host load and retry.')
    case 'process_exited':
      return t('Check the server log for the engine exit line, then retry.')
    case 'invalid_node':
    case 'node_invalid':
      return t('Disable or fix the named node, then retry.')
    case 'chain_unavailable':
      return t('Pick another member in the front group, then retry.')
    case 'listener_failed':
      return t('Free the listener port on this host, then retry.')
    case 'database_error':
      return t('Check the database connection, then retry.')
    case 'unresponsive':
      return t('Retry the deployment to restart the engine on this instance.')
    default:
      return t('Retry to deploy the engine again.')
  }
}

/**
 * The reason the subscription-nodes status row should surface: a failed
 * instance first, then an unresponsive one so the row offers a retry instead
 * of spinning forever.
 */
export function clusterStatusRowReason(
  nodes: ClusterNode[]
): ClusterLocalMihomoReason | undefined {
  const failed = nodes.find(
    (node) => node.online && node.status === 'failed' && node.reason
  )
  if (failed?.reason) return failed.reason
  const stalled = nodes.find(
    (node) => node.online && node.status === 'unresponsive'
  )
  if (stalled) {
    return stalled.reason ?? { code: 'unresponsive' }
  }
  return undefined
}
