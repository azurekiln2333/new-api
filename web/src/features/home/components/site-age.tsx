import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

export function SiteAge(props: { startedAt?: number }) {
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
      <div className='kiln-age kiln-age--unavailable'>
        <span className='kiln-eyebrow'>{t('Site age')}</span>
        <span className='kiln-age-unavailable'>
          {t('Site start date unavailable')}
        </span>
      </div>
    )
  }

  const elapsed = Math.max(0, now - startedAt)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const parts = [
    Math.floor(elapsed / 86400),
    Math.floor((elapsed % 86400) / 3600),
    Math.floor((elapsed % 3600) / 60),
    elapsed % 60,
  ]
  const labels = [t('Days'), t('Hours'), t('Minutes'), t('Seconds')]

  return (
    <div className='kiln-age'>
      <span className='kiln-eyebrow'>
        <span className='kiln-status-dot' aria-hidden='true' />
        {t('Site age')}
      </span>
      <div role='timer' aria-label={t('Site age')} className='kiln-age-timer'>
        {parts.map((part, index) => (
          <span className='kiln-age-part' key={labels[index]}>
            {index > 0 && <span className='kiln-age-colon'> : </span>}
            <span className='kiln-age-digits'>
              {formatNumber(part, locale).padStart(2, '0')}
            </span>
            <span className='kiln-age-unit'>{labels[index]}</span>
          </span>
        ))}
      </div>
    </div>
  )
}
