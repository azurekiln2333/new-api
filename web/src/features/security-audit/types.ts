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

/** The list filter state, mapped 1:1 to `GET /api/security-audit/logs`. */
export interface AuditFilters {
  p: number
  page_size: number
  actor_user_id?: number
  actor_email?: string
  username?: string
  q?: string
  action?: string
  method?: string
  auth_method?: string
  client_ip?: string
  success?: 'true' | 'false'
  category?: string
  start_timestamp?: number
  end_timestamp?: number
  token_ref?: string
  request_id?: string
}

/**
 * One audit row. The list and detail projections share it; the event views of
 * `/authentication` and `/overview` are a smaller shape, so a field only one
 * endpoint returns stays optional.
 */
export interface AuditRow {
  event_id: string
  user_id: number
  username: string
  actor_role: number
  created_at: number
  category: string
  action: string
  ip: string
  status: number
  success: boolean
  request_id: string
  content: string
  other: Record<string, unknown> | null
  id?: number
  actor_email?: string
  auth_method?: string
  credential_masked?: string
  client_ip?: string
  latency_ms?: number
  method?: string
  route?: string
  user_agent?: string
  /** Only the authentication view names the outcome this way. */
  outcome?: string
  /**
   * Never populated by any audit projection: the list select intentionally
   * omits the token fingerprint. Declared optional only so an existing fixture
   * shape still type-checks; do not read it in UI code.
   */
  token_ref?: string
}

export interface AuditListResult {
  items: AuditRow[]
  total: number
  page: number
  page_size: number
}

/** One key whose value changed in an `option.update` audit row. */
export interface ChangedSetting {
  key: string
  before: string | null
  after: string | null
  secret?: boolean
}

export interface RawRequestRef {
  ref: string
  status: string
  session_id?: string
  captured_bytes: number
  truncated: boolean
  created_at?: number
  payload?: unknown
}

export interface AuditDetail extends AuditRow {
  changed_settings?: ChangedSetting[]
  raw_request?: RawRequestRef | null
}

/** Full original request retained independently from usage-log retention. */
export interface AuditEvidence {
  request_id: string
  user_id: number
  username: string
  token_id: number
  token_name: string
  ip: string
  model_name: string
  channel_id: number
  created_at: number
  method: string
  route: string
  headers: Record<string, string>
  reason: string
  sha256: string
  body_base64: string
  body_available: boolean
}

/**
 * Server chain state, mirroring `model.SecurityAuditChainState`. `supported`
 * only means the store can verify at all; `verifiable` is the verification
 * verdict and `reason` explains a non-verifiable result. A capped scan sets
 * `partial`, and a broken link sets `first_broken_seq` / `missing_to_seq`.
 */
export interface AuditChainStatus {
  supported: boolean
  verifiable: boolean
  partial: boolean
  /** Same fact as `partial`: the scan stopped at its cap. */
  truncated?: boolean
  reason?: string
  verified_rows: number
  total_rows: number
  /** Business rows written before the chain existed; never verifiable. */
  legacy_rows?: number
  broken_at_event_id?: string
  first_broken_seq?: number
  missing_to_seq?: number
  retained_from_seq?: number
  retained_to_seq?: number
  anchor_seq?: number
  generation: number
}

export interface AuditSettings {
  retention_days: number
  retention_min_days: number
  retention_max_days: number
  /** Site-wide IP recording policy; the audit projection of the log option. */
  record_ip_enabled: boolean
  chain: AuditChainStatus
}

export type InterceptionJudgment =
  | 'confirmed'
  | 'review_failed'
  | 'invalid_verdict'
  | 'review_passed'
  | 'unreviewed'

export type InterceptionCounts = Partial<Record<
  InterceptionJudgment | 'released' | 'blocked' | 'released_suspect',
  number
>>

export interface AuditSummary {
  total: number
  last_24h: number
  retention_days: number
  chain: AuditChainStatus
  interception_counts?: InterceptionCounts
}

export interface ClearAuditResult {
  deleted: number
  tombstone_event_id: string
}

export interface AuditOverviewCoverage {
  audit_window_start: number
  audit_window_end: number
  failed_logins_source: string
  blocked_burst_source: string
  /** The stored rows carry an IP only, so this never names a country source. */
  country_source?: string
  coverage_started_at: number
}

export interface AuditOutcomeCounts {
  total: number
  success: number
  failure: number
}

export interface AuditCategoryCount {
  category: string
  count: number
  success_count?: number
  failure_count?: number
}

export interface AuditTopIp {
  ip: string
  count: number
  success_count: number
  failure_count: number
}

export interface AuditOverview {
  range?: string
  generated_at?: number
  total: number
  /** The retained 24-hour window, split by outcome; not a bare count. */
  last_24h: AuditOutcomeCounts
  high_risk: number
  chain_ok: boolean
  chain_status: string
  categories: AuditCategoryCount[]
  failed_logins?: number
  top_ips: AuditTopIp[]
  recent_high_risk: AuditRow[]
  interception_counts?: InterceptionCounts
  coverage: AuditOverviewCoverage
}

export interface AuthenticationBurst {
  actor_user_id?: number
  username?: string
  ip?: string
  count: number
  window_start: number
  window_end: number
  event_ids: string[]
}

export interface AuthenticationData {
  events: AuditRow[]
  bursts: AuthenticationBurst[]
  total?: number
  page?: number
  page_size?: number
}

export type SensitiveChangeKind =
  | 'role'
  | 'channel_key'
  | 'api_token'
  | 'key_reveal'
  | 'oauth'
  | 'retention'
  | 'other'

export interface SensitiveChange {
  event_id: string
  created_at: number
  username: string
  actor_role: number
  category: string
  action: string
  kind: SensitiveChangeKind
  summary: string
  request_id: string
  changed_settings?: ChangedSetting[]
}

export interface SensitiveChangesData {
  changes: SensitiveChange[]
  total?: number
  page?: number
  page_size?: number
}

export type AnomalyKind =
  | 'new_ip_login'
  | 'admin_403_burst'
  | 'token_new_ip'
  | 'blocked_burst'
  | 'rate_limit_burst'

export type AnomalySeverity = 'low' | 'medium' | 'high' | 'critical'
/** The derivation only ever reports an open finding; nothing persists state. */
export type AnomalyStatus = 'open'

export interface AnomalyItem {
  /** Derived identity, e.g. `user:name` or `ip:1.2.3.4`; never a row id. */
  id: string
  kind: AnomalyKind
  severity: AnomalySeverity
  first_seen: number
  last_seen: number
  /** The bucket the finding was derived for, such as `ip:1.2.3.4`. */
  subject: string
  actor_user_id?: number
  username?: string
  ip?: string
  count: number
  summary: string
  status: AnomalyStatus
  evidence_event_ids: string[]
  request_ids?: string[]
}

export interface AnomaliesData {
  items: AnomalyItem[]
  generated_at?: number
}

/** One interception entry, projected from the administrator request-plugin
 * step already stored on a usage log. */
export type InterceptionKind =
  | 'plugin_processed'
  | 'review_passed'
  | 'review_failed_allowed'
  | 'review_invalid_allowed'
  | 'review_unreviewed'
  | 'keyword_blocked'
  | 'keyword_observed'
  | 'review_rejected'
  | 'prehash_blocked'
  | 'async_flagged'
  | 'auto_banned'
  | 'review_error'

export type InterceptionOutcome = 'passed' | 'blocked' | 'observed' | 'error'

export type ReviewJudgment =
  | 'confirmed'
  | 'review_failed'
  | 'invalid_verdict'
  | 'review_passed'
  | 'unreviewed'

export type ReviewStatus = ReviewJudgment

/** Full site-model result returned to root for an interception detail. */
export interface InterceptionReviewResult {
  model?: string
  verdict?: string
  category?: string
  raw_output?: string
  text?: string
  truncated?: boolean
  duration_ms?: number
  prompt_tokens?: number
  completion_tokens?: number
  quota?: number
  failure?: string
  policy?: string
  reused?: boolean
}

/** One durable request-plugin execution stored in the primary audit store. */
export interface InterceptionEntry {
  id?: number
  request_id: string
  user_id?: number
  token_id?: number
  token_name?: string
  group?: string
  ip?: string
  channel?: number
  channel_name?: string
  judgment?: ReviewJudgment
  released?: boolean
  not_forwarded?: boolean
  review_failure?: string
  review_verdict?: string
  review_model?: string
  review_category?: string
  review_raw_output?: string
  review_text?: string
  review_truncated?: boolean
  review_duration_ms?: number
  review_prompt_tokens?: number
  review_completion_tokens?: number
  review_quota?: number
  review_policy?: string
  review_reused?: boolean
  review?: InterceptionReviewResult | null
  review_status?: ReviewStatus
  /** Complete snapshot of the common usage-log entry, including JSON `other`. */
  log?: import('@/features/usage-logs/data/schema').UsageLog | null
  kind: InterceptionKind
  outcome: InterceptionOutcome
  instance: string
  name?: string
  plugin: string
  stage: string
  action?: string
  duration_ms?: number
  username?: string
  model_name?: string
  created_at: number
  match_count: number
  categories?: string[]
  error_class?: string
}

export interface InterceptionsData {
  items: InterceptionEntry[]
  /** Per-kind tally over the whole filtered set, not this page. */
  counts: Partial<Record<InterceptionKind, number>>
  /** Every entry the filters matched, so pages stay consistent. */
  total: number
  page: number
  page_size: number
  /** Kept for older responses; the primary-store endpoint does not scan logs. */
  scanned_logs?: number
  /** Kept for older responses; primary-store pagination is not scan-limited. */
  truncated?: boolean
}

export interface InterceptionFilters {
  judgment?: ReviewJudgment
  released?: boolean
  review?: 'reviewed' | 'flagged'
  request_id?: string
  kind?: InterceptionKind
  /**
   * Case-insensitive substring over the step's instance, plugin and stage, so
   * an operator can narrow the list to one rule instance without a new store.
   */
  source?: string
  /** Exact match on one finding category already stored with the step. */
  category?: string
  username?: string
  token_name?: string
  group?: string
  model_name?: string
  start_timestamp?: number
  end_timestamp?: number
  p?: number
  page_size?: number
}

export interface ApiEnvelope<T> {
  success: boolean
  message?: string
  code?: string
  data?: T
}
