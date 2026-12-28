import type { AccountUsage } from './types'

export interface CpaCredentialStatusResult {
  auth_index: string
  success: boolean
  message?: string
  code?: string
  error_class?: string
}

export interface CpaSettings {
  base_url: string
  key_configured: boolean
  auth_failed_at: number
  revision: string
}

export interface CpaSettingsInput {
  base_url: string
  revision: string
  management_key?: string
  clear_key?: boolean
}

export interface CpaSource {
  id: number
  name: string
  base_url: string
  key_configured: boolean
  enabled: boolean
  auth_failed_at: number
  revision: string
  created_time: number
  updated_time: number
}

export interface CpaSourceInput {
  name: string
  base_url: string
  management_key?: string
  clear_key?: boolean
  enabled?: boolean
  revision?: string
}

export interface CpaSourceTestInput {
  id?: number
  base_url?: string
  management_key?: string
}

export interface CpaQuotaObservation {
  observed_at?: string
  signals: Record<string, string>
}

// Server-persisted usage result for one CPA credential. A failed refresh keeps
// the previous `usage` and only moves `error_code`/`error_at`, so a reload shows
// the last usable snapshot instead of an empty cell.
export interface CpaUsageSnapshot {
  usage?: AccountUsage | null
  fetched_at: number
  error_code?: string
  error_at?: number
}

export interface CpaCredential {
  source_id?: number
  source_name?: string
  auth_index: string
  name: string
  provider: string
  type?: string
  label?: string
  status: string
  status_message?: string
  disabled: boolean
  unavailable: boolean
  email?: string
  account_type?: string
  account?: string
  account_id?: string
  plan_type?: string
  prefix?: string
  last_refresh?: string
  next_retry_after?: string
  /** Real credential expiry reported by CPA; absent means "no expiry known". */
  expires_at?: string | number
  access_token_expires_at?: string
  siwc_expires_at?: string
  quota: CpaQuotaObservation
  model_quotas?: Record<string, CpaQuotaObservation>
  success: number
  failed: number
  /** Present once the backend persists CPA usage; absent on older servers. */
  usage_snapshot?: CpaUsageSnapshot | null
  /** False when the provider has no usage endpoint this gateway can query. */
  usage_supported?: boolean
}

export interface CpaCredentialsResult {
  items: CpaCredential[]
  fetched_at: number
}

export interface CpaSourceFetchError {
  source_id: number
  source_name: string
  code: string
  error_class: string
  message: string
}

export interface CpaAggregatedCredentialsResult {
  items: CpaCredential[]
  errors: CpaSourceFetchError[]
  fetched_at: number
}

export interface CpaUsageItem {
  source_id: number
  auth_index: string
}

export interface CpaUsageResult {
  source_id?: number
  auth_index: string
  usage?: AccountUsage | null
}
