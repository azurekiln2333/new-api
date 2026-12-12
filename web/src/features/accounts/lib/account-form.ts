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
] as const

export function accountFormSchema(t: TFunction) {
  return z.object({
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
  })
}

export type AccountForm = z.infer<ReturnType<typeof accountFormSchema>>

export function accountFormDefaults(account?: Account): AccountForm {
  return {
    name: account?.name ?? '',
    notes: account?.notes ?? '',
    platform: account?.platform ?? 'anthropic',
    type: (account?.type as AccountForm['type']) ?? 'oauth',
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
  }
}

export function accountFormMissingRequiredCredential(
  form: AccountForm
): 'access_token' | 'token' | 'api_key' | undefined {
  let field: 'access_token' | 'token' | 'api_key' = 'access_token'
  if (form.type === 'setup-token') field = 'token'
  if (form.type === 'apikey' || form.type === 'upstream') field = 'api_key'
  return form.credentials[field]?.trim() ? undefined : field
}

export function accountFormPayload(
  form: AccountForm,
  extraChanged = false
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
  for (const key of fields) {
    const value = form.credentials[key]
    if (value) credentials[key] = value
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
    extra_json: extraChanged ? form.extra_json : undefined,
    credentials,
    clear_credentials: form.clear_credentials,
  }
}
