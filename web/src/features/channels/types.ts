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
import { z } from 'zod'

import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'

import type { UpstreamEndpoint } from './lib/upstream-endpoints'

export type { StatisticsCoverage }

// ============================================================================
// Channel Schema & Types
// ============================================================================

const channelModelUnavailabilitySchema = z.object({
  upstream_model: z.string(),
  key_fingerprint: z.string(),
  status_code: z.number(),
  evidence: z.enum(['error_code', 'error_message']),
  observed_at: z.number(),
})

export type ChannelModelUnavailability = z.infer<
  typeof channelModelUnavailabilitySchema
>

export const channelUpstreamProtocolSchema = z.enum([
  'inherit',
  'messages',
  'chat',
  'responses',
  'gemini',
])

export type ChannelUpstreamProtocol = z.infer<
  typeof channelUpstreamProtocolSchema
>

export type KeyModelMappingMode = 'inherit' | 'overlay' | 'replace'

export const channelInfoSchema = z.object({
  model_unavailable: z.array(channelModelUnavailabilitySchema).optional(),
  key_entry_revision: z.number().optional(),
  is_multi_key: z.boolean().default(false),
  multi_key_size: z.number().default(0),
  multi_key_status_list: z.record(z.string(), z.number()).optional(),
  multi_key_disabled_reason: z.record(z.string(), z.string()).optional(),
  multi_key_disabled_time: z.record(z.string(), z.number()).optional(),
  // Key index -> models that key may serve. Absent or empty = every channel model.
  multi_key_models: z.record(z.string(), z.array(z.string())).optional(),
  multi_key_upstream_protocols: z
    .record(z.string(), channelUpstreamProtocolSchema)
    .optional(),
  // Key index -> user ID that exclusively owns the key. Absent = public key.
  multi_key_users: z.record(z.string(), z.number()).optional(),
  multi_key_polling_index: z.number().default(0),
  multi_key_mode: z.enum(['random', 'polling']).default('random'),
})

export type ChannelInfo = z.infer<typeof channelInfoSchema>

/** One limit of a balance, such as a usage window that resets. */
const channelBalanceWindowSchema = z.object({
  name: z.union([z.string(), z.record(z.string(), z.string())]),
  used: z.number(),
  limit: z.number(),
  unit: z.string().nullish(),
  /** Unix seconds. */
  resetAt: z.number().nullish(),
})

const channelBalanceResultSchema = z.object({
  /** In `currency`; null when the upstream reports only windows. */
  amount: z.number().nullish(),
  currency: z.string().nullish(),
  unlimited: z.boolean().nullish(),
  windows: z.array(channelBalanceWindowSchema).nullish(),
  /** The last failed query, kept beside the last good result. */
  error: z.string().nullish(),
})

export const channelBalanceDetailSchema = channelBalanceResultSchema.extend({
  /** The balance of each key of a multi-key channel, by key index. */
  keys: z.record(z.string(), channelBalanceResultSchema).nullish(),
})

export type ChannelBalanceWindow = z.infer<typeof channelBalanceWindowSchema>
export type ChannelBalanceResult = z.infer<typeof channelBalanceResultSchema>
export type ChannelBalanceDetail = z.infer<typeof channelBalanceDetailSchema>

export const channelSchema = z.object({
  id: z.number(),
  type: z.number(),
  key: z.string(),
  openai_organization: z.string().nullish(),
  test_model: z.string().nullish(),
  status: z.number(), // 1: enabled, 0: manual disabled, 2: auto disabled
  hidden: z.boolean().optional(),
  site_type: z.enum(['none', 'sub2api', 'newapi', '']).nullish(),
  name: z.string(),
  weight: z.number().nullish(),
  created_time: z.number(),
  test_time: z.number(),
  response_time: z.number(), // in milliseconds
  base_url: z.string().nullish(),
  other: z.string().default(''),
  balance: z.number().default(0), // in USD
  balance_updated_time: z.number(),
  balance_detail: channelBalanceDetailSchema.nullish(),
  models: z.string().default(''),
  group: z.string().default('default'),
  used_quota: z.number().default(0),
  model_mapping: z.string().nullish(),
  status_code_mapping: z.string().nullish(),
  priority: z.number().nullish(),
  auto_ban: z.number().nullish(),
  other_info: z.string().default(''),
  tag: z.string().nullish(),
  setting: z.string().nullish(),
  param_override: z.string().nullish(),
  header_override: z.string().nullish(),
  remark: z.string().default(''),
  max_input_tokens: z.number().default(0),
  channel_info: channelInfoSchema.default({
    is_multi_key: false,
    multi_key_size: 0,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  }),
  settings: z.string().default('{}'), // other_settings JSON
})

export type Channel = z.infer<typeof channelSchema>

// ============================================================================
// Channel Settings Types
// ============================================================================

export interface AccountPoolBinding {
  account_id: number
  priority?: number
  weight?: number
  enabled?: boolean
  models?: string[]
}

export interface AccountPoolConfig {
  platform: 'anthropic' | 'openai'
  account_ids?: number[]
  bindings?: AccountPoolBinding[]
  group_names?: string[]
  sticky_seconds?: number
}

export interface ChannelSettings {
  account_pool?: AccountPoolConfig | null
  base_urls?: string[]
  homepage_url?: string
  model_id_case_insensitive?: boolean | null
  max_concurrent_requests?: number
  upstream_first_byte_timeout_seconds?: number | null
  supported_endpoints?: UpstreamEndpoint[]
  model_endpoints?: Record<string, UpstreamEndpoint>
  gemini_upstream_auth?: '' | 'bearer'
  task_plugin_key?: string
  task_extend_plugin_keys?: string[]
  /** Request processing instance ids, in the order they run. */
  request_plugins?: string[]
  force_format?: boolean
  thinking_to_content?: boolean
  proxy?: string
  /** Egress node policy (design-proxy-mihomo-egress.md §4). */
  egress_node_mode?: 'direct' | 'include' | 'exclude'
  egress_node_refs?: string[]
  pass_through_body_enabled?: boolean
  responses_websocket_enabled?: boolean
  /** Skips automatic/all-channel health tests; normal traffic is unchanged. */
  no_health_probes?: boolean
  /**
   * Refuses recognized goal-triggered turns, such as Codex automatic goal
   * continuations. Only turns carrying the canonical turn_trigger signal are
   * recognized, so this is not complete coverage of goal-associated traffic.
   */
  deny_goal?: boolean
  avoid_after_429_enabled?: boolean
  avoid_after_429_threshold?: number
  avoid_after_429_cooldown_seconds?: number
  system_prompt?: string
  system_prompt_override?: boolean
  http_protocol?: 'auto' | 'http1' | string
  http2_connection_shards?: number
  tls_insecure_skip_verify?: boolean
}

export interface ChannelOtherSettings {
  azure_responses_version?: string
  vertex_key_type?: 'json' | 'api_key'
  vertex_project_id?: string
  vertex_api_version?: 'v1' | 'v1beta1'
  openrouter_enterprise?: boolean
  aws_key_type?: 'ak_sk' | 'api_key'
  aws_api_type?: 'invoke_model' | 'mantle'
  allow_service_tier?: boolean
  disable_store?: boolean
  allow_safety_identifier?: boolean
  allow_include_obfuscation?: boolean
  allow_inference_geo?: boolean
  allow_speed?: boolean
  claude_beta_query?: boolean
  ollama_openai_chat?: boolean
  disable_task_polling_sleep?: boolean
  upstream_model_update_check_enabled?: boolean
  upstream_model_update_auto_sync_enabled?: boolean
  upstream_model_update_ignored_models?: string[]
  upstream_model_update_last_check_time?: number
  upstream_model_update_last_detected_models?: string[]
  // Group -> models visible to that group. Absent or empty = every channel model.
  group_models?: Record<string, string[]>
  advanced_custom?: AdvancedCustomConfig
  /** The values of the bound plugin's channel settings (type 61). */
  plugin_config?: Record<string, unknown>
}

export interface AdvancedCustomConfig {
  advanced_routes?: AdvancedCustomRoute[]
}

export interface AdvancedCustomRoute {
  incoming_path?: string
  upstream_path?: string
  converter?: AdvancedCustomConverter
  models?: string[]
  auth?: AdvancedCustomRouteAuth
  pass_through_body_enabled?: boolean
}

export interface AdvancedCustomRouteAuth {
  type?: AdvancedCustomAuthType
  name?: string
  value?: string
}

export type AdvancedCustomConverter =
  | 'none'
  | 'anthropic_messages_to_openai_chat_completions'
  | 'openai_chat_completions_to_anthropic_messages'
  | 'openai_chat_completions_to_openai_responses'
  | 'openai_responses_to_openai_chat_completions'
  | 'openai_responses_to_gemini_generate_content'
  | 'gemini_generate_content_to_openai_chat_completions'
  | 'openai_chat_completions_to_gemini_generate_content'
  | 'claude_messages_to_openai_responses'
  | 'gemini_generate_content_to_openai_responses'

export type AdvancedCustomAuthType = 'none' | 'header' | 'query'

// ============================================================================
// API Response Types
// ============================================================================

export interface GetChannelsResponse {
  success: boolean
  message?: string
  data?: {
    items: Channel[]
    total: number
    page: number
    page_size: number
    type_counts?: Record<string, number>
  }
}

export interface SearchChannelsResponse {
  success: boolean
  message?: string
  data?: {
    items: Channel[]
    total: number
    type_counts?: Record<string, number>
  }
}

export interface GetChannelResponse {
  success: boolean
  message?: string
  data?: Channel
}

export interface ChannelOpsResponse {
  success: boolean
  message?: string
  data?: {
    retry_times: number
    request_policy?: {
      automatic_disable: boolean
      source: string
    }
  }
}

export const channelCheckinSummarySchema = z.object({
  channel_id: z.number().int().positive(),
  pending_action: z.string(),
  request_id: z.string(),
  result: z.string(),
  last_checked_at: z.number().int().nonnegative(),
  last_confirmed_at: z.number().int().nonnegative(),
  next_run_at: z.number().int().nonnegative(),
  balance: z.number().finite().nullish(),
  balance_unit: z.string().optional(),
  // Schedule fields. Older servers omit them; read them as optional here and
  // fall back to the server-side defaults in the schedule editor.
  account_id: z.number().int().positive().optional(),
  site_url: z.string().optional(),
  daily_time: z.string().optional(),
  time_zone: z.string().optional(),
  jitter_minutes: z.number().int().min(0).max(120).optional(),
  paused: z.boolean().optional(),
  human_reason: z.string().optional(),
})

export type ChannelCheckinSummary = z.infer<typeof channelCheckinSummarySchema>

export const channelCheckinScheduleSchema = z.object({
  daily_time: z
    .string()
    .regex(/^([01]\d|2[0-3]):[0-5]\d$/, 'Use HH:MM between 00:00 and 23:59'),
  time_zone: z.string().trim().min(1).max(64),
  jitter_minutes: z.number().int().min(0).max(120),
  paused: z.boolean(),
})

export type ChannelCheckinSchedule = z.infer<
  typeof channelCheckinScheduleSchema
>

export interface ChannelCheckinRequestResponse {
  request_id: string
  pending: boolean
  summary: ChannelCheckinSummary
}

/**
 * R64 admin-only upstream failure evidence, the top-level `upstream_error`
 * of the test response: `{status, code?, type?, message?, body?}`. The server
 * owns collection, redaction and the 4 KiB body bound; this client only reads
 * it, so nothing here is recomputed or widened.
 */
export interface ChannelTestUpstreamError {
  status: number | null
  code: string
  type: string
  message: string
  body: string
}

/** Server-owned reason codes for a manual test that found no testable key. */
export type ChannelTestKeyFailureReasonCode =
  | 'channel_has_no_keys'
  | 'key_does_not_allow_model'
  | 'disabled_by_administrator'
  | 'bound_to_another_user'
  | 'budget_exhausted'
  | 'budget_status_read_failed'
  | 'invalid_model_mapping'

export interface ChannelTestKeyFailureReason {
  code?: ChannelTestKeyFailureReasonCode
  /** One-based key numbers, as shown in the channel key editor. */
  keys?: number[]
  model?: string
}

/** Normalized diagnostic data passed from channel actions to the test dialog. */
export interface ChannelTestDiagnostic {
  upstreamStatus: number | null
  responseBody: string
  responseBodyTruncated: boolean
  /** R64 evidence, or null when this test produced no upstream error. */
  upstreamError: ChannelTestUpstreamError | null
  /** Key of the channel that served a manual test; -1 for a single-key channel. */
  keyIndex: number | null
  /** Operator name of that key, when the server knows one. */
  keyName: string | null
  /** Structured reasons when no key could be tested. */
  keyFailureReasons: ChannelTestKeyFailureReason[]
}

/**
 * Server-owned diagnostic fields remain optional for older responses. Channel
 * actions normalize them once before invoking UI callbacks. `upstream_status`,
 * `response_body` and `response_body_truncated` stay at the legacy 16 KiB
 * bound; the R64 `upstream_error` body is separately bounded to 4 KiB.
 */
export interface ChannelTestResponse {
  /** The actual upstream HTTP status; null when no upstream response arrived. */
  upstream_status?: number | null
  response_body?: string
  response_body_truncated?: boolean
  /** R64 top-level upstream failure evidence, when the test captured one. */
  upstream_error?: {
    status: number
    code?: string
    type?: string
    message?: string
    /** Redacted excerpt, at most 4096 UTF-8 bytes. */
    body?: string
  } | null
  success: boolean
  message?: string
  error_code?: string
  time?: number
  /** Key that served this test: -1 when the channel has one key. */
  key_index?: number
  /** Operator name of that key, when one is set. */
  key_name?: string
  /** Structured reasons when no key could be tested. */
  key_failure_reasons?: ChannelTestKeyFailureReason[]
  data?: {
    response_time?: number
    error?: string
  }
}

export interface ChannelBalanceResponse {
  success: boolean
  message?: string
  balance?: number
  balance_detail?: ChannelBalanceDetail | null
  currency?: string
  raw_response?: string
}

export interface FetchModelsResponse {
  success: boolean
  message?: string
  data?: string[]
  partial?: boolean
  results?: MultiKeyModelFetchResult[]
}

export interface CopyChannelResponse {
  success: boolean
  message?: string
  data?: {
    id: number
  }
}

// ============================================================================
// Multi-Key Management Types
// ============================================================================

/**
 * One channel/Key budget account, in station quota units. `remaining_quota` is
 * absent (or null) while the scope is unlimited; `exhausted` reports that an
 * enforced limit has no capacity left for the next request.
 */
export interface ChannelBudgetView {
  scope_type: 'channel' | 'key'
  scope_id: string
  channel_id: number
  ledger_enabled: boolean
  enabled: boolean
  limit_quota: number
  period_used_quota: number
  lifetime_used_quota: number
  reserved_quota: number
  remaining_quota?: number | null
  reset_epoch: number
  config_version: number
  accounting_started_at: number
  exhausted?: boolean
}

/** One key's budget view, nested in its stable allocation status. */
export type KeyQuotaView = ChannelBudgetView

export interface SetChannelBudgetParams {
  enabled: boolean
  limit_quota: number
  expected_config_version: number
}

export interface ResetChannelBudgetParams {
  expected_config_version: number
  operation_id: string
}

export interface KeyConcurrencyGroup {
  id: string
  name: string
  max_concurrent_requests: number
  assigned_keys: number
  /** Stable decimal IDs of every assigned allocation, sorted for echo. */
  member_key_ids?: string[]
  current: number | null
  scope: 'instance' | 'cluster'
  sample_time: number
}

/** One named pool submitted by a batch create. */
export interface BatchCreateConcurrencyGroupItem {
  name: string
  max_concurrent_requests: number
  key_entry_ids?: string[]
  append_keys?: { key: string; name?: string; remark?: string }[]
}

export interface KeyStatus {
  index: number
  /** Stable allocation ID as a decimal string; survives add, reorder, delete. */
  id?: string
  /** Allocation configuration revision this status was read at. */
  rev?: number
  status: number // 1: enabled, 2: manual disabled, 3: auto disabled
  disabled_time?: number
  reason?: string
  key_preview?: string
  // A nonempty saved list is always an allowlist, even with legacy all mode.
  // Empty lists use the channel catalog only when scope_mode is explicitly all.
  models?: string[]
  /**
   * Saved Key model names that may be tested, including names outside the
   * channel catalog; all-mode Keys without a saved list use channel models.
   * Absent from older servers; never broadens a nonempty saved list.
   */
  testable_models?: string[]
  // User that exclusively owns this key; absent or 0 = public key.
  user_id?: number
  username?: string
  scope_mode?: 'all' | 'allowlist'
  /** Stored Key map; the explicit mode determines inheritance. */
  model_mapping?: string
  model_mapping_mode?: KeyModelMappingMode
  effective_model_mapping?: string
  /** Null inherits the channel pool; zero is unlimited; positive is independent. */
  max_concurrent_requests?: number | null
  /** Shared named concurrency group ID (decimal string); empty/absent = own policy. */
  concurrency_group_id?: string
  /** Within-channel routing defaults; null uses priority 0 and weight 1. */
  priority?: number | null
  weight?: number | null
  /** Stable display name for this allocation; independent from the remark. */
  name?: string
  /** Stable operator note for this allocation; an empty string clears it. */
  remark?: string
  upstream_protocol?: ChannelUpstreamProtocol
  // Absent when the budget ledger is not available; never faked as unlimited.
  quota?: KeyQuotaView
}

export type MultiKeyConfirmAction = {
  type:
    | 'enable'
    | 'disable'
    | 'delete'
    | 'enable-all'
    | 'disable-all'
    | 'delete-disabled'
  keyIndex?: number
  /** Stable allocation ID for a single-entry action. */
  keyEntryId?: string
  expectedRev?: number
  /** Channel allocation-set revision shown when a bulk action was confirmed. */
  expectedRevision?: number
}

/** `set_key_configuration`: the new row revision and the allocation-set revision. */
export interface MultiKeyConfigurationResponse {
  success: boolean
  message?: string
  error_code?: string
  error_field?: string
  data?: {
    revision: number
    key_entry_id: string
    rev: number
    /** Authoritative channel model catalog after the save. */
    channel_models?: string[]
  }
}

export interface MultiKeyStatusResponse {
  success: boolean
  message?: string
  error_code?: string
  code?: string
  data?: {
    revision?: number
    keys: KeyStatus[]
    total: number
    page: number
    page_size: number
    total_pages: number
    enabled_count: number
    manual_disabled_count: number
    auto_disabled_count: number
    /** Current ledger activation, independent of the filtered rows. */
    quota_supported?: boolean
  }
}

export interface MultiKeyProtocolResponse {
  success: boolean
  message?: string
  data?: {
    revision: number
    key_entry_id: string
    key_revision?: number
    /** Compatibility with the initial persistence response. */
    rev?: number
    upstream_protocol: ChannelUpstreamProtocol
  }
}

/** One set of allocations an explicit dedup would merge. */
export interface MultiKeyDedupGroup {
  survivor_id: string
  entry_ids: string[]
  merged_period_used: number
  merged_lifetime_used: number
  limit_quota?: number | null
  /** Entries left out because they are busy; they stay as they are. */
  skipped: { id: string; reason: string }[]
}

/** Preview of a dedup, plus its apply summary when `apply` was true. */
export interface MultiKeyDedupResult {
  preview_token?: string
  revision?: number
  applied?: boolean
  groups: MultiKeyDedupGroup[]
  merged_groups?: number
  retired_entries?: number
  skipped_entries?: number
}

// ============================================================================
// API Request Parameters
// ============================================================================

export type ChannelSortBy =
  | 'id'
  | 'name'
  | 'priority'
  | 'balance'
  | 'response_time'
  | 'test_time'

export type ChannelSortOrder = 'asc' | 'desc'

export interface GetChannelsParams {
  p?: number
  page_size?: number
  status?: string // 'enabled', 'disabled', or empty for all
  type?: number
  group?: string
  id_sort?: boolean
  tag_mode?: boolean
  sort_by?: ChannelSortBy
  sort_order?: ChannelSortOrder
}

export interface SearchChannelsParams {
  keyword?: string
  group?: string
  model?: string
  status?: string
  type?: number
  id_sort?: boolean
  tag_mode?: boolean
  sort_by?: ChannelSortBy
  sort_order?: ChannelSortOrder
  p?: number
  page_size?: number
}

/** Lightweight channel projection for the fingerprint dropdown (admin only). */
export interface ChannelOption {
  id: number
  name: string
  models: string[]
}

export interface ChannelOptionsParams {
  /** 1-based page. */
  p?: number
  /** Defaults to 30; the server clamps values above 100. */
  page_size?: number
  /** Narrows by channel id, name or model. */
  keyword?: string
  /** False omits model catalogs while retaining the models:[] response shape. */
  include_models?: boolean
  /**
   * Channel ids outside the current page that must still resolve, so an
   * off-page selection keeps its label. Deduplicated and capped at 100 by the
   * server; extra ids are ignored.
   */
  ids?: string
}

export interface ChannelOptionsResponse {
  success: boolean
  message?: string
  data?: {
    items: ChannelOption[]
    page: number
    page_size: number
    /** Matching channels for the keyword, independent of the page window. */
    total: number
    /** True while more matching rows exist after this page. */
    has_more: boolean
  }
}

export interface ChannelTestParams {
  test_model?: string
}

export interface CopyChannelParams {
  suffix?: string
  reset_balance?: boolean
}

export type MultiKeyManageAction =
  | 'append_keys'
  | 'get_key_status'
  | 'get_concurrency_groups'
  | 'create_concurrency_group'
  | 'update_concurrency_group'
  | 'delete_concurrency_group'
  | 'batch_create_concurrency_groups'
  | 'set_key_concurrency_group'
  | 'disable_key'
  | 'enable_key'
  | 'enable_all_keys'
  | 'disable_all_keys'
  | 'delete_key'
  | 'delete_disabled_keys'
  | 'set_key_models'
  | 'set_key_model_mapping'
  | 'set_key_name'
  | 'set_key_remark'
  | 'set_key_protocol'
  | 'set_key_concurrency'
  | 'set_key_configuration'
  | 'set_key_routing'
  | 'set_key_user'
  | 'set_key_quota'
  | 'reset_key_quota'
  | 'deduplicate_keys'
  | 'reorder_keys'
  | 'fetch_key_models'
  | 'sync_key_models'

export interface MultiKeyManageParams {
  append_keys?: { key: string; name?: string; remark?: string }[]
  channel_id: number
  action: MultiKeyManageAction
  key_index?: number
  key_entry_id?: string
  expected_revision?: number
  key_entry_ids?: string[]
  preview_token?: string
  scope_mode?: 'all' | 'allowlist'
  page?: number
  page_size?: number
  status?: number // 1=enabled, 2=manual_disabled, 3=auto_disabled
  // get_key_status: empty or omitted reads every Key, 'none' reads Keys that
  // belong to no concurrency group, and any other value is a group id.
  concurrency_group_filter?: string
  upstream_protocol?: ChannelUpstreamProtocol // set_key_protocol: explicitly present; set_key_configuration
  models?: string[] // set_key_models: empty array clears; set_key_configuration
  secret?: string // set_key_configuration: empty preserves the saved credential
  model_mapping?: string // Empty replaces with no mapping in replace mode.
  preserve_models?: boolean // Explicit mapping-row ordering leaves model scope untouched.
  mode?: KeyModelMappingMode // Omission retains legacy overlay/clear semantics.
  add_models?: boolean // merge additions without replacing the current scope
  model_selections?: MultiKeyModelSelection[] // explicit per-Key discovery additions
  user_id?: number // set_key_user: 0 unbinds
  apply?: boolean // sync_key_models / deduplicate_keys: write the previewed result
  // set_key_quota / reset_key_quota
  expected_rev?: number
  remark?: string // set_key_remark: empty clears the note
  reason?: string // set_key_remark: omitted preserves, empty clears; nonempty requires a disabled Key
  max_concurrent_requests?: number | null // set_key_concurrency: explicit null restores inheritance
  // create/update/delete_concurrency_group and set_key_concurrency_group.
  group_id?: string
  concurrency_group_id?: string
  confirm_assigned?: boolean
  concurrency_groups?: BatchCreateConcurrencyGroupItem[]
  // set_key_routing: both fields are always present; null restores the default.
  priority?: number | null
  weight?: number | null
  name?: string // set_key_name: empty clears the name; the remark is untouched
  expected_config_version?: number
  enabled?: boolean
  limit_quota?: number
  operation_id?: string
}

/** Upstream models reported for one key by `fetch_key_models` / `sync_key_models`. */
export interface MultiKeyModelFetchResult {
  key_index: number
  key_entry_id?: string
  rev?: number
  key_preview?: string
  models?: string[]
  error?: string
  skipped?: boolean
}

export interface MultiKeyModelSelection {
  key_entry_id: string
  rev: number
  models: string[]
  /** How the selected models combine with this Key's saved list. */
  mode?: 'replace' | 'append'
}

/** `sync_key_models` preview: per-key candidates, never automatic additions. */
export interface MultiKeyModelSyncResult {
  revision?: number
  preview_token?: string
  results: MultiKeyModelFetchResult[]
  added_models: string[]
  channel_models?: string[]
  applied: boolean
}

export interface BatchDeleteParams {
  ids: number[]
}

export interface BatchSetTagParams {
  ids: number[]
  tag: string | null
}

export interface TagOperationParams {
  tag: string
  new_tag?: string
  priority?: number
  weight?: number
  model_mapping?: string
  models?: string
  groups?: string
}

// ============================================================================
// Form Data Types
// ============================================================================

export interface ChannelFormData {
  name: string
  site_type?: 'none' | 'sub2api' | 'newapi'
  type: number
  base_url: string
  key: string
  openai_organization?: string
  models: string
  group: string
  model_mapping?: string
  priority?: number
  weight?: number
  test_model?: string
  auto_ban?: number
  status: number
  status_code_mapping?: string
  tag?: string
  remark?: string
  setting?: string
  param_override?: string
  header_override?: string
  settings?: string
  other?: string
  // Multi-key specific
  multi_key_mode?: 'single' | 'batch' | 'multi_to_single'
  multi_key_type?: 'random' | 'polling'
  batch_add_set_key_prefix_2_name?: boolean
}

//
// Update (PUT /api/channel/) adds a few control fields on top of the channel
// payload: `key_mode` decides append/replace for multi-key channels and
// `to_multi_key` converts a single-key channel into a multi-key one, using
// `multi_key_mode` for the resulting key selection strategy.
//
export interface ChannelUpdateRequest extends Partial<Channel> {
  expected_revision?: number
  key_mode?: 'append' | 'replace'
  to_multi_key?: boolean
  multi_key_mode?: 'random' | 'polling'
}

// ============================================================================
// Add Channel Request (special structure)
// ============================================================================

export interface AddChannelRequest {
  mode: 'single' | 'batch' | 'multi_to_single'
  multi_key_mode?: 'random' | 'polling'
  batch_add_set_key_prefix_2_name?: boolean
  channel: Partial<Channel>
}

// ============================================================================
// Channel usage statistics
// ============================================================================

export interface ChannelUsageSummary {
  channel_id: number
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  quota: number
  coverage?: StatisticsCoverage
}

export interface ChannelModelUsage {
  model_name: string
  enabled: boolean
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  quota: number
  last_used_at: number
}

export interface ChannelUsageDetail extends ChannelUsageSummary {
  models: ChannelModelUsage[]
}

/**
 * One persisted fingerprint measurement of an exact channel/model pair. A
 * measurement only describes the configuration it was sampled under, so
 * `fresh` and `revision` decide whether an action may still use it.
 */
export interface ChannelModelFingerprintSnapshot {
  model_name: string
  effective_upstream_model: string
  requested_match_percent: number | null
  top_matched_model: string
  top_match_percent: number | null
  is_routed_mismatch: boolean
  sampled_at: number
  status: string
  error_code: string
  fresh: boolean
  revision: string
  /** Bank identity the measurement was scored against; empty when unrecorded. */
  bank_version?: string
  bank_sha256?: string
  detector_sha256?: string
}

/** The exact correction the server would save; it never mutates the channel. */
export interface ChannelFingerprintMappingPreview {
  revision: string
  model_name: string
  detected_model: string
  effective_upstream_model: string
  previous_target: string | null
  overwrite_required: boolean
  remove_requested: boolean
  models: string[]
  model_mapping: Record<string, string>
}

/** Which coordinator produced a live concurrency sample. */
export type ChannelConcurrencyScope = 'cluster' | 'instance'

/**
 * One channel's live attempt sample from `GET /api/channel/concurrency`.
 * `current` is null when the sample is unavailable — never a stand-in for a
 * real zero. `limit` is null for an unlimited channel, so the UI shows the
 * current count without inventing a cap.
 */
export interface ChannelConcurrencyEntry {
  id: number
  current: number | null
  limit: number | null
  scope: ChannelConcurrencyScope
  /** Coordinator/server clock, Unix milliseconds. */
  sample_time: number
  /** Shared-pool live count when requested; null means the requested sample is unavailable. */
  shared?: number | null
  /** Per-Key samples when requested; omitted when not sampled. */
  keys?: ChannelConcurrencyKeyEntry[]
}

export interface ChannelConcurrencyKeyEntry {
  id: string
  current: number | null
  limit: number | null
  pool: 'key' | 'shared' | 'unlimited'
}
