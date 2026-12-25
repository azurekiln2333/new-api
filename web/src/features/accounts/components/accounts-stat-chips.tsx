import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

export type AccountStatKey =
  | 'all'
  | 'normal'
  | 'abnormal'
  | 'disabled'
  | 'hidden'

export interface AccountStatCounts {
  all: number
  normal: number
  abnormal: number
  disabled: number
  hidden: number
}

const STAT_ACCENTS: Record<AccountStatKey, string> = {
  all: 'bg-primary',
  normal: 'bg-emerald-500',
  abnormal: 'bg-destructive',
  disabled: 'bg-neutral',
  hidden: 'bg-amber-500',
}

const STAT_LABELS: Record<AccountStatKey, string> = {
  all: 'All',
  normal: 'Normal',
  abnormal: 'Abnormal',
  disabled: 'Disabled',
  hidden: 'Hidden',
}

/**
 * Clickable status chips above the list. Clicking a chip filters on the status
 * it describes; clicking the active chip clears it. "All" explicitly excludes
 * hidden rows and re-selecting it clears every filter.
 */
export function AccountsStatChips(props: {
  active: AccountStatKey
  counts: AccountStatCounts
  isLoading?: boolean
  onChange: (next: AccountStatKey) => void
}) {
  const { t } = useTranslation()
  const order: AccountStatKey[] = [
    'all',
    'normal',
    'abnormal',
    'disabled',
    'hidden',
  ]
  return (
    <div className='flex min-w-0 flex-col gap-1'>
      <div
        role='group'
        aria-label={t('Account statistics')}
        aria-busy={props.isLoading}
        className='flex min-w-0 flex-wrap items-center gap-2'
      >
        {order.map((key) => {
          const pressed = props.active === key
          return (
            <button
              key={key}
              type='button'
              aria-pressed={pressed}
              onClick={() => props.onChange(key)}
              className={cn(
                'inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md border bg-background px-2 text-[11px] whitespace-nowrap transition-colors sm:gap-2 sm:px-2.5 sm:text-xs',
                pressed
                  ? 'border-primary bg-primary/8 text-primary'
                  : 'border-border/60 text-muted-foreground hover:bg-muted/50'
              )}
            >
              <span
                aria-hidden='true'
                className={cn(
                  'h-3.5 w-0.5 shrink-0 rounded-full',
                  STAT_ACCENTS[key]
                )}
              />
              <span>{t(STAT_LABELS[key])}</span>
              <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
                {props.isLoading ? '—' : props.counts[key]}
              </span>
            </button>
          )
        })}
      </div>
      <p className='text-muted-foreground text-[11px]'>
        {t('Statistics cover all matching credentials')}
      </p>
    </div>
  )
}
