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
  extra: Record<string, unknown>
  extra_json?: string
  proxy_id: number | null
  proxy_pending: boolean
  concurrency: number
  priority: number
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
}

export interface AccountImportResult {
  proxy_created: number
  proxy_reused: number
  proxy_failed: number
  account_created: number
  account_failed: number
  errors?: { kind: string; name?: string; message: string }[]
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
      platform: string
      type: string
      status: string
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
      platform: string
      type: string
      status: string
      credential: import('./cpa-types').CpaCredential
    }
