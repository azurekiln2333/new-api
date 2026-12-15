import type { Page } from '@playwright/test'

import { sessionHeaders } from './auth'

export interface ApiEnvelope<T = unknown> {
  success: true
  data?: T
  message?: unknown
  [key: string]: unknown
}

export interface ApiRequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
  data?: unknown
  params?: Record<string, string | number | boolean>
  headers?: Record<string, string>
}

// Use the browser's actual issued session for API fixture creation. Requests
// are sent once: a mutation or single-use authorization is never replayed.
export async function apiRequest<T = unknown>(
  page: Page,
  path: string,
  options: ApiRequestOptions = {}
): Promise<ApiEnvelope<T>> {
  const origin = new URL(page.url()).origin
  const url = new URL(path, origin)
  if (!path.startsWith('/api/') || url.origin !== origin) {
    throw new Error('E2E fixture requests must use a same-origin /api/ path')
  }
  const method = options.method ?? 'GET'
  const response = await page.request.fetch(url.toString(), {
    method,
    data: options.data,
    params: options.params,
    headers: {
      ...options.headers,
      ...(await sessionHeaders(page)),
      Origin: origin,
    },
    timeout: 30_000,
    maxRedirects: 0,
    maxRetries: 0,
  })
  try {
    if (!response.ok()) {
      throw new Error(`${method} ${url.pathname} returned HTTP ${response.status()}`)
    }
    const body: unknown = await response.json()
    if (
      typeof body !== 'object' ||
      body === null ||
      !('success' in body) ||
      body.success !== true
    ) {
      throw new Error(`${method} ${url.pathname} did not return a successful API envelope`)
    }
    return body as ApiEnvelope<T>
  } finally {
    await response.dispose()
  }
}
