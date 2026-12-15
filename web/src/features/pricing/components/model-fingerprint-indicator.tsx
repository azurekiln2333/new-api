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

import { ResourceUsage } from '@/components/resource-usage'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampRelative } from '@/lib/format'

import { isFreshModelFingerprint } from '../hooks/use-model-fingerprints'
import type { ModelFingerprintItem } from '../types'

export function ModelFingerprintIndicator(props: {
  item: ModelFingerprintItem
  modelName: string
  showDetails?: boolean
}) {
  const { t, i18n } = useTranslation()
  if (
    props.item.model_name !== props.modelName ||
    !isFreshModelFingerprint(props.item)
  ) {
    return null
  }
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const percent = formatNumber(props.item.match_percent, locale)
  const detail = t('Range {{min}}%–{{max}}% · Checked {{time}}', {
    min: formatNumber(props.item.min, locale),
    max: formatNumber(props.item.max, locale),
    time: formatTimestampRelative(
      props.item.sampled_at,
      'seconds',
      locale
    ),
  })
  const tooltip = (
    <span className='grid gap-1'>
      <span>{t('Reference consistency')}</span>
      <span>{detail}</span>
    </span>
  )

  return (
    <div className='flex min-w-0 items-center gap-2'>
      <ResourceUsage
        value={props.item.match_percent}
        quality
        ariaLabel={t('Group fingerprint match for {{model}}: {{percent}}%', {
          model: props.modelName,
          percent,
        })}
        locale={locale}
        maximumFractionDigits={2}
        tooltip={tooltip}
        compact
        className='gap-1'
      />
      {props.showDetails && (
        <p className='text-muted-foreground min-w-0 text-xs break-words tabular-nums'>
          {detail}
        </p>
      )}
    </div>
  )
}
