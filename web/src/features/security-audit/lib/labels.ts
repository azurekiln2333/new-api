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
import type { TFunction } from 'i18next'

import type {
  AnomalyKind,
  AnomalySeverity,
  SensitiveChangeKind,
} from '../types'

const SENSITIVE_CHANGE_KEYS: Record<SensitiveChangeKind, string> = {
  role: 'Role change',
  channel_key: 'Channel key',
  api_token: 'API token',
  key_reveal: 'Key revealed',
  oauth: 'Linked account',
  retention: 'Retention',
  other: 'Other change',
}

export function sensitiveChangeLabel(
  kind: SensitiveChangeKind,
  t: TFunction
): string {
  return t(SENSITIVE_CHANGE_KEYS[kind] ?? 'Other change')
}

const ANOMALY_KEYS: Record<AnomalyKind, string> = {
  new_ip_login: 'Sign-in from a new IP',
  admin_403_burst: 'Repeated forbidden administrator requests',
  token_new_ip: 'API token used from a new IP',
  blocked_burst: 'Repeated blocked requests',
  rate_limit_burst: 'Repeated rate-limit rejections',
}

export function anomalyLabel(kind: AnomalyKind, t: TFunction): string {
  return t(ANOMALY_KEYS[kind] ?? 'Anomaly')
}

const SEVERITY_KEYS: Record<AnomalySeverity, string> = {
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  critical: 'Critical',
}

export function severityLabel(severity: AnomalySeverity, t: TFunction): string {
  return t(SEVERITY_KEYS[severity] ?? 'Low')
}

export const SEVERITY_VARIANTS: Record<
  AnomalySeverity,
  'neutral' | 'warning' | 'danger'
> = {
  low: 'neutral',
  medium: 'warning',
  high: 'danger',
  critical: 'danger',
}

/** Chain reasons come from the verifier; keep unknown codes visible verbatim. */
const CHAIN_REASON_KEYS: Record<string, string> = {
  unstable_secret:
    'No persistent signing key is configured. The audit chain cannot be verified.',
  secret_changed:
    'The signing key changed. The audit chain cannot be verified.',
  partial: 'The verification scan stopped before the full retained range',
  anchor_behind: 'The audit chain checkpoint is behind retained rows',
  broken: 'The audit chain is broken',
  checkpoint_invalid: 'The audit chain checkpoint is invalid',
  hash_mismatch: 'An audit row failed its integrity check',
  legacy: 'Rows written before the chain existed were not verified',
  link_mismatch: 'An audit row does not link to the preceding row',
  missing_anchor: 'The audit chain checkpoint is missing',
  missing_row: 'An audit chain row is missing',
  missing_tail: 'The audit chain tail is missing',
  sequence_gap: 'The audit chain has a sequence gap',
  unavailable: 'Audit chain verification is unavailable',
}

export function chainReasonLabel(reason: string | undefined, t: TFunction) {
  if (!reason) return ''
  const key = CHAIN_REASON_KEYS[reason]
  return key ? t(key) : reason
}

export const CATEGORY_KEYS: Record<string, string> = {
  login: 'Sign-in',
  security: 'Security',
  operation: 'Operation',
  access_token: 'API token',
}

export function categoryLabel(category: string, t: TFunction): string {
  const key = CATEGORY_KEYS[category]
  return key ? t(key) : category || t('Unknown')
}

export function auditFilterSummary(
  filters: Record<string, unknown>,
  t: TFunction
): string {
  const parts: string[] = []
  if (filters.start_timestamp) parts.push(t('Filtered by date range'))
  if (filters.username) parts.push(`${t('Username')}: ${filters.username}`)
  if (filters.actor_email) parts.push(`${t('Email')}: ${filters.actor_email}`)
  if (filters.action) parts.push(`${t('Action')}: ${filters.action}`)
  if (filters.method) parts.push(`${t('Method')}: ${filters.method}`)
  if (filters.category) parts.push(`${t('Category')}: ${filters.category}`)
  if (filters.client_ip) parts.push(`IP: ${filters.client_ip}`)
  if (filters.request_id) parts.push(`Request ID: ${filters.request_id}`)
  if (filters.success) {
    parts.push(
      `${t('Result')}: ${filters.success === 'true' ? t('Success') : t('Failed')}`
    )
  }
  return parts.length ? parts.join(' · ') : t('All audit records')
}
