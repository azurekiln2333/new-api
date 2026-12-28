import type { AccountQuotaWireBucket } from '../quota-types'
import type { AccountUsage } from '../types'

export type UsageTone = 'primary' | 'amber' | 'danger' | 'muted'

export interface UsageWindowRow {
  id: string
  /** Short window label such as `5h`, `7d`, `7d Opus` or `Primary`. */
  label: string
  /** Utilization percentage 0–100, or null when the source gave no number. */
  percent: number | null
  /** Unix seconds when the window resets, or null when the source gave none. */
  resetAt: number | null
}

// A presentation contract, not a claim that every provider's HTTP adapter is
// shipped. Adapters supply native quantities; the views never convert credits
// into gateway money or aggregate buckets with different units.
export interface AccountQuotaBucket {
  id: string
  label: string
  unit: string
  status: 'ready' | 'unfetched' | 'error'
  kind?: AccountQuotaWireBucket['kind']
  wireState?: AccountQuotaWireBucket['state']
  utilization?: number | null
  total?: number | null
  used?: number | null
  remaining?: number | null
  frozen?: number | null
  reset_at?: string | number
  expires_at?: string | number
}

export interface UsageSummary {
  supported: boolean
  fetchedAt: number | null
  errorMessage: string
  windows: UsageWindowRow[]
  /** Free-form native quantities (credits, core hours, tokens). */
  buckets: AccountQuotaBucket[]
}

const MAX_WINDOWS = 12
const MAX_BUCKETS = 3

// Known provider sentences are localized; upstream bodies are reduced to one
// short line so the cell never grows into a wall of text.
export function usageErrorMessage(rawMessage: string | undefined): string {
  const text = (rawMessage || '').trim()
  if (!text) return ''
  const jsonStart = text.indexOf('{')
  const candidate = jsonStart >= 0 ? text.slice(jsonStart) : text
  if (jsonStart >= 0) {
    try {
      const parsed = JSON.parse(candidate) as {
        error?: { message?: unknown; type?: unknown } | string
        message?: unknown
      }
      if (typeof parsed.error === 'string' && parsed.error.trim()) {
        return parsed.error.trim()
      }
      if (parsed.error && typeof parsed.error === 'object') {
        if (
          typeof parsed.error.message === 'string' &&
          parsed.error.message.trim()
        ) {
          return parsed.error.message.trim()
        }
        if (typeof parsed.error.type === 'string' && parsed.error.type.trim()) {
          return parsed.error.type.trim()
        }
      }
      if (typeof parsed.message === 'string' && parsed.message.trim()) {
        return parsed.message.trim()
      }
    } catch {
      // Not JSON: keep the trimmed sentence below.
    }
  }
  return text.replaceAll(/\s+/g, ' ').trim()
}

/** Warns once less than a fifth of a window is left, and again when it is spent. */
function percentTone(percent: number | null): UsageTone {
  if (percent === null) return 'muted'
  if (percent >= 100) return 'danger'
  if (percent > 80) return 'amber'
  return 'primary'
}

export function usageWindowTone(window: UsageWindowRow): UsageTone {
  return percentTone(window.percent)
}

export function usageBarClass(tone: UsageTone): string {
  switch (tone) {
    case 'danger':
      return 'bg-destructive'
    case 'amber':
      return 'bg-amber-500'
    case 'primary':
      return 'bg-primary'
    default:
      return 'bg-muted-foreground/40'
  }
}

export function usageToneTextClass(tone: UsageTone): string {
  switch (tone) {
    case 'danger':
      return 'text-destructive'
    case 'amber':
      return 'text-amber-600 dark:text-amber-400'
    case 'primary':
      return 'text-foreground'
    default:
      return 'text-muted-foreground'
  }
}

function resetSeconds(
  value: string | number | undefined | null
): number | null {
  if (typeof value === 'number' && Number.isFinite(value) && value > 0) {
    // Wire reset_at may arrive in seconds or milliseconds; both are normalised
    // to seconds so the countdown matches fetched_at and the page clock.
    return value > 1e12 ? Math.round(value / 1000) : value
  }
  if (typeof value === 'string' && value) {
    const parsed = Date.parse(value)
    if (Number.isFinite(parsed)) return Math.round(parsed / 1000)
  }
  return null
}

const WINDOW_LABELS: Record<string, string> = {
  'five-hour': '5h',
  'seven-day': '7d',
  'seven-day-opus': '7d Opus',
  primary: 'Primary',
  secondary: 'Secondary',
  'kimi-5h': '5h',
  'kimi-weekly': '7d',
  'xai-weekly': '7d',
  'xai-monthly': '30d',
}

export function adaptWireBucket(
  bucket: AccountQuotaWireBucket
): AccountQuotaBucket {
  // Unknown/unlimited are explicit states, not a guessed numeric balance.
  // Partial retains each actually returned quantity without completing totals.
  const quantitative = bucket.state === 'known' || bucket.state === 'partial'
  return {
    id: bucket.id,
    label: bucket.label || WINDOW_LABELS[bucket.id] || bucket.id,
    unit: bucket.unit,
    kind: bucket.kind,
    wireState: bucket.state,
    status: bucket.state === 'unknown' ? 'unfetched' : 'ready',
    utilization: quantitative ? bucket.utilization : undefined,
    total: quantitative ? bucket.total : undefined,
    used: quantitative ? bucket.used : undefined,
    remaining: quantitative ? bucket.remaining : undefined,
    frozen: quantitative ? bucket.frozen : undefined,
    reset_at: bucket.reset_at ?? undefined,
    expires_at: bucket.expires_at ?? undefined,
  }
}

function finitePercent(value: number | null | undefined): number | null {
  if (typeof value !== 'number' || !Number.isFinite(value)) return null
  return Math.min(100, Math.max(0, value))
}

/** Names a rolling window by its length, such as `5h` or `7d`. */
function windowLengthLabel(
  seconds: number | undefined,
  fallback: string
): string {
  if (!seconds || seconds <= 0) return fallback
  if (seconds % 86400 === 0) return `${seconds / 86400}d`
  if (seconds % 3600 === 0) return `${seconds / 3600}h`
  return fallback
}

/**
 * Flattens a list snapshot into display rows: rolling percentage windows first
 * (one row each), then any native-unit wire buckets. Providers with neither a
 * percentage window nor a native bucket simply show an empty usage cell.
 */
export function summarizeAccountUsage(
  snapshot: AccountUsage | null | undefined,
  supported = true
): UsageSummary {
  if (!snapshot) {
    return {
      supported,
      fetchedAt: null,
      errorMessage: '',
      windows: [],
      buckets: [],
    }
  }
  const windows: UsageWindowRow[] = []
  const addWindow = (
    id: string,
    label: string,
    utilization: number | null | undefined,
    resetAt: string | number | undefined
  ) => {
    if (windows.length >= MAX_WINDOWS) return
    windows.push({
      id,
      label,
      percent: finitePercent(utilization),
      resetAt: resetSeconds(resetAt),
    })
  }
  if (snapshot.five_hour) {
    addWindow(
      'five-hour',
      WINDOW_LABELS['five-hour'],
      snapshot.five_hour.utilization,
      snapshot.five_hour.resets_at
    )
  }
  if (snapshot.seven_day) {
    addWindow(
      'seven-day',
      WINDOW_LABELS['seven-day'],
      snapshot.seven_day.utilization,
      snapshot.seven_day.resets_at
    )
  }
  if (snapshot.seven_day_opus) {
    addWindow(
      'seven-day-opus',
      WINDOW_LABELS['seven-day-opus'],
      snapshot.seven_day_opus.utilization,
      snapshot.seven_day_opus.resets_at
    )
  }
  const primary = snapshot.rate_limit?.primary_window
  if (primary) {
    addWindow(
      'primary',
      windowLengthLabel(primary.limit_window_seconds, WINDOW_LABELS.primary),
      primary.used_percent,
      primary.reset_at
    )
  }
  const secondary = snapshot.rate_limit?.secondary_window
  if (secondary) {
    addWindow(
      'secondary',
      windowLengthLabel(
        secondary.limit_window_seconds,
        WINDOW_LABELS.secondary
      ),
      secondary.used_percent,
      secondary.reset_at
    )
  }
  const buckets: AccountQuotaBucket[] = []
  for (const wire of snapshot.quota_buckets ?? []) {
    const bucket = adaptWireBucket(wire)
    if (
      wire.kind === 'rolling_percent' &&
      wire.unit === 'percent' &&
      wire.state === 'known'
    ) {
      // A percentage window is one bar; its raw amounts have no unit to show.
      if (!windows.some((row) => row.id === bucket.id)) {
        addWindow(bucket.id, bucket.label, bucket.utilization, bucket.reset_at)
      }
      continue
    }
    if (buckets.length < MAX_BUCKETS) buckets.push(bucket)
  }
  return {
    supported,
    fetchedAt: snapshot.fetched_at ?? null,
    errorMessage: usageErrorMessage(snapshot.message),
    windows,
    buckets,
  }
}
