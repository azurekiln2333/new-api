import { spawn } from 'node:child_process'

import { startAccountOAuthProviderFixture } from './account-oauth-provider-fixture'

const binary = process.env.E2E_APP_BINARY
const sqlitePath = process.env.E2E_SQLITE_PATH

if (!binary || !sqlitePath) {
  throw new Error('E2E_APP_BINARY and E2E_SQLITE_PATH are required')
}

const oauthProvider = await startAccountOAuthProviderFixture(sqlitePath)
const child = spawn(binary, ['--port', process.env.PORT ?? '3000'], {
  env: {
    ...process.env,
    HOST: process.env.HOST ?? '127.0.0.1',
    PORT: process.env.PORT ?? '3000',
    SQLITE_PATH: sqlitePath,
    // Keep the child isolated from a developer or hosted runner's deployment
    // environment. The E2E contract is a fresh SQLite primary with no log DB
    // and no Redis; SQLITE_PATH is consumed when SQL_DSN is unset.
    SQL_DSN: '',
    LOG_SQL_DSN: '',
    REDIS_CONN_STRING: '',
    // Only this fresh application trusts the ephemeral CA and uses the
    // allowlisted proxy. Existing loopback relay fixtures remain direct.
    HTTPS_PROXY: oauthProvider.proxyURL,
    https_proxy: oauthProvider.proxyURL,
    HTTP_PROXY: oauthProvider.proxyURL,
    http_proxy: oauthProvider.proxyURL,
    NO_PROXY: 'localhost,127.0.0.1,::1',
    no_proxy: 'localhost,127.0.0.1,::1',
    SSL_CERT_FILE: oauthProvider.caPath,
    NODE_TYPE: 'master',
    SESSION_SECRET:
      process.env.SESSION_SECRET ?? 'e2e-session-secret-change-me',
    CRYPTO_SECRET: process.env.CRYPTO_SECRET ?? 'e2e-crypto-secret-change-me',
    GIN_MODE: process.env.GIN_MODE ?? 'release',
    // All browser contexts share loopback. Give this isolated application a
    // suite-sized authentication budget while retaining rate-limit checks.
    CRITICAL_RATE_LIMIT: '1000',
    // Browser cases issue fresh root sessions; retries exceeded the 100-per-day
    // production allowance. Keep this isolated suite's issuance budget finite.
    USER_SESSION_ISSUANCE_LIMIT: '500',
    // The full suite made 2,091 API calls before its first 429 at limit 2,000.
    // Keep the isolated test bucket finite while allowing that measured suite.
    // Routing specs still enforce the production-sized per-page read budget.
    GLOBAL_API_RATE_LIMIT: '5000',
    // SPA navigations share that loopback across every browser context too.
    GLOBAL_WEB_RATE_LIMIT: '2000',
    BATCH_UPDATE_ENABLED: 'false',
    DEBUG: 'false',
  },
  stdio: ['inherit', 'pipe', 'pipe'],
})

child.stdout?.on('data', (chunk: Buffer) => {
  oauthProvider.observeApplicationOutput(chunk)
  process.stdout.write(chunk)
})
child.stderr?.on('data', (chunk: Buffer) => {
  oauthProvider.observeApplicationOutput(chunk)
  process.stderr.write(chunk)
})

const terminate = (signal: NodeJS.Signals) => {
  if (!child.killed) child.kill(signal)
}

process.on('SIGINT', () => terminate('SIGINT'))
process.on('SIGTERM', () => terminate('SIGTERM'))

child.on('error', async () => {
  await oauthProvider.stop()
  process.exit(1)
})

child.on('exit', async (code, signal) => {
  await oauthProvider.stop()
  process.exit(signal ? 0 : (code ?? 1))
})
