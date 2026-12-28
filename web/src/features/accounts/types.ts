import type { CpaCredential, CpaUsageSnapshot } from './cpa-types'

export interface AccountUsage {
  quota_buckets?: import('./quota-types').AccountQuotaWireBucket[]
  five_hour?: { utilization: number | null; resets_at?: string }
  seven_day?: { utilization: number | null; resets_at?: string }
  seven_day_opus?: { utilization: number | null; resets_at?: string }
  rate_limit?: {
    primary_window?: CodexUsageWindow
    secondary_window?: CodexUsageWindow
  }
  error_class?: string
  message?: string
  fetched_at: number
}

export interface CodexUsageWindow {
  used_percent: number | null
  limit_window_seconds: number
  reset_at: number
}

export interface Account {
  id: number
  name: string
  notes: string
  platform: string
  type: string
  credentials_masked: Record<string, string>
  /** Email and plan the provider reported at sign-in; older servers omit them. */
  email?: string
  plan_type?: string
  /** Non-secret check-in site fields for newapi/sub2api accounts. */
  site_account?: Record<string, string>
  extra: Record<string, unknown>
  extra_json?: string
  proxy_id: number | null
  proxy_pending: boolean
  concurrency: number
  priority: number
  /** Scheduler weight; older payloads omit it. */
  weight?: number
  rate_multiplier: number
  status: string
  error_message: string
  schedulable: boolean
  expires_at: number
  last_used_at?: number
  rate_limited_at?: number
  rate_limit_reset_at?: number
  overload_until?: number
  temp_unschedulable_until?: number
  temp_unschedulable_reason?: string
  /** Set aside by the scheduler until a quota window resets. */
  quota_paused?: boolean
  auto_pause_on_expired: boolean
  usage_snapshot: AccountUsage | null
  usage_fetched_at: number
  created_time: number
  updated_time: number
}

export interface AccountInput {
  name?: string
  notes?: string
  platform?: string
  type?: string
  credentials?: Record<string, unknown>
  clear_credentials?: string[]
  concurrency?: number
  priority?: number
  rate_multiplier?: number
  status?: string
  schedulable?: boolean
  extra_json?: string
  expires_at?: number
  auto_pause_on_expired?: boolean
}

export interface AccountListParams {
  p: number
  page_size: number
  keyword?: string
  platform?: string
  type?: string
  status?: string
  group_name?: string
  tag?: string
  pinned?: boolean
  visibility?: AccountVisibility
  sort?: AccountSortKey
  order?: AccountSortOrder
}

export type AccountVisibility = 'visible' | 'all' | 'hidden'

export type AccountSortKey =
  | 'priority'
  | 'weight'
  | 'recent'
  | 'quota_remaining'
  | 'created'

export type AccountSortOrder = 'asc' | 'desc'

export interface AccountGroupOption {
  name: string
  count: number
}

// Metadata UI-owned fields. Priority, weight and scheduler state are never sent
// by the metadata patch; omitted fields stay untouched on the server.
export interface AccountMetadataPatch {
  pinned?: boolean
  hidden?: boolean
  group_name?: string
  tags?: string[]
}

export type AccountCredentialIdentity =
  | { kind: 'local'; account_id: number }
  | { kind: 'cpa'; source_id: number; auth_index: string }

export interface AccountMetadataPatchResponse {
  updated: number
  items: AccountCredentialIdentity[]
}

export type AccountCredentialsParams = AccountListParams & {
  source?: string
}

export interface AccountMetadataTarget {
  id: AccountCredentialIdentity
  rowId: string
  name: string
}

export interface AccountImportResult {
  proxy_created: number
  proxy_reused: number
  proxy_failed: number
  account_created: number
  account_failed: number
  errors?: { kind: string; name?: string; message: string }[]
}

// Patch fields a batch edit may submit. Only the checked fields are sent; every
// omitted key stays untouched on the server for every selected account.
export interface AccountBatchUpdatePatch {
  status?: string
  priority?: number
  weight?: number
  concurrency?: number
  rate_multiplier?: number
  proxy_id?: number | null
  /** CPA credentials only: enables or disables the credential upstream. */
  disabled?: boolean
}

export interface AccountBatchUpdateResult {
  id: number
  success: boolean
  message?: string
}

export interface AccountUsageBatchItem {
  id?: number
  kind?: 'local' | 'cpa'
  source_id?: number
  auth_index?: string
  success: boolean
  usage_snapshot?: AccountUsage | null
  code?: string
  error_class?: string
  message?: string
}

export interface AccountStatCounts {
  all: number
  normal: number
  abnormal: number
  disabled: number
  hidden: number
}

// One raw credential row exactly as the server returns it. A local account
// carries `kind: 'local'` and its `account`; a CPA credential carries
// `kind: 'cpa'` and its `credential`. `unifiedRows` re-labels the local kind
// to `native`, so the cached rows must never be typed as `UnifiedAccountRow`.
export type AccountCredentialListItem =
  | {
      kind: 'local'
      row_id?: string
      source_label?: string
      name?: string
      platform?: string
      type?: string
      status?: string
      pinned?: boolean
      hidden?: boolean
      group_name?: string
      tags?: string[]
      account_id?: number
      account: Account
    }
  | {
      kind: 'cpa'
      row_id?: string
      source_key?: string
      source_label?: string
      name?: string
      platform?: string
      type?: string
      status?: string
      pinned?: boolean
      hidden?: boolean
      group_name?: string
      tags?: string[]
      credential: CpaCredential
      usage_snapshot?: CpaUsageSnapshot | null
      usage_supported?: boolean
    }

export interface AccountCredentialListResponse {
  items: AccountCredentialListItem[]
  total: number
  page: number
  page_size: number
  groups: string[]
  stats: AccountStatCounts
  errors: {
    source_id?: number
    source_name?: string
    code?: string
    error_class?: string
    message?: string
  }[]
}

export interface CpaCredentialStatusResult {
  auth_index: string
  success: boolean
  message?: string
  code?: string
  error_class?: string
}

export type AccountAction =
  | 'create'
  | 'update'
  | 'delete'
  | 'update-credentials'
  | 'import'
  | 'export'
  | 'import-credentials'
  | 'export-credentials'

export type UnifiedAccountRow =
  | {
      kind: 'native'
      rowId: string
      sourceKey: 'local'
      sourceLabel: string
      name: string
      source_label?: string
      row_id?: string
      platform: string
      type: string
      status: string
      pinned?: boolean
      hidden?: boolean
      group_name?: string
      tags?: string[]
      account: Account
      /** CNB organization projection matched by account_ids for platform='cnb' rows. */
      cnb?: import('./cnb-types').CNBOrganization
    }
  | {
      kind: 'cpa'
      rowId: string
      sourceKey: string
      sourceId: number
      sourceName: string
      sourceLabel: string
      name: string
      source_label?: string
      row_id?: string
      platform: string
      type: string
      status: string
      pinned?: boolean
      hidden?: boolean
      group_name?: string
      tags?: string[]
      credential: import('./cpa-types').CpaCredential
      usage_snapshot?: import('./cpa-types').CpaUsageSnapshot | null
      usage_supported?: boolean
    }
