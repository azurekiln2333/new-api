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
/**
 * Type definitions for usage logs
 */
import type { RequestRuleTrace } from '@/features/pricing/lib/billing-expr'
import type { PolicyEvent } from '@/features/system-settings/request-policies/api'
import type { LocalizedTextValue } from '@/lib/localized-text'
import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'

import type { UsageLog } from './data/schema'
// ============================================================================
// Log Category Types
// ============================================================================

/**
 * Log category for different log types
 */
export type LogCategory = 'common' | 'drawing' | 'task'

// ============================================================================
// Filter Types
// ============================================================================

/**
 * Common filters (shared across all log types)
 */
export interface CommonFilters {
  startTime?: Date
  endTime?: Date
  channel?: string
}

/**
 * Common logs specific filters
 */
export interface CommonLogFilters extends CommonFilters {
  model?: string
  token?: string
  group?: string
  username?: string
  requestId?: string
  upstreamRequestId?: string
  match?: LogTextMatchMode
  auditFilter?: LogAuditFilter
}

/**
 * Drawing logs specific filters
 */
export interface DrawingLogFilters extends CommonFilters {
  mjId?: string
}

/**
 * Task logs specific filters
 */
export interface TaskLogFilters extends CommonFilters {
  taskId?: string
}

/**
 * How the usage-log text filters compare stored values. Fuzzy (contains) is the
 * default; exact only matches the whole value.
 */
export type LogTextMatchMode = 'fuzzy' | 'exact'

/**
 * Union type for all log filters
 */
export type LogFilters = CommonLogFilters | DrawingLogFilters | TaskLogFilters

// ============================================================================
// Common Logs Additional Types
// ============================================================================

/**
 * Parsed data from the 'other' field in usage logs
 */
export interface ChannelAffinityInfo {
  rule_name?: string
  selected_group?: string
  key_source?: string
  key_path?: string
  key_key?: string
  key_hint?: string
  key_fp?: string
  using_group?: string
}

export const USAGE_BILLING_PATH = {
  LOCAL: 'local',
  UPSTREAM: 'upstream',
  OPENAI: 'billing-usage-openai',
  OPENAI_ESTIMATED: 'billing-usage-openai-estimated',
  ANTHROPIC: 'billing-usage-anthropic',
  ANTHROPIC_ESTIMATED: 'billing-usage-anthropic-estimated',
  GEMINI: 'billing-usage-gemini',
  GEMINI_ESTIMATED: 'billing-usage-gemini-estimated',
} as const

export type UsageBillingPath =
  (typeof USAGE_BILLING_PATH)[keyof typeof USAGE_BILLING_PATH]

export interface ToolSurchargeItem {
  name: string
  count: number
  price: number
}

/** One change a request processing plugin made, as the log owner sees it. */
export type RequestPluginRecordChange = {
  op: string
  path: string
  /** Set for move and copy: where the value came from. */
  from?: string
  /** The new value, when it is safe to show. */
  value?: unknown
  /** Otherwise the kind of value and its length. */
  type?: string
  length?: number
  /** The channel's own settings ran later and replaced this change. */
  overridden?: boolean
}

/**
 * What a plugin did with one attachment of the request. The record never
 * holds the file's name or content.
 */
export type RequestPluginRecordAttachment = {
  kind: string
  mime: string
  /** checked, truncated (only the first part was read) or unchecked. */
  status: string
  /** Why an unchecked attachment was left out, when known. */
  reason?: string
  /** The plugin replaced the attachment's text. */
  rewritten?: boolean
}

/** What one request processing plugin did to a request, public on the log. */
export type RequestPluginRecordEntry = {
  plugin: string
  name?: LocalizedTextValue
  stage: string
  changes?: RequestPluginRecordChange[]
  more_changes?: number
  headers?: {
    set?: string[]
    remove?: string[]
    /** Header names the channel's own settings replaced afterwards. */
    overridden?: string[]
  }
  reasoning_effort?: string
  media?: {
    index: number
    from: { mime: string; bytes: number }
    to: { mime: string; bytes: number }
    lossless?: boolean
  }[]
  findings?: { rule?: string; category?: string; count: number }[]
  notice?: LocalizedTextValue
  rejected?: { code: string }
  /** How many parts of the answer a reply check masked. */
  masked?: number
  /** The plugin could not read the request body or the answer, so it did not run. */
  unchecked?: boolean
  /** With unchecked: the audio input of a Realtime session went unchecked. */
  audio?: boolean
  /** The attachments the plugin looked at, in request order. */
  attachments?: RequestPluginRecordAttachment[]
  more_attachments?: number
}

/**
 * The final error message the gateway sent to the API client. Administrators
 * can compare it with the separately recorded upstream failure.
 */
export interface GatewayErrorInfo {
  message: string
  /** The gateway's own HTTP status; absent when none was produced. */
  status?: number
}

/**
 * The provider's own failure, recorded before the gateway projected a safe
 * message for the client. `body` is a bounded excerpt (4 KiB) with credentials
 * removed, so it can be longer than what the client received.
 */
export interface UpstreamErrorInfo {
  /** The received upstream HTTP status. */
  status: number
  /** The provider's error code, when its envelope carried one. */
  code?: string
  /** The provider's error type. */
  type?: string
  /** The provider's own error message. */
  message?: string
  /** Bounded, credential-free excerpt of the upstream response body. */
  body?: string
}

/** The record ends with a count of the entries left out, when it was cut. */
export type RequestPluginRecordItem =
  | RequestPluginRecordEntry
  | { truncated: number }

/** One request processing run as administrators see it. */
export type RequestPluginAdminStep = {
  /**
   * What the step itself did: `reject` stopped the request, `continue` let it
   * through, `stop` ended a reply check, `fail` / `unchecked` did nothing.
   * Written only under admin_info.
   */
  action?: 'reject' | 'continue' | 'stop' | 'fail' | 'unchecked' | string
  instance: string
  name?: string
  plugin: string
  version?: string
  stage: string
  action?: string
  /**
   * Set only when a rule actually matched: `reject` for a block and `observe`
   * for a hit the rule let through. Absent on every step that did not match.
   * Written by the relay only, under admin_info, never in the public record.
   */
  hit_action?: 'reject' | 'observe' | string
  /**
   * How the site model review settled a step: `confirmed` when the model
   * judged the text violating, `review_passed` when it allowed it,
   * `review_failed` / `invalid_verdict` when the verdict could not be used.
   * Written only under admin_info.
   */
  judgment?:
    | 'invalid_verdict'
    | 'review_failed'
    | 'confirmed'
    | 'review_passed'
    | string
  /** Set when the relay released the request although a rule matched it. */
  released?: boolean
  effects?: number
  duration_ms?: number
  error?: string
  error_class?: string
  rule?: string
  rule_id?: string
  findings?: { rule: string; category?: string; count: number }[] | null
  /** Fixed server-owned review data, present only in administrator steps. */
  review?: {
    model: string
    verdict?: string
    category?: string
    failure?: string
    /** The actual handling chosen by the host: reject or allow. */
    policy?: 'reject' | 'allow' | string
    /** True when the text sent to the review model was cut to fit. */
    truncated?: boolean
    /** True when the verdict came from a cached review of the same text. */
    reused?: boolean
  }
}

/**
 * Capture state of the original prompt/messages of one request. `status`
 * describes what was stored, not whether the request succeeded.
 */
export type RequestContentStatus =
  | 'recorded'
  | 'truncated'
  | 'no_content'
  | 'unsupported'
  | 'invalid'
  | 'unavailable'
  | 'disabled'
  | 'storage_failed'

/**
 * Lightweight request-content reference kept on a log. The text itself is only
 * fetched from the detail endpoint while an authorized dialog is open.
 */
export interface RequestContentMetadata {
  ref?: string
  status?: RequestContentStatus | string
  captured_bytes?: number
  truncated?: boolean
  session_id?: string
  turn?: number
  body_sha256?: string
}

/**
 * `GET /api/log/request/:ref`. The server omits the payload when nothing was
 * stored, and only returns content for an existing associated log.
 */
export interface LogRequestContent {
  ref: string
  request_id: string
  submit_node_name?: string
  status?: RequestContentStatus | string
  captured_bytes?: number
  truncated?: boolean
  payload?: unknown | null
  session_id?: string
  turn?: number
  body_sha256?: string
}

export interface RequestSessionMessage {
  index: number
  role: string
  raw_sha256: string
  canon_sha256: string
  bytes: number
  reused: boolean
}

export interface RequestSessionTurn {
  /** Compatibility display value; turn_seq owns ordering and identity. */
  turn: number
  turn_seq: number
  request_id: string
  ref: string
  created_at: number
  status: string
  total_bytes: number
  body_sha256: string
  messages: RequestSessionMessage[]
  findings: unknown[]
}

export interface RequestSessionWindow {
  turns: RequestSessionTurn[]
  next_cursor: string
  has_more: boolean
  context: { turns: RequestSessionTurn[] }
}

export interface LogOtherData {
  admin_info?: {
    request_policy?: PolicyEvent[]
    request_plugins?: RequestPluginAdminStep[]
    review_call?: {
      review_model: string
      source_request_id: string
      outcome: string
    }
    is_multi_key?: boolean
    multi_key_index?: number
    /** Selected allocation snapshot; old logs retain only their recorded index. */
    key_entry_id?: string
    key_name?: string
    key_remark?: string
    use_channel?: number[]
    local_count_tokens?: boolean
    usage_billing_path?: UsageBillingPath | string
    channel_affinity?: ChannelAffinityInfo
    // Top-up audit fields (type=1, admin only)
    payment_method?: string
    callback_payment_method?: string
    caller_ip?: string
    server_ip?: string
    version?: string
    /** The instance that processed this log event; never backfilled from a task. */
    node_name?: string
    /** The instance that originally submitted an asynchronous request. */
    submit_node_name?: string
    /** A reference plus capture metadata; never the prompt text itself. */
    request_content?: RequestContentMetadata
    // Operator identity for audit logs (type=3, admin only)
    admin_username?: string
    admin_id?: number | string
    admin_role?: number
    auth_method?: 'session' | 'access_token' | string
    // Quota saturation marker: set when a quota conversion clamped at the
    // supported single-request bound (overflow/underflow) or hit a NaN fallback while computing
    // this request's charge. Admin-only (nested under admin_info).
    quota_saturation?: {
      op: string
      kind: 'overflow' | 'underflow' | 'nan'
      original: number
      clamped: number
    }
    // Reject / intercept reason (admin only)
    reject_reason?: string
    // Present only when the gateway recorded a successful error write.
    gateway_error?: GatewayErrorInfo
    // The provider's own refusal, captured before the client-safe projection.
    upstream_error?: UpstreamErrorInfo
    task_plugin?: TaskPluginInfo
  }
  root_info?: {
    task_plugin?: TaskPluginRuntimeInfo
    upstream_task_id?: string
    node_name?: string
  }
  // Structured log content: English source keys plus params, rendered in the
  // viewer's language. `content` keeps the English text for older clients.
  content_parts?: {
    key: string
    params?: Record<string, string | number | boolean>
  }[]
  // Language-independent operation descriptor (audit/login logs).
  // Frontend renders localized content from action + params via i18n templates.
  op?: {
    action?: string
    params?: Record<string, string | number | boolean | string[]>
  }
  // Operation audit details written by the admin-audit fallback in authHelper (type=3, admin only)
  audit_info?: {
    method?: string
    route?: string
    path?: string
    status?: number
    success?: boolean
    params?: Record<string, string>
  }
  // Login audit fields (type=7); visible to the log owner
  login_method?: string
  user_agent?: string
  request_path?: string
  request_conversion?: string[]
  ws?: boolean
  audio?: boolean
  audio_input?: number
  audio_output?: number
  text_input?: number
  text_output?: number
  cache_tokens?: number
  image_cache_tokens?: number
  billing_tokens?: Record<string, number>
  cache_creation_tokens?: number
  cache_creation_tokens_5m?: number
  cache_creation_tokens_1h?: number
  cache_creation_tokens_12h?: number
  claude?: boolean
  model_ratio?: number
  completion_ratio?: number
  model_price?: number
  group_ratio?: number
  user_group_ratio?: number
  cache_ratio?: number
  cache_creation_ratio?: number
  cache_creation_ratio_5m?: number
  cache_creation_ratio_1h?: number
  cache_creation_ratio_12h?: number
  is_model_mapped?: boolean
  upstream_model_name?: string
  // Diagnostic only. Whether the names disagree is derived in the UI via
  // isResponseModelMismatch so old rows follow the current comparison rule.
  response_model?: {
    requested_model: string
    upstream_model: string
    returned_model: string
  }
  /** Actual received upstream HTTP status, independent of gateway output. */
  upstream_status?: number
  /** Last non-empty service tier reported by the upstream response. */
  upstream_service_tier?: string
  audio_ratio?: number
  audio_completion_ratio?: number
  frt?: number
  // Tiered (expression-based) billing fields, set by backend when
  // billing_mode === 'tiered_expr'. expr_b64 is the base64-encoded billing
  // expression; the matched tier and request-rule traces come from the actual
  // settlement run.
  billing_mode?: string
  billing_unit?: 'token' | 'request'
  fixed_price?: number
  image_count?: number
  expr_b64?: string
  matched_tier?: string
  request_rules?: RequestRuleTrace[]
  usage_facts?: Record<string, string | number>
  reasoning_effort?: string
  image?: boolean
  image_ratio?: number
  image_output?: number
  web_search?: boolean
  web_search_call_count?: number
  web_search_price?: number
  file_search?: boolean
  file_search_call_count?: number
  file_search_price?: number
  tool_surcharges?: ToolSurchargeItem[]
  audio_input_seperate_price?: boolean
  audio_input_token_count?: number
  audio_input_price?: number
  image_generation_call?: boolean
  image_generation_call_price?: number
  image_generation_call_count?: number
  is_system_prompt_overwritten?: boolean
  po?: string[]
  request_plugins?: RequestPluginRecordItem[]
  billing_source?: string
  group?: string
  stream_status?: {
    status?: string
    end_reason?: string
    error_count?: number
    end_error?: string
    errors?: string[]
  }
  // Violation fee fields
  violation_fee?: boolean
  violation_fee_code?: string
  violation_fee_marker?: string
  fee_quota?: number
  // Task-related fields (for refund logs, type=6)
  is_task?: boolean
  // The submitting request returned the task result itself (an immediate
  // result, or an OpenAI Images request the gateway waited on).
  task_sync?: boolean
  // The inline result was not persisted, so no artifact can be retrieved.
  result_discarded?: boolean
  task_id?: string
  reason?: string
  // Subscription billing fields
  subscription_plan_id?: string
  subscription_plan_title?: string
  subscription_id?: string
  subscription_pre_consumed?: number
  subscription_post_delta?: number
  subscription_consumed?: number
  subscription_remain?: number
  subscription_total?: number
}

/** Durable consume-event rates, already normalized per minute by the server. */
export interface LogRatePoint {
  timestamp: number
  rpm: number
  tpm: number
}

/**
 * Log statistics data
 */
export interface LogStatistics {
  quota: number
  // These cards retain their existing last-60-second window.
  rpm: number
  tpm: number
  // Present only when include_rates=true; timestamps and bucket size use seconds.
  rates?: LogRatePoint[]
  // Start-anchored buckets; the final bucket can cover fewer seconds.
  bucket_seconds?: number
  // Cache-read tokens and the total input tokens under settlement semantics.
  // Null means cache metadata is unavailable, not a known zero.
  // The header card derives the cache hit rate from these two totals.
  cache_read_tokens?: number | null
  input_tokens?: number | null
}

// ============================================================================
// Drawing Logs (MjProxy) Types
// ============================================================================

export interface MidjourneyLog {
  id: number
  user_id: number
  channel_id: number
  code: number
  mj_id: string
  action: string // IMAGINE, UPSCALE, VARIATION, etc. (backend field name)
  submit_time: number // milliseconds
  finish_time?: number // milliseconds
  start_time?: number // milliseconds
  fail_reason?: string
  progress: string
  prompt: string
  prompt_en?: string
  description?: string
  buttons?: string
  properties?: string
  image_url?: string
  status: string // NOT_START, SUBMITTED, IN_PROGRESS, SUCCESS, FAILURE, MODAL
  other?: string
  created_at?: number
  updated_at?: number
}

// ============================================================================
// Task Logs Types
// ============================================================================

export interface TaskLog {
  id: number
  user_id: number
  username?: string
  platform: string // suno, kling, runway, etc.
  task_id: string
  action: string // MUSIC, LYRICS, GENERATE, TEXT_GENERATE, etc.
  channel_id: number
  group: string
  quota: number
  submit_time: number // seconds
  start_time?: number // seconds
  finish_time?: number // seconds
  progress?: string
  progress_message_en?: string
  data?: unknown
  properties?: {
    input?: string
    upstream_model_name?: string
    origin_model_name?: string
  }
  legacy_video_available?: boolean
  // A synchronous result returned inline and never persisted; artifact
  // retrieval is not offered for it.
  result_discarded?: boolean
  fail_reason?: string
  status: string // NOT_START, SUBMITTED, IN_PROGRESS, SUCCESS, FAILURE, QUEUED, UNKNOWN
  admin_info?: {
    request_id?: string
    request_path?: string
    task_plugin?: TaskPluginInfo
  }
  root_info?: {
    task_plugin?: TaskPluginRuntimeInfo
    upstream_task_id?: string
    node_name?: string
  }
  created_at?: number
  updated_at?: number
}

export interface TaskPluginInfo {
  key: string
  name: string
  version?: string
  author?: TaskPluginAuthor
}

export interface TaskPluginAuthor {
  name: string
  url?: string
}

export interface TaskPluginRuntimeInfo {
  key: string
  version: string
  api_version: number
  generation: number
}

export type TaskArtifactType = 'image' | 'video' | 'audio' | 'file'

export interface TaskArtifact {
  key: string
  type: TaskArtifactType
  mime_type?: string
  content_url: string
}

export interface AudioClip {
  clip_id?: string
  id?: string
  title?: string
  tags?: string
  duration?: number
  audio_url?: string
  image_url?: string
  image_large_url?: string
  metadata?: {
    tags?: string
    duration?: number
  }
}

export interface TaskArtifactProjection {
  artifacts: TaskArtifact[]
  legacyContentUrl?: string
  legacyAudioClips?: AudioClip[]
}

export interface TaskArtifactsResponse {
  success: boolean
  message?: string
  code?: string
  data?: {
    artifacts?: unknown
    legacy_content_url?: unknown
    legacy_audio_clips?: unknown
  }
}

// ============================================================================
// Common Log Types
// ============================================================================

export type AdminLogUserScope = 'all' | 'self' | 'others'

/** Administrator security audit outcome filter over recorded request steps. */
export type LogAuditFilter =
  | 'word_blocked'
  | 'word_observed'
  | 'review_rejected'
  | 'review_allowed'
  | 'review_failed'

export const LOG_AUDIT_FILTER_VALUES: readonly LogAuditFilter[] = [
  'word_blocked',
  'word_observed',
  'review_rejected',
  'review_allowed',
  'review_failed',
]

export function isLogAuditFilter(value: unknown): value is LogAuditFilter {
  return (
    typeof value === 'string' &&
    (LOG_AUDIT_FILTER_VALUES as readonly string[]).includes(value)
  )
}

export interface GetLogsParams {
  p?: number
  page_size?: number
  user_scope?: AdminLogUserScope
  type?: number
  username?: string
  token_name?: string
  model_name?: string
  start_timestamp?: number
  end_timestamp?: number
  channel?: number
  group?: string
  request_id?: string
  upstream_request_id?: string
  match_mode?: LogTextMatchMode
  audit_filter?: LogAuditFilter
}

export interface GetLogsResponse {
  success: boolean
  message?: string
  data?: {
    items: UsageLog[] | MidjourneyLog[] | TaskLog[]
    total: number
    page: number
    page_size: number
  }
}

export interface GetLogStatsParams {
  include_rates?: boolean
  user_scope?: AdminLogUserScope
  type?: number
  username?: string
  token_name?: string
  model_name?: string
  start_timestamp?: number
  end_timestamp?: number
  channel?: number
  group?: string
  request_id?: string
  upstream_request_id?: string
  match_mode?: LogTextMatchMode
  audit_filter?: LogAuditFilter
}

export interface GetLogStatsResponse {
  success: boolean
  message?: string
  data?: LogStatistics
  coverage?: StatisticsCoverage
}

// ============================================================================
// Drawing Log Types
// ============================================================================

export interface GetMidjourneyLogsParams {
  p?: number
  page_size?: number
  channel_id?: string
  mj_id?: string
  start_timestamp?: number
  end_timestamp?: number
}

// ============================================================================
// Task Log Types
// ============================================================================

export interface GetTaskLogsParams {
  p?: number
  page_size?: number
  channel_id?: string
  task_id?: string
  start_timestamp?: number
  end_timestamp?: number
}

// ============================================================================
// Fetch Logs Configuration
// ============================================================================

/**
 * Configuration for fetching logs by category
 */
export interface FetchLogsConfig {
  logCategory: LogCategory
  isAdmin: boolean
  userScope?: AdminLogUserScope
  signal?: AbortSignal
  page: number
  pageSize: number
  searchParams: Record<string, unknown>
  columnFilters: Array<{ id: string; value: unknown }>
}

// ============================================================================
// User Info Types
// ============================================================================

export interface UserInfo {
  id: number
  username: string
  display_name?: string
  quota: number
  used_quota: number
  request_count: number
  group?: string
  aff_code?: string
  aff_count?: number
  aff_quota?: number
  remark?: string
}
