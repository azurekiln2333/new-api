import type { TFunction } from 'i18next'
import { z } from 'zod'

import type { Account, AccountInput } from '../types'

export const credentialFields = [
  'access_token',
  'refresh_token',
  'id_token',
  'account_id',
  'expires_at',
  'token',
  'api_key',
  'cnb_api_key',
  'cnb_token',
  'registration_token',
] as const

export const cnbUpstreamModes = ['inherit', 'auto', 'ide', 'classic'] as const

export type CNBUpstreamMode = (typeof cnbUpstreamModes)[number]

export const cnbOrgPattern = /^[A-Za-z0-9._-]+$/

export function accountFormSchema(t: TFunction) {
  return z
    .object({
      name: z.string().trim().min(1, t('Account name is required')).max(100),
      notes: z.string().max(24000),
      platform: z.string().min(1).max(50),
      type: z.enum(['oauth', 'setup-token', 'apikey', 'upstream']),
      concurrency: z.number().int().min(0),
      priority: z.number().int().min(0),
      rate_multiplier: z.number().min(0),
      status: z.enum(['active', 'disabled', 'error']),
      expires_at: z.number().int().min(0),
      auto_pause_on_expired: z.boolean(),
      schedulable: z.boolean(),
      extra_json: z
        .string()
        .max(24000)
        .refine((value) => {
          try {
            const object: unknown = JSON.parse(value)
            return (
              object !== null &&
              typeof object === 'object' &&
              !Array.isArray(object)
            )
          } catch {
            return false
          }
        }, t('Invalid JSON')),
      credentials: z.record(z.string(), z.string()),
      clear_credentials: z.array(z.string()),
      cnb_org: z.string(),
      cnb_repo: z.string(),
      cnb_upstream_mode: z.enum(cnbUpstreamModes),
    })
    .superRefine((value, ctx) => {
      if (value.platform !== 'cnb') return
      const org = value.cnb_org.trim()
      if (!org) {
        ctx.addIssue({
          code: 'custom',
          path: ['cnb_org'],
          message: t('Organization name is required'),
        })
        return
      }
      if (
        org.length > 200 ||
        org === '.' ||
        org === '..' ||
        !cnbOrgPattern.test(org)
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['cnb_org'],
          message: t('Invalid organization name'),
        })
      }
      if (
        value.cnb_repo.trim().length > 512 ||
        value.cnb_repo.includes('\r') ||
        value.cnb_repo.includes('\n') ||
        value.cnb_repo.includes('\0')
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['cnb_repo'],
          message: t('Invalid repository'),
        })
      }
    })
}

export type AccountForm = z.infer<ReturnType<typeof accountFormSchema>>

function cnbExtraDefaults(
  account?: Account
): Pick<AccountForm, 'cnb_org' | 'cnb_repo' | 'cnb_upstream_mode'> {
  const extra = account?.extra
  const mode = extra?.upstreamMode
  return {
    cnb_org: typeof extra?.org === 'string' ? extra.org : '',
    cnb_repo: typeof extra?.repo === 'string' ? extra.repo : '',
    cnb_upstream_mode: cnbUpstreamModes.includes(mode as CNBUpstreamMode)
      ? (mode as CNBUpstreamMode)
      : 'inherit',
  }
}

export function accountFormDefaults(account?: Account): AccountForm {
  return {
    name: account?.name ?? '',
    notes: account?.notes ?? '',
    platform: account?.platform ?? 'anthropic',
    type:
      (account?.type as AccountForm['type']) ??
      (account?.platform === 'cnb' ? 'apikey' : 'oauth'),
    concurrency: account?.concurrency ?? 3,
    priority: account?.priority ?? 50,
    rate_multiplier: account?.rate_multiplier ?? 1,
    status: (account?.status as AccountForm['status']) ?? 'active',
    expires_at: account?.expires_at ?? 0,
    auto_pause_on_expired: account?.auto_pause_on_expired ?? true,
    schedulable: account?.schedulable ?? true,
    extra_json: account?.extra_json ?? JSON.stringify(account?.extra ?? {}),
    credentials: Object.fromEntries(credentialFields.map((key) => [key, ''])),
    clear_credentials: [],
    ...cnbExtraDefaults(account),
  }
}

export function accountFormMissingRequiredCredential(
  form: AccountForm
): 'access_token' | 'token' | 'api_key' | 'cnb_api_key' | undefined {
  // A CNB organization always authenticates with the panel API key, so its
  // required credential is the proxy key rather than a relay token.
  if (form.platform === 'cnb') {
    return form.credentials.cnb_api_key?.trim() ? undefined : 'cnb_api_key'
  }
  let field: 'access_token' | 'token' | 'api_key' = 'access_token'
  if (form.type === 'setup-token') field = 'token'
  if (form.type === 'apikey' || form.type === 'upstream') field = 'api_key'
  return form.credentials[field]?.trim() ? undefined : field
}

function cnbCredentialPayload(
  form: AccountForm,
  editing: boolean
): Record<string, string> {
  const credentials: Record<string, string> = {}
  const apiKey = form.credentials.cnb_api_key?.trim()
  if (apiKey) credentials.apiKey = apiKey
  const cnbToken = form.credentials.cnb_token?.trim()
  if (cnbToken) credentials.cnbToken = cnbToken
  // A registration token is a create-time enrolment secret. An edit never
  // repeats it: the server rejects a second registration token on update.
  if (!editing) {
    const registrationToken = form.credentials.registration_token?.trim()
    if (registrationToken) credentials.registrationToken = registrationToken
  }
  return credentials
}

function cnbExtraJson(baseJson: string, form: AccountForm): string {
  let base: Record<string, unknown> = {}
  try {
    const parsed: unknown = JSON.parse(baseJson)
    if (
      parsed !== null &&
      typeof parsed === 'object' &&
      !Array.isArray(parsed)
    ) {
      base = parsed as Record<string, unknown>
    }
  } catch {
    base = {}
  }
  return JSON.stringify({
    ...base,
    org: form.cnb_org.trim(),
    repo: form.cnb_repo.trim(),
    upstreamMode: form.cnb_upstream_mode,
  })
}

export function accountFormPayload(
  form: AccountForm,
  extraChanged = false,
  editing = false
): AccountInput {
  const credentials: Record<string, string> = {}
  let fields: readonly string[] = [
    'access_token',
    'refresh_token',
    'expires_at',
  ]
  if (form.platform === 'openai') {
    fields = [
      'access_token',
      'refresh_token',
      'id_token',
      'account_id',
      'expires_at',
    ]
  }
  if (form.type === 'setup-token') fields = ['token']
  if (form.type === 'apikey' || form.type === 'upstream') fields = ['api_key']
  const cnb = form.platform === 'cnb'
  if (cnb) {
    Object.assign(credentials, cnbCredentialPayload(form, editing))
  } else {
    for (const key of fields) {
      const value = form.credentials[key]
      if (value) credentials[key] = value
    }
  }
  let extraJSON = extraChanged ? form.extra_json : undefined
  if (cnb && (!editing || extraChanged)) {
    // A create always carries the organization identity. An edit only rewrites
    // metadata when one of the CNB fields (or the raw JSON) actually changed,
    // so masked metadata is never echoed back over stored secrets.
    extraJSON = cnbExtraJson(form.extra_json, form)
  }
  return {
    name: form.name,
    notes: form.notes,
    platform: form.platform,
    type: form.type,
    concurrency: form.concurrency,
    priority: form.priority,
    rate_multiplier: form.rate_multiplier,
    status: form.status,
    expires_at: form.expires_at,
    auto_pause_on_expired: form.auto_pause_on_expired,
    schedulable: form.schedulable,
    extra_json: extraJSON,
    credentials,
    clear_credentials: form.clear_credentials,
  }
}
