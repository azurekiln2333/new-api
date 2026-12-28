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
import { cnbStatusPresentation } from '../cnb-presentation'
import type { CNBOrganization } from '../cnb-types'
import { canonicalPlatform } from '../components/account-platform'
import type { Account, AccountUsage, UnifiedAccountRow } from '../types'
import {
  ACCOUNT_STATUS_TONE,
  resolveAccountStatus,
  type ResolvedAccountStatus,
} from './account-status'
import { cpaCredentialUsageSupported } from './cpa-usage'

/** Message keys for the ways a credential signs in. */
const TYPE_LABELS: Record<string, string> = {
  oauth: 'OAuth',
  'setup-token': 'Setup token',
  apikey: 'API Key',
  api_key: 'API Key',
  upstream: 'Upstream',
  password: 'Password',
  token: 'Access token',
}

/** The email behind a credential, when the source reports one. */
export function accountRowEmail(row: UnifiedAccountRow): string {
  if (row.kind === 'cpa') {
    return (row.credential.email || row.credential.account || '').trim()
  }
  return (row.account.email || row.account.site_account?.email || '').trim()
}

/** A plan spelled for reading: `max_5x` is `Max 5x`. */
export function accountPlanLabel(plan: string | undefined): string {
  const words = (plan ?? '').trim().replaceAll(/[_-]+/g, ' ')
  return words.charAt(0).toUpperCase() + words.slice(1)
}

export function accountRowPlan(row: UnifiedAccountRow): string {
  return accountPlanLabel(
    row.kind === 'cpa' ? row.credential.plan_type : row.account.plan_type
  )
}

/** How a credential signs in, as a message key; unknown ways keep their name. */
export function accountTypeLabel(type: string): string {
  return TYPE_LABELS[type.toLowerCase()] ?? type
}

export function accountRowType(row: UnifiedAccountRow): string {
  return accountTypeLabel(
    row.kind === 'cpa' ? (row.credential.account_type ?? '') : row.type
  )
}

/** A short mark that tells one credential from another with the same email. */
function accountRowMark(row: UnifiedAccountRow): string {
  return row.kind === 'cpa'
    ? `#${row.credential.auth_index.slice(-4)}`
    : `#${row.account.id}`
}

/**
 * Marks for the rows that look alike: same source, same name. Every other row
 * is already told apart by its name and gets none.
 */
export function accountRowMarks(
  rows: UnifiedAccountRow[]
): Map<string, string> {
  const alike = new Map<string, UnifiedAccountRow[]>()
  for (const row of rows) {
    const key = JSON.stringify([
      row.sourceKey,
      canonicalPlatform(row.platform),
      row.name.toLowerCase(),
    ])
    alike.set(key, [...(alike.get(key) ?? []), row])
  }
  const marks = new Map<string, string>()
  for (const group of alike.values()) {
    if (group.length < 2) continue
    for (const row of group) marks.set(row.rowId, accountRowMark(row))
  }
  return marks
}

/** The status of an account kept here; a CNB one follows its organization. */
export function localAccountStatus(
  account: Account,
  cnb?: CNBOrganization
): ResolvedAccountStatus {
  if (cnb) {
    const shown = cnbStatusPresentation(
      cnb.status,
      cnb.enabled,
      cnb.conflict === true
    )
    let code: ResolvedAccountStatus['code'] = 'active'
    if (cnb.conflict) code = 'error'
    else if (!cnb.enabled) code = 'disabled'
    else if (cnb.status === 'offline') code = 'error'
    else if (cnb.status === 'cooldown') code = 'rate_limited'
    return {
      code,
      label: shown.label,
      variant: shown.variant,
      abnormal: ACCOUNT_STATUS_TONE[code].abnormal,
      detail: account.error_message,
      until: code === 'rate_limited' ? (cnb.cooldown_until ?? 0) : 0,
    }
  }
  return resolveAccountStatus(
    { kind: 'native', status: account.status },
    {
      errorMessage: account.error_message,
      rateLimitResetAt: account.rate_limit_reset_at,
      tempUnschedulableReason: account.temp_unschedulable_reason,
      tempUnschedulableUntil: account.temp_unschedulable_until,
      quotaPaused: account.quota_paused,
    }
  )
}

/** The status a row shows, the same in the list, the cards and the details. */
export function accountRowStatus(
  row: UnifiedAccountRow
): ResolvedAccountStatus {
  if (row.kind === 'native') return localAccountStatus(row.account, row.cnb)
  return resolveAccountStatus({
    kind: 'cpa',
    status: row.credential.status || row.status,
    disabled: row.credential.disabled,
    unavailable: row.credential.unavailable,
    statusMessage: row.credential.status_message,
  })
}

/** When a credential stops working, in Unix seconds; 0 when nothing says so. */
export function accountRowExpiry(row: UnifiedAccountRow): number {
  if (row.kind === 'native') return row.account.expires_at || 0
  // `last_refresh` is not an expiry and is never used as one.
  for (const value of [
    row.credential.expires_at,
    row.credential.access_token_expires_at,
    row.credential.siwc_expires_at,
  ]) {
    if (!value) continue
    if (typeof value === 'number') {
      return value > 1e12 ? Math.floor(value / 1000) : value
    }
    const parsed = Date.parse(value)
    if (Number.isFinite(parsed)) return Math.floor(parsed / 1000)
  }
  return 0
}

/** The last usage the server or a refresh on this page produced. */
export function accountRowUsage(row: UnifiedAccountRow): AccountUsage | null {
  if (row.kind === 'native') return row.account.usage_snapshot
  return (
    row.usage_snapshot?.usage ?? row.credential.usage_snapshot?.usage ?? null
  )
}

/** Whether the provider of a credential has a usage query this gateway knows. */
export function accountRowUsageSupported(row: UnifiedAccountRow): boolean {
  if (row.kind === 'cpa') {
    return cpaCredentialUsageSupported(
      row.credential.provider,
      row.usage_supported ?? row.credential.usage_supported
    )
  }
  const type = row.type.toLowerCase()
  switch (canonicalPlatform(row.platform)) {
    case 'cnb':
      return true
    case 'anthropic':
      return type === 'oauth' || type === 'setup-token'
    case 'openai':
      return type === 'oauth'
    default:
      return false
  }
}

/**
 * True while the server is still going to fetch the first usage of a row on its
 * own. A credential nothing refreshes never claims to be waiting.
 */
export function awaitsFirstUsage(
  row: UnifiedAccountRow,
  enabledSourceIds: ReadonlySet<number>
): boolean {
  if (accountRowUsage(row) || !accountRowUsageSupported(row)) return false
  if (row.kind === 'cpa') {
    return (
      enabledSourceIds.has(row.sourceId) &&
      !row.credential.disabled &&
      !row.credential.usage_snapshot?.error_code
    )
  }
  return (
    row.status === 'active' &&
    row.account.proxy_id === null &&
    !row.account.proxy_pending
  )
}
