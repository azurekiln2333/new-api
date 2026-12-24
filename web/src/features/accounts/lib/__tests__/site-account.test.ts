import { describe, expect, it } from 'vitest'

import {
  accountsMatchingSite,
  accountSiteUrl,
  canonicalCheckinSiteUrl,
} from '../site-url'
import {
  siteAccountDefaults,
  siteAccountFields,
  siteAccountMissingCredential,
  siteAccountPayload,
  siteAccountTypeOf,
} from '../site-account'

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
    expect(
      canonicalCheckinSiteUrl('https://a.example.com/base/?x=1#top')
    ).toBe('https://a.example.com/base')
    expect(accountSiteUrl({ credentials_masked: { base_url: ' https://b ' } })).toBe(
      'https://b'
    )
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
      siteAccountMissingCredential('newapi', 'password', {
        site_url: 'https://x',
        access_token: 'tok',
      })
    ).toBeUndefined()
  })

  it('detects the saved connection method and seeded site address', () => {
    expect(siteAccountTypeOf({ credentials_masked: { auth_mode: 'token' } })).toBe(
      'token'
    )
    expect(siteAccountTypeOf({ type: 'apikey' })).toBe('token')
    expect(siteAccountTypeOf(undefined)).toBe('password')
    expect(siteAccountFields('sub2api', 'password')).toContain('password')
    expect(siteAccountFields('sub2api', 'password')).not.toContain('access_token')
    const defaults = siteAccountDefaults('newapi', undefined, 'https://s')
    expect(defaults.platform).toBe('newapi')
    expect(defaults.site_url).toBe('https://s')
    expect(siteAccountPayload(defaults).name).toBe('')
    expect(t).toBeDefined()
  })
})
