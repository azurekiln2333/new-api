import { AlertTriangle } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import type { AccountQuotaWireBucket } from '../quota-types'
import type { AccountUsage } from '../types'

// A presentation contract, not a claim that every provider's HTTP adapter is
// shipped. Adapters supply native quantities; this view never converts credits
// into gateway money or aggregates buckets with different units.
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

export type AccountUsagePresentation = AccountUsage & {
  quota_buckets?: AccountQuotaWireBucket[]
}

export interface AccountUsageDisplayProps {
  provider?: string
  snapshot?: AccountUsagePresentation | null
  buckets?: AccountQuotaBucket[]
  supported?: boolean
  errorMessage?: string
  refreshLabel?: string
  onRefresh?: () => void
  refreshPending?: boolean
  refreshDisabled?: boolean
}

function formatReset(resetAt: string | number | undefined): string {
  if (typeof resetAt === 'number' && Number.isFinite(resetAt) && resetAt > 0) {
    return formatTimestampToDate(resetAt)
  }
  if (typeof resetAt === 'string') {
    const timestamp = Date.parse(resetAt)
    if (Number.isFinite(timestamp)) {
      return formatTimestampToDate(timestamp, 'milliseconds')
    }
  }
  return '-'
}

function validQuantity(value: number | null | undefined): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
}

function formatQuantity(value: number, locale: string | undefined): string {
  // Preserve all source precision up to JavaScript's reliable decimal range.
  const literal = value.toString().toLowerCase()
  const [mantissa, exponentText] = literal.split('e')
  const decimalPlaces = mantissa.split('.')[1]?.length ?? 0
  const exponent = Number(exponentText ?? 0)
  const maximumFractionDigits = Math.min(
    20,
    Math.max(0, decimalPlaces - exponent)
  )
  return new Intl.NumberFormat(locale, { maximumFractionDigits }).format(value)
}

function adaptWireBucket(bucket: AccountQuotaWireBucket): AccountQuotaBucket {
  // Unknown/unlimited are explicit states, not a guessed numeric balance.
  // Partial retains each actually returned quantity without completing totals.
  const quantitative = bucket.state === 'known' || bucket.state === 'partial'
  return {
    id: bucket.id,
    label: bucket.label,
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

function rollingUsageBuckets(
  snapshot: AccountUsage | null | undefined,
  provider: string | undefined
): AccountQuotaBucket[] {
  const buckets: AccountQuotaBucket[] = []
  if (provider === 'anthropic') {
    for (const [id, label, window] of [
      ['five-hour', '5h', snapshot?.five_hour],
      ['seven-day', '7d', snapshot?.seven_day],
      ['seven-day-opus', '7d Opus', snapshot?.seven_day_opus],
    ] as const) {
      if (window) {
        buckets.push({
          id,
          label,
          unit: 'percent',
          status: 'ready',
          utilization: window.utilization,
          reset_at: window.resets_at,
        })
      }
    }
  }
  if (provider === 'openai') {
    for (const [id, label, window] of [
      ['primary', 'Primary window', snapshot?.rate_limit?.primary_window],
      ['secondary', 'Secondary window', snapshot?.rate_limit?.secondary_window],
    ] as const) {
      if (window) {
        buckets.push({
          id,
          label,
          unit: 'percent',
          status: 'ready',
          utilization: window.used_percent,
          reset_at: window.reset_at,
        })
      }
    }
  }
  return buckets
}

function usageMessage(rawMessage: string): string {
  const text = rawMessage.trim()
  if (!text) return text
  // An upstream body may be wrapped by the HTTP client into a single line
  // like `Request failed with status code 429: {...}`. Reduce any embedded
  // JSON object to its message fragment so the cell shows a short sentence.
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
        if (
          typeof parsed.error.type === 'string' &&
          parsed.error.type.trim()
        ) {
          return parsed.error.type.trim()
        }
      }
      if (typeof parsed.message === 'string' && parsed.message.trim()) {
        return parsed.message.trim()
      }
    } catch {
      // Not JSON: fall through below.
    }
  }
  return text.replace(/\s+/g, ' ').trim()
}

function QuotaBucket(props: { bucket: AccountQuotaBucket }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const bucket = props.bucket
  let label = t(bucket.label)
  switch (bucket.label) {
    case 'Credit balance':
      label = t('Credit balance')
      break
    case 'Enterprise credit balance':
      label = t('Enterprise credit balance')
      break
    case 'CNB credits':
      label = t('CNB credits')
      break
    case 'Development core hours':
      label = t('Development core hours')
      break
    case 'CI core hours':
      label = t('CI core hours')
      break
    case 'Primary window':
      label = t('Primary window')
      break
    case 'Secondary window':
      label = t('Secondary window')
      break
    case '5h':
      label = t('5h')
      break
    case '7d':
      label = t('7d')
      break
    case '7d Opus':
      label = t('7d Opus')
      break
  }
  let unit = bucket.unit
  switch (bucket.unit) {
    case 'credits':
      unit = t('credits')
      break
    case 'core_hours':
      unit = t('core hours')
      break
    case 'tokens':
      unit = t('Tokens')
      break
    case 'tool_usage':
      unit = t('Tool usage')
      break
    case 'requests':
      unit = t('Requests')
      break
  }
  const percentage =
    bucket.unit === 'percent' &&
    (!bucket.kind || bucket.kind === 'rolling_percent')
  const unlimited = bucket.wireState === 'unlimited'
  let percent: number | null = null
  if (
    bucket.status === 'ready' &&
    !unlimited &&
    percentage &&
    validQuantity(bucket.utilization)
  ) {
    percent = bucket.utilization
  }
  let percentText = '-'
  if (percent !== null) {
    percentText = `${formatNumber(percent, locale)}%`
    if (bucket.wireState === 'partial') {
      percentText = t('Reported {{value}}%', {
        value: formatNumber(percent, locale),
      })
    }
  }
  const fields = [
    { key: 'remaining', label: t('Remaining'), value: bucket.remaining },
    { key: 'used', label: t('Used'), value: bucket.used },
    { key: 'total', label: t('Total'), value: bucket.total },
    { key: 'frozen', label: t('Frozen'), value: bucket.frozen },
  ]

  return (
    <div role='group' aria-label={label} className='min-w-0 space-y-1'>
      <div className='flex min-w-0 flex-wrap justify-between gap-x-2'>
        <span className='min-w-0 truncate'>{label}</span>
        {percentage && bucket.status === 'ready' && !unlimited && (
          <span className='shrink-0 tabular-nums'>{percentText}</span>
        )}
      </div>
      {bucket.status === 'unfetched' && (
        <p className='text-muted-foreground break-words'>
          {bucket.wireState === 'unknown'
            ? t('Quota is unknown')
            : t('Quota has not been fetched')}
        </p>
      )}
      {bucket.status === 'error' && (
        <p role='alert' className='text-destructive break-words'>
          {t('Failed to fetch quota')}
        </p>
      )}
      {unlimited && (
        <p className='text-muted-foreground break-words'>{t('Unlimited')}</p>
      )}
      {bucket.wireState === 'partial' && (
        <p className='text-muted-foreground break-words'>
          {t('Partial quota data')}
        </p>
      )}
      {bucket.status === 'ready' && !unlimited && (
        <>
          {percent !== null && bucket.wireState !== 'partial' && (
            <Progress
              value={Math.min(100, Math.max(0, percent))}
              aria-label={label}
              className={
                percent >= 90
                  ? '[&_[data-slot=progress-indicator]]:bg-destructive'
                  : ''
              }
            />
          )}
          {!percentage && (
            <dl className='grid grid-cols-[auto_1fr] gap-x-2 gap-y-1'>
              {fields.map((field) => {
                const formatted = validQuantity(field.value)
                  ? `${formatQuantity(field.value, locale)} ${unit}`
                  : '-'
                return (
                  <div key={field.key} className='contents'>
                    <dt className='text-muted-foreground'>{field.label}</dt>
                    <dd className='text-end break-words tabular-nums'>
                      {formatted}
                    </dd>
                  </div>
                )
              })}
            </dl>
          )}
          {(percentage || bucket.reset_at !== undefined) && (
            <p className='text-muted-foreground break-words'>
              {t('Reset at:')} {formatReset(bucket.reset_at)}
            </p>
          )}
          {bucket.expires_at !== undefined && (
            <p className='text-muted-foreground break-words'>
              {t('Expires')} {formatReset(bucket.expires_at)}
            </p>
          )}
        </>
      )}
    </div>
  )
}

export function AccountUsageDisplay(props: AccountUsageDisplayProps) {
  const { t } = useTranslation()
  const rolling = rollingUsageBuckets(props.snapshot, props.provider)
  const additional = props.snapshot?.quota_buckets?.map(adaptWireBucket) ?? []
  const buckets = props.buckets ?? [
    ...rolling,
    ...additional.filter(
      (bucket) => !rolling.some((window) => window.id === bucket.id)
    ),
  ]
  const rawMessage = props.errorMessage ?? props.snapshot?.message
  // Known gateway sentences are localized and never split into JSON; an
  // upstream body is reduced to a short readable sentence for the inline row
  // and its original text stays in the tooltip.
  const shown = rawMessage ? usageMessage(rawMessage) : ''
  const message = shown ? t(shown) : undefined
  // The tooltip carries the original upstream text when the inline summary
  // differs from it; a known gateway sentence is shown localized as-is.
  const detailMessage = rawMessage && shown !== rawMessage ? rawMessage : undefined
  const supported = props.supported ?? true

  return (
    <div className='min-w-0 max-w-full space-y-2 overflow-hidden text-xs'>
      {buckets.map((bucket) => (
        <QuotaBucket key={bucket.id} bucket={bucket} />
      ))}
      {message &&
        (detailMessage ? (
          <Tooltip>
            <TooltipTrigger
              render={
                <p
                  role='alert'
                  className='text-destructive flex min-w-0 max-w-full items-start gap-1'
                >
                  <AlertTriangle
                    className='mt-0.5 size-3 shrink-0'
                    aria-hidden='true'
                  />
                  <span className='line-clamp-2 min-w-0 flex-1 break-words'>
                    {message}
                  </span>
                </p>
              }
            />
            <TooltipContent className='max-w-[320px] break-words whitespace-pre-wrap'>
              {detailMessage}
            </TooltipContent>
          </Tooltip>
        ) : (
          <p
            role='alert'
            className='text-destructive flex min-w-0 max-w-full items-start gap-1'
          >
            <AlertTriangle
              className='mt-0.5 size-3 shrink-0'
              aria-hidden='true'
            />
            <span className='line-clamp-2 min-w-0 flex-1 break-words'>
              {message}
            </span>
          </p>
        ))}
      {!supported && buckets.length === 0 && !message && (
        <p className='text-muted-foreground break-words'>
          {t('Plan usage is not supported for this account')}
        </p>
      )}
      {supported && buckets.length === 0 && !message && (
        <p className='text-muted-foreground break-words'>
          {t('Usage has not been fetched')}
        </p>
      )}
      {props.onRefresh && (
        <Button
          size='sm'
          variant='ghost'
          disabled={props.refreshPending || props.refreshDisabled}
          aria-label={props.refreshLabel ?? t('Refresh usage')}
          onClick={props.onRefresh}
        >
          {props.refreshPending ? t('Loading...') : t('Refresh usage')}
        </Button>
      )}
    </div>
  )
}
