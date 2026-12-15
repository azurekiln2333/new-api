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

import { Badge } from '@/components/ui/badge'
import { formatNumber, formatQuota } from '@/lib/format'
import { toIntlLocale } from '@/i18n/languages'
import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'

import type { KeyUsageWindow, KeyUsageWindowName } from '../types'

type KeyUsageSummaryProps = {
  window: KeyUsageWindowName
  data: KeyUsageWindow
}

const COVERAGE_LABEL_KEYS: Record<StatisticsCoverage['coverage'], string> = {
  complete: 'Totals include verified retained history.',
  retained_verified:
    'Totals include verified retained history; some older usage may be missing.',
  partial: 'Totals are partial and may not include all usage.',
  unknown: 'Coverage is unknown; totals may be incomplete.',
}

/** One window of durable consume/refund subtotals plus its real coverage. */
export function KeyUsageSummary(props: KeyUsageSummaryProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const data = props.data
  const coverage = data.coverage
  const rows = [
    {
      key: 'consume_count',
      label: t('Requests'),
      value: formatNumber(data.consume_count, locale),
    },
    {
      key: 'quota',
      label: t('Consumed'),
      value: formatQuota(data.quota),
    },
    {
      key: 'refund_quota',
      label: t('Refunded'),
      value: formatQuota(data.refund_quota),
    },
    {
      key: 'prompt_tokens',
      label: t('Prompt tokens'),
      value: formatNumber(data.prompt_tokens, locale),
    },
    {
      key: 'completion_tokens',
      label: t('Completion tokens'),
      value: formatNumber(data.completion_tokens, locale),
    },
  ]

  return (
    <section
      aria-label={t('Usage for {{window}}', {
        window: props.window,
        interpolation: { escapeValue: false },
      })}
      data-window={props.window}
      className='min-w-0 space-y-3'
    >
      <h3 className='text-sm font-medium'>
        {props.window === '24h' ? t('Last 24 hours') : t('Last 7 days')}
      </h3>
      <dl className='grid grid-cols-2 gap-x-4 gap-y-2 sm:grid-cols-3'>
        {rows.map((row) => (
          <div key={row.key} className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{row.label}</dt>
            <dd className='truncate text-sm font-medium tabular-nums'>
              {row.value}
            </dd>
          </div>
        ))}
      </dl>
      <Badge variant={coverage.complete ? 'secondary' : 'warning'}>
        {t(COVERAGE_LABEL_KEYS[coverage.coverage])}
      </Badge>
    </section>
  )
}
