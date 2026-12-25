import type { TFunction } from 'i18next'
import { z } from 'zod'

/**
 * Check-in site account form helpers, shared by the accounts drawer and the
 * channel check-in panel. These files stay outside the component module so
 * fast refresh only sees component exports there.
 */
export type SiteAccountPlatform = 'sub2api' | 'newapi'

export const SITE_ACCOUNT_PLATFORMS: readonly SiteAccountPlatform[] = [
  'sub2api',
  'newapi',
]

/** Whether an account platform is edited with the check-in site form. */
export function isSiteAccountPlatform(
  platform: string | undefined
): platform is SiteAccountPlatform {
  return platform === 'sub2api' || platform === 'newapi'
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
  credentials: Record<string, string | undefined>,
  options?: { editing?: boolean; saved?: Record<string, string | undefined> }
): string | undefined {
  if (!credentials.site_url?.trim()) return 'site_url'
  // Editing keeps a saved secret when the field is left empty.
  const saved = options?.editing ? (options.saved ?? {}) : {}
  const hasSaved = (key: string) => Boolean(saved[key])
  if (type === 'token') {
    if (!credentials.access_token?.trim()) {
      // Sub2API can refresh with the refresh token alone.
      if (platform === 'sub2api' && credentials.refresh_token?.trim()) {
        return undefined
      }
      // Editing keeps the saved token when the field stays empty.
      if (
        hasSaved('access_token') ||
        (platform === 'sub2api' && hasSaved('refresh_token'))
      ) {
        if (
          platform === 'newapi' &&
          !credentials.user_id?.trim() &&
          !hasSaved('user_id')
        ) {
          return 'user_id'
        }
        return undefined
      }
      return 'access_token'
    }
    if (
      platform === 'newapi' &&
      !credentials.user_id?.trim() &&
      !hasSaved('user_id')
    ) {
      return 'user_id'
    }
    return undefined
  }
  const hasPassword = Boolean(credentials.password?.trim())
  if (hasPassword) {
    if (platform === 'newapi') {
      // New API signs in with the username only.
      if (credentials.username?.trim() || hasSaved('username')) return undefined
      return 'username'
    }
    // Sub2API signs in with username or email; either one plus the password.
    const identity = credentials.username?.trim() || credentials.email?.trim()
    if (identity) return undefined
    if (hasSaved('username') || hasSaved('email')) return undefined
    return 'username'
  }
  if (hasSaved('password')) return undefined
  if (platform === 'newapi' && credentials.access_token?.trim()) {
    if (!credentials.user_id?.trim() && !hasSaved('user_id')) return 'user_id'
    return undefined
  }
  return 'password'
}

/** The connection method an existing account record was saved with. */
export function siteAccountTypeOf(account?: {
  type?: string
  site_account?: SiteAccountView
}): string {
  const mode = account?.site_account?.auth_mode
  if (mode === 'password' || mode === 'token') return mode
  // A password account is stored as upstream; every other type carries a token.
  if (account?.type && account.type !== 'upstream') return 'token'
  return 'password'
}

/**
 * Real, non-secret check-in account fields the management API returns.
 * Secrets never appear here; `credentials_masked` only says they are `set`.
 */
export type SiteAccountView = {
  site_url?: string
  username?: string
  email?: string
  user_id?: string
  auth_mode?: string
}

/** A non-secret site account field as shown in the edit form. */
export function siteAccountText(
  siteAccount: SiteAccountView | undefined,
  key: keyof SiteAccountView
): string {
  const value = siteAccount?.[key]
  if (typeof value !== 'string') return ''
  return value.trim()
}

/**
 * Fields an edit form shows but the saved record does not carry. The server
 * only returns a flag for secrets, so a missing non-secret value is empty.
 */
export function siteAccountIdentityDefaults(account?: {
  site_account?: SiteAccountView
}): Pick<SiteAccountForm, 'username' | 'email' | 'user_id'> {
  return {
    username: siteAccountText(account?.site_account, 'username'),
    email: siteAccountText(account?.site_account, 'email'),
    user_id: siteAccountText(account?.site_account, 'user_id'),
  }
}

export function siteAccountSchema(
  t: TFunction,
  options?: { editing?: boolean; saved?: Record<string, string | undefined> }
) {
  const editing = Boolean(options?.editing)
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
      const missing = siteAccountMissingCredential(
        value.platform,
        value.type,
        {
          site_url: value.site_url,
          username: value.username,
          email: value.email,
          user_id: value.user_id,
          password: value.password,
          access_token: value.access_token,
          refresh_token: value.refresh_token,
        },
        editing ? { editing: true, saved: options?.saved } : undefined
      )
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
    site_account?: SiteAccountView
  },
  siteUrl = ''
): SiteAccountForm {
  let resolvedPlatform: SiteAccountPlatform = platform
  if (account?.platform === 'newapi' || account?.platform === 'sub2api') {
    resolvedPlatform = account.platform
  }
  const savedSite = account
    ? siteAccountText(account.site_account, 'site_url')
    : ''
  return {
    name: account?.name ?? '',
    notes: account?.notes ?? '',
    platform: resolvedPlatform,
    type: siteAccountTypeOf(account) as SiteAccountForm['type'],
    status: (account?.status as SiteAccountForm['status']) ?? 'active',
    site_url: savedSite || siteUrl,
    ...siteAccountIdentityDefaults(account),
    password: '',
    access_token: '',
    refresh_token: '',
    totp: '',
  }
}

/**
 * Saved secrets marked `set` in the management view. An edit form cannot
 * re-enter them, so leaving the input empty keeps the stored value.
 */
export function siteAccountSavedSecrets(account?: {
  type?: string
  credentials_masked?: Record<string, unknown>
}): Record<string, string | undefined> {
  const masked = account?.credentials_masked ?? {}
  const saved: Record<string, string | undefined> = {}
  for (const key of ['password', 'access_token', 'refresh_token', 'totp']) {
    if (masked[key] === 'set') saved[key] = 'set'
  }
  return saved
}

export function siteAccountPayload(
  values: SiteAccountForm,
  options?: {
    editing?: boolean
    account?: { type?: string; site_account?: SiteAccountView }
  }
) {
  const credentials: Record<string, string> = {}
  for (const key of siteAccountFields(values.platform, values.type)) {
    const value = values[key as keyof SiteAccountForm]
    if (typeof value === 'string' && value) credentials[key] = value
  }
  // The server validates site_url, auth_mode and the mode's credentials and
  // never stores a login password in token mode; the account type names the
  // auth mode it accepts (upstream for password, apikey for token).
  // A New API account may be created from the password form with a token only.
  const savedPassword =
    options?.editing && siteAccountTypeOf(options.account) === 'password'
  const usesPassword =
    values.type === 'password' &&
    (Boolean(values.password) || !values.access_token || savedPassword)
  const type = usesPassword ? 'upstream' : 'apikey'
  credentials.auth_mode = usesPassword ? 'password' : 'token'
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
