import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { getSiteAgeParts } from '../lib/site-age'

export function SiteAge(props: { startedAt?: number; compact?: boolean }) {
  const { t, i18n } = useTranslation()
  const [now, setNow] = useState(() => Math.floor(Date.now() / 1000))
  const startedAt = props.startedAt ?? 0
  const valid =
    Number.isSafeInteger(startedAt) && startedAt > 0 && startedAt <= now

  useEffect(() => {
    if (!Number.isSafeInteger(startedAt) || startedAt <= 0) return
    const interval = window.setInterval(
      () => setNow(Math.floor(Date.now() / 1000)),
      1000
    )
    return () => window.clearInterval(interval)
  }, [startedAt])

  if (!valid) {
    return (
      <div className={cn('kiln-age', props.compact && 'kiln-age--compact')}>
        {!props.compact && (
          <span className='kiln-eyebrow'>{t('Site age')}</span>
        )}
        <span className='kiln-age-unavailable'>
          {t('Site start date unavailable')}
        </span>
      </div>
    )
  }

  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [months = 0, days = 0, hours = 0, minutes = 0, seconds = 0] =
    getSiteAgeParts(startedAt, now)
  const clock = [hours, minutes, seconds]
    .map((value) => formatNumber(value, locale).padStart(2, '0'))
    .join(':')

  return (
    <div className={cn('kiln-age', props.compact && 'kiln-age--compact')}>
      {!props.compact && (
        <span className='kiln-eyebrow'>
          <span className='kiln-status-dot' aria-hidden='true' />
          {t('Site age')}
        </span>
      )}
      <div
        role='timer'
        aria-label={t('Site age')}
        className='kiln-age-timer tabular-nums'
      >
        {t(
          'Since opening: {{months}} {{monthLabel}} {{days}} {{dayLabel}} · {{clock}}',
          {
            months: formatNumber(months, locale),
            monthLabel: t('Months'),
            days: formatNumber(days, locale),
            dayLabel: t('Days'),
            clock,
          }
        )}
      </div>
    </div>
  )
}
