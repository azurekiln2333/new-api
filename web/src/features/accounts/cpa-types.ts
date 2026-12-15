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

export interface CpaQuotaObservation {
  observed_at?: string
  signals: Record<string, string>
}

export interface CpaCredential {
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

export interface CpaCredentialImportInput {
  revision: string
  auth_indexes: string[]
}

export interface CpaCredentialImportItem {
  index: number
  source: 'cliproxy-auth-files'
  success: boolean
  account_id?: number
  message?: string
}

export interface CpaCredentialImportResult {
  created: number
  failed: number
  items: CpaCredentialImportItem[]
}

export interface CpaUsageResult {
  auth_index: string
  usage?: AccountUsage | null
}
