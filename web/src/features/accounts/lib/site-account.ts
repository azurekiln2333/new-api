import type { TFunction } from 'i18next'
import { z } from 'zod'

/**
 * Check-in site account form helpers, shared by the accounts drawer and the
 * channel check-in panel. These files stay outside the component module so
 * fast refresh only sees component exports there.
 */
export type SiteAccountPlatform = 'sub2api' | 'newapi'

/** Window event that opens the accounts page's add-account drawer. */
export const SITE_ACCOUNT_CREATE_EVENT = 'checkin-site-account:create'

/** Window event that opens the accounts page's import dialog. */
export const CHECKIN_IMPORT_EVENT = 'checkin-import:open'

export type SiteAccountCreateDetail = {
  platform: SiteAccountPlatform
  siteUrl?: string
}

export function openSiteAccountCreate(detail: SiteAccountCreateDetail): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(
    new CustomEvent<SiteAccountCreateDetail>(SITE_ACCOUNT_CREATE_EVENT, {
      detail,
    })
  )
}

/** Window event that opens the accounts page's edit form for one account. */
export const SITE_ACCOUNT_EDIT_EVENT = 'checkin-site-account:edit'

export type SiteAccountEditDetail = {
  platform: SiteAccountPlatform
  siteUrl?: string
  accountId?: number
}
export function openSiteAccountEdit(detail: SiteAccountEditDetail): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(
    new CustomEvent<SiteAccountEditDetail>(SITE_ACCOUNT_EDIT_EVENT, {
      detail,
    })
  )
}

export function openCheckinImport(): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(new Event(CHECKIN_IMPORT_EVENT))
}

export const siteAccountTypes = ['password', 'token'] as const

const SITE_ACCOUNT_CREDENTIALS = [
  'site_url',
  'username',
  'email',
  'user_id',
  'password',
  'access_token',
  'refresh_token',
  'totp',
] as const

const SITE_ACCOUNT_LABELS: Record<string, string> = {
  site_url: 'Site address',
  username: 'Username',
  email: 'Email',
  user_id: 'User ID',
  password: 'Password',
  access_token: 'Access token',
  refresh_token: 'Refresh token',
  totp: 'TOTP secret',
}

export function siteAccountCredentialLabels(
  t: TFunction
): Record<string, string> {
  const labels: Record<string, string> = {}
  for (const key of SITE_ACCOUNT_CREDENTIALS) {
    labels[key] = t(SITE_ACCOUNT_LABELS[key])
  }
  return labels
}

/**
 * Fields shown for one platform and connection method. A token account can be
 * refreshed with the refresh token, so the token form also carries it.
 */
export function siteAccountFields(
  platform: SiteAccountPlatform,
  type: string
): readonly string[] {
  const shared = ['site_url', 'username', 'email', 'user_id']
  if (type === 'token') {
    return [...shared, 'access_token', 'refresh_token', 'totp']
  }
  if (platform === 'newapi') {
    return [...shared, 'password', 'access_token', 'totp']
  }
  return [...shared, 'password', 'totp']
}

export function siteAccountMissingCredential(
  platform: SiteAccountPlatform,
  type: string,
  credentials: Record<string, string | undefined>
): string | undefined {
  if (!credentials.site_url?.trim()) return 'site_url'
  if (type === 'token') {
    return credentials.access_token?.trim() ? undefined : 'access_token'
  }
  if (credentials.password?.trim()) return undefined
  if (platform === 'newapi' && credentials.access_token?.trim()) {
    return undefined
  }
  return 'password'
}

/** The connection method an existing account record was saved with. */
export function siteAccountTypeOf(account?: {
  type?: string
  credentials_masked?: Record<string, unknown>
}): string {
  const masked = account?.credentials_masked ?? {}
  const mode = masked.auth_mode
  if (mode === 'password' || mode === 'token') return mode
  if (account?.type === 'apikey' || account?.type === 'setup-token') {
    return 'token'
  }
  return 'password'
}

export function siteAccountSchema(t: TFunction) {
  return z
    .object({
      name: z.string().trim().min(1, t('Account name is required')).max(100),
      notes: z.string().max(24000),
      platform: z.enum(['sub2api', 'newapi']),
      type: z.enum(siteAccountTypes),
      status: z.enum(['active', 'disabled', 'error']),
      site_url: z.string(),
      username: z.string(),
      email: z.string(),
      user_id: z.string(),
      password: z.string(),
      access_token: z.string(),
      refresh_token: z.string(),
      totp: z.string(),
    })
    .superRefine((value, ctx) => {
      const missing = siteAccountMissingCredential(value.platform, value.type, {
        site_url: value.site_url,
        password: value.password,
        access_token: value.access_token,
      })
      if (missing) {
        ctx.addIssue({
          code: 'custom',
          path: [missing],
          message: t('Account credentials are required'),
        })
      }
    })
}

export type SiteAccountForm = z.infer<ReturnType<typeof siteAccountSchema>>

export function siteAccountDefaults(
  platform: SiteAccountPlatform,
  account?: {
    name?: string
    notes?: string
    platform?: string
    type?: string
    status?: string
    credentials_masked?: Record<string, unknown>
  },
  siteUrl = ''
): SiteAccountForm {
  let resolvedPlatform: SiteAccountPlatform = platform
  if (account?.platform === 'newapi' || account?.platform === 'sub2api') {
    resolvedPlatform = account.platform
  }
  return {
    name: account?.name ?? '',
    notes: account?.notes ?? '',
    platform: resolvedPlatform,
    type: siteAccountTypeOf(account) as SiteAccountForm['type'],
    status: (account?.status as SiteAccountForm['status']) ?? 'active',
    site_url: siteUrl,
    username: '',
    email: '',
    user_id: '',
    password: '',
    access_token: '',
    refresh_token: '',
    totp: '',
  }
}

export function siteAccountPayload(values: SiteAccountForm) {
  const credentials: Record<string, string> = {}
  for (const key of siteAccountFields(values.platform, values.type)) {
    const value = values[key as keyof SiteAccountForm]
    if (typeof value === 'string' && value) credentials[key] = value
  }
  // The server validates site_url, auth_mode and the mode's credentials and
  // never stores a login password in token mode; the account type names the
  // auth mode it accepts (upstream for password, apikey for token).
  let type = 'apikey'
  if (values.type === 'token') {
    type = 'apikey'
  } else if (
    values.platform === 'newapi' &&
    !credentials.password &&
    credentials.access_token
  ) {
    type = 'apikey'
  } else {
    type = 'upstream'
  }
  credentials.auth_mode = type === 'apikey' ? 'token' : 'password'
  return {
    name: values.name,
    notes: values.notes,
    platform: values.platform,
    type,
    status: values.status,
    credentials,
  }
}

/** Defaults of a check-in schedule the user has not customized yet. */
export const CHECKIN_SCHEDULE_DEFAULTS = {
  dailyTime: '08:00',
  timeZone: 'UTC',
  jitterMinutes: 0,
  paused: false,
}

/** IANA zone names the browser accepts, with a runtime fallback to UTC. */
export function checkinTimeZones(current?: string): string[] {
  const zones: string[] = ['UTC']
  const supported =
    typeof Intl.supportedValuesOf === 'function'
      ? Intl.supportedValuesOf('timeZone')
      : []
  for (const zone of supported) {
    if (!zones.includes(zone)) zones.push(zone)
  }
  for (const fallback of [
    current,
    typeof Intl.DateTimeFormat().resolvedOptions === 'function'
      ? Intl.DateTimeFormat().resolvedOptions().timeZone
      : undefined,
  ]) {
    if (fallback && !zones.includes(fallback)) zones.push(fallback)
  }
  return zones
}
