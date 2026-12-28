import { once } from 'node:events'
import {
  createServer,
  type IncomingMessage,
  type Server,
  type ServerResponse,
} from 'node:http'

// Local fake CPA management server used by real-backend E2E tests. It speaks
// the subset of /v0/management that the gateway calls: auth-files listing,
// /api-call usage forwarding with $TOKEN$ substitution, and credential status
// toggles. All credentials are synthetic; no real upstream is contacted.

export interface FakeCpaCredential {
  auth_index: string
  name: string
  provider: string
  account_type?: string
  status?: string
  disabled?: boolean
  project_id?: string
}

export interface CpaUsageResponse {
  status_code: number
  body: string
}

export interface FakeCpaUpstream {
  url: string
  managementKey: string
  credentials: FakeCpaCredential[]
  usage: Map<string, CpaUsageResponse>
  statusCalls: { name: string; auth_index: string; disabled: boolean }[]
  /** Auth index whose status PATCH returns CPA's 404 credential-not-found. */
  failStatusAuthIndex: string | null
  apiCalls: Record<string, unknown>[]
  close: () => Promise<void>
}

const usageBodies: Record<string, string> = {
  claude: JSON.stringify({
    five_hour: { utilization: 12.5, resets_at: '2030-01-02T03:04:05Z' },
    seven_day: { utilization: 40 },
  }),
  codex: JSON.stringify({
    rate_limit: {
      primary_window: {
        used_percent: 21,
        limit_window_seconds: 18000,
        reset_at: 1900000000,
      },
      secondary_window: {
        used_percent: 48,
        limit_window_seconds: 604800,
        reset_at: 1900000001,
      },
    },
  }),
  kimi: JSON.stringify({
    limits: [
      {
        detail: {
          limit: 100,
          remaining: 40,
          resetTime: '2030-01-02T03:04:05Z',
        },
      },
    ],
    usage: { limit: 200, remaining: 150, resetTime: '2030-01-05T00:00:00Z' },
  }),
  xai: JSON.stringify({
    config: {
      currentPeriod: { type: 'weekly', end: '2030-01-08T00:00:00Z' },
      creditUsagePercent: 42.5,
    },
  }),
  antigravity: JSON.stringify({
    models: {
      'gemini-2.5-pro': {
        displayName: 'Gemini 2.5 Pro',
        quotaInfo: {
          remainingFraction: 0.25,
          resetTime: '2030-01-02T03:04:05Z',
        },
      },
    },
  }),
}

export function defaultUsageBody(provider: string): string {
  return usageBodies[provider.toLowerCase()] ?? '{}'
}

async function readBody(request: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = []
  for await (const chunk of request) chunks.push(Buffer.from(chunk as Buffer))
  return Buffer.concat(chunks).toString('utf8')
}

function sendJson(
  response: ServerResponse,
  status: number,
  body: unknown
): void {
  response.writeHead(status, { 'Content-Type': 'application/json' })
  response.end(JSON.stringify(body))
}

export async function startFakeCpaUpstream(
  managementKey: string,
  credentials: FakeCpaCredential[]
): Promise<FakeCpaUpstream> {
  const usage = new Map<string, CpaUsageResponse>()
  const statusCalls: { name: string; auth_index: string; disabled: boolean }[] =
    []
  const apiCalls: Record<string, unknown>[] = []
  const byIndex = new Map(credentials.map((item) => [item.auth_index, item]))
  const state: Pick<FakeCpaUpstream, 'failStatusAuthIndex'> = {
    failStatusAuthIndex: null,
  }

  const server: Server = createServer(async (request, response) => {
    const url = new URL(request.url ?? '/', 'http://127.0.0.1')
    if (request.headers.authorization !== `Bearer ${managementKey}`) {
      sendJson(response, 401, { error: 'invalid management key' })
      return
    }
    const raw = await readBody(request)
    if (
      url.pathname === '/v0/management/auth-files' &&
      request.method === 'GET'
    ) {
      sendJson(response, 200, { files: [...byIndex.values()] })
      return
    }
    if (
      url.pathname === '/v0/management/api-call' &&
      request.method === 'POST'
    ) {
      const input = JSON.parse(raw) as Record<string, unknown>
      apiCalls.push(input)
      const authIndex = String(input.auth_index ?? '')
      const credential = byIndex.get(authIndex)
      if (!credential || credential.disabled) {
        sendJson(response, 200, {
          status_code: 404,
          body: '{"error":"unavailable"}',
        })
        return
      }
      const headers = input.header as Record<string, string> | undefined
      if (headers?.Authorization !== 'Bearer $TOKEN$') {
        sendJson(response, 200, {
          status_code: 401,
          body: '{"error":"missing token placeholder"}',
        })
        return
      }
      const configured = usage.get(authIndex)
      if (configured) {
        sendJson(response, 200, configured)
      } else {
        sendJson(response, 200, {
          status_code: 200,
          body: defaultUsageBody(credential.provider),
        })
      }
      return
    }
    if (
      url.pathname === '/v0/management/auth-files/status' &&
      request.method === 'PATCH'
    ) {
      const input = JSON.parse(raw) as {
        name?: string
        auth_index?: string
        disabled?: boolean
      }
      const entry = byIndex.get(String(input.auth_index ?? ''))
      const call = {
        name: String(input.name ?? ''),
        auth_index: String(input.auth_index ?? ''),
        disabled: Boolean(input.disabled),
      }
      statusCalls.push(call)
      if (entry && state.failStatusAuthIndex === call.auth_index) {
        // Partial upstream failure: the gateway must still apply the other
        // credentials in this source and name this one in the error toast.
        // CPA's own 404 status contract maps to ErrCPACredentialNotFound.
        sendJson(response, 404, { error: 'synthetic credential unavailable' })
        return
      }
      if (!entry || entry.name !== call.name) {
        sendJson(response, 404, { error: 'credential not found' })
        return
      }
      entry.disabled = Boolean(input.disabled)
      entry.status = entry.disabled ? 'disabled' : 'active'
      sendJson(response, 200, { status: 'ok' })
      return
    }
    sendJson(response, 404, { error: 'unknown endpoint' })
  })

  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const address = server.address()
  if (!address || typeof address === 'string')
    throw new Error('No loopback address for fake CPA upstream')
  return {
    url: `http://127.0.0.1:${address.port}`,
    managementKey,
    credentials,
    usage,
    statusCalls,
    get failStatusAuthIndex() {
      return state.failStatusAuthIndex
    },
    set failStatusAuthIndex(value: string | null) {
      state.failStatusAuthIndex = value
    },
    apiCalls,
    close: () =>
      new Promise<void>((done, reject) => {
        server.close((error) => (error ? reject(error) : done()))
        server.closeAllConnections()
      }),
  }
}
