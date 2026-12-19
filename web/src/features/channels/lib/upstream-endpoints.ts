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

/** One concrete upstream text endpoint; the relay resolves it from model, Key, then channel. */
export type UpstreamEndpoint = 'chat' | 'responses' | 'messages' | 'gemini'

/** `supported_endpoints` and a Key's `upstream_protocol` accept these plus inherit. */
export type UpstreamEndpointChoice = 'inherit' | UpstreamEndpoint

export const UPSTREAM_ENDPOINTS: readonly UpstreamEndpoint[] = [
  'chat',
  'responses',
  'messages',
  'gemini',
]

/** Labels are i18n keys; render them through t(). */
export const UPSTREAM_ENDPOINT_LABEL_KEYS: Record<UpstreamEndpoint, string> = {
  chat: 'Chat Completions (/v1/chat/completions)',
  responses: 'Responses (/v1/responses)',
  messages: 'Anthropic Messages (/v1/messages)',
  gemini: 'Gemini generateContent (:generateContent)',
}

export const GEMINI_UPSTREAM_AUTH_OPTIONS = [
  { value: 'default', label: 'x-goog-api-key header (default)' },
  { value: 'bearer', label: 'Authorization: Bearer header' },
] as const

export function validEndpointPattern(pattern: string): boolean {
  const star = pattern.indexOf('*')
  return (
    pattern.length > 0 &&
    !/[\s\p{White_Space}]/u.test(pattern) &&
    (star === -1 || (star > 0 && star === pattern.length - 1))
  )
}

/** Match a channel model before the upstream alias mapping is applied. */
export function matchingEndpointPattern(
  rules: Record<string, string>,
  model: string
): string | undefined {
  if (Object.hasOwn(rules, model) && rules[model]) return model
  let best = ''
  for (const pattern of Object.keys(rules)) {
    if (
      pattern.length > best.length &&
      pattern.endsWith('*') &&
      validEndpointPattern(pattern) &&
      model.startsWith(pattern.slice(0, -1))
    ) {
      best = pattern
    }
  }
  return best || undefined
}

export function modelUpstreamEndpoint(
  modelEndpoints: Record<string, string> | undefined,
  model: string
): UpstreamEndpoint | undefined {
  if (!modelEndpoints) return undefined
  const pattern = matchingEndpointPattern(modelEndpoints, model)
  if (!pattern) return undefined
  const value = modelEndpoints[pattern]
  return UPSTREAM_ENDPOINTS.find((endpoint) => endpoint === value)
}

export function parseModelEndpoints(
  value: unknown
): Record<string, UpstreamEndpoint> {
  const result: Record<string, UpstreamEndpoint> = {}
  if (!value || typeof value !== 'object' || Array.isArray(value)) return result
  for (const [model, endpoint] of Object.entries(
    value as Record<string, unknown>
  )) {
    const valid = UPSTREAM_ENDPOINTS.find((candidate) => candidate === endpoint)
    if (valid) result[model] = valid
  }
  return result
}

/**
 * Which declaration a model inherits when it has no model-level endpoint:
 * a Key pinned to a protocol wins over the channel's endpoint set (the relay
 * picks the model's Key before routing; the UI shows the channel view).
 */
export function inheritedEndpointSource(
  inheritedProtocol: UpstreamEndpointChoice | undefined,
  channelEndpoints: readonly string[] | undefined
): { kind: 'key' | 'channel' } | null {
  if (inheritedProtocol && inheritedProtocol !== 'inherit') {
    return { kind: 'key' }
  }
  if (channelEndpoints?.length) {
    return { kind: 'channel' }
  }
  return null
}

/** Normalize a stored setting's endpoints and model map. */
export function readUpstreamEndpoints(parsed: unknown): {
  supportedEndpoints: UpstreamEndpoint[]
  modelEndpoints: Record<string, UpstreamEndpoint>
} {
  const record =
    parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : {}
  const supportedEndpoints = Array.isArray(record.supported_endpoints)
    ? record.supported_endpoints.filter((value): value is UpstreamEndpoint =>
        UPSTREAM_ENDPOINTS.some((endpoint) => endpoint === value)
      )
    : []
  return {
    supportedEndpoints,
    modelEndpoints: parseModelEndpoints(record.model_endpoints),
  }
}
