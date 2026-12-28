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
import { useTranslation } from 'react-i18next'

import { DetailItem } from '@/components/detail-item'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { ProxyQualityResult } from '../api'
import type { ProxyQuality } from '../hooks/use-proxy-quality'

function targetStatus(status: string) {
  if (status === 'pass') return 'Passed'
  if (status === 'challenge') return 'Challenge'
  return 'Failed'
}

/** Quality check inside the details of a proxy or a subscription node. */
export function ProxyQualityCheck(props: {
  quality: ProxyQuality
  proxyId: number
}) {
  const { t } = useTranslation()
  const check = props.quality.checks[props.proxyId]
  const running = check?.running === true
  return (
    <section
      aria-label={t('Proxy quality')}
      className='space-y-3 border-t pt-4'
    >
      <div className='flex items-center justify-between gap-2'>
        <h3 className='text-sm font-medium'>{t('Proxy quality')}</h3>
        <Button
          size='sm'
          variant='outline'
          disabled={running}
          onClick={() => void props.quality.check(props.proxyId)}
        >
          {running && <Spinner aria-hidden='true' />}
          {t(running ? 'Checking...' : 'Run check')}
        </Button>
      </div>
      {check?.error && (
        <p role='alert' className='text-destructive text-sm'>
          {check.error}
        </p>
      )}
      {check?.result && <QualityResult result={check.result} />}
    </section>
  )
}

function QualityResult(props: { result: ProxyQualityResult }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const result = props.result
  return (
    <dl className='grid grid-cols-2 gap-3 sm:grid-cols-4'>
      <DetailItem label={t('Grade')}>{result.grade}</DetailItem>
      <DetailItem label={t('Score')}>
        {formatNumber(result.score, locale)}
      </DetailItem>
      <DetailItem label={t('Passed')}>
        {formatNumber(result.passed_count, locale)}
      </DetailItem>
      <DetailItem label={t('Failed')}>
        {formatNumber(result.failed_count, locale)}
      </DetailItem>
      <div className='col-span-full'>
        <dt className='text-muted-foreground text-xs'>
          {t('Quality targets')}
        </dt>
        <dd className='mt-1 space-y-1'>
          {result.items.map((item) => (
            <div
              key={item.target}
              className='flex justify-between gap-2 text-sm'
            >
              <span>{item.target}</span>
              <span>{t(targetStatus(item.status))}</span>
            </div>
          ))}
        </dd>
      </div>
    </dl>
  )
}
