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

import channel429AvoidLimits from '../../../../../relaykit/dto/channel_429_avoid.json'
import {
  CLAUDE_FIELD_PASSTHROUGH_TYPES,
  CHANNEL_TYPE_NEW_API,
  CHANNEL_TYPE_OPENAI,
  CHANNEL_TYPE_OLLAMA,
  CHANNEL_TYPE_TASK_PLUGIN,
  CHANNEL_TYPE_VLLM,
  CHANNEL_TYPE_SGLANG,
  CHANNEL_STATUS,
  ERROR_MESSAGES,
  FIELD_PASSTHROUGH_TYPES,
  MODEL_FETCHABLE_TYPES,
  OPENAI_FIELD_PASSTHROUGH_TYPES,
} from '../constants'
import type { Channel, ChannelSettings } from '../types'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  advancedCustomConfigUsesRelativeUpstreamPath,
  hasValidAdvancedCustomModelListRoute,
  parseAdvancedCustomConfig,
  stringifyAdvancedCustomConfig,
  validateAdvancedCustomConfig,
} from './advanced-custom'
import { parseGroupModels, pruneGroupModels } from './channel-group-models'
import { readTaskExtendPluginKeys } from './channel-plugin-extensions'
import {
  isValidChannelHttpUrl,
  supportsChannelUpstreamPool,
} from './channel-utils'
import {
  type EgressNodeMode,
  type EgressPolicyIssue,
  MAX_EGRESS_NODE_REFS,
  buildEgressSettingJSONField,
  egressPolicyIssue,
  parseChannelSettingPolicy,
} from './egress-node-policy'
import { supportsResponsesWebSocket } from './responses-websocket'
import { parseModelEndpoints, validEndpointPattern } from './upstream-endpoints'

// ============================================================================
// Form Validation Schema
// ============================================================================

const SUPPORTED_PROXY_PROTOCOLS = new Set([
  'http:',
  'https:',
  'socks5:',
  'socks5h:',
])

function isOptionalProxyURL(value: string | undefined): boolean {
  const trimmedValue = value?.trim() || ''
  if (!trimmedValue) return true

  const schemeSeparatorIndex = trimmedValue.indexOf('://')
  if (schemeSeparatorIndex <= 0) return false

  const authorityAndSuffix = trimmedValue.slice(schemeSeparatorIndex + 3)
  const suffixIndex = authorityAndSuffix.search(/[/?#]/)
  if (suffixIndex >= 0 && authorityAndSuffix.slice(suffixIndex) !== '/') {
    return false
  }

  try {
    const parsedURL = new URL(trimmedValue)
    return (
      SUPPORTED_PROXY_PROTOCOLS.has(parsedURL.protocol) &&
      Boolean(parsedURL.hostname) &&
      parsedURL.port !== '0'
    )
  } catch {
    return false
  }
}

export const HTTP_PROTOCOL_AUTO = 'auto'
export const HTTP_PROTOCOL_HTTP1 = 'http1'
export const MAX_HTTP2_CONNECTION_SHARDS = 8

export function supportsChannelEndpointSelection(channelType: number): boolean {
  return [1, 3, 6, 20, 47].includes(channelType)
}

// An Anthropic Messages upstream is served by the plain OpenAI adaptor only, so
// the endpoint list grows for that type alone; the others keep chat/responses.
export function supportsMessagesEndpoint(channelType: number): boolean {
  return channelType === CHANNEL_TYPE_OPENAI
}

export function normalizeHttpProtocol(
  value: string | undefined | null
): 'auto' | 'http1' {
  const normalized = String(value || '')
    .trim()
    .toLowerCase()
  if (normalized === HTTP_PROTOCOL_HTTP1) {
    return HTTP_PROTOCOL_HTTP1
  }
  return HTTP_PROTOCOL_AUTO
}

export function normalizeHttp2ConnectionShards(
  value: number | undefined | null
): number {
  if (value == null || Number.isNaN(value) || value === 0) {
    return 1
  }
  if (value < 1) {
    return 1
  }
  if (value > MAX_HTTP2_CONNECTION_SHARDS) {
    return MAX_HTTP2_CONNECTION_SHARDS
  }
  return value
}

function parseOptionalJson(value: string | undefined): unknown {
  if (!value?.trim()) return undefined
  return JSON.parse(value)
}

function isJsonObjectValue(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isOptionalJsonObject(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    return parsed === undefined || isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

function isOptionalModelMapping(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.values(parsed).every((item) => typeof item === 'string')
  } catch {
    return false
  }
}

function isOptionalStatusCodeMapping(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.entries(parsed).every(([from, to]) => {
      const fromCode = Number(from)
      const toCode = Number(to)
      return (
        Number.isInteger(fromCode) &&
        Number.isInteger(toCode) &&
        fromCode >= 100 &&
        fromCode <= 599 &&
        toCode >= 100 &&
        toCode <= 599
      )
    })
  } catch {
    return false
  }
}

function isCodexCredential(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    return (
      isJsonObjectValue(parsed) &&
      typeof parsed.access_token === 'string' &&
      parsed.access_token.trim().length > 0 &&
      typeof parsed.account_id === 'string' &&
      parsed.account_id.trim().length > 0
    )
  } catch {
    return false
  }
}

function isVertexJsonKey(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (Array.isArray(parsed)) {
      return parsed.every((item) => isJsonObjectValue(item))
    }
    return isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

function addRequiredIssue(
  ctx: z.RefinementCtx,
  path: string,
  message: string
): void {
  ctx.addIssue({
    code: z.ZodIssueCode.custom,
    path: [path],
    message,
  })
}

export const channelFormSchema = z
  .object({
    name: z.string().min(1, ERROR_MESSAGES.REQUIRED_NAME),
    site_type: z.enum(['none', 'sub2api', 'newapi']).optional(),
    type: z.number().min(0, ERROR_MESSAGES.REQUIRED_TYPE),
    base_url: z.string().optional(),
    base_urls: z.string().optional(),
    homepage_url: z.string().optional(),
    task_plugin_key: z.string().optional(),
    task_extend_plugin_keys: z.array(z.string()).optional(),
    request_plugins: z.array(z.string()).optional(),
    key: z.string(),
    openai_organization: z.string().optional(),
    models: z.string(),
    group: z.array(z.string()).min(1, ERROR_MESSAGES.REQUIRED_GROUP),
    model_mapping: z
      .string()
      .optional()
      .refine(
        isOptionalModelMapping,
        'Model mapping must be a JSON object with string values'
      ),
    priority: z.number().optional(),
    weight: z.number().optional(),
    test_model: z.string().optional(),
    auto_ban: z.number().optional(),
    status: z.number(),
    status_code_mapping: z
      .string()
      .optional()
      .refine(
        isOptionalStatusCodeMapping,
        'Status code mapping must use valid HTTP status codes'
      ),
    tag: z.string().optional(),
    remark: z
      .string()
      .max(255, 'Remark must be less than 255 characters')
      .optional(),
    setting: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    param_override: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    header_override: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    settings: z
      .string()
      .optional()
      .refine(isOptionalJsonObject, ERROR_MESSAGES.INVALID_JSON),
    advanced_custom: z.string().optional(),
    other: z.string().optional(),
    // Multi-key options (not sent to backend directly)
    multi_key_mode: z.enum(['single', 'batch', 'multi_to_single']).optional(),
    multi_key_type: z.enum(['random', 'polling']).optional(),
    batch_add_set_key_prefix_2_name: z.boolean().optional(),
    key_mode: z.enum(['append', 'replace']).optional(), // For editing multi-key channels
    // Convert a single-key channel into a multi-key one on save
    to_multi_key: z.boolean().optional(),
    // Group -> models visible to that group (stored in settings JSON)
    group_models: z.record(z.string(), z.array(z.string())).optional(),
    // Channel extra settings (stored in setting JSON, not sent directly)
    max_concurrent_requests: z
      .number()
      .int('max_concurrent_requests must be an integer between 0 and 1000000')
      .min(
        0,
        'max_concurrent_requests must be an integer between 0 and 1000000'
      )
      .max(
        1000000,
        'max_concurrent_requests must be an integer between 0 and 1000000'
      )
      .optional(),
    upstream_first_byte_timeout_mode: z.enum(['inherit', 'custom']).optional(),
    upstream_first_byte_timeout_seconds: z.number().optional(),
    supported_endpoints: z
      .array(
        z.enum(['chat', 'responses', 'messages', 'gemini'], {
          error:
            'supported_endpoints must contain only chat, responses, messages or gemini',
        }),
        {
          error:
            'supported_endpoints must contain only chat, responses, messages or gemini',
        }
      )
      .optional(),
    model_endpoints: z
      .record(
        z.string(),
        z.enum(['chat', 'responses', 'messages', 'gemini'], {
          error:
            'model_endpoints must map models to chat, responses, messages or gemini',
        })
      )
      .optional(),
    gemini_upstream_auth: z.enum(['', 'bearer']).optional(),
    force_format: z.boolean().optional(),
    thinking_to_content: z.boolean().optional(),
    proxy: z
      .string()
      .optional()
      .refine(isOptionalProxyURL, ERROR_MESSAGES.INVALID_PROXY),
    egress_node_mode: z.enum(['direct', 'include', 'exclude']).optional(),
    egress_node_refs: z.array(z.string()).max(MAX_EGRESS_NODE_REFS).optional(),
    egress_policy_touched: z.boolean().optional(),
    // Raw stored policy (unmodified by form normalization) so an invalid
    // legacy record is surfaced and never rewritten as direct merely by
    // opening and saving the channel.
    egress_policy_raw: z.string().optional(),
    http_protocol: z.enum(['auto', 'http1']).optional(),
    http2_connection_shards: z.number().int().optional(),
    tls_insecure_skip_verify: z.boolean().optional(),
    pass_through_body_enabled: z.boolean().optional(),
    responses_websocket_enabled: z.boolean().optional(),
    model_id_case_insensitive: z
      .enum(['inherit', 'enabled', 'disabled'])
      .optional(),
    no_health_probes: z.boolean().optional(),
    deny_goal: z.boolean().optional(),
    avoid_after_429_enabled: z.boolean().optional(),
    avoid_after_429_threshold: z.number().optional(),
    avoid_after_429_cooldown_seconds: z.number().optional(),
    system_prompt: z.string().optional(),
    system_prompt_override: z.boolean().optional(),
    // Type-specific settings (stored in settings JSON)
    is_enterprise_account: z.boolean().optional(), // OpenRouter specific
    vertex_key_type: z.enum(['json', 'api_key']).optional(), // Vertex AI specific
    vertex_project_id: z.string().optional(), // Vertex AI specific (api_key mode only)
    vertex_api_version: z.enum(['v1', 'v1beta1']).optional(), // Vertex AI Google model (Gemini, Imagen) path version
    aws_key_type: z.enum(['ak_sk', 'api_key']).optional(), // AWS specific
    aws_api_type: z.enum(['invoke_model', 'mantle']).optional(),
    azure_responses_version: z.string().optional(), // Azure specific
    // Field passthrough controls (stored in settings JSON)
    allow_service_tier: z.boolean().optional(), // OpenAI/Anthropic
    disable_store: z.boolean().optional(), // OpenAI only
    allow_safety_identifier: z.boolean().optional(), // OpenAI only
    allow_include_obfuscation: z.boolean().optional(), // OpenAI: include usage obfuscation
    allow_inference_geo: z.boolean().optional(), // OpenAI/Anthropic: inference geography
    allow_speed: z.boolean().optional(), // Anthropic: speed mode control
    claude_beta_query: z.boolean().optional(), // Anthropic: beta query passthrough
    ollama_openai_chat: z.boolean().optional(), // Ollama: OpenAI-compatible /v1/chat/completions instead of native /api/chat
    disable_task_polling_sleep: z.boolean().optional(),
    // Upstream model update settings (stored in settings JSON)
    upstream_model_update_check_enabled: z.boolean().optional(),
    upstream_model_update_auto_sync_enabled: z.boolean().optional(),
    upstream_model_update_ignored_models: z.string().optional(),
    // The bound plugin's channel settings (type 61, stored in settings JSON)
    plugin_config: z.record(z.string(), z.unknown()).optional(),
    // Their values as typed, null until edited (not sent to backend)
    plugin_config_draft: z
      .record(z.string(), z.unknown())
      .nullable()
      .optional(),
  })
  .superRefine((data, ctx) => {
    if (data.avoid_after_429_enabled) {
      const threshold =
        data.avoid_after_429_threshold ??
        channel429AvoidLimits.threshold_default
      if (
        !Number.isInteger(threshold) ||
        threshold < channel429AvoidLimits.threshold_min ||
        threshold > channel429AvoidLimits.threshold_max
      ) {
        addRequiredIssue(
          ctx,
          'avoid_after_429_threshold',
          'Upstream 429 threshold must be 1 or 2'
        )
      }
      const seconds =
        data.avoid_after_429_cooldown_seconds ??
        channel429AvoidLimits.cooldown_default
      if (
        !Number.isInteger(seconds) ||
        seconds < channel429AvoidLimits.cooldown_min ||
        seconds > channel429AvoidLimits.cooldown_max
      ) {
        addRequiredIssue(
          ctx,
          'avoid_after_429_cooldown_seconds',
          '429 cooldown must be an integer between 1 and 86400 seconds'
        )
      }
    }
    const poolLines = (data.base_urls ?? '')
      .split(/\r?\n/)
      .filter((line) => line.trim())
    const pool = poolLines.map((line) => line.trim())
    if (pool.length > 16) {
      addRequiredIssue(
        ctx,
        'base_urls',
        'Base URL pool must contain at most 16 URLs'
      )
    }
    if (new Set(pool).size !== pool.length) {
      addRequiredIssue(
        ctx,
        'base_urls',
        'Base URL pool must not contain duplicate URLs'
      )
    }
    if (poolLines.some((url) => !isValidChannelHttpUrl(url))) {
      addRequiredIssue(
        ctx,
        'base_urls',
        'Base URLs must be HTTP(S), at most 2048 bytes, without credentials, query, fragment, control characters or backslashes'
      )
    }
    if (
      data.homepage_url?.trim() &&
      !isValidChannelHttpUrl(data.homepage_url, true)
    ) {
      addRequiredIssue(
        ctx,
        'homepage_url',
        'Homepage URL must be HTTP(S), at most 2048 bytes, without credentials, control characters or backslashes'
      )
    }
    if (
      !supportsChannelUpstreamPool(data.type) &&
      (pool.length || data.homepage_url?.trim())
    ) {
      addRequiredIssue(
        ctx,
        'base_urls',
        'Upstream address settings are only supported for OpenAI and Anthropic channels'
      )
    }
    if (data.supported_endpoints?.length) {
      if (!supportsChannelEndpointSelection(data.type)) {
        addRequiredIssue(
          ctx,
          'supported_endpoints',
          'supported_endpoints is not supported for this channel type'
        )
      }
      if (
        new Set(data.supported_endpoints).size !==
        data.supported_endpoints.length
      ) {
        addRequiredIssue(
          ctx,
          'supported_endpoints',
          'supported_endpoints must not contain duplicates'
        )
      }
      if (
        data.supported_endpoints.includes('messages') &&
        !supportsMessagesEndpoint(data.type)
      ) {
        addRequiredIssue(
          ctx,
          'supported_endpoints',
          'supported_endpoints messages is only supported for the OpenAI channel type'
        )
      }
      if (data.pass_through_body_enabled) {
        addRequiredIssue(
          ctx,
          'supported_endpoints',
          'supported_endpoints cannot be combined with pass_through_body_enabled'
        )
      }
    }
    if (data.model_endpoints && Object.keys(data.model_endpoints).length) {
      if (!supportsChannelEndpointSelection(data.type)) {
        addRequiredIssue(
          ctx,
          'model_endpoints',
          'model_endpoints is not supported for this channel type'
        )
      }
      if (data.pass_through_body_enabled) {
        addRequiredIssue(
          ctx,
          'model_endpoints',
          'model_endpoints cannot be combined with pass_through_body_enabled'
        )
      }
      for (const [model, endpoint] of Object.entries(data.model_endpoints)) {
        if (!model.trim()) {
          addRequiredIssue(
            ctx,
            'model_endpoints',
            'model_endpoints must use non-empty model names'
          )
        } else if (!validEndpointPattern(model)) {
          addRequiredIssue(
            ctx,
            'model_endpoints',
            'Use an exact model name or a prefix ending in a single *.'
          )
        }
        if (endpoint === 'messages' && !supportsMessagesEndpoint(data.type)) {
          addRequiredIssue(
            ctx,
            'model_endpoints',
            'model_endpoints messages is only supported for the OpenAI channel type'
          )
        }
      }
    }
    if (
      data.gemini_upstream_auth === 'bearer' &&
      !supportsChannelEndpointSelection(data.type)
    ) {
      addRequiredIssue(
        ctx,
        'gemini_upstream_auth',
        'gemini_upstream_auth is not supported for this channel type'
      )
    }
    if (
      data.upstream_first_byte_timeout_mode === 'custom' &&
      (!Number.isInteger(data.upstream_first_byte_timeout_seconds) ||
        (data.upstream_first_byte_timeout_seconds ?? -1) < 0 ||
        (data.upstream_first_byte_timeout_seconds ?? 0) > 86400)
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['upstream_first_byte_timeout_seconds'],
        message:
          'upstream_first_byte_timeout_seconds must be an integer between 0 and 86400',
      })
    }
    if (
      [
        3,
        8,
        36,
        45,
        CHANNEL_TYPE_NEW_API,
        CHANNEL_TYPE_TASK_PLUGIN,
        CHANNEL_TYPE_VLLM,
        CHANNEL_TYPE_SGLANG,
      ].includes(data.type) &&
      !data.base_url?.trim()
    ) {
      addRequiredIssue(
        ctx,
        'base_url',
        'Base URL is required for this channel type'
      )
    }
    if (
      data.type === CHANNEL_TYPE_TASK_PLUGIN &&
      !data.task_plugin_key?.trim()
    ) {
      addRequiredIssue(ctx, 'task_plugin_key', 'Task plugin is required')
    }

    if (data.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
      const advancedCustomConfig = parseAdvancedCustomConfig(
        data.advanced_custom
      )
      const advancedCustomError =
        validateAdvancedCustomConfig(advancedCustomConfig)
      if (advancedCustomError) {
        addRequiredIssue(ctx, 'advanced_custom', advancedCustomError.message)
      }
      if (
        advancedCustomConfigUsesRelativeUpstreamPath(advancedCustomConfig) &&
        !data.base_url?.trim()
      ) {
        addRequiredIssue(
          ctx,
          'base_url',
          'Base URL is required when an advanced route uses an upstream path'
        )
      }
      if (
        data.upstream_model_update_check_enabled === true &&
        !hasValidAdvancedCustomModelListRoute(advancedCustomConfig)
      ) {
        addRequiredIssue(
          ctx,
          'upstream_model_update_check_enabled',
          'OpenAI Models route is required to enable upstream model checks'
        )
      }
    }

    if ([3, 18, 21, 39, 41, 49].includes(data.type) && !data.other?.trim()) {
      addRequiredIssue(
        ctx,
        'other',
        'This channel type requires additional configuration'
      )
    }

    if (data.type === 57) {
      if (data.multi_key_mode && data.multi_key_mode !== 'single') {
        addRequiredIssue(
          ctx,
          'multi_key_mode',
          'Codex channels do not support batch creation'
        )
      }
      if (data.key?.trim() && !isCodexCredential(data.key)) {
        addRequiredIssue(
          ctx,
          'key',
          'Codex credential must be a JSON object with access_token and account_id'
        )
      }
    }

    if (
      data.type === 41 &&
      data.vertex_key_type === 'json' &&
      data.key?.trim() &&
      !isVertexJsonKey(data.key)
    ) {
      addRequiredIssue(
        ctx,
        'key',
        'Vertex AI service account key must be valid JSON'
      )
    }

    if (
      data.type === 41 &&
      data.vertex_key_type === 'api_key' &&
      data.multi_key_mode &&
      data.multi_key_mode !== 'single'
    ) {
      addRequiredIssue(
        ctx,
        'multi_key_mode',
        'Vertex AI API Key mode does not support batch creation'
      )
    }

    const egressTouched = data.egress_policy_touched === true
    // One touched rule drives both the form error display and this submit
    // check: a touched form is validated from the visible selection in every
    // mode (direct with refs included); an untouched legacy record is validated
    // from its raw stored policy when that policy is present (invalid legacy
    // records are never rewritten as direct), while a setting without either
    // egress field is a valid unconfigured direct channel.
    let egressIssue: EgressPolicyIssue | null = null
    if (egressTouched) {
      egressIssue = egressPolicyIssue({
        mode: data.egress_node_mode as EgressNodeMode,
        refs: data.egress_node_refs ?? [],
      })
    } else if (data.egress_policy_raw) {
      egressIssue = parseChannelSettingPolicy(data.egress_policy_raw).issue
    }
    if (egressIssue) {
      const detail = egressIssue.detail ?? egressIssue.value
      ctx.addIssue({
        code: 'custom',
        path: ['egress_node_refs'],
        message: detail ? `${egressIssue.key}: ${detail}` : egressIssue.key,
      })
    }

    const protocol = normalizeHttpProtocol(data.http_protocol)
    const shards = data.http2_connection_shards ?? 1
    if (shards < 1 || shards > MAX_HTTP2_CONNECTION_SHARDS) {
      addRequiredIssue(
        ctx,
        'http2_connection_shards',
        ERROR_MESSAGES.INVALID_HTTP2_CONNECTION_SHARDS
      )
    }
    if (protocol === HTTP_PROTOCOL_HTTP1 && shards > 1) {
      addRequiredIssue(
        ctx,
        'http2_connection_shards',
        ERROR_MESSAGES.INVALID_HTTP1_WITH_SHARDS
      )
    }
  })

export class EgressPolicyValidationError extends Error {
  issue: EgressPolicyIssue
  constructor(issue: EgressPolicyIssue) {
    super(issue.key)
    this.name = 'EgressPolicyValidationError'
    this.issue = issue
  }
}

export type ChannelFormValues = z.infer<typeof channelFormSchema>
/** The three modes the form can hold; legacy/unknown stored values stay only
 * in `egress_policy_raw` until the admin corrects or the save is rejected. */
export type ChannelFormEgressMode = 'direct' | 'include' | 'exclude'

// ============================================================================
// Default Form Values
// ============================================================================

export const CHANNEL_FORM_DEFAULT_VALUES: ChannelFormValues = {
  name: '',
  site_type: 'none',
  type: 1,
  base_url: '',
  base_urls: '',
  homepage_url: '',
  task_plugin_key: '',
  task_extend_plugin_keys: [],
  request_plugins: [],
  key: '',
  openai_organization: '',
  models: '',
  group: ['default'],
  model_mapping: '',
  priority: 0,
  weight: 0,
  test_model: '',
  auto_ban: 1,
  status: CHANNEL_STATUS.ENABLED,
  status_code_mapping: '',
  tag: '',
  remark: '',
  setting: '',
  param_override: '',
  header_override: '',
  settings: '{}',
  other: '',
  multi_key_mode: 'single',
  multi_key_type: 'random',
  batch_add_set_key_prefix_2_name: false,
  key_mode: 'append',
  to_multi_key: false,
  group_models: {},
  // Channel extra settings
  max_concurrent_requests: 0,
  upstream_first_byte_timeout_mode: 'inherit',
  upstream_first_byte_timeout_seconds: 0,
  supported_endpoints: [],
  model_endpoints: {},
  gemini_upstream_auth: '',
  force_format: false,
  thinking_to_content: false,
  proxy: '',
  egress_node_mode: 'direct',
  egress_node_refs: [],
  egress_policy_touched: false,
  egress_policy_raw: undefined,
  http_protocol: HTTP_PROTOCOL_AUTO,
  http2_connection_shards: 1,
  tls_insecure_skip_verify: false,
  pass_through_body_enabled: false,
  responses_websocket_enabled: false,
  model_id_case_insensitive: 'inherit',
  no_health_probes: false,
  deny_goal: false,
  avoid_after_429_enabled: false,
  avoid_after_429_threshold: channel429AvoidLimits.threshold_default,
  avoid_after_429_cooldown_seconds: channel429AvoidLimits.cooldown_default,
  system_prompt: '',
  system_prompt_override: false,
  // Type-specific settings
  is_enterprise_account: false,
  vertex_key_type: 'json',
  vertex_project_id: '',
  vertex_api_version: 'v1',
  aws_key_type: 'ak_sk',
  aws_api_type: 'invoke_model',
  azure_responses_version: '',
  // Field passthrough controls
  allow_service_tier: false,
  disable_store: false,
  allow_safety_identifier: false,
  allow_include_obfuscation: false,
  allow_inference_geo: false,
  allow_speed: false,
  claude_beta_query: false,
  ollama_openai_chat: false,
  disable_task_polling_sleep: false,
  upstream_model_update_check_enabled: false,
  upstream_model_update_auto_sync_enabled: false,
  upstream_model_update_ignored_models: '',
  advanced_custom: '',
  plugin_config: {},
  plugin_config_draft: null,
}

// ============================================================================
// Transform Functions
// ============================================================================

/**
 * Transform Channel from API to Form default values
 */
export function transformChannelToFormDefaults(
  channel: Channel
): ChannelFormValues {
  // Parse channel extra settings from setting field
  let extraSettings: {
    base_urls: string
    homepage_url: string
    max_concurrent_requests: number
    upstream_first_byte_timeout_mode: 'inherit' | 'custom'
    upstream_first_byte_timeout_seconds: number
    supported_endpoints: NonNullable<ChannelSettings['supported_endpoints']>
    model_endpoints: NonNullable<ChannelSettings['model_endpoints']>
    gemini_upstream_auth: '' | 'bearer'
    task_plugin_key: string
    task_extend_plugin_keys: string[]
    request_plugins: string[]
    force_format: boolean
    thinking_to_content: boolean
    proxy: string
    egress_node_mode: ChannelFormEgressMode
    egress_node_refs: string[]
    egress_policy_touched: boolean
    egress_policy_raw: string | undefined
    http_protocol: 'auto' | 'http1'
    http2_connection_shards: number
    tls_insecure_skip_verify: boolean
    pass_through_body_enabled: boolean
    responses_websocket_enabled: boolean
    model_id_case_insensitive: 'inherit' | 'enabled' | 'disabled'
    no_health_probes: boolean
    deny_goal: boolean
    avoid_after_429_enabled: boolean
    avoid_after_429_threshold: number
    avoid_after_429_cooldown_seconds: number
    system_prompt: string
    system_prompt_override: boolean
  } = {
    base_urls: '',
    homepage_url: '',
    max_concurrent_requests: 0,
    upstream_first_byte_timeout_mode: 'inherit' as 'inherit' | 'custom',
    upstream_first_byte_timeout_seconds: 0,
    supported_endpoints: [] as NonNullable<
      ChannelSettings['supported_endpoints']
    >,
    model_endpoints: {} as Record<
      string,
      'chat' | 'responses' | 'messages' | 'gemini'
    >,
    gemini_upstream_auth: '' as '' | 'bearer',
    task_plugin_key: '',
    task_extend_plugin_keys: [] as string[],
    request_plugins: [] as string[],
    force_format: false,
    thinking_to_content: false,
    proxy: '',
    egress_node_mode: 'direct',
    egress_node_refs: [],
    egress_policy_touched: false,
    egress_policy_raw: undefined,
    http_protocol: HTTP_PROTOCOL_AUTO as 'auto' | 'http1',
    http2_connection_shards: 1,
    tls_insecure_skip_verify: false,
    pass_through_body_enabled: false,
    responses_websocket_enabled: false,
    model_id_case_insensitive: 'inherit' as 'inherit' | 'enabled' | 'disabled',
    no_health_probes: false,
    deny_goal: false,
    avoid_after_429_enabled: false,
    avoid_after_429_threshold: channel429AvoidLimits.threshold_default,
    avoid_after_429_cooldown_seconds: channel429AvoidLimits.cooldown_default,
    system_prompt: '',
    system_prompt_override: false,
  }

  const parsedPolicy = parseChannelSettingPolicy(channel.setting)
  if (channel.setting) {
    try {
      const parsed = JSON.parse(channel.setting)
      const protocol = normalizeHttpProtocol(parsed.http_protocol)
      const shards = normalizeHttp2ConnectionShards(
        parsed.http2_connection_shards
      )
      extraSettings = {
        base_urls: Array.isArray(parsed.base_urls)
          ? parsed.base_urls.join('\n')
          : '',
        homepage_url:
          typeof parsed.homepage_url === 'string' ? parsed.homepage_url : '',
        max_concurrent_requests: parsed.max_concurrent_requests ?? 0,
        upstream_first_byte_timeout_mode:
          parsed.upstream_first_byte_timeout_seconds == null
            ? 'inherit'
            : 'custom',
        upstream_first_byte_timeout_seconds:
          parsed.upstream_first_byte_timeout_seconds ?? 0,
        supported_endpoints: parsed.supported_endpoints ?? [],
        model_endpoints: parseModelEndpoints(parsed.model_endpoints),
        gemini_upstream_auth:
          parsed.gemini_upstream_auth === 'bearer' ? 'bearer' : '',
        task_plugin_key: parsed.task_plugin_key || '',
        task_extend_plugin_keys: readTaskExtendPluginKeys(channel.type, parsed),
        request_plugins: Array.isArray(parsed.request_plugins)
          ? parsed.request_plugins.filter(
              (id: unknown): id is string => typeof id === 'string'
            )
          : [],
        force_format: parsed.force_format || false,
        thinking_to_content: parsed.thinking_to_content || false,
        proxy: parsed.proxy || '',
        // A setting without either egress field is a direct channel that was
        // never configured: show direct, untouched, and omit both fields on
        // save. Explicit null / non-string modes and non-array or mixed-type
        // refs stay visible and are rejected until corrected. The form value
        // is narrowed to the known modes; the untouched raw setting keeps the
        // original stored value for review and rejection.
        egress_node_mode:
          parsedPolicy.mode === 'include' ||
          parsedPolicy.mode === 'exclude' ||
          parsedPolicy.mode === 'direct'
            ? parsedPolicy.mode
            : 'direct',
        egress_node_refs: parsedPolicy.refs,
        egress_policy_touched: false,
        egress_policy_raw: channel.setting,
        http_protocol: protocol,
        http2_connection_shards: protocol === HTTP_PROTOCOL_HTTP1 ? 1 : shards,
        tls_insecure_skip_verify: parsed.tls_insecure_skip_verify === true,
        pass_through_body_enabled: parsed.pass_through_body_enabled || false,
        responses_websocket_enabled:
          parsed.responses_websocket_enabled === true,
        model_id_case_insensitive: 'inherit',
        no_health_probes: parsed.no_health_probes === true,
        deny_goal: parsed.deny_goal === true,
        avoid_after_429_enabled: parsed.avoid_after_429_enabled === true,
        avoid_after_429_threshold:
          parsed.avoid_after_429_threshold ??
          channel429AvoidLimits.threshold_default,
        avoid_after_429_cooldown_seconds:
          parsed.avoid_after_429_cooldown_seconds ??
          channel429AvoidLimits.cooldown_default,
        system_prompt: parsed.system_prompt || '',
        system_prompt_override: parsed.system_prompt_override || false,
      }
      if (parsed.model_id_case_insensitive === true) {
        extraSettings.model_id_case_insensitive = 'enabled'
      } else if (parsed.model_id_case_insensitive === false) {
        extraSettings.model_id_case_insensitive = 'disabled'
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel setting:', error)
    }
  }

  // Parse type-specific settings from settings field
  let vertexKeyType: 'json' | 'api_key' = 'json'
  let vertexProjectId = ''
  let vertexApiVersion: 'v1' | 'v1beta1' = 'v1'
  let azureResponsesVersion = ''
  let isEnterpriseAccount = false
  let awsKeyType: 'ak_sk' | 'api_key' = 'ak_sk'
  let awsApiType: 'invoke_model' | 'mantle' = 'invoke_model'
  let allowServiceTier = false
  let disableStore = false
  let allowSafetyIdentifier = false
  let allowIncludeObfuscation = false
  let allowInferenceGeo = false
  let allowSpeed = false
  let claudeBetaQuery = false
  let ollamaOpenAIChat = false
  let disableTaskPollingSleep = false
  let upstreamModelUpdateCheckEnabled = false
  let upstreamModelUpdateAutoSyncEnabled = false
  let upstreamModelUpdateIgnoredModels = ''
  let advancedCustom = ''
  let pluginConfig: Record<string, unknown> = {}

  if (channel.settings) {
    try {
      const parsed = JSON.parse(channel.settings)
      vertexKeyType = parsed.vertex_key_type || 'json'
      vertexProjectId = parsed.vertex_project_id || ''
      vertexApiVersion =
        parsed.vertex_api_version === 'v1beta1' ? 'v1beta1' : 'v1'
      azureResponsesVersion = parsed.azure_responses_version || ''
      isEnterpriseAccount = parsed.openrouter_enterprise === true
      awsKeyType = parsed.aws_key_type || 'ak_sk'
      awsApiType = parsed.aws_api_type || 'invoke_model'
      allowServiceTier = parsed.allow_service_tier === true
      disableStore = parsed.disable_store === true
      allowSafetyIdentifier = parsed.allow_safety_identifier === true
      allowIncludeObfuscation = parsed.allow_include_obfuscation === true
      allowInferenceGeo = parsed.allow_inference_geo === true
      allowSpeed = parsed.allow_speed === true
      claudeBetaQuery = parsed.claude_beta_query === true
      ollamaOpenAIChat = parsed.ollama_openai_chat === true
      disableTaskPollingSleep = parsed.disable_task_polling_sleep === true
      upstreamModelUpdateCheckEnabled =
        parsed.upstream_model_update_check_enabled === true
      upstreamModelUpdateAutoSyncEnabled =
        parsed.upstream_model_update_auto_sync_enabled === true
      upstreamModelUpdateIgnoredModels = Array.isArray(
        parsed.upstream_model_update_ignored_models
      )
        ? parsed.upstream_model_update_ignored_models.join(',')
        : ''
      if (parsed.advanced_custom) {
        advancedCustom = stringifyAdvancedCustomConfig(parsed.advanced_custom)
      }
      if (isJsonObjectValue(parsed.plugin_config)) {
        pluginConfig = parsed.plugin_config
      }
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse channel settings:', error)
    }
  }

  return {
    name: channel.name || '',
    site_type: channel.site_type || 'none',
    type: channel.type,
    base_url: channel.base_url || '',
    key: '', // Never populate key from backend for security
    openai_organization: channel.openai_organization || '',
    models: channel.models || '',
    group: parseGroups(channel.group || 'default'),
    model_mapping: channel.model_mapping || '',
    priority: channel.priority || 0,
    weight: channel.weight || 0,
    test_model: channel.test_model || '',
    auto_ban: channel.auto_ban ?? 1,
    status: channel.status,
    status_code_mapping: channel.status_code_mapping || '',
    tag: channel.tag || '',
    remark: channel.remark || '',
    setting: channel.setting ?? '',
    param_override: channel.param_override || '',
    header_override: channel.header_override || '',
    settings: channel.settings || '{}',
    other: channel.other || '',
    multi_key_mode: 'single',
    multi_key_type: channel.channel_info.multi_key_mode || 'random',
    batch_add_set_key_prefix_2_name: false,
    key_mode: 'append', // Default to append mode for editing multi-key channels
    to_multi_key: false,
    group_models: parseGroupModels(channel.settings),
    // Channel extra settings
    ...extraSettings,
    // Type-specific settings
    is_enterprise_account: isEnterpriseAccount,
    vertex_key_type: vertexKeyType,
    vertex_project_id: vertexProjectId,
    vertex_api_version: vertexApiVersion,
    azure_responses_version: azureResponsesVersion,
    aws_key_type: awsKeyType,
    aws_api_type: awsApiType,
    allow_service_tier: allowServiceTier,
    disable_store: disableStore,
    allow_include_obfuscation: allowIncludeObfuscation,
    allow_inference_geo: allowInferenceGeo,
    allow_speed: allowSpeed,
    claude_beta_query: claudeBetaQuery,
    ollama_openai_chat: ollamaOpenAIChat,
    disable_task_polling_sleep: disableTaskPollingSleep,
    allow_safety_identifier: allowSafetyIdentifier,
    upstream_model_update_check_enabled: upstreamModelUpdateCheckEnabled,
    upstream_model_update_auto_sync_enabled: upstreamModelUpdateAutoSyncEnabled,
    upstream_model_update_ignored_models: upstreamModelUpdateIgnoredModels,
    advanced_custom: advancedCustom,
    plugin_config: pluginConfig,
    plugin_config_draft: null,
  }
}

/**
 * Build the setting JSON string from form extra settings
 */
export function buildSettingJSON(formData: ChannelFormValues): string {
  let modelCasePolicy: boolean | null | undefined
  let hadUpstreamAddressSettings = false
  if (formData.setting?.trim()) {
    try {
      const parsed: unknown = JSON.parse(formData.setting)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        hadUpstreamAddressSettings =
          'base_urls' in parsed || 'homepage_url' in parsed
        const value = (parsed as Record<string, unknown>)
          .model_id_case_insensitive
        if (value === null || typeof value === 'boolean') {
          modelCasePolicy = value
        }
      }
    } catch {
      // Other settings retain their existing replacement semantics. A malformed
      // legacy document must not block editing these structured fields.
    }
  }
  // A legacy channel whose saved policy was never loaded into the form keeps
  // its stored egress fields omitted so the server preserves them; an explicit
  // direct from the form is written as direct + []. An invalid selection is
  // rejected on save and is never rewritten as direct.
  const egressPolicy = buildEgressSettingJSONField(
    formData.egress_node_mode ?? 'direct',
    formData.egress_node_refs ?? [],
    formData.egress_policy_raw ?? formData.setting ?? undefined,
    formData.egress_policy_touched === true
  )
  if (!egressPolicy.ok) {
    throw new EgressPolicyValidationError(egressPolicy.issue)
  }
  const settingObj: Record<string, unknown> = {
    model_id_case_insensitive: modelCasePolicy,
    max_concurrent_requests: formData.max_concurrent_requests || undefined,
    upstream_first_byte_timeout_seconds:
      formData.upstream_first_byte_timeout_mode === 'custom'
        ? (formData.upstream_first_byte_timeout_seconds ?? 0)
        : undefined,
    task_plugin_key:
      formData.type === CHANNEL_TYPE_TASK_PLUGIN
        ? formData.task_plugin_key?.trim() || ''
        : undefined,
    task_extend_plugin_keys:
      formData.type === CHANNEL_TYPE_NEW_API &&
      formData.task_extend_plugin_keys?.length
        ? formData.task_extend_plugin_keys
        : undefined,
    request_plugins: formData.request_plugins?.length
      ? formData.request_plugins
      : undefined,
    supported_endpoints: formData.supported_endpoints?.length
      ? formData.supported_endpoints
      : undefined,
    // Endpoint rules configure routing, not model availability or authorization.
    model_endpoints:
      formData.model_endpoints && Object.keys(formData.model_endpoints).length
        ? formData.model_endpoints
        : undefined,
    gemini_upstream_auth:
      supportsChannelEndpointSelection(formData.type) &&
      formData.gemini_upstream_auth === 'bearer'
        ? 'bearer'
        : undefined,
    force_format: formData.force_format || false,
    thinking_to_content: formData.thinking_to_content || false,
    proxy: formData.proxy?.trim() || '',
    ...egressPolicy.settings,
    pass_through_body_enabled: formData.pass_through_body_enabled === true,
    no_health_probes: formData.no_health_probes === true,
    deny_goal: formData.deny_goal === true,
    // Legacy settings acquire no new opt-in fields.
    avoid_after_429_enabled:
      formData.avoid_after_429_enabled === true ? true : undefined,
    avoid_after_429_threshold: formData.avoid_after_429_enabled
      ? formData.avoid_after_429_threshold
      : undefined,
    avoid_after_429_cooldown_seconds: formData.avoid_after_429_enabled
      ? formData.avoid_after_429_cooldown_seconds
      : undefined,
    // A plugin channel shows the switch only when its plugin can serve it.
    responses_websocket_enabled:
      (supportsResponsesWebSocket(formData.type) ||
        formData.type === CHANNEL_TYPE_TASK_PLUGIN) &&
      formData.responses_websocket_enabled === true,
    system_prompt: formData.system_prompt || '',
    system_prompt_override: formData.system_prompt_override || false,
  }

  if (supportsChannelUpstreamPool(formData.type)) {
    settingObj.base_urls = (formData.base_urls ?? '')
      .split(/\r?\n/)
      .map((url) => url.trim())
      .filter(Boolean)
    settingObj.homepage_url = formData.homepage_url?.trim() || ''
  } else if (hadUpstreamAddressSettings) {
    // Explicit clears are required by the server's patch-preservation contract.
    settingObj.base_urls = []
    settingObj.homepage_url = ''
  }

  if (formData.model_id_case_insensitive === 'inherit') {
    settingObj.model_id_case_insensitive = null
  } else if (formData.model_id_case_insensitive !== undefined) {
    settingObj.model_id_case_insensitive =
      formData.model_id_case_insensitive === 'enabled'
  }

  const protocol = normalizeHttpProtocol(formData.http_protocol)
  const shards =
    protocol === HTTP_PROTOCOL_HTTP1
      ? 1
      : normalizeHttp2ConnectionShards(formData.http2_connection_shards)

  // Omit defaults so unchanged channels keep equivalent JSON.
  if (protocol === HTTP_PROTOCOL_HTTP1) {
    settingObj.http_protocol = HTTP_PROTOCOL_HTTP1
  } else if (shards > 1) {
    settingObj.http2_connection_shards = shards
  }
  if (formData.tls_insecure_skip_verify === true) {
    settingObj.tls_insecure_skip_verify = true
  }

  return JSON.stringify(settingObj)
}

/**
 * Build the settings JSON string (for type-specific config like vertex_key_type)
 */
function buildSettingsJSON(formData: ChannelFormValues): string {
  let settingsObj: Record<string, unknown> = {}

  // Try to parse existing settings first
  if (formData.settings && formData.settings !== '{}') {
    try {
      settingsObj = JSON.parse(formData.settings)
    } catch (error) {
      // eslint-disable-next-line no-console
      console.error('Failed to parse existing settings:', error)
    }
  }

  // Add vertex_key_type for Vertex AI channels (type 41)
  if (formData.type === 41) {
    settingsObj.vertex_key_type = formData.vertex_key_type || 'json'
    const vertexProjectId = formData.vertex_project_id?.trim()
    if (settingsObj.vertex_key_type === 'api_key' && vertexProjectId) {
      settingsObj.vertex_project_id = vertexProjectId
    } else {
      delete settingsObj.vertex_project_id
    }
    settingsObj.vertex_api_version = formData.vertex_api_version || 'v1'
  } else {
    delete settingsObj.vertex_key_type
    delete settingsObj.vertex_project_id
    delete settingsObj.vertex_api_version
  }

  // Add azure_responses_version for Azure channels (type 3)
  if (formData.type === 3 && formData.azure_responses_version) {
    settingsObj.azure_responses_version = formData.azure_responses_version
  } else if ('azure_responses_version' in settingsObj) {
    delete settingsObj.azure_responses_version
  }

  // Add enterprise account setting for OpenRouter (type 20)
  if (formData.type === 20) {
    settingsObj.openrouter_enterprise = formData.is_enterprise_account === true
  } else if ('openrouter_enterprise' in settingsObj) {
    delete settingsObj.openrouter_enterprise
  }

  // AWS interface selection is opt-in; existing channels retain InvokeModel.
  if (formData.type === 33) {
    settingsObj.aws_key_type = formData.aws_key_type || 'ak_sk'
    settingsObj.aws_api_type = formData.aws_api_type || 'invoke_model'
  } else {
    delete settingsObj.aws_key_type
    delete settingsObj.aws_api_type
  }

  // Field passthrough controls:
  // - OpenAI, Anthropic, Codex, and New API: allow_service_tier
  // - OpenAI request fields: OpenAI, Codex, and New API
  // - Claude request fields: Anthropic and New API
  if (FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_service_tier = formData.allow_service_tier === true
  } else if ('allow_service_tier' in settingsObj) {
    delete settingsObj.allow_service_tier
  }

  if (OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.disable_store = formData.disable_store === true
    settingsObj.allow_safety_identifier =
      formData.allow_safety_identifier === true
    settingsObj.allow_include_obfuscation =
      formData.allow_include_obfuscation === true
  } else {
    if ('disable_store' in settingsObj) {
      delete settingsObj.disable_store
    }
    if ('allow_safety_identifier' in settingsObj) {
      delete settingsObj.allow_safety_identifier
    }
    if ('allow_include_obfuscation' in settingsObj) {
      delete settingsObj.allow_include_obfuscation
    }
  }

  if (
    OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type) ||
    CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)
  ) {
    settingsObj.allow_inference_geo = formData.allow_inference_geo === true
  } else if ('allow_inference_geo' in settingsObj) {
    delete settingsObj.allow_inference_geo
  }

  if (CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_speed = formData.allow_speed === true
  } else if ('allow_speed' in settingsObj) {
    delete settingsObj.allow_speed
  }

  // Only the Anthropic adaptor supports forcing the Claude beta query.
  if (formData.type === 14) {
    settingsObj.claude_beta_query = formData.claude_beta_query === true
  } else if ('claude_beta_query' in settingsObj) {
    delete settingsObj.claude_beta_query
  }

  // Only the Ollama adaptor can switch chat completions to the OpenAI-compatible endpoint.
  if (formData.type === CHANNEL_TYPE_OLLAMA) {
    settingsObj.ollama_openai_chat = formData.ollama_openai_chat === true
  } else if ('ollama_openai_chat' in settingsObj) {
    delete settingsObj.ollama_openai_chat
  }

  settingsObj.disable_task_polling_sleep =
    formData.disable_task_polling_sleep === true

  // Upstream model update settings (for model-fetchable channel types; a
  // plugin channel shows them when its plugin can list models)
  if (
    MODEL_FETCHABLE_TYPES.has(formData.type) ||
    formData.type === CHANNEL_TYPE_TASK_PLUGIN
  ) {
    settingsObj.upstream_model_update_check_enabled =
      formData.upstream_model_update_check_enabled === true
    settingsObj.upstream_model_update_auto_sync_enabled =
      settingsObj.upstream_model_update_check_enabled === true &&
      formData.upstream_model_update_auto_sync_enabled === true
    settingsObj.upstream_model_update_ignored_models = [
      ...new Set(
        String(formData.upstream_model_update_ignored_models || '')
          .split(',')
          .map((model) => model.trim())
          .filter(Boolean)
      ),
    ]
    if (
      !Array.isArray(settingsObj.upstream_model_update_last_detected_models) ||
      settingsObj.upstream_model_update_check_enabled !== true
    ) {
      settingsObj.upstream_model_update_last_detected_models = []
    }
    if (typeof settingsObj.upstream_model_update_last_check_time !== 'number') {
      settingsObj.upstream_model_update_last_check_time = 0
    }
  }

  if (formData.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
    const advancedCustomConfig = parseAdvancedCustomConfig(
      formData.advanced_custom
    )
    if (advancedCustomConfig) {
      settingsObj.advanced_custom = advancedCustomConfig
    }
  } else if ('advanced_custom' in settingsObj) {
    delete settingsObj.advanced_custom
  }

  // Per-group model visibility follows the channel's current groups and models,
  // so removing either one also drops the stale whitelist entries.
  const groupModels = pruneGroupModels(
    formData.group_models ?? {},
    formData.group,
    parseModels(formData.models)
  )
  if (Object.keys(groupModels).length > 0) {
    settingsObj.group_models = groupModels
  } else if ('group_models' in settingsObj) {
    delete settingsObj.group_models
  }

  // Only set values are kept; the plugin's defaults apply to the rest.
  if (
    formData.type === CHANNEL_TYPE_TASK_PLUGIN &&
    Object.keys(formData.plugin_config ?? {}).length > 0
  ) {
    settingsObj.plugin_config = formData.plugin_config
  } else {
    delete settingsObj.plugin_config
  }

  return JSON.stringify(settingsObj)
}

function normalizeBaseUrl(value: string | undefined): string {
  return String(value || '')
    .trim()
    .replace(/\/+$/, '')
}

/**
 * Transform form data to API payload for creating channel
 */
export function transformFormDataToCreatePayload(formData: ChannelFormValues): {
  mode: 'single' | 'batch' | 'multi_to_single'
  multi_key_mode?: 'random' | 'polling'
  batch_add_set_key_prefix_2_name?: boolean
  channel: Partial<Channel>
} {
  const mode = formData.multi_key_mode || 'single'

  const channel: Partial<Channel> = {
    name: formData.name,
    site_type: formData.site_type ?? 'none',
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || null,
    key: formData.key,
    openai_organization: formData.openai_organization || null,
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || null,
    priority: formData.priority || null,
    weight: formData.weight || null,
    test_model: formData.test_model || null,
    auto_ban: formData.auto_ban ?? 1,
    status: formData.status,
    status_code_mapping: formData.status_code_mapping || null,
    tag: formData.tag || null,
    remark: formData.remark || '',
    setting: buildSettingJSON(formData),
    param_override: formData.param_override || null,
    header_override: formData.header_override || null,
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  // Keep an explicit empty model catalog; other optional strings use null.
  Object.keys(channel).forEach((key) => {
    if (key !== 'models' && channel[key as keyof typeof channel] === '') {
      ;(channel as Record<string, unknown>)[key] = null
    }
  })

  return {
    mode,
    multi_key_mode:
      mode === 'multi_to_single' ? formData.multi_key_type : undefined,
    batch_add_set_key_prefix_2_name:
      mode === 'batch' ? formData.batch_add_set_key_prefix_2_name : undefined,
    channel,
  }
}

/**
 * Transform form data to API payload for updating channel
 */
export function transformFormDataToUpdatePayload(
  formData: ChannelFormValues,
  channelId: number
): Partial<Channel> {
  const payload: Partial<Channel> = {
    id: channelId,
    site_type: formData.site_type ?? 'none',
    name: formData.name,
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || null,
    openai_organization: formData.openai_organization || null,
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || null,
    priority: formData.priority ?? 0,
    weight: formData.weight ?? 0,
    test_model: formData.test_model || null,
    auto_ban: formData.auto_ban ?? 1,
    status_code_mapping: formData.status_code_mapping || null,
    tag: formData.tag || null,
    remark: formData.remark || '',
    setting: buildSettingJSON(formData),
    param_override: formData.param_override || null,
    header_override: formData.header_override || null,
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  // Only include key if it was changed (not empty)
  if (formData.key && formData.key.trim()) {
    payload.key = formData.key
  }

  // Keep an explicit empty model catalog; other optional strings use null.
  Object.keys(payload).forEach((key) => {
    if (key !== 'models' && payload[key as keyof typeof payload] === '') {
      ;(payload as Record<string, unknown>)[key] = null
    }
  })

  // Send explicit empty strings for nullable fields so GORM updates can clear them.
  payload.base_url = normalizeBaseUrl(formData.base_url) || ''
  payload.openai_organization = formData.openai_organization || ''
  payload.test_model = formData.test_model || ''
  payload.tag = formData.tag || ''
  payload.remark = formData.remark || ''
  payload.model_mapping = formData.model_mapping || ''
  payload.status_code_mapping = formData.status_code_mapping || ''
  payload.param_override = formData.param_override || ''
  payload.header_override = formData.header_override || ''

  return payload
}

// ============================================================================
// Validation Helpers
// ============================================================================

/**
 * Validate JSON string
 */
export function validateJSON(value: string): boolean {
  if (!value || value.trim() === '') return true
  try {
    JSON.parse(value)
    return true
  } catch {
    return false
  }
}

/**
 * Validate model mapping format
 */
export function validateModelMapping(value: string): boolean {
  if (!value || value.trim() === '') return true
  return validateJSON(value)
}

/**
 * Parse models string to array
 */
export function parseModels(models: string): string[] {
  if (!models) return []
  return models
    .split(',')
    .map((m) => m.trim())
    .filter((m) => m.length > 0)
}

/**
 * Parse groups string to array
 */
export function parseGroups(groups: string): string[] {
  if (!groups) return []
  return groups
    .split(',')
    .map((g) => g.trim())
    .filter((g) => g.length > 0)
}

/**
 * Format models array to string
 */
export function formatModels(models: string[]): string {
  return models.join(',')
}

/**
 * Format groups array to string
 */
export function formatGroups(groups: string[]): string {
  return groups.join(',')
}
