export type ProxyProtocol = 'http' | 'https' | 'socks5' | 'socks5h'
export type ProxyAvailability =
  | 'ready'
  | 'disabled'
  | 'expired'
  | 'mihomo_not_enabled'
  | 'node_unsupported'
  | 'node_pending'
  | 'node_failed'
  | 'unavailable'
export type ProxyAction =
  | 'create'
  | 'update'
  | 'delete'
  | 'batch_create'
  | 'batch_delete'
  | 'import'
  | 'export'
  | 'mihomo_settings'
  | 'egress_group_delete'

export interface ProxyView {
  id: number
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  status: 'active' | 'disabled'
  expires_at: number
  expiry_warn_days: number
  expiring_soon: boolean
  fallback_mode: 'none' | 'proxy' | 'direct'
  backup_proxy_id: number | null
  node_id: number | null
  bound_account_count: number
  username_configured: boolean
  password_configured: boolean
  credentials_masked: { username?: 'set'; password?: 'set' }
  selectable: boolean
  availability: ProxyAvailability
  sync_status: '' | 'disabled' | 'pending' | 'synced' | 'failed'
  last_latency_ms: number | null
  last_exit_ip: string
  last_country: string
  last_country_code: string
  last_region: string
  last_city: string
  last_checked_at: number
  last_probe_status: string
  created_time: number
  updated_time: number
}

export interface ProxyInput {
  name?: string
  protocol?: ProxyProtocol
  host?: string
  port?: number
  username?: string
  clear_username?: boolean
  password?: string
  clear_password?: boolean
  status?: 'active' | 'disabled'
  expires_at?: number
  expiry_warn_days?: number
  fallback_mode?: 'none' | 'proxy' | 'direct'
  backup_proxy_id?: number
}

export interface ProxyDataPayload {
  type: 'sub2api-data' | 'sub2api-bundle'
  version: 0 | 1
  exported_at?: string
  proxies: {
    proxy_key: string
    name: string
    protocol: ProxyProtocol
    host: string
    port: number
    username?: string
    password?: string
    status: 'active' | 'disabled'
    expires_at?: number
    fallback_mode?: 'none' | 'proxy' | 'direct'
    backup_proxy_name?: string
    expiry_warn_days?: number
  }[]
  accounts: []
}

export interface ProxyImportResult {
  proxy_created: number
  proxy_reused: number
  proxy_failed: number
  skipped?: number
  errors?: { kind: string; message: string }[]
}

export interface ProxyBatchCreateResult {
  created: number
  skipped: number
}

export interface ProxyPage<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}
export interface ProxyQuery {
  p: number
  page_size: number
  keyword?: string
  protocol?: string
  status?: string
  /** Leaves out engine listeners; their nodes are managed as subscriptions. */
  exclude_nodes?: true
}
export interface ProxyGroup {
  name: string
  type: string
  proxies: string[]
}
export interface ProxySubscription {
  id: number
  name: string
  source: 'file' | 'url'
  node_count: number
  groups: ProxyGroup[]
  last_fetched_at: number
}
export type ProxyEngineStatus =
  | 'disabled'
  | 'pending'
  | 'ready'
  | 'failed'
  | 'unavailable'

export interface ProxyNode {
  id: number
  name: string
  type: string
  server: string
  port: number
  supported: boolean
  unsupported_reason?: string
  enabled: boolean
  sync_status: string
  sync_error?: string
  listener_port: number | null
  group_ids?: string[]
  group_names?: string[]
  chain_next?: string
  /** Source member names; only group rows carry them. */
  members?: string[]
  engine_status?: ProxyEngineStatus
  engine_applied?: number
  engine_total?: number
  engine_reason?: string
  /** The engine listener of a node that was enabled at least once. Tests and
   * bindings go through it, so the fields below are missing without it. */
  proxy_id?: number
  bound_account_count?: number
  last_checked_at?: number
  last_probe_status?: string
  last_latency_ms?: number | null
  last_exit_ip?: string
  last_country?: string
  last_region?: string
  last_city?: string
}

export interface ProxyNodeBatchResult {
  succeeded: number
  failed: number
  items: ProxyNode[]
  failures: { id: number; reason: string }[]
}

export interface ClashGroupPlanEntry {
  name: string
  source_name: string
  type: string
  kind: string
  members: number
  exists: boolean
  renamed: boolean
  selected: boolean
  bound: boolean
}

export interface ClashUnsupportedGroup {
  name: string
  reason: string
}

export interface ClashNodeCatalogEntry {
  name: string
  type: string
  supported: boolean
  unsupported_reason?: string
  groups: string[]
  mihomo_enabled: boolean
  dialer_proxy?: string
  provider?: string
}

export interface ClashProviderCatalogEntry {
  name: string
  type: string
  override_dialer_proxy?: string
  filter?: string
  exclude_filter?: string
  need_upload: boolean
  nodes: number
  skipped?: string
}

export interface ClashGroupCatalogEntry {
  name: string
  type: string
  kind: string
  members: string[]
  groups: string[]
  builtins: string[]
  use?: string[]
  has_cycle: boolean
}

export interface ClashSubscriptionCatalog {
  nodes: ClashNodeCatalogEntry[]
  groups: ClashGroupCatalogEntry[]
  providers?: ClashProviderCatalogEntry[]
}

export interface ClashGroupPreview {
  nodes: number
  unsupported: { name: string; type: string; reason?: string }[]
  group_plan: ClashGroupPlanEntry[]
  unsupported_groups: ClashUnsupportedGroup[]
  catalog?: ClashSubscriptionCatalog
}

export interface ClashImportResult {
  subscription_id: number
  created: number
  updated: number
  unsupported: { name: string; type: string }[]
  group_plan?: ClashGroupPlanEntry[]
  groups_created?: number
  groups_updated?: number
  groups_skipped?: number
  groups_bound?: number
  unsupported_groups?: ClashUnsupportedGroup[]
}
export interface MihomoSettings {
  controller_url: string
  secret_configured: boolean
  listen_host: string
  port_base: number
}
export interface ClusterLocalMihomoReason {
  code: string
  detail?: string
  node?: string
  port?: number
  exit?: string
}
export interface ClusterNode {
  name: string
  domain: string
  online: boolean
  /** Master instances sort first (same rule as the system instances panel). */
  is_master?: boolean
  /** True for the instance that served this response. */
  is_local?: boolean
  status:
    | 'disabled'
    | 'pending'
    | 'ready'
    | 'failed'
    | 'unavailable'
    | 'unresponsive'

  phase?: string
  applied: number
  reason?: ClusterLocalMihomoReason
  /** Nodes this instance could not apply; they stay unavailable here. */
  skipped?: ClusterLocalMihomoReason[]
}
/** Overall row at the top of the subscription nodes tab. */
export interface ClusterEngineSummary {
  enabled: boolean
  ready: number
  total: number
  pending: boolean
  failed: number
  failure?: ClusterLocalMihomoReason
  /** True while the deployment request for the switch is in flight. */
  deploying: boolean
}
export interface ProxyCluster {
  local_enabled: boolean
  nodes: ClusterNode[]
}
export interface ClashImportInput {
  name: string
  source: 'file' | 'url'
  url?: string
  data?: string
  subscription_id?: number
  group_selection?: string[]
}
