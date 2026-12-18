import type { AccountUsage } from './types'

export type CNBOrganizationStatus =
  | 'online'
  | 'cooldown'
  | 'offline'
  | 'unknown'
export type CNBOrganizationQuotaState =
  | 'unfetched'
  | 'error'
  | 'known'
  | 'partial'
export type CNBUpstreamMode = 'inherit' | 'auto' | 'ide' | 'classic'

/** Safe management projection; the stored registration credential is never included. */
export interface CNBOrganization {
  id: number
  org: string
  name?: string
  repo?: string
  endpoint?: string | null
  upstream_mode: CNBUpstreamMode
  status: CNBOrganizationStatus
  enabled: boolean
  registered_at?: number | null
  probed_at?: number | null
  cooldown_until?: number | null
  registration_token_configured: boolean
  registration_token_masked?: string
  conflict?: boolean
  account_ids?: number[]
  revision: string
  quota_state: CNBOrganizationQuotaState
  quota_snapshot?: AccountUsage | null
}

/** The raw token is returned only by the one-time rotation response. */
export interface CNBRegistrationRotation {
  registration_token: string
  revision: string
}
