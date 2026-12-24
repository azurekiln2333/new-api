import { describe, expect, it } from 'vitest'

import {
  reportMissingEditableFields,
  siteAccountDefaults,
  siteAccountFields,
  siteAccountMissingCredential,
  siteAccountPayload,
  siteAccountSavedSecrets,
  siteAccountSchema,
  siteAccountTypeOf,
} from '../site-account'
import {
  accountsMatchingSite,
  accountSiteUrl,
  canonicalCheckinSiteUrl,
} from '../site-url'

const t = ((key: string) => key) as never

describe('check-in site account helpers', () => {
  it('matches accounts by canonical site address only', () => {
    const rows = [
      { id: 1, site_url: 'https://Site.example.com/' },
      { id: 2, credentials_masked: { site_url: 'https://other.example.com' } },
      { id: 3 },
    ]
    const matched = accountsMatchingSite(rows, 'https://site.example.com')
    expect(matched.map((row) => row.id)).toEqual([1])
    expect(accountsMatchingSite(rows, '')).toEqual([])
  })

  it('normalizes trailing slashes, query and fragment', () => {
    expect(canonicalCheckinSiteUrl('https://a.example.com/base/?x=1#top')).toBe(
      'https://a.example.com/base'
    )
    expect(
      accountSiteUrl({ credentials_masked: { base_url: ' https://b ' } })
    ).toBe('https://b')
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
      site_url: 'https://saved.example.com',
      credentials_masked: { site_url: 'https://saved.example.com' },
    })
    expect(defaults.platform).toBe('newapi')
    expect(defaults.type).toBe('token')
    expect(defaults.site_url).toBe('https://saved.example.com')
    const redacted = siteAccountDefaults('sub2api', {
      platform: 'sub2api',
      credentials_masked: { site_url: '***' },
    })
    expect(redacted.site_url).toBe('')
  })

  it('detects the saved connection method and seeded site address', () => {
    expect(
      siteAccountTypeOf({ credentials_masked: { auth_mode: 'token' } })
    ).toBe('token')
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
  const savedMasked = {
    site_url: 'https://saved.example.com',
    username: 'alice',
    email: 'alice@example.com',
    user_id: '42',
    password: 'set',
    auth_mode: 'password',
  }
  const editingAccount = {
    platform: 'sub2api',
    type: 'upstream',
    name: 'Saved',
    status: 'active',
    credentials_masked: savedMasked,
  }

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
        credentials_masked: { site_url: 'https://saved.example.com' },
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

  it('restores non-secret identity fields and re-sends missing ones the server needs', () => {
    const masked = { site_url: 'https://saved.example.com' }
    const account = {
      platform: 'newapi',
      type: 'upstream',
      name: 'Saved',
      status: 'active',
      credentials_masked: masked,
    }
    const defaults = siteAccountDefaults('newapi', account)
    expect(defaults.username).toBe('')
    expect(reportMissingEditableFields(account)).toEqual([
      'username',
      'email',
      'user_id',
    ])
    const echoed = siteAccountDefaults('newapi', {
      ...account,
      credentials_masked: {
        site_url: 'https://saved.example.com',
        username: 'saved-user',
        email: 'saved@example.com',
      },
    })
    expect(echoed.username).toBe('saved-user')
    expect(echoed.email).toBe('saved@example.com')
    expect(
      reportMissingEditableFields({
        ...account,
        credentials_masked: {
          site_url: 'https://saved.example.com',
          username: 'saved-user',
          email: 'saved@example.com',
        },
      })
    ).toEqual(['user_id'])
    const payload = siteAccountPayload(
      { ...defaults, password: 'new-password' },
      { editing: true, account }
    )
    expect(payload.credentials.site_url).toBe('https://saved.example.com')
    expect(payload.credentials.password).toBe('new-password')
  })

  it('allows a sub2api token account that only carries a refresh token', () => {
    const values = {
      ...siteAccountDefaults('sub2api'),
      name: 'Refresh only',
      type: 'token',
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
