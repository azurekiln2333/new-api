import type { CpaUsageSnapshot } from '../cpa-types'
import type { AccountUsage } from '../types'

/**
 * Errors that mean the whole CPA source refuses the session. They stop the
 * source's per-row usage queries instead of being shown as a usage failure.
 */
export function cpaSourceStopCode(code: string | undefined): boolean {
  return code === 'CPA_AUTH_FAILED' || code === 'CPA_OUTCOME_UNKNOWN'
}

export function cpaCredentialUsageSupported(
  provider: string,
  reported: boolean | undefined
): boolean {
  if (typeof reported === 'boolean') return reported
  // Servers that predate persisted CPA usage do not send `usage_supported`;
  // keep the historical Claude/Codex capability there.
  const lower = provider.toLowerCase()
  return lower === 'claude' || lower === 'codex'
}

/**
 * Builds the usage snapshot a CPA row renders from the list payload. A failed
 * refresh only carries `error_code`/`error_at`, so the last good usage stays
 * visible with a short red error next to it.
 */
export function cpaUsageSnapshot(
  credential: {
    usage_snapshot?: CpaUsageSnapshot | null
    usage_supported?: boolean
  },
  fallback?: {
    usage?: AccountUsage | null
    message?: string
    fetchedAt?: number | null
  } | null
): AccountUsage | null {
  const stored = credential.usage_snapshot ?? null
  const usage = stored?.usage ?? fallback?.usage ?? null
  const errorMessage =
    stored?.error_code || fallback?.message || undefined
  if (!usage && !errorMessage) return null
  return {
    ...(usage ?? { fetched_at: 0 }),
    fetched_at:
      usage?.fetched_at ?? stored?.fetched_at ?? fallback?.fetchedAt ?? 0,
    ...(errorMessage
      ? { error_class: usage?.error_class, message: errorMessage }
      : {}),
  }
}
