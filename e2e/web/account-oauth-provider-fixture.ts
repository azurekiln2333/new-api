import { spawnSync } from 'node:child_process'
import { createHash, randomBytes, timingSafeEqual } from 'node:crypto'
import { chmod, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import {
  createServer,
  type IncomingMessage,
  type ServerResponse,
} from 'node:http'
import { createServer as createSecureServer } from 'node:https'
import { connect, type Socket } from 'node:net'
import { dirname, join, relative, resolve } from 'node:path'

const providerHost = 'platform.claude.com'
const tokenPath = '/v1/oauth/token'
const redirectURI = 'https://platform.claude.com/oauth/code/callback'
const clientID = '9d1c250a-e61b-44d9-88ed-5944d1962f5e'

export interface AccountOAuthProviderManifest {
  controlURL: string
  controlToken: string
}

export interface AccountOAuthProviderSnapshot {
  tokenPosts: number
  acceptedTokenPosts: number
  rejectedTokenPosts: number
  pkceVerified: boolean
}

interface ProviderCase extends AccountOAuthProviderSnapshot {
  code: string
  state: string
  challenge: string
  accessToken: string
  refreshToken: string
  plaintextInOutput: boolean
}

async function requestObject(
  request: IncomingMessage
): Promise<Record<string, unknown>> {
  const chunks: Buffer[] = []
  let size = 0
  for await (const chunk of request) {
    const bytes = Buffer.from(chunk)
    size += bytes.length
    if (size > 16_384) throw new Error('Fixture body limit exceeded')
    chunks.push(bytes)
  }
  const body: unknown = JSON.parse(Buffer.concat(chunks).toString('utf8'))
  if (!body || typeof body !== 'object' || Array.isArray(body))
    throw new Error('Invalid fixture body')
  return body as Record<string, unknown>
}

function respond(
  response: ServerResponse,
  status: number,
  body: unknown
): void {
  response.writeHead(status, {
    'Content-Type': 'application/json',
    'Cache-Control': 'no-store',
  })
  response.end(JSON.stringify(body))
}

// Only loopback sockets and ephemeral certificate files belong to this fixture.
// It never resolves or connects to a requested external destination. Go still
// verifies the fixed hostname and private CA through its ordinary TLS client.
export async function startAccountOAuthProviderFixture(sqlitePath: string) {
  const tempRoot = resolve(process.env.RUNNER_TEMP ?? 'E:/MyNewProjects/Temp')
  const databasePath = resolve(sqlitePath)
  const relativeDatabase = relative(tempRoot, databasePath)
  if (
    relativeDatabase.startsWith('..') ||
    resolve(tempRoot, relativeDatabase) !== databasePath
  )
    throw new Error('OAuth fixture requires an isolated temporary database')
  const directory = await mkdtemp(
    join(dirname(databasePath), 'account-oauth-provider-')
  )
  await chmod(directory, 0o700)
  const manifestPath = databasePath + '.account-oauth-provider.json'
  const caPath = join(directory, 'ca.pem')
  const caKeyPath = join(directory, 'ca.key')
  const leafPath = join(directory, 'provider.pem')
  const leafKeyPath = join(directory, 'provider.key')
  const csrPath = join(directory, 'provider.csr')
  const extensionsPath = join(directory, 'provider.ext')
  const sockets = new Set<Socket>()
  const cases = new Map<string, ProviderCase>()
  let applicationOutputTail = ''
  const controlToken = randomBytes(32).toString('base64url')
  const openssl = process.env.E2E_OPENSSL_BINARY ?? 'openssl'
  const certificateCommand = (args: string[]) => {
    const result = spawnSync(openssl, args, {
      stdio: 'ignore',
      timeout: 30_000,
    })
    if (result.status !== 0 || result.error)
      throw new Error('OAuth fixture certificate generation failed')
  }
  const proxy = createServer((_request, response) =>
    respond(response, 403, { error: 'CONNECT required' })
  )
  let secure: ReturnType<typeof createSecureServer> | undefined
  let control: ReturnType<typeof createServer> | undefined
  let stopped = false
  const trackSocket = (socket: Socket) => {
    sockets.add(socket)
    socket.on('error', () => socket.destroy())
    socket.once('close', () => sockets.delete(socket))
  }
  const stop = async () => {
    if (stopped) return
    stopped = true
    for (const socket of sockets) socket.destroy()
    await Promise.all(
      [proxy, secure, control].map(async (server) => {
        if (server?.listening)
          await new Promise<void>((resolve) => server.close(() => resolve()))
      })
    )
    cases.clear()
    applicationOutputTail = ''
    await rm(manifestPath, { force: true })
    await rm(directory, { recursive: true, force: true })
  }

  try {
    certificateCommand([
      'req',
      '-x509',
      '-newkey',
      'rsa:2048',
      '-nodes',
      '-sha256',
      '-days',
      '1',
      '-subj',
      '/CN=New API OAuth E2E private CA',
      '-keyout',
      caKeyPath,
      '-out',
      caPath,
      '-addext',
      'basicConstraints=critical,CA:TRUE',
      '-addext',
      'keyUsage=critical,keyCertSign,cRLSign',
    ])
    certificateCommand([
      'req',
      '-newkey',
      'rsa:2048',
      '-nodes',
      '-sha256',
      '-subj',
      '/CN=' + providerHost,
      '-keyout',
      leafKeyPath,
      '-out',
      csrPath,
    ])
    await writeFile(
      extensionsPath,
      'subjectAltName=DNS:' +
        providerHost +
        '\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth\n',
      { mode: 0o600 }
    )
    certificateCommand([
      'x509',
      '-req',
      '-in',
      csrPath,
      '-CA',
      caPath,
      '-CAkey',
      caKeyPath,
      '-CAcreateserial',
      '-days',
      '1',
      '-sha256',
      '-extfile',
      extensionsPath,
      '-out',
      leafPath,
    ])
    await Promise.all(
      [caKeyPath, leafKeyPath].map((path) => chmod(path, 0o600))
    )

    secure = createSecureServer(
      {
        key: await readFile(leafKeyPath),
        cert: await readFile(leafPath),
        minVersion: 'TLSv1.2',
      },
      async (request, response) => {
        if (
          request.method !== 'POST' ||
          request.url !== tokenPath ||
          request.headers.host !== providerHost ||
          request.headers.authorization ||
          !request.headers['content-type']?.startsWith('application/json')
        ) {
          respond(response, 400, { error: 'Invalid provider request' })
          return
        }
        try {
          const body = await requestObject(request)
          const current =
            typeof body.code === 'string' ? cases.get(body.code) : undefined
          if (!current) {
            respond(response, 400, { error: 'Unknown authorization code' })
            return
          }
          current.tokenPosts++
          const verifier =
            typeof body.code_verifier === 'string' ? body.code_verifier : ''
          const challenge = createHash('sha256')
            .update(verifier)
            .digest('base64url')
          if (
            current.acceptedTokenPosts !== 0 ||
            body.grant_type !== 'authorization_code' ||
            body.client_id !== clientID ||
            body.redirect_uri !== redirectURI ||
            body.state !== current.state ||
            verifier.length < 43 ||
            challenge !== current.challenge
          ) {
            current.rejectedTokenPosts++
            respond(response, 400, { error: 'Invalid authorization grant' })
            return
          }
          current.acceptedTokenPosts++
          current.pkceVerified = true
          respond(response, 200, {
            access_token: current.accessToken,
            refresh_token: current.refreshToken,
            token_type: 'Bearer',
            expires_in: 3600,
          })
        } catch {
          respond(response, 400, { error: 'Invalid provider body' })
        }
      }
    )
    secure.on('connection', trackSocket)
    secure.on('tlsClientError', (_error, socket) => socket.destroy())
    secure.requestTimeout = 10_000
    await new Promise<void>((resolve, reject) => {
      secure!.once('error', reject)
      secure!.listen(0, '127.0.0.1', resolve)
    })
    const secureAddress = secure.address()
    if (!secureAddress || typeof secureAddress === 'string')
      throw new Error('OAuth provider has no port')

    proxy.on('connection', trackSocket)
    proxy.on('connect', (request, socket, head) => {
      if (request.url !== providerHost + ':443') {
        socket.end('HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n')
        return
      }
      const upstream = connect(secureAddress.port, '127.0.0.1')
      trackSocket(upstream)
      upstream.once('connect', () => {
        socket.write('HTTP/1.1 200 Connection Established\r\n\r\n')
        if (head.length > 0) upstream.write(head)
        socket.pipe(upstream).pipe(socket)
      })
      socket.once('close', () => upstream.destroy())
      upstream.once('close', () => socket.destroy())
    })
    await new Promise<void>((resolve, reject) => {
      proxy.once('error', reject)
      proxy.listen(0, '127.0.0.1', resolve)
    })
    const proxyAddress = proxy.address()
    if (!proxyAddress || typeof proxyAddress === 'string')
      throw new Error('OAuth proxy has no port')

    control = createServer(async (request, response) => {
      const authorization = request.headers.authorization ?? ''
      const expected = 'Bearer ' + controlToken
      if (
        request.headers.origin ||
        Buffer.byteLength(authorization) !== Buffer.byteLength(expected) ||
        !timingSafeEqual(Buffer.from(authorization), Buffer.from(expected))
      ) {
        respond(response, 403, { error: 'Fixture access denied' })
        return
      }
      try {
        if (request.method === 'POST' && request.url === '/prepare') {
          const input = await requestObject(request)
          const address = new URL(
            typeof input.authorizationURL === 'string'
              ? input.authorizationURL
              : ''
          )
          const state = address.searchParams.get('state')
          const challenge = address.searchParams.get('code_challenge')
          if (
            address.origin + address.pathname !==
              'https://claude.com/cai/oauth/authorize' ||
            address.username ||
            address.password ||
            address.hash ||
            address.searchParams.get('client_id') !== clientID ||
            address.searchParams.get('redirect_uri') !== redirectURI ||
            address.searchParams.get('code_challenge_method') !== 'S256' ||
            !state ||
            !challenge ||
            cases.size >= 100
          ) {
            respond(response, 400, { error: 'Invalid authorization URL' })
            return
          }
          const code = 'e2e-code-' + randomBytes(24).toString('base64url')
          const current: ProviderCase = {
            code,
            state,
            challenge,
            accessToken: 'e2e-access-' + randomBytes(24).toString('base64url'),
            refreshToken:
              'e2e-refresh-' + randomBytes(24).toString('base64url'),
            tokenPosts: 0,
            acceptedTokenPosts: 0,
            rejectedTokenPosts: 0,
            pkceVerified: false,
            plaintextInOutput: false,
          }
          cases.set(code, current)
          respond(response, 200, {
            code,
            accessToken: current.accessToken,
            refreshToken: current.refreshToken,
          })
          return
        }
        const code = request.url?.startsWith('/case/')
          ? request.url.slice('/case/'.length)
          : ''
        const current = cases.get(code)
        if (!current) {
          respond(response, 404, { error: 'Unknown fixture case' })
          return
        }
        if (request.method === 'GET') {
          const {
            tokenPosts,
            acceptedTokenPosts,
            rejectedTokenPosts,
            pkceVerified,
          } = current
          respond(response, 200, {
            tokenPosts,
            acceptedTokenPosts,
            rejectedTokenPosts,
            pkceVerified,
          })
        } else if (
          request.method === 'POST' &&
          request.url === '/case/' + code
        ) {
          respond(response, 200, {
            plaintextPresent: current.plaintextInOutput,
          })
        } else if (request.method === 'DELETE') {
          cases.delete(code)
          respond(response, 200, { disposed: true })
        } else respond(response, 405, { error: 'Invalid fixture method' })
      } catch {
        respond(response, 400, { error: 'Invalid fixture request' })
      }
    })
    control.on('connection', trackSocket)
    control.requestTimeout = 10_000
    await new Promise<void>((resolve, reject) => {
      control!.once('error', reject)
      control!.listen(0, '127.0.0.1', resolve)
    })
    const controlAddress = control.address()
    if (!controlAddress || typeof controlAddress === 'string')
      throw new Error('OAuth control has no port')
    const manifest: AccountOAuthProviderManifest = {
      controlURL: 'http://127.0.0.1:' + controlAddress.port,
      controlToken,
    }
    await writeFile(manifestPath, JSON.stringify(manifest), { mode: 0o600 })
    return {
      proxyURL: 'http://127.0.0.1:' + proxyAddress.port,
      caPath,
      stop,
      observeApplicationOutput: (chunk: Buffer | string) => {
        const output = applicationOutputTail + chunk.toString()
        for (const current of cases.values()) {
          current.plaintextInOutput ||=
            output.includes(current.accessToken) ||
            output.includes(current.refreshToken)
        }
        applicationOutputTail = output.slice(-512)
      },
    }
  } catch (error) {
    await stop()
    throw error
  }
}
