import { useMutation, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { AuthOperationError } from '@/lib/secure-verification'
import { getServerErrorStatus } from '@/lib/server-error-message'

import { refreshAccountUsage } from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import type { Account, AccountUsage } from '../types'

export function AccountUsageCell(props: { account: Account; snapshot?: AccountUsage | null }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const source = useRef(props.account)
  source.current = props.account
  const requestRef = useRef<ReturnType<typeof scope.begin> | null>(null)
  useEffect(() => () => requestRef.current?.abort(), [props.account])
  const [latest, setLatest] = useState<{ source: Account; snapshot: AccountUsage; request: ReturnType<typeof scope.begin> } | null>(null)
  const refresh = useMutation({
    mutationFn: (request: { account: Account; owner: ReturnType<typeof scope.begin>; queryKey: typeof scope.queryKey }) => refreshAccountUsage(request.account.id, request.owner.signal),
    onSuccess: (snapshot, request) => {
      if (!request.owner.isCurrent() || source.current !== request.account) return
      setLatest({ source: request.account, snapshot, request: request.owner })
      client.setQueriesData<{ items: Account[]; total: number }>({ queryKey: request.queryKey }, (previous) => {
        if (!previous) return previous
        return { ...previous, items: previous.items.map((account) => account === request.account ? { ...account, usage_snapshot: snapshot, usage_fetched_at: snapshot.fetched_at } : account) }
      })
    },
    onSettled: (_data, _error, request) => request.owner.finish(),
    meta: { errorToast: false },
  })
  const snapshot = (latest?.source === props.account && latest.request.isCurrent() ? latest.snapshot : undefined) ?? props.snapshot ?? props.account.usage_snapshot
  const windows: { label: string; percent: number | null; reset?: string | number }[] = []
  if (props.account.platform === 'anthropic' && snapshot?.five_hour) windows.push({ label: t('5h'), percent: snapshot.five_hour.utilization, reset: snapshot.five_hour.resets_at })
  if (props.account.platform === 'anthropic' && snapshot?.seven_day) windows.push({ label: t('7d'), percent: snapshot.seven_day.utilization, reset: snapshot.seven_day.resets_at })
  if (props.account.platform === 'anthropic' && snapshot?.seven_day_opus) windows.push({ label: t('7d Opus'), percent: snapshot.seven_day_opus.utilization, reset: snapshot.seven_day_opus.resets_at })
  if (props.account.platform === 'openai' && snapshot?.rate_limit?.primary_window) {
    const window = snapshot.rate_limit.primary_window
    windows.push({ label: t('Primary window'), percent: window.used_percent, reset: window.reset_at })
  }
  if (props.account.platform === 'openai' && snapshot?.rate_limit?.secondary_window) {
    const window = snapshot.rate_limit.secondary_window
    windows.push({ label: t('Secondary window'), percent: window.used_percent, reset: window.reset_at })
  }
  const supported = (props.account.platform === 'anthropic' && ['oauth', 'setup-token'].includes(props.account.type)) || (props.account.platform === 'openai' && props.account.type === 'oauth')
  let message = snapshot?.message
  const currentRequest = refresh.variables?.account === props.account && refresh.variables.owner.isCurrent()
  const pending = refresh.isPending && currentRequest
  if (refresh.isError && currentRequest) {
    message = 'Failed to fetch account usage'
    if (getServerErrorStatus(refresh.error) === 409 || refresh.error instanceof AuthOperationError && refresh.error.message === 'Account changed; reload and try again') message = 'Account changed; reload and try again'
  }

  return (
    <div className='min-w-0 space-y-2 text-xs'>
      {windows.map((window) => {
        let reset = '-'
        if (typeof window.reset === 'number' && window.reset > 0) reset = formatTimestampToDate(window.reset)
        if (typeof window.reset === 'string') reset = formatTimestampToDate(Date.parse(window.reset), 'milliseconds')
        const percent = window.percent
        return (
          <div key={window.label} className='space-y-1'>
            <div className='flex flex-wrap justify-between gap-x-2'>
              <span>{window.label}</span>
              <span className='tabular-nums'>{percent == null ? '-' : `${formatNumber(percent, locale)}%`}</span>
            </div>
            {percent != null && Number.isFinite(percent) && (
              <Progress value={Math.min(100, Math.max(0, percent))} aria-label={window.label} className={percent >= 90 ? '[&_[data-slot=progress-indicator]]:bg-destructive' : ''} />
            )}
            <p className='text-muted-foreground break-words'>{t('Reset at:')} {reset}</p>
          </div>
        )
      })}
      {message && <p role='alert' className='text-destructive flex items-start gap-1 break-words'><AlertTriangle className='mt-0.5 size-3 shrink-0' aria-hidden='true' />{t(message)}</p>}
      {!supported && <p className='text-muted-foreground'>{t('Plan usage is not supported for this account')}</p>}
      {supported && windows.length === 0 && !message && <p className='text-muted-foreground'>{t('Usage has not been fetched')}</p>}
      {supported && <Button size='sm' variant='ghost' disabled={pending} aria-label={t('Refresh usage for {{name}}', { name: props.account.name })} onClick={() => {
        requestRef.current?.abort()
        const owner = scope.begin()
        if (!owner.isCurrent()) { owner.abort(); return }
        requestRef.current = owner
        refresh.mutate({ account: props.account, owner, queryKey: scope.queryKey })
      }}><RefreshCw className='size-3' aria-hidden='true' />{pending ? t('Loading...') : t('Refresh usage')}</Button>}
    </div>
  )
}
