import { spawn } from 'node:child_process'

const binary = process.env.E2E_APP_BINARY
const sqlitePath = process.env.E2E_SQLITE_PATH

if (!binary || !sqlitePath) {
  throw new Error('E2E_APP_BINARY and E2E_SQLITE_PATH are required')
}

const child = spawn(binary, ['--port', process.env.PORT ?? '3000'], {
  env: {
    ...process.env,
    HOST: process.env.HOST ?? '127.0.0.1',
    PORT: process.env.PORT ?? '3000',
    SQLITE_PATH: sqlitePath,
    // Keep the child isolated from a developer or hosted runner's deployment
    // environment. Only the capacity suite uses the isolated CI Redis service.
    // SQLITE_PATH is consumed when SQL_DSN is unset.
    SQL_DSN: '',
    LOG_SQL_DSN: '',
    REDIS_CONN_STRING: process.env.E2E_CAPACITY_REDIS === '1' ? 'redis://127.0.0.1:6379/0' : '',
    NODE_TYPE: 'master',
    SESSION_SECRET: process.env.SESSION_SECRET ?? 'e2e-session-secret-change-me',
    CRYPTO_SECRET: process.env.CRYPTO_SECRET ?? 'e2e-crypto-secret-change-me',
    GIN_MODE: process.env.GIN_MODE ?? 'release',
    // All browser contexts share loopback. Give this isolated application a
    // suite-sized authentication budget while retaining rate-limit checks.
    CRITICAL_RATE_LIMIT: '1000',
    // Every browser case uses a real root login; retries and themes exceed the
    // production issuance budget while still keeping the isolated cap finite.
    USER_SESSION_ISSUANCE_LIMIT: '1000',
    // Key searches share the same root user across themes, viewports and browsers.
    SEARCH_RATE_LIMIT: '100',
    // The full suite made 2,091 API calls before its first 429 at limit 2,000.
    // Keep the isolated test bucket finite while allowing that measured suite.
    // Routing specs still enforce the production-sized per-page read budget.
    GLOBAL_API_RATE_LIMIT: '5000',
    // SPA navigations share that loopback across every browser context too.
    GLOBAL_WEB_RATE_LIMIT: '2000',
    BATCH_UPDATE_ENABLED: 'false',
    DEBUG: 'false',
  },
  stdio: 'inherit',
})

const terminate = (signal: NodeJS.Signals) => {
  if (!child.killed) child.kill(signal)
}

process.on('SIGINT', () => terminate('SIGINT'))
process.on('SIGTERM', () => terminate('SIGTERM'))

child.on('exit', (code, signal) => {
  if (signal) process.kill(process.pid, signal)
  process.exit(code ?? 1)
})
