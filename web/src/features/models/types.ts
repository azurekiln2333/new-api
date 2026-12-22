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

import type {
  PriorityChange,
  PriorityMove,
} from '@/features/channels/lib/channel-priority-order'

// ============================================================================
// Model Types
// ============================================================================

/**
 * Bound channel information
 */
export interface BoundChannel {
  name: string
  type: number
}

/**
 * Model entity from API
 */
export type ModelSquareState = 'visible' | 'unavailable' | 'hidden' | 'partial'

export interface Model {
  square_state?: ModelSquareState
  has_metadata?: boolean
  configured_channel_count?: number
  id: number
  model_name: string
  description?: string
  icon?: string
  tags?: string
  vendor_id?: number
  endpoints?: string
  supported_endpoints?: string[]
  status: number
  sync_official: number
  created_time: number
  updated_time: number
  name_rule: number
  // Runtime fields
  bound_channels?: BoundChannel[]
  enable_groups?: string[]
  quota_types?: number[]
  matched_models?: string[]
  matched_count?: number
}

/**
 * Vendor entity from API
 */
export interface Vendor {
  model_count?: number
  version?: string
  id: number
  name: string
  description?: string
  icon?: string
  status: number
  created_time: number
  updated_time: number
}

/**
 * Prefill group entity
 */
export interface PrefillGroup {
  id: number
  name: string
  type: 'model' | 'tag' | 'endpoint'
  items: string | string[]
  description?: string
}

// ============================================================================
// API Request/Response Types
// ============================================================================

/**
 * Get models list parameters
 */
export interface GetModelsParams {
  square_state?: ModelSquareState
  include_channel_models?: boolean
  p?: number
  page_size?: number
  vendor?: string // vendor ID to filter by
  status?: string // filter by status
  sync_official?: string // filter by sync_official status
}

/**
 * Search models parameters
 */
export interface SearchModelsParams {
  square_state?: ModelSquareState
  include_channel_models?: boolean
  keyword?: string
  vendor?: string // vendor ID to filter by
  status?: string // filter by status
  sync_official?: string // filter by sync_official status
  p?: number
  page_size?: number
}

/**
 * Get models response
 */
export interface GetModelsResponse {
  success: boolean
  message?: string
  data?: {
    items: Model[]
    total: number
    page: number
    page_size: number
    vendor_counts?: Record<string, number>
  }
}

/**
 * Get model detail response
 */
export interface GetModelResponse {
  success: boolean
  message?: string
  data?: Model
}

/**
 * Get vendors response
 */
export interface GetVendorsResponse {
  success: boolean
  message?: string
  data?: {
    items: Vendor[]
    total: number
    page: number
    page_size: number
  }
}

/**
 * Get vendor response
 */
export interface GetVendorResponse {
  success: boolean
  message?: string
  data?: Vendor
}

/**
 * Sync diff data
 */
export type MetadataSyncField =
  | 'description'
  | 'icon'
  | 'tags'
  | 'vendor'
  | 'endpoints'
  | 'name_rule'
  | 'status'
export type MetadataSyncValues = {
  description: string
  icon: string
  tags: string
  vendor: string
  endpoints: string
  name_rule: number
  status: number
}
export type MetadataSyncCandidate = {
  model_name: string
  kind:
    | 'create'
    | 'update'
    | 'unchanged'
    | 'blocked'
    | 'missing_upstream'
    | 'missing_vendor'
  scope: 'site' | 'catalog'
  record_version: string
  fields: Array<{
    field: MetadataSyncField
    local: string | number
    upstream: string | number
  }>
  upstream?: MetadataSyncValues
  vendor_to_create?: string
}
export type MetadataSyncSource = {
  locale: SyncLocale
  models_url: string
  vendors_url: string
  version: string
}
export type MetadataSyncPreview = {
  source: MetadataSyncSource
  candidates: MetadataSyncCandidate[]
}
export type MetadataSyncSelection = {
  model_name: string
  record_version: string
  create: boolean
  fields: MetadataSyncField[]
}
export type MetadataSyncRequest = {
  locale: SyncLocale
  source_version: string
  selections: MetadataSyncSelection[]
}
export type MetadataSyncResult = {
  created_models: string[]
  updated_models: MetadataSyncSelection[]
  created_vendors: string[]
}
export interface SyncUpstreamResponse {
  success: boolean
  message?: string
  data?: MetadataSyncResult
}
export interface PreviewUpstreamDiffResponse {
  success: boolean
  message?: string
  data?: MetadataSyncPreview
}

/**
 * Missing models response
 */
export interface MissingModelsResponse {
  success: boolean
  message?: string
  data?: string[]
}

/**
 * Prefill groups response
 */
export interface PrefillGroupsResponse {
  success: boolean
  message?: string
  data?: PrefillGroup[]
}

// ============================================================================
// Form Data Types
// ============================================================================

/**
 * Model form schema
 */
export const modelFormSchema = z.object({
  id: z.number().optional(),
  model_name: z.string().min(1, 'Model name is required'),
  description: z.string().default(''),
  icon: z.string().default(''),
  tags: z.array(z.string()).default([]),
  vendor_id: z.number().optional(),
  endpoints: z.string().default(''),
  name_rule: z.number().min(0).max(3).default(0),
  status: z.boolean().default(true),
  sync_official: z.boolean().default(true),
})

export type ModelFormValues = z.infer<typeof modelFormSchema>

/**
 * Vendor form schema
 */
export const vendorFormSchema = z.object({
  id: z.number().optional(),
  name: z
    .string()
    .trim()
    .min(1, 'Vendor name is required')
    .max(128, 'Vendor name and icon must not exceed 128 characters.'),
  description: z.string().default(''),
  icon: z
    .string()
    .max(128, 'Vendor name and icon must not exceed 128 characters.')
    .default(''),
  version: z.string().optional(),
})

export type VendorFormValues = z.infer<typeof vendorFormSchema>

/**
 * Prefill group form schema
 */
export const prefillGroupFormSchema = z.object({
  id: z.number().optional(),
  name: z.string().min(1, 'Group name is required'),
  description: z.string().optional(),
  type: z.enum(['model', 'tag', 'endpoint']),
  items: z.union([z.string(), z.array(z.string())]),
})

export type PrefillGroupFormValues = z.infer<typeof prefillGroupFormSchema>

// ============================================================================
// Utility Types
// ============================================================================

/**
 * Name rule type
 */
export type NameRule = 0 | 1 | 2 | 3 // exact, prefix, contains, suffix

/**
 * Model status type
 */
export type ModelStatus = 0 | 1 // disabled, enabled

/**
 * Quota type
 */
export type QuotaType = 0 | 1 // usage-based, per-call

/**
 * Sync locale
 */
export type SyncLocale = 'zh' | 'zh-CN' | 'en' | 'ja'

/**
 * Sync upstream source
 */
export type SyncSource = 'official'

// ============================================================================
// Model Channel Priority Types
// ============================================================================

export type ModelChannelPrioritySource = 'group' | 'all_groups' | 'channel'

export type ModelChannelPriorityItem = {
  id: number
  name: string
  type: number
  status: number
  weight: number
  channel_priority: number
  all_groups_priority: number | null
  group_priority: number | null
  effective_priority: number
  source: ModelChannelPrioritySource
}

export type ModelChannelPriorityChange = PriorityChange

export type ModelChannelPriorityOrder = {
  model: string
  group: string
  revision: string
  items: ModelChannelPriorityItem[]
  changes: ModelChannelPriorityChange[]
}

/** Omit restore for a move; nullable change values restore scope inheritance. */
export type ModelChannelPriorityMove = PriorityMove & {
  model: string
  group: string
}

export type ModelChannelPriorityModel = {
  model: string
  channel_count: number
  groups: string[]
  override_scopes: string[]
  /**
   * Catalog vendor of the model (0 when the model has no metadata), so the
   * routing page can filter cards by supplier.
   */
  vendor_id: number
}

export type ModelChannelPriorityReset = {
  model: string
  group: string
  revision: string
}

export type ModelChannelPriorityQueryIdentity = {
  userId: number | null
  role: number
  canRead: boolean
  canWrite: boolean
}

// ============================================================================
// Model Key Routing Types
// ============================================================================

export type ModelKeyRouteItem = {
  channel_id: number
  channel_name: string
  channel_type: number
  channel_status: number
  channel_priority: number
  /** Saved within-channel Key priority; null inherits the Key default. */
  entry_priority?: number | null
  /** Saved within-channel Key weight; null inherits the Key default. */
  entry_weight?: number | null
  /** Nullable model/group override; null restores inherited routing policy. */
  priority_override?: number | null
  weight_override?: number | null
  effective_priority: number
  effective_weight: number
  entry_id: string
  key_index: number
  key_name: string
  key_status: number
  bound_user_id: number
  new: boolean
  concurrency_current: number | null
  /** Pool cap; 0 means unlimited. Read `concurrency_limit_known` for meaning. */
  concurrency_limit?: number
  /** False when the limit could not be resolved; an unknown limit is not unlimited. */
  concurrency_limit_known?: boolean
  concurrency_scope: string
  /** "key" for an independent pool, "unlimited" for an explicit-zero Key, "shared" for an inherited Key. */
  concurrency_pool?: 'key' | 'shared' | 'unlimited'
}

export type ModelKeyRouteOrder = {
  model: string
  group: string
  custom: boolean
  custom_scope: 'group' | 'all' | ''
  revision: string
  items: ModelKeyRouteItem[]
}

export type ModelKeyRouteReset = {
  model: string
  group: string
  revision: string
}

export type ModelKeyRouteSave = ModelKeyRouteReset & {
  entry_ids: string[]
  /**
   * Priority overrides saved together with the permutation in one transaction.
   * Omitted when the drop changes no tier, so older readers see the same body.
   */
  priority_changes?: ModelKeyRoutePriorityChange[]
}

export type ModelKeyRoutePriorityChange = {
  entry_id: string
  /** Null restores the inherited priority, which undo needs after a renumber. */
  priority: number | null
}

export type ModelKeyRouteSettings = ModelKeyRouteReset & {
  entry_id: string
  priority: number | null
  weight: number | null
}

export type ModelKeyRouteSettingsBatch = ModelKeyRouteReset & {
  entry_ids: string[]
  priority: number | null
  weight: number | null
}

// The preview binds the displayed source to all affected group overrides.
export type ModelKeyRouteGlobalPreview = ModelKeyRouteOrder & {
  global_revision: string
}

export type ModelKeyRouteApplyGlobal = ModelKeyRouteReset & {
  global_revision: string
}

// ============================================================================
// Model Deployments Types
// ============================================================================

/**
 * Model tab type
 */
export type ModelTabCategory =
  | 'routing'
  | 'metadata'
  | 'vendors'
  | 'deployments'

/**
 * Deployment entity from API
 */
export interface Deployment {
  id: string | number
  container_name?: string
  deployment_name?: string
  name?: string
  status?: string
  provider?: string
  /**
   * Human readable string returned by backend, e.g. "2 hour 15 minutes"
   * or "completed".
   */
  time_remaining?: string
  /**
   * Remaining minutes (numeric) returned by backend.
   */
  compute_minutes_remaining?: number
  /**
   * Served minutes (numeric) returned by backend.
   */
  compute_minutes_served?: number
  /**
   * Completed percent (0-100) returned by backend.
   */
  completed_percent?: number
  hardware_info?: string | Record<string, unknown>
  hardware_name?: string
  brand_name?: string
  hardware_quantity?: number
  created_at?: string | number
  updated_at?: string | number
  [key: string]: unknown
}

/**
 * Deployment settings response
 */
export interface DeploymentSettingsResponse {
  success: boolean
  message?: string
  data?: {
    enabled?: boolean
    [key: string]: unknown
  }
}

/**
 * List deployments response
 */
export interface ListDeploymentsResponse {
  success: boolean
  message?: string
  data?: {
    items?: Deployment[]
    total?: number
    page?: number
    page_size?: number
    status_counts?: Record<string, number>
  }
}

/**
 * Deployment logs response
 */
export interface DeploymentLogsResponse {
  success: boolean
  message?: string
  data?: {
    logs?: Array<{
      timestamp?: string
      level?: string
      message?: string
      source?: string
    }>
    cursor?: string
  }
}

// ============================================================================
// Model Concurrency Types
// ============================================================================

export type ModelCapacityBound =
  | { kind: 'finite'; value: number }
  | { kind: 'unlimited' }
  | { kind: 'unavailable' }

export type ModelConcurrencyState = 'known' | 'partial' | 'unavailable'

export type ModelConcurrencyErrorClass =
  | 'coordinator_missing'
  | 'coordinator_unavailable'
  | 'invalid_response'
  | 'incomplete'
  | 'config_changed'
  | 'scope_unavailable'
  | 'graph_too_large'
  | 'configuration_unavailable'
  | 'count_out_of_range'

export type ModelConcurrencyEntry = {
  model: string
  group: string
  /** Capacity graph identity, independent of the route write revision. */
  config_revision: string
  /** Unique shared-resource owner count supplied by the coordinator. */
  current: number | null
  configured_limit: ModelCapacityBound
  configured_remaining: ModelCapacityBound
  effective_limit: ModelCapacityBound
  effective_remaining: ModelCapacityBound
  scope: 'cluster'
  state: ModelConcurrencyState
  error_class?: ModelConcurrencyErrorClass
  resource_ids: string[]
  membership_ids: string[]
}

export type ModelConcurrencyResource = {
  id: string
  current: number | null
  configured_limit: ModelCapacityBound
  state: ModelConcurrencyState
  error_class?: ModelConcurrencyErrorClass
} & (
  | {
      kind: 'channel_pool'
      channel_id: number
      /** Canonical signed decimal identity; never converted to Number. */
      pool_id: string
    }
  | {
      kind: 'account'
      account_id: number
    }
)

export type ModelConcurrencyMembership = {
  id: string
  channel_pool_id: string
  account_resource_id: string | null
}

export type ModelConcurrencyData = {
  /** Successful Redis TIME in milliseconds; null is not a known-zero sample. */
  sample_time: number | null
  enforcement: 'on' | 'off'
  resources: ModelConcurrencyResource[]
  memberships: ModelConcurrencyMembership[]
  items: ModelConcurrencyEntry[]
}
