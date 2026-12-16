import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export const UPSTREAM_ERROR_CATEGORIES = [
  'upstream_error',
  'upstream_rejected',
  'upstream_quota_exhausted',
  'upstream_rate_limit',
  'upstream_concurrency',
  'upstream_unavailable',
  'upstream_first_byte_timeout',
] as const
export type UpstreamErrorCategory = (typeof UPSTREAM_ERROR_CATEGORIES)[number]
export type UpstreamErrorMessageDescriptor = {
  category: UpstreamErrorCategory
  default_message: string
  effective_message: string
  overridden: boolean
}

export type UpstreamErrorCustomRule = {
  id: string
  name: string
  enabled: boolean
  match_status_codes: string
  match_type: 'contains' | 'regex'
  match_pattern: string
  channel_ids: number[]
  response_status: number
  response_code: string
  response_message: string
  skip_retry: boolean
  skip_auto_disable: boolean
}

export type PolicyConfig = {
  options: Record<string, string>
  upstream_error_messages: UpstreamErrorMessageDescriptor[]
  upstream_error_custom_rules: UpstreamErrorCustomRule[]
  relay_api_enabled: boolean
  relay_api_disabled_message: string
}
export type PolicyDecision = { action: string; reason: string; source: string }
export type PolicyEvent = {
  attempt: number
  channel_id?: number
  group?: string
  rule?: string
  status?: number
  error_code?: string
  error_source?: string
  elapsed_ms: number
  decision: PolicyDecision
  health?: string
  channel_429_avoid?: {
    channel_id: number
    action: string
    count?: number
    threshold: number
    cooldown_seconds: number
    cooldown_until?: number
    shared_store: 'redis' | 'local'
  }
}
type Response<T> = { success: boolean; message?: string; data: T }

function languageHeaders(language: string) {
  return { 'Accept-Language': toIntlLocale(language) ?? 'en' }
}

export async function getPolicyConfig(
  languageOrContext?: string | { signal?: AbortSignal },
  signal?: AbortSignal
) {
  const language =
    typeof languageOrContext === 'string' ? languageOrContext : undefined
  const requestSignal =
    typeof languageOrContext === 'string' ? signal : languageOrContext?.signal
  const response = await api.get<Response<PolicyConfig>>(
    '/api/option/request_policy',
    language
      ? { headers: languageHeaders(language), signal: requestSignal }
      : { signal: requestSignal }
  )
  return requireServerSuccess(response.data).data
}
export async function savePolicyConfig(
  options: Record<string, string>,
  language?: string
) {
  if (language) {
    const response = await api.patch<Response<PolicyConfig>>(
      '/api/option/request_policy',
      { options },
      { headers: languageHeaders(language) }
    )
    return requireServerSuccess(response.data).data
  }
  const response = await api.patch<Response<PolicyConfig>>(
    '/api/option/request_policy',
    { options }
  )
  return requireServerSuccess(response.data).data
}

export async function saveUpstreamErrorMessages(
  messages: Partial<Record<UpstreamErrorCategory, string>>,
  language: string
) {
  const response = await api.patch<Response<PolicyConfig>>(
    '/api/option/request_policy',
    { options: { UpstreamErrorMessages: JSON.stringify(messages) } },
    { headers: languageHeaders(language) }
  )
  return requireServerSuccess(response.data).data
}
