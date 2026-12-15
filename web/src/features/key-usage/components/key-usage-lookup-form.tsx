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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LoadingState } from '@/components/loading-state'
import { Turnstile } from '@/components/turnstile'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useStatus } from '@/hooks/use-status'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'

import { lookupKeyUsage, type KeyUsageLookupResult } from '../api'
import type { KeyUsage } from '../types'
import { KeyUsageRecentLogs } from './key-usage-recent-logs'
import { KeyUsageSummary } from './key-usage-summary'

type Failure = Extract<KeyUsageLookupResult, { ok: false }>

/** Trim what a browser may paste; the server strips `sk-` and validates shape. */
function normalizeSubmittedKey(value: string): string {
  return value.trim()
}

export function KeyUsageLookupForm() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const [apiKey, setApiKey] = useState('')
  const [turnstileToken, setTurnstileToken] = useState('')
  const [turnstileWidgetKey, setTurnstileWidgetKey] = useState(0)
  const [pending, setPending] = useState(false)
  const [result, setResult] = useState<KeyUsage | null>(null)
  const [failure, setFailure] = useState<Failure | null>(null)

  const turnstileEnabled = Boolean(
    status?.turnstile_check && status?.turnstile_site_key
  )
  const turnstileSiteKey = status?.turnstile_site_key ?? ''

  async function submit() {
    const submitted = normalizeSubmittedKey(apiKey)
    if (submitted === '') return
    setPending(true)
    setFailure(null)
    setResult(null)
    try {
      const outcome = await lookupKeyUsage(
        submitted,
        turnstileEnabled ? turnstileToken : undefined
      )
      if (outcome.ok) {
        setResult(outcome.data)
        return
      }
      setFailure(outcome)
      // A spent challenge cannot be reused, so render a fresh widget.
      if (turnstileEnabled) setTurnstileWidgetKey((value) => value + 1)
      setTurnstileToken('')
    } catch {
      setFailure({ ok: false, failure: 'temporarily_unavailable' })
    } finally {
      setPending(false)
    }
  }

  const disabledForSubmit =
    pending || apiKey.trim() === '' || (turnstileEnabled && turnstileToken === '')

  return (
    <div className='mx-auto flex w-full max-w-3xl flex-col gap-6'>
      <Card>
        <CardHeader>
          <CardTitle>{t('API Key Usage')}</CardTitle>
        </CardHeader>
        <CardContent className='space-y-4'>
          <form
            className='space-y-4'
            onSubmit={(event) => {
              event.preventDefault()
              void submit()
            }}
          >
            <div className='space-y-2'>
              <Label htmlFor='key-usage-api-key'>{t('API key')}</Label>
              <Input
                id='key-usage-api-key'
                name='api_key'
                type='password'
                autoComplete='off'
                autoCapitalize='none'
                spellCheck={false}
                value={apiKey}
                onChange={(event) => setApiKey(event.target.value)}
                placeholder={t('Enter your API key')}
              />
              <p className='text-muted-foreground text-xs'>
                {t(
                  'The key is sent in the request body only, is never placed in the URL, and is not stored in this page.'
                )}
              </p>
            </div>
            {turnstileEnabled && (
              <div className='flex justify-center py-2'>
                <Turnstile
                  key={turnstileWidgetKey}
                  siteKey={turnstileSiteKey}
                  onVerify={setTurnstileToken}
                  onExpire={() => {
                    setTurnstileToken('')
                    setTurnstileWidgetKey((value) => value + 1)
                  }}
                />
              </div>
            )}
            <Button type='submit' disabled={disabledForSubmit}>
              {pending ? t('Loading...') : t('Look up usage')}
            </Button>
          </form>

          {failure !== null && <KeyUsageFailureAlert failure={failure} />}
        </CardContent>
      </Card>

      {pending && <LoadingState message={t('Loading...')} />}
      {result !== null && <KeyUsageResult result={result} />}
    </div>
  )
}

function KeyUsageFailureAlert(props: { failure: Failure }) {
  const { t } = useTranslation()
  const message = (() => {
    switch (props.failure.failure) {
      case 'unavailable':
        return t(
          'This key is unavailable. Check the key value, expiration, status and allowed IP addresses.'
        )
      case 'disabled':
        return t('Public key usage lookup is disabled.')
      case 'rate_limited':
        return t('Too many requests')
      default:
        return t('Operation failed')
    }
  })()

  return (
    <Alert variant='destructive' role='alert'>
      <AlertTitle>{t('Lookup failed')}</AlertTitle>
      <AlertDescription>{message}</AlertDescription>
    </Alert>
  )
}

function KeyUsageResult(props: { result: KeyUsage }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const data = props.result

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Usage')}</CardTitle>
      </CardHeader>
      <CardContent className='space-y-6'>
        <dl className='grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-3'>
          <div className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>
              {t('Remaining Quota')}
            </dt>
            <dd className='truncate text-sm font-medium tabular-nums'>
              {data.unlimited
                ? t('Unlimited')
                : formatQuota(data.remaining_quota)}
            </dd>
          </div>
          <div className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{t('Used Quota')}</dt>
            <dd className='truncate text-sm font-medium tabular-nums'>
              {formatQuota(data.used_quota)}
            </dd>
          </div>
          <div className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{t('Status')}</dt>
            <dd className='text-sm font-medium'>
              {data.status === 'exhausted' ? t('Exhausted') : t('Enabled')}
            </dd>
          </div>
          <div className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{t('Expires')}</dt>
            <dd className='text-sm font-medium'>
              {data.expires_at === null
                ? t('Never expires')
                : new Date(data.expires_at * 1000).toLocaleDateString(locale)}
            </dd>
          </div>
          <div className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{t('Quota Source')}</dt>
            <dd className='text-sm font-medium'>
              {data.quota_source === 'redis' ? t('Cache') : t('Database')}
            </dd>
          </div>
        </dl>

        <div className='grid gap-6 sm:grid-cols-2'>
          <KeyUsageSummary window='24h' data={data.usage['24h']} />
          <KeyUsageSummary window='7d' data={data.usage['7d']} />
        </div>

        <section className='min-w-0 space-y-3'>
          <h3 className='text-sm font-medium'>{t('Recent Usage')}</h3>
          <KeyUsageRecentLogs logs={data.recent_logs} />
        </section>
      </CardContent>
    </Card>
  )
}
