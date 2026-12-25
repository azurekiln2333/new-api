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
export type SystemInstanceStatus = 'online' | 'stale'

export type SystemInstanceInfo = {
  schema_version?: number
  node?: {
    name?: string
    source?: string
    manually_configured?: boolean
    should_configure_manually?: boolean
    [key: string]: unknown
  }
  role?: {
    is_master?: boolean
    [key: string]: unknown
  }
  runtime?: {
    version?: string
    goos?: string
    goarch?: string
    started_at?: number
    [key: string]: unknown
  }
  host?: {
    hostname?: string
    public_ip?: string
    ip_source?: string
    [key: string]: unknown
  }
  resources?: {
    cpu?: {
      usage_percent?: number
      [key: string]: unknown
    }
    memory?: {
      usage_percent?: number
      [key: string]: unknown
    }
    storage?: {
      total_bytes?: number
      used_bytes?: number
      free_bytes?: number
      used_percent?: number
      [key: string]: unknown
    }
    [key: string]: unknown
  }
  /** What this node last loaded, per sync topic. */
  sync?: Record<
    string,
    {
      revision: number
      applied_at: number
      error?: string
      errors?: Record<string, string>
    }
  >
  [key: string]: unknown
}

export type InstanceHealthStatus =
  | 'healthy'
  | 'unhealthy'
  | 'stale'
  | 'unconfigured'
  | 'duplicate'
  | 'unknown'
  | 'tls_failed'
  | 'identity_failed'
  | 'unreachable'

export type InstanceDNSStatus =
  | 'active'
  | 'pending'
  | 'removed'
  | 'conflict'
  | 'last_healthy'
  | 'error'
  | 'disabled'

export type InstanceDNSState = {
  node_name: string
  managed_ip: string
  health: InstanceHealthStatus
  dns: InstanceDNSStatus
  last_check: number
  manual_out: boolean
  version: number
}

export type InstanceRotation = InstanceDNSState & {
  enabled: boolean
  probe_mode: 'origin_ca' | 'public' | 'direct'
  port: number
  revision: string
}

export type SystemInstance = {
  node_name: string
  status: SystemInstanceStatus
  stale_after_seconds: number
  started_at: number
  last_seen_at: number
  /** Whether this node is blocked from every edge-node call. */
  disabled?: boolean
  /** Whether this node has a host-local manual updater configured. */
  update_capable?: boolean
  info?: SystemInstanceInfo
  rotation?: InstanceRotation
}

export type NodeUpdateMode = 'rolling' | 'parallel'

export type NodeUpdateTarget = {
  node_name: string
  online: boolean
  update_capable: boolean
  self?: boolean
}

export type NodeUpdateTargetsResponse = {
  success: boolean
  message: string
  data?: {
    nodes: NodeUpdateTarget[]
    self: string
  }
}

export type NodeUpdateNodeStatus =
  | 'pending'
  | 'triggering'
  | 'restarting'
  | 'completed'
  | 'failed'
  | 'skipped'

export type NodeUpdateNodeState = {
  node_name: string
  status: NodeUpdateNodeStatus
  started_at?: number
  message?: string
}

export type NodeUpdateState = {
  mode: NodeUpdateMode
  current?: string
  progress: number
  total: number
  processed: number
  nodes: NodeUpdateNodeState[]
  started_at?: number
  finished_at?: number
}

export type NodeUpdateTask = {
  id: number
  task_id: string
  type: string
  status: 'pending' | 'running' | 'succeeded' | 'failed'
  error: string
  state?:
    | NodeUpdateState
    | NodeUpdateNodeStatus
    | Record<string, unknown>
    | null
  created_at: number
  updated_at: number
  locked_by?: string
}

export type NodeUpdateStatusResponse = {
  success: boolean
  message: string
  data?: NodeUpdateTask | null
  code?: string
}

export type NodeUpdateTriggerResponse = {
  success: boolean
  message: string
  data?: NodeUpdateTask
  code?: string
}

export type SystemInstanceListResponse = {
  success: boolean
  message: string
  data?: SystemInstance[]
}

export type SecretBoxStatusResponse = {
  configured: boolean
  mismatched_nodes: string[]
  unreported_nodes: string[]
}

export type SystemInstanceDeleteResponse = {
  success: boolean
  message: string
  data?: {
    deleted_count: number
  }
}

export type NodeSyncTopicState = {
  synced: boolean
  applied_at: number
  error: string
  /** Per-item load failures, such as plugins, by item key. */
  errors: Record<string, string>
}

export type NodeSyncNode = {
  node_name: string
  online: boolean
  topics: Record<string, NodeSyncTopicState>
}

export type NodeSync = {
  topics: Array<{
    topic: string
    revision: number
    updated_at: number
    updated_by: string
  }>
  nodes: NodeSyncNode[]
}

export type NodeSyncResponse = {
  success: boolean
  message: string
  data?: Partial<NodeSync>
}

export type SystemTaskHistoryDeleteResponse = {
  success: boolean
  message: string
  data?: { deleted_count: number }
}
