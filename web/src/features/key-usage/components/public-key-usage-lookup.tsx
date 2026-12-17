/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { KeyRound, Search } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { PublicLayout } from '@/components/layout'
import { Turnstile } from '@/components/turnstile'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { useStatus } from '@/hooks/use-status'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatLogQuota,
  formatNumber,
  formatTimestamp,
  formatTokens,
  formatUseTime,
} from '@/lib/format'

import { lookupPublicKeyUsage } from '../api'
import type { PublicKeyUsageOutcome } from '../api'
import type { PublicKeyUsage, PublicKeyUsageWindow } from '../types'

// The server verifies the Turnstile action "key_usage" (service/public_key_usage.go).
const TURNSTILE_ACTION = 'key_usage'

// A lookup failure, including the local "verification not completed" state.
type LookupFailure = PublicKeyUsageOutcome['kind'] | 'challenge'

function usageWindow(
  usage: PublicKeyUsage['usage'],
  key: '24h' | '7d'
): PublicKeyUsageWindow {
  return (
    usage[key] ?? {
      consume_count: 0,
      quota: 0,
      refund_quota: 0,
      prompt_tokens: 0,
      completion_tokens: 0,
      coverage: {
        complete: false,
        coverage: 'unknown',
        historical_coverage: 'unknown',
        live_coverage: 'unknown',
        legacy_baseline_included: false,
        start_timestamp: 0,
        end_timestamp: 0,
      },
    }
  )
}

export function PublicKeyUsageLookup() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { status } = useStatus()
  const isTurnstileEnabled = !!(
    status?.turnstile_check && status?.turnstile_site_key
  )
  const turnstileSiteKey = status?.turnstile_site_key || ''
  const [turnstileToken, setTurnstileToken] = useState('')
  // Bumped after every submission so the single-use verification token is
  // discarded and the widget issues a fresh one.
  const [turnstileCycle, setTurnstileCycle] = useState(0)
  const [apiKey, setApiKey] = useState('')
  const [result, setResult] = useState<PublicKeyUsage | null>(null)
  const [failure, setFailure] = useState<LookupFailure | null>(null)
  const [pending, setPending] = useState(false)
  const controller = useRef<AbortController | null>(null)

  // A response for an earlier input or an aborted request must never write
  // into the page: invalidate whatever is in flight when the input changes.
  const invalidate = useCallback(() => {
    controller.current?.abort()
    controller.current = null
    setPending(false)
    setResult(null)
    setFailure(null)
  }, [])

  useEffect(() => {
    return () => controller.current?.abort()
  }, [])
  useEffect(() => {
    if (isTurnstileEnabled) return
    setTurnstileToken('')
    setTurnstileCycle(0)
  }, [isTurnstileEnabled])

  const handleVerify = useCallback((token: string) => {
    setTurnstileToken(token)
    // A new token satisfies the pending verification: drop only that hint,
    // keeping rate-limit, disabled and service errors as they are.
    setFailure((previous) => (previous === 'challenge' ? null : previous))
  }, [])
  const handleExpire = useCallback(() => {
    setTurnstileToken('')
  }, [])

  const submit = async (event: React.FormEvent) => {
    event.preventDefault()
    controller.current?.abort()
    setResult(null)
    setFailure(null)
    const key = apiKey.trim()
    // The verification token is single-use: once the request is about to be
    // sent it is consumed here, before awaiting anything, and the widget is
    // reset for the next lookup. Nothing after the await touches it.
    const token = isTurnstileEnabled ? turnstileToken : ''
    if (isTurnstileEnabled && !token) {
      setFailure('challenge')
      return
    }
    if (!key) {
      setFailure('unavailable')
      return
    }
    if (isTurnstileEnabled) {
      setTurnstileToken('')
      setTurnstileCycle((cycle) => cycle + 1)
    }
    const current = new AbortController()
    controller.current = current
    setPending(true)
    const outcome = await lookupPublicKeyUsage(key, token, current.signal)
    // Identity is checked before any state write: a late answer for an older
    // request never changes results, errors, pending state or verification.
    if (controller.current !== current || current.signal.aborted) return
    controller.current = null
    setPending(false)
    if (outcome.kind === 'ok') {
      setResult(outcome.data)
      return
    }
    setFailure(outcome.kind)
  }

  const failureText = (() => {
    switch (failure) {
      case 'rate_limited':
        return t('Too many lookup attempts. Please wait a minute and try again.')
      case 'disabled':
        return t('The public key usage lookup page is not enabled.')
      case 'error':
        return t(
          'The lookup service is temporarily unavailable. Please try again later.'
        )
      case 'challenge':
        return t('Please complete the human verification first.')
      case 'unavailable':
        return t('The key is invalid, expired, or unavailable.')
      default:
        return null
    }
  })()

  const windows: Array<{ key: '24h' | '7d'; label: string }> = [
    { key: '24h', label: t('Last 24 hours') },
    { key: '7d', label: t('Last 7 days') },
  ]

  return (
    <PublicLayout>
      <div className='mx-auto flex max-w-4xl flex-col gap-6 py-6'>
        <div className='space-y-1'>
          <h1 className='text-2xl font-semibold'>
            {t('Public Key Usage Lookup')}
          </h1>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Enter your API key to view its quota, expiry, status and recent usage. The key is sent only in the request body and is never stored or shown again.'
            )}
          </p>
        </div>

        <Card>
          <CardHeader>
            <CardTitle className='flex items-center gap-2 text-base'>
              <KeyRound className='h-4 w-4' />
              {t('API Key')}
            </CardTitle>
            <CardDescription>
              {t(
                'Only the key you enter is checked; no account information is returned.'
              )}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form className='flex flex-col gap-4' onSubmit={submit}>
              <div className='grid gap-2'>
                <Label htmlFor='public-key-usage-input'>{t('API Key')}</Label>
                <Input
                  id='public-key-usage-input'
                  type='password'
                  autoComplete='off'
                  spellCheck={false}
                  value={apiKey}
                  onChange={(event) => {
                    setApiKey(event.target.value)
                    invalidate()
                  }}
                  placeholder='sk-...'
                />
              </div>
              {isTurnstileEnabled ? (
                <Turnstile
                  siteKey={turnstileSiteKey}
                  action={TURNSTILE_ACTION}
                  resetKey={turnstileCycle}
                  onVerify={handleVerify}
                  onExpire={handleExpire}
                />
              ) : null}
              <div className='flex flex-wrap items-center gap-3'>
                <Button type='submit' disabled={pending}>
                  <Search className='h-4 w-4' />
                  {pending ? t('Looking up...') : t('Look up')}
                </Button>
              </div>
              {failureText ? (
                <p role='alert' className='text-destructive text-sm'>
                  {failureText}
                </p>
              ) : null}
            </form>
          </CardContent>
        </Card>

        {result ? (
          <>
            <div className='grid gap-4 sm:grid-cols-2 lg:grid-cols-4'>
              <SummaryCard
                label={t('Status')}
                value={t(result.status === 'enabled' ? 'Enabled' : 'Exhausted')}
              />
              <SummaryCard
                label={t('Unlimited quota')}
                value={result.unlimited ? t('Yes') : t('No')}
              />
              <SummaryCard
                label={t('Remaining quota')}
                value={
                  result.unlimited
                    ? t('Unlimited')
                    : formatLogQuota(result.remaining_quota)
                }
              />
              <SummaryCard
                label={t('Used quota')}
                value={formatLogQuota(result.used_quota)}
              />
              <SummaryCard
                label={t('Expires at')}
                value={
                  result.expires_at
                    ? formatTimestamp(result.expires_at)
                    : t('Never expires')
                }
              />
              <SummaryCard
                label={t('Quota source')}
                value={t(
                  result.quota_source === 'redis'
                    ? 'Live quota (cache)'
                    : 'Quota (database)'
                )}
              />
              <SummaryCard
                label={t('As of')}
                value={formatTimestamp(result.as_of)}
              />
            </div>

            <div className='grid gap-4 md:grid-cols-2'>
              {windows.map(({ key, label }) => {
                const window = usageWindow(result.usage, key)
                return (
                  <Card key={key}>
                    <CardHeader>
                      <CardTitle className='text-base'>{label}</CardTitle>
                    </CardHeader>
                    <CardContent className='space-y-2 text-sm'>
                      <div className='flex justify-between'>
                        <span className='text-muted-foreground'>
                          {t('Requests')}
                        </span>
                        <span>
                          {formatNumber(window.consume_count, locale)}
                        </span>
                      </div>
                      <div className='flex justify-between'>
                        <span className='text-muted-foreground'>
                          {t('Consumed quota')}
                        </span>
                        <span>{formatLogQuota(window.quota)}</span>
                      </div>
                      <div className='flex justify-between'>
                        <span className='text-muted-foreground'>
                          {t('Refunded quota')}
                        </span>
                        <span>{formatLogQuota(window.refund_quota)}</span>
                      </div>
                      <div className='flex justify-between'>
                        <span className='text-muted-foreground'>
                          {t('Prompt tokens')}
                        </span>
                        <span>
                          {formatTokens(window.prompt_tokens, locale)}
                        </span>
                      </div>
                      <div className='flex justify-between'>
                        <span className='text-muted-foreground'>
                          {t('Completion tokens')}
                        </span>
                        <span>
                          {formatTokens(window.completion_tokens, locale)}
                        </span>
                      </div>
                      {!window.coverage.complete ? (
                        <p className='text-muted-foreground text-xs'>
                          {t(
                            'Totals cover recorded usage only; some periods were not fully verified.'
                          )}
                        </p>
                      ) : null}
                    </CardContent>
                  </Card>
                )
              })}
            </div>

            <Card>
              <CardHeader>
                <CardTitle className='text-base'>
                  {t('Recent usage')}
                </CardTitle>
              </CardHeader>
              <CardContent>
                {result.recent_logs.length === 0 ? (
                  // The 24h/7d totals above come from the durable usage
                  // statistics, which survive clearing ordinary log rows; an
                  // empty detail list only means no rows are shown here.
                  <EmptyState
                    className='min-h-0'
                    icon={KeyRound}
                    title={t('No recent usage details')}
                    description={t(
                      'Usage logs for the last 7 days are not available for display. The summaries above still count recorded usage.'
                    )}
                  />
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t('Time')}</TableHead>
                        <TableHead>{t('Type')}</TableHead>
                        <TableHead>{t('Quota')}</TableHead>
                        <TableHead>{t('Prompt tokens')}</TableHead>
                        <TableHead>{t('Completion tokens')}</TableHead>
                        <TableHead>{t('Duration')}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {result.recent_logs.map((log, index) => (
                        <TableRow key={`${log.created_at}-${index}`}>
                          <TableCell>
                            {formatTimestamp(log.created_at)}
                          </TableCell>
                          <TableCell>
                            {t(
                              log.type === 2
                                ? 'Consume'
                                : log.type === 6
                                  ? 'Refund'
                                  : 'Error'
                            )}
                          </TableCell>
                          <TableCell>{formatLogQuota(log.quota)}</TableCell>
                          <TableCell>
                            {formatTokens(log.prompt_tokens, locale)}
                          </TableCell>
                          <TableCell>
                            {formatTokens(log.completion_tokens, locale)}
                          </TableCell>
                          <TableCell>{formatUseTime(log.use_time)}</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </CardContent>
            </Card>
          </>
        ) : null}
      </div>
    </PublicLayout>
  )
}

function SummaryCard({ label, value }: { label: string; value: string }) {
  return (
    <Card>
      <CardContent className='space-y-1 p-4'>
        <p className='text-muted-foreground text-xs'>{label}</p>
        <p className='text-sm font-medium break-words'>{value}</p>
      </CardContent>
    </Card>
  )
}
