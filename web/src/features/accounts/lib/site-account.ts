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
      if (hasSaved('access_token')) return undefined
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
    if (platform === 'newapi') return undefined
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
  if (platform === 'newapi' && hasSaved('access_token')) {
    if (!credentials.user_id?.trim() && !hasSaved('user_id')) return 'user_id'
    return undefined
  }
  return 'password'
}

/** The connection method an existing account record was saved with. */
/** A masked credential field that is not a redacted secret. */
export function maskedText(
  masked: Record<string, unknown> | undefined,
  key: string
): string {
  const value = masked?.[key]
  if (typeof value !== 'string' || !value.trim()) return ''
  // The server returns a redaction placeholder for secrets; never echo it.
  if (value.includes('*')) return ''
  return value.trim()
}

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

/**
 * Non-secret identity fields the server needs but cannot echo back. An edit
 * form cannot fill them, so the payload re-sends the saved values; this list
 * names the ones the API did not return and the UI must not silently send
 * empty strings for.
 */
export function reportMissingEditableFields(account?: {
  platform?: string
  credentials_masked?: Record<string, unknown>
}): string[] {
  if (!account) return []
  const masked = account.credentials_masked ?? {}
  const missing: string[] = []
  for (const key of ['username', 'email', 'user_id'] as const) {
    if (!maskedText(masked, key)) missing.push(key)
  }
  return missing
}

/** The non-secret identity fields the server echoes for the edit form. */
export function siteAccountIdentityDefaults(account?: {
  credentials_masked?: Record<string, unknown>
}): Pick<SiteAccountForm, 'username' | 'email' | 'user_id'> {
  const masked = account?.credentials_masked
  return {
    username: maskedText(masked, 'username'),
    email: maskedText(masked, 'email'),
    user_id: maskedText(masked, 'user_id'),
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
    site_url?: string
    credentials_masked?: Record<string, unknown>
  },
  siteUrl = ''
): SiteAccountForm {
  let resolvedPlatform: SiteAccountPlatform = platform
  if (account?.platform === 'newapi' || account?.platform === 'sub2api') {
    resolvedPlatform = account.platform
  }
  const savedSite = account
    ? maskedText(account.credentials_masked, 'site_url') ||
      (account.site_url ?? '')
    : ''
  return {
    name: account?.name ?? '',
    notes: account?.notes ?? '',
    platform: resolvedPlatform,
    type: siteAccountTypeOf(account) as SiteAccountForm['type'],
    status: (account?.status as SiteAccountForm['status']) ?? 'active',
    site_url: savedSite.trim() || siteUrl,
    ...siteAccountIdentityDefaults(account),
    password: '',
    access_token: '',
    refresh_token: '',
    totp: '',
  }
}

/**
 * Editable saved secrets that the server flags as `set`. An edit form cannot
 * re-enter them, so leaving the input empty keeps the stored value.
 */
export function siteAccountSavedSecrets(account?: {
  type?: string
  credentials_masked?: Record<string, unknown>
}): Record<string, string | undefined> {
  const masked = account?.credentials_masked ?? {}
  const saved: Record<string, string | undefined> = {}
  for (const key of [
    'password',
    'access_token',
    'refresh_token',
    'username',
    'email',
    'user_id',
  ]) {
    if (masked[key] === 'set' || typeof masked[key] === 'string') {
      saved[key] = 'set'
    }
  }
  return saved
}

export function siteAccountPayload(
  values: SiteAccountForm,
  options?: { editing?: boolean; account?: { type?: string } }
) {
  const credentials: Record<string, string> = {}
  for (const key of siteAccountFields(values.platform, values.type)) {
    const value = values[key as keyof SiteAccountForm]
    if (typeof value === 'string' && value) credentials[key] = value
  }
  // The server validates site_url, auth_mode and the mode's credentials and
  // never stores a login password in token mode; the account type names the
  // auth mode it accepts (upstream for password, apikey for token).
  const hasPassword = values.type === 'password' && Boolean(values.password)
  let type = hasPassword ? 'upstream' : 'apikey'
  if (
    options?.editing &&
    !values.password &&
    !values.access_token &&
    !values.refresh_token
  ) {
    // No new secret was entered: keep the saved account type and auth mode.
    if (options.account?.type === 'upstream') type = 'upstream'
    else if (options.account?.type === 'apikey') type = 'apikey'
  }
  credentials.auth_mode = type === 'upstream' ? 'password' : 'token'
  return {
    name: values.name,
    notes: values.notes,
    platform: values.platform,
    type,
    status: values.status,
    credentials,
  }
}
