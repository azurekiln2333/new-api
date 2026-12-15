import { api } from '@/lib/api'
import {
  AuthOperationError,
  authRequestOptions,
  authResult,
} from '@/lib/secure-verification'

import type {
  AccountOAuthCompletion,
  AccountOAuthFlow,
  AccountOAuthStart,
} from './oauth-types'

export async function startAccountOAuth(
  input: AccountOAuthStart,
  signal: AbortSignal
) {
  return readAccountOAuthFlow(
    await authResult<unknown>(
      api.post('/api/account/oauth/start', input, {
        ...authRequestOptions,
        signal,
        timeout: 30_000,
        singleUseAuthorization: true,
      })
    ),
    input
  )
}

export async function pollAccountOAuth(
  flow: AccountOAuthFlow,
  signal: AbortSignal
) {
  return readAccountOAuthFlow(
    await authResult<unknown>(
      api.post(
        '/api/account/oauth/poll',
        { flow_id: flow.flow_id },
        {
          ...authRequestOptions,
          signal,
          timeout: 30_000,
          singleUseAuthorization: true,
        }
      )
    ),
    flow
  )
}

export async function completeAccountOAuth(
  flow: AccountOAuthFlow,
  completion: AccountOAuthCompletion,
  signal: AbortSignal
) {
  return readAccountOAuthFlow(
    await authResult<unknown>(
      api.post(
        '/api/account/oauth/complete',
        { flow_id: flow.flow_id, ...completion },
        {
          ...authRequestOptions,
          signal,
          timeout: 30_000,
          singleUseAuthorization: true,
        }
      )
    ),
    flow
  )
}

// Project only the documented public fields; unexpected credential-bearing
// provider fields never enter feature state or query caches.
function readAccountOAuthFlow(
  value: unknown,
  expected: AccountOAuthStart & { flow_id?: string; expires_at?: number }
): AccountOAuthFlow {
  const invalid = () =>
    new AuthOperationError(
      'Account authorization failed. Start a new authorization.'
    )
  if (!value || typeof value !== 'object') throw invalid()
  const data = value as Record<string, unknown>
  if (
    typeof data.flow_id !== 'string' ||
    !data.flow_id ||
    data.flow_id.length > 512 ||
    (expected.flow_id !== undefined && expected.flow_id !== data.flow_id) ||
    data.provider !== expected.provider ||
    data.method !== expected.method ||
    typeof data.expires_at !== 'number' ||
    !Number.isSafeInteger(data.expires_at) ||
    (expected.expires_at !== undefined &&
      data.expires_at !== expected.expires_at) ||
    data.expires_at * 1000 > Date.now() + 15 * 60_000 ||
    typeof data.poll_after_ms !== 'number' ||
    !Number.isSafeInteger(data.poll_after_ms) ||
    data.poll_after_ms < 0 ||
    data.poll_after_ms > 900_000
  ) {
    throw invalid()
  }
  const base = {
    flow_id: data.flow_id,
    provider: expected.provider,
    method: expected.method,
    expires_at: data.expires_at,
    poll_after_ms: data.poll_after_ms,
  }
  if (data.status === 'awaiting_authorization') {
    if (
      data.completion_kind !== 'callback_url' ||
      typeof data.authorization_url !== 'string' ||
      data.authorization_url.length > 8192
    ) {
      throw invalid()
    }
    let url: URL
    try {
      url = new URL(data.authorization_url)
    } catch {
      throw invalid()
    }
    const endpoint =
      expected.provider === 'anthropic'
        ? 'https://claude.com/cai/oauth/authorize'
        : 'https://auth.openai.com/oauth/authorize'
    if (
      `${url.origin}${url.pathname}` !== endpoint ||
      url.username ||
      url.password ||
      url.hash ||
      url.protocol !== 'https:'
    ) {
      throw invalid()
    }
    return {
      ...base,
      status: 'awaiting_authorization',
      authorization_url: url.href,
      completion_kind: 'callback_url',
    }
  }
  if (data.status === 'processing' || data.status === 'expired') {
    return { ...base, status: data.status }
  }
  if (
    data.status === 'failed' &&
    typeof data.failure_code === 'string' &&
    /^ACCOUNT_OAUTH_[A-Z_]+$/.test(data.failure_code)
  ) {
    return { ...base, status: 'failed', failure_code: data.failure_code }
  }
  if (
    data.status === 'succeeded' &&
    typeof data.account_id === 'number' &&
    Number.isSafeInteger(data.account_id) &&
    data.account_id > 0 &&
    data.platform === expected.provider &&
    data.type ===
      (expected.method === 'setup-token' ? 'setup-token' : 'oauth') &&
    typeof data.name === 'string' &&
    [...data.name].length <= 100
  ) {
    return {
      ...base,
      status: 'succeeded',
      account_id: data.account_id,
      platform: data.platform,
      type: data.type,
      name: data.name,
    }
  }
  throw invalid()
}
