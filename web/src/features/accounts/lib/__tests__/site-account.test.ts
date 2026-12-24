import { describe, expect, it } from 'vitest'

import {
  siteAccountDefaults,
  siteAccountFields,
  siteAccountMissingCredential,
  siteAccountPayload,
  siteAccountSavedSecrets,
  siteAccountSchema,
  siteAccountTypeOf,
} from '../site-account'
import { accountsMatchingSite, canonicalCheckinSiteUrl } from '../site-url'

const t = ((key: string) => key) as never

describe('check-in site account helpers', () => {
  it('matches accounts by canonical site address only', () => {
    const rows = [
      { id: 1, site_account: { site_url: 'https://Site.example.com/' } },
      { id: 2, site_account: { site_url: 'https://other.example.com' } },
      { id: 3 },
    ]
    const matched = accountsMatchingSite(rows, 'https://site.example.com')
    expect(matched.map((row) => row.id)).toEqual([1])
    expect(
      accountsMatchingSite(rows, 'https://site.example.com/v1').map(
        (row) => row.id
      )
    ).toEqual([1])
    expect(accountsMatchingSite(rows, '')).toEqual([])
  })

  it('normalizes trailing slashes, query and fragment', () => {
    expect(canonicalCheckinSiteUrl('https://a.example.com/base/?x=1#top')).toBe(
      'https://a.example.com/base'
    )
    expect(canonicalCheckinSiteUrl(' https://b/api/v1/ ')).toBe('https://b')
  })

  it('builds a password payload for sub2api and a token payload for newapi', () => {
    const password = siteAccountPayload({
      ...siteAccountDefaults('sub2api', undefined, 'https://site.example.com'),
      name: 'Site',
      username: 'alice',
      password: 'secret',
    })
    expect(password).toMatchObject({
      platform: 'sub2api',
      type: 'upstream',
      credentials: {
        site_url: 'https://site.example.com',
        username: 'alice',
        password: 'secret',
        auth_mode: 'password',
      },
    })

    const token = siteAccountPayload({
      ...siteAccountDefaults('newapi'),
      name: 'Site',
      type: 'token',
      site_url: 'https://newapi.example.com',
      user_id: '42',
      access_token: 'tok',
      password: 'ignored',
    })
    expect(token.type).toBe('apikey')
    expect(token.credentials).toEqual({
      site_url: 'https://newapi.example.com',
      user_id: '42',
      access_token: 'tok',
      auth_mode: 'token',
    })
  })

  it('requires a site address and the mode credential', () => {
    expect(siteAccountMissingCredential('sub2api', 'password', {})).toBe(
      'site_url'
    )
    expect(
      siteAccountMissingCredential('sub2api', 'password', {
        site_url: 'https://x',
      })
    ).toBe('password')
    expect(
      siteAccountMissingCredential('newapi', 'token', { site_url: 'https://x' })
    ).toBe('access_token')
    expect(
      siteAccountMissingCredential('newapi', 'token', {
        site_url: 'https://x',
        access_token: 'tok',
      })
    ).toBe('user_id')
    expect(
      siteAccountMissingCredential('newapi', 'password', {
        site_url: 'https://x',
        access_token: 'tok',
      })
    ).toBe('user_id')
    expect(
      siteAccountMissingCredential('newapi', 'password', {
        site_url: 'https://x',
        user_id: '42',
        access_token: 'tok',
      })
    ).toBeUndefined()
    expect(
      siteAccountMissingCredential('sub2api', 'password', {
        site_url: 'https://x',
        password: 'p',
      })
    ).toBe('username')
    expect(
      siteAccountMissingCredential('sub2api', 'password', {
        site_url: 'https://x',
        password: 'p',
        email: 'a@b.c',
      })
    ).toBeUndefined()
  })

  it('restores the saved site address and connection method when editing', () => {
    const defaults = siteAccountDefaults('sub2api', {
      platform: 'newapi',
      type: 'apikey',
      site_account: { site_url: 'https://saved.example.com' },
    })
    expect(defaults.platform).toBe('newapi')
    expect(defaults.type).toBe('token')
    expect(defaults.site_url).toBe('https://saved.example.com')
  })

  it('detects the saved connection method and seeded site address', () => {
    expect(siteAccountTypeOf({ site_account: { auth_mode: 'token' } })).toBe(
      'token'
    )
    expect(siteAccountTypeOf({ type: 'oauth' })).toBe('token')
    expect(siteAccountTypeOf({ type: 'upstream' })).toBe('password')
    expect(siteAccountTypeOf({ type: 'apikey' })).toBe('token')
    expect(siteAccountTypeOf(undefined)).toBe('password')
    expect(siteAccountFields('sub2api', 'password')).toContain('password')
    expect(siteAccountFields('sub2api', 'token')).not.toContain('password')
    expect(siteAccountFields('newapi', 'token')).toContain('user_id')
    const defaults = siteAccountDefaults('newapi', undefined, 'https://s')
    expect(defaults.platform).toBe('newapi')
    expect(defaults.site_url).toBe('https://s')
    expect(siteAccountPayload(defaults).name).toBe('')
    expect(t).toBeDefined()
  })
})

describe('editing an existing check-in site account', () => {
  // Backend shape: every stored credential key is the literal "set" in
  // credentials_masked; only site_account carries real non-secret values.
  const editingAccount = {
    platform: 'sub2api',
    type: 'upstream',
    name: 'Saved',
    status: 'active',
    credentials_masked: {
      site_url: 'set',
      username: 'set',
      email: 'set',
      user_id: 'set',
      password: 'set',
      auth_mode: 'set',
    },
    site_account: {
      site_url: 'https://saved.example.com',
      username: 'alice',
      email: 'alice@example.com',
      user_id: '42',
      auth_mode: 'password',
    },
  }

  it('never copies the set placeholder into the form', () => {
    const defaults = siteAccountDefaults('sub2api', editingAccount)
    expect(defaults.site_url).toBe('https://saved.example.com')
    expect(defaults.username).toBe('alice')
    expect(defaults.email).toBe('alice@example.com')
    expect(defaults.user_id).toBe('42')
    expect(JSON.stringify(defaults)).not.toContain('"set"')
  })

  it('reads auth_mode from site_account, not credentials_masked', () => {
    const importedToken = {
      platform: 'newapi',
      type: 'oauth',
      name: 'Imported',
      status: 'active',
      credentials_masked: { auth_mode: 'set', access_token: 'set' },
      site_account: {
        site_url: 'https://newapi.example.com',
        user_id: '42',
        auth_mode: 'token',
      },
    }
    expect(siteAccountTypeOf(importedToken)).toBe('token')
    const defaults = siteAccountDefaults('newapi', importedToken)
    expect(defaults.type).toBe('token')
    expect(defaults.site_url).toBe('https://newapi.example.com')
    expect(defaults.user_id).toBe('42')
    expect(JSON.stringify(defaults)).not.toContain('"set"')
  })

  it('saves an edit that only changes the name without re-entering secrets', () => {
    const schema = siteAccountSchema(t, {
      editing: true,
      saved: siteAccountSavedSecrets(editingAccount),
    })
    const parsed = schema.safeParse({
      ...siteAccountDefaults('sub2api', editingAccount),
      name: 'Renamed',
      password: '',
      access_token: '',
      refresh_token: '',
    })
    expect(parsed.success).toBe(true)
  })

  it('still requires a new password when the connection method has none stored', () => {
    const schema = siteAccountSchema(t, { editing: true, saved: {} })
    const parsed = schema.safeParse({
      ...siteAccountDefaults('newapi', {
        platform: 'newapi',
        type: 'apikey',
        site_account: {
          site_url: 'https://saved.example.com',
          auth_mode: 'token',
        },
      }),
      name: 'Saved',
      type: 'token',
      access_token: '',
    })
    expect(parsed.success).toBe(false)
  })

  it('keeps the saved account type and mode when no new secret is entered', () => {
    const values = {
      ...siteAccountDefaults('sub2api', editingAccount),
      name: 'Renamed',
      password: '',
    }
    const payload = siteAccountPayload(values, {
      editing: true,
      account: editingAccount,
    })
    expect(payload.type).toBe('upstream')
    expect(payload.credentials.auth_mode).toBe('password')
    expect(payload.credentials).not.toHaveProperty('password')
    expect(payload.credentials.site_url).toBe('https://saved.example.com')
    expect(payload.credentials.username).toBe('alice')
    expect(JSON.stringify(payload)).not.toContain('"set"')
  })

  it('keeps an imported token account as token when editing its notes only', () => {
    const account = {
      platform: 'newapi',
      type: 'oauth',
      name: 'Imported',
      status: 'active',
      credentials_masked: { access_token: 'set', auth_mode: 'set' },
      site_account: {
        site_url: 'https://newapi.example.com',
        user_id: '42',
        auth_mode: 'token',
      },
    }
    const values = {
      ...siteAccountDefaults('newapi', account),
      notes: 'Updated',
    }
    const payload = siteAccountPayload(values, { editing: true, account })
    expect(payload.type).toBe('apikey')
    expect(payload.credentials.auth_mode).toBe('token')
    expect(payload.credentials).not.toHaveProperty('access_token')
    expect(payload.credentials).not.toHaveProperty('password')
    expect(JSON.stringify(payload)).not.toContain('"set"')
  })

  it('saves an edit of a sub2api token account that only stores a refresh token', () => {
    const account = {
      platform: 'sub2api',
      type: 'oauth',
      name: 'Refresh',
      status: 'active',
      credentials_masked: { refresh_token: 'set', auth_mode: 'set' },
      site_account: {
        site_url: 'https://sub.example.com',
        username: 'alice',
        auth_mode: 'token',
      },
    }
    const schema = siteAccountSchema(t, {
      editing: true,
      saved: siteAccountSavedSecrets(account),
    })
    const defaults = siteAccountDefaults('sub2api', account)
    expect(defaults.type).toBe('token')
    const parsed = schema.safeParse({ ...defaults, notes: 'Renamed' })
    expect(parsed.success).toBe(true)
    const payload = siteAccountPayload(
      { ...defaults, notes: 'Renamed' },
      { editing: true, account }
    )
    expect(payload.type).toBe('apikey')
    expect(payload.credentials.auth_mode).toBe('token')
    expect(payload.credentials).not.toHaveProperty('refresh_token')
  })

  it('switches to token mode only when a new token is entered on edit', () => {
    const values = {
      ...siteAccountDefaults('sub2api', editingAccount),
      name: 'Renamed',
      type: 'token' as const,
      access_token: 'new-token',
    }
    const payload = siteAccountPayload(values, {
      editing: true,
      account: editingAccount,
    })
    expect(payload.type).toBe('apikey')
    expect(payload.credentials.auth_mode).toBe('token')
    expect(payload.credentials.access_token).toBe('new-token')
  })

  it('keeps password mode when a token is refreshed on a password account', () => {
    const account = { ...editingAccount, platform: 'newapi' }
    const payload = siteAccountPayload(
      { ...siteAccountDefaults('newapi', account), access_token: 'new-token' },
      { editing: true, account }
    )
    expect(payload.type).toBe('upstream')
    expect(payload.credentials.auth_mode).toBe('password')
    expect(payload.credentials.access_token).toBe('new-token')
  })

  it('asks for a password before moving a token account to password mode', () => {
    expect(
      siteAccountMissingCredential(
        'newapi',
        'password',
        { site_url: 'https://saved.example.com', user_id: '42' },
        { editing: true, saved: { access_token: 'set' } }
      )
    ).toBe('password')
  })

  it('shows empty fields when the server returned no site_account values', () => {
    const account = {
      platform: 'newapi',
      type: 'upstream',
      name: 'Saved',
      status: 'active',
      credentials_masked: { site_url: 'set', username: 'set' },
      site_account: {
        site_url: 'https://saved.example.com',
        auth_mode: 'password',
      },
    }
    const defaults = siteAccountDefaults('newapi', account)
    expect(defaults.username).toBe('')
    expect(defaults.email).toBe('')
    expect(defaults.user_id).toBe('')
    expect(defaults.site_url).toBe('https://saved.example.com')
    const payload = siteAccountPayload(
      { ...defaults, password: 'new-password' },
      { editing: true, account }
    )
    expect(payload.credentials.site_url).toBe('https://saved.example.com')
    expect(payload.credentials.password).toBe('new-password')
    expect(JSON.stringify(payload)).not.toContain('"set"')
  })

  it('allows a sub2api token account that only carries a refresh token', () => {
    const values = {
      ...siteAccountDefaults('sub2api'),
      name: 'Refresh only',
      type: 'token' as const,
      site_url: 'https://sub.example.com',
      access_token: '',
      refresh_token: 'refresh-only',
    }
    expect(
      siteAccountMissingCredential('sub2api', 'token', values)
    ).toBeUndefined()
    const schema = siteAccountSchema(t)
    expect(schema.safeParse(values).success).toBe(true)
    expect(
      siteAccountMissingCredential('newapi', 'token', {
        site_url: 'https://n.example.com',
        user_id: '42',
        refresh_token: 'r',
      })
    ).toBe('access_token')
  })
})
