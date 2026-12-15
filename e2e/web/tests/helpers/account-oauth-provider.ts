import { spawnSync } from 'node:child_process'
import { createDecipheriv, hkdfSync } from 'node:crypto'
import { readFile } from 'node:fs/promises'

import type {
  AccountOAuthProviderManifest,
  AccountOAuthProviderSnapshot,
} from '../../account-oauth-provider-fixture'

// Node-only control of the synthetic provider. This capability never enters a
// browser page, storage, application configuration or management request.
export async function prepareAccountOAuthProvider(authorizationURL: string) {
  const sqlitePath = process.env.E2E_SQLITE_PATH
  if (!process.env.E2E_APP_BINARY || !sqlitePath)
    throw new Error(
      'OAuth provider fixture requires the isolated E2E application'
    )
  const manifest = JSON.parse(
    await readFile(sqlitePath + '.account-oauth-provider.json', 'utf8')
  ) as AccountOAuthProviderManifest
  const controlURL = new URL(manifest.controlURL)
  if (
    controlURL.protocol !== 'http:' ||
    controlURL.hostname !== '127.0.0.1' ||
    controlURL.pathname !== '/' ||
    controlURL.username ||
    controlURL.password
  )
    throw new Error('Invalid OAuth fixture control address')
  const control = async (path: string, method: string, body?: unknown) => {
    const response = await fetch(new URL(path, controlURL), {
      method,
      headers: {
        Authorization: 'Bearer ' + manifest.controlToken,
        'Content-Type': 'application/json',
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      redirect: 'error',
      signal: AbortSignal.timeout(10_000),
    })
    if (!response.ok)
      throw new Error('OAuth fixture control failed: ' + response.status)
    return response.json()
  }
  const result = (await control('/prepare', 'POST', { authorizationURL })) as {
    code: string
    accessToken: string
    refreshToken: string
  }
  const authorization = new URL(authorizationURL)
  const callback = new URL('https://platform.claude.com/oauth/code/callback')
  callback.searchParams.set('code', result.code)
  callback.searchParams.set(
    'state',
    authorization.searchParams.get('state') ?? ''
  )
  return {
    callbackURL: callback.toString(),
    credentials: {
      accessToken: result.accessToken,
      refreshToken: result.refreshToken,
    },
    snapshot: async () =>
      (await control(
        '/case/' + result.code,
        'GET'
      )) as AccountOAuthProviderSnapshot,
    output: async () =>
      (await control('/case/' + result.code, 'POST')) as {
        plaintextPresent: boolean
      },
    storage: (accountID: number) => {
      if (!Number.isSafeInteger(accountID) || accountID <= 0)
        throw new Error('Invalid fixture account ID')
      const inspection = spawnSync(
        process.env.E2E_PYTHON_BINARY ?? 'python3',
        [
          '-c',
          [
            'import json, pathlib, sqlite3, sys',
            'data = json.load(sys.stdin)',
            'database = sqlite3.connect(pathlib.Path(data["path"]).resolve().as_uri() + "?mode=ro", uri=True)',
            'row = database.execute("SELECT credentials FROM accounts WHERE id = ? AND deleted_at IS NULL", (data["id"],)).fetchone()',
            'database.close()',
            'print(json.dumps({"envelope": row[0] if row else None, "plaintextPresent": bool(row and any(secret in row[0] for secret in data["secrets"]))}))',
          ].join('\n'),
        ],
        {
          input: JSON.stringify({
            path: sqlitePath,
            id: accountID,
            secrets: [result.accessToken, result.refreshToken],
          }),
          encoding: 'utf8',
          timeout: 10_000,
        }
      )
      if (inspection.status !== 0 || inspection.error)
        throw new Error('OAuth fixture account storage inspection failed')
      const stored = JSON.parse(inspection.stdout) as {
        envelope: string | null
        plaintextPresent: boolean
      }
      if (!stored.envelope?.startsWith('v1:'))
        return {
          credentialEncrypted: false,
          plaintextPresent: stored.plaintextPresent,
          credentialMatches: false,
        }
      const purpose = 'accounts/credentials/' + accountID
      const secret =
        (process.env.CRYPTO_SECRET ?? 'e2e-crypto-secret-change-me') ||
        (process.env.SESSION_SECRET ?? 'e2e-session-secret-change-me')
      const key = hkdfSync(
        'sha256',
        Buffer.from(secret),
        Buffer.alloc(0),
        Buffer.from('new-api/secret-box/v1/' + purpose),
        32
      )
      const sealed = Buffer.from(stored.envelope.slice(3), 'base64')
      if (sealed.length < 28)
        throw new Error('OAuth fixture account credential envelope is invalid')
      const decipher = createDecipheriv(
        'aes-256-gcm',
        Buffer.from(key),
        sealed.subarray(0, 12)
      )
      decipher.setAAD(Buffer.from(purpose))
      decipher.setAuthTag(sealed.subarray(-16))
      const opened = Buffer.concat([
        decipher.update(sealed.subarray(12, -16)),
        decipher.final(),
      ])
      try {
        const credentials = JSON.parse(opened.toString('utf8')) as {
          access_token?: string
          refresh_token?: string
        }
        return {
          credentialEncrypted: true,
          plaintextPresent: stored.plaintextPresent,
          credentialMatches:
            credentials.access_token === result.accessToken &&
            credentials.refresh_token === result.refreshToken,
        }
      } finally {
        opened.fill(0)
      }
    },
    dispose: async () => {
      await control('/case/' + result.code, 'DELETE')
    },
  }
}
