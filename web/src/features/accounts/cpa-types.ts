import type { AccountUsage } from './types'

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
  quota: CpaQuotaObservation
  model_quotas?: Record<string, CpaQuotaObservation>
  success: number
  failed: number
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

export interface CpaUsageResult {
  source_id?: number
  auth_index: string
  usage?: AccountUsage | null
}
