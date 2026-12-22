/**
 * Status vocabulary shared by the list badges, the card header badge and the
 * "abnormal" stat chip, so all three agree on which rows are unhealthy.
 */
export const ACCOUNT_STATUS_TONE = {
  active: {
    code: 'active',
    label: 'Active',
    variant: 'success',
    abnormal: false,
  },
  disabled: {
    code: 'disabled',
    label: 'Disabled',
    variant: 'neutral',
    abnormal: false,
  },
  error: {
    code: 'error',
    label: 'Error',
    variant: 'danger',
    abnormal: true,
  },
  rate_limited: {
    code: 'rate_limited',
    label: 'Rate limited',
    variant: 'warning',
    abnormal: true,
  },
  token_expired: {
    code: 'token_expired',
    label: 'Token expired',
    variant: 'danger',
    abnormal: true,
  },
  quota_exhausted: {
    code: 'quota_exhausted',
    label: 'Quota exhausted',
    variant: 'warning',
    abnormal: true,
  },
  refreshing: {
    code: 'refreshing',
    label: 'Refreshing',
    variant: 'purple',
    abnormal: false,
  },
} as const

export type AccountStatusCode = keyof typeof ACCOUNT_STATUS_TONE

/** Status groups the stat chips filter on. */
export type AccountStatusGroup = 'normal' | 'abnormal' | 'disabled'

export function accountStatusGroup(
  code: AccountStatusCode
): AccountStatusGroup {
  if (code === 'disabled') return 'disabled'
  if (ACCOUNT_STATUS_TONE[code].abnormal) return 'abnormal'
  return 'normal'
}

export type ResolvedStatusCode = keyof typeof ACCOUNT_STATUS_TONE

export interface AccountStatusContextRow {
  kind: 'native' | 'cpa'
  status: string
  disabled?: boolean
  unavailable?: boolean
  statusMessage?: string
}

export interface ResolvedAccountStatus {
  code: ResolvedStatusCode
  label: string
  variant: (typeof ACCOUNT_STATUS_TONE)[ResolvedStatusCode]['variant']
  abnormal: boolean
  /** Short reason line shown next to the badge; the caller truncates it. */
  detail: string
}

const ERROR_CODE_MAP: Record<string, ResolvedStatusCode> = {
  rate_limited: 'rate_limited',
  rate_limit: 'rate_limited',
  rate_limit_exceeded: 'rate_limited',
  token_expired: 'token_expired',
  expired_token: 'token_expired',
  unauthorized: 'token_expired',
  auth_expired: 'token_expired',
  needs_reauth: 'token_expired',
  quota_exhausted: 'quota_exhausted',
  insufficient_quota: 'quota_exhausted',
  quota_exceeded: 'quota_exhausted',
  disabled: 'disabled',
  error: 'error',
  active: 'active',
}

function inferCodeFromText(text: string): ResolvedStatusCode | null {
  const lower = text.toLowerCase()
  if (!lower) return null
  if (/rate[\s_-]?limit|too many requests|429|cooldown|冷却|限流/.test(lower)) {
    return 'rate_limited'
  }
  if (/quota|额度|insufficient|exhausted|balance|余额/.test(lower)) {
    return 'quota_exhausted'
  }
  if (
    /token|expired|unauthorized|401|reauth|re-auth|sign in|登录|过期|授权/.test(
      lower
    )
  ) {
    return 'token_expired'
  }
  return null
}

function cpaStatusCode(row: AccountStatusContextRow): ResolvedStatusCode {
  if (row.disabled) return 'disabled'
  const status = (row.status || '').toLowerCase()
  if (status === 'refreshing' || status === 'updating') return 'refreshing'
  if (status === 'active' || status === 'ready') {
    return row.unavailable ? 'error' : 'active'
  }
  const mapped = ERROR_CODE_MAP[status]
  if (mapped) return mapped
  return 'error'
}

function nativeStatusCode(
  row: AccountStatusContextRow,
  options: {
    errorMessage?: string
    rateLimitResetAt?: number
    tempUnschedulableUntil?: number
    quotaPaused?: boolean
  }
): ResolvedStatusCode {
  const status = (row.status || '').toLowerCase()
  if (status === 'disabled') return 'disabled'
  if (options.quotaPaused) return 'quota_exhausted'
  const until = options.rateLimitResetAt || options.tempUnschedulableUntil || 0
  if (until * 1000 > Date.now()) return 'rate_limited'
  if (status === 'error') {
    return inferCodeFromText(options.errorMessage || '') ?? 'error'
  }
  if (status === 'active') return 'active'
  return 'error'
}

/** True when an active local account is inside its rate-limit cooldown. */
export function isNativeRateLimited(
  account: { rate_limit_reset_at?: number; temp_unschedulable_until?: number },
  now = Math.floor(Date.now() / 1000)
): boolean {
  const until = Math.max(
    account.rate_limit_reset_at ?? 0,
    account.temp_unschedulable_until ?? 0
  )
  return until > now
}

/**
 * Resolves the status shown on a row. Native accounts carry their stored state
 * plus error message; CPA credentials carry their own `status`/`disabled`/
 * `unavailable` flags and a message. Both map onto the same status vocabulary
 * so the list badge, the card header and the abnormal stat chip agree.
 */
export function resolveAccountStatus(
  row: AccountStatusContextRow,
  options: {
    errorMessage?: string
    rateLimitResetAt?: number
    tempUnschedulableReason?: string
    tempUnschedulableUntil?: number
    quotaPaused?: boolean
    refreshing?: boolean
  } = {}
): ResolvedAccountStatus {
  if (options.refreshing) {
    const tone = ACCOUNT_STATUS_TONE.refreshing
    return {
      code: tone.code,
      label: tone.label,
      variant: tone.variant,
      abnormal: tone.abnormal,
      detail: '',
    }
  }
  const code =
    row.kind === 'cpa' ? cpaStatusCode(row) : nativeStatusCode(row, options)
  const tone = ACCOUNT_STATUS_TONE[code]
  let detail = row.statusMessage || options.errorMessage || ''
  if (code === 'rate_limited' && !detail && options.tempUnschedulableReason) {
    detail = options.tempUnschedulableReason
  }
  return {
    code,
    label: tone.label,
    variant: tone.variant,
    abnormal: tone.abnormal,
    detail,
  }
}
