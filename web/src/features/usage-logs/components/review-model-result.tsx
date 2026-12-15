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
*/
import { ShieldAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { DetailRow, DetailSection } from '@/features/usage-logs/components/dialogs/log-detail-layout'
import { formatLogQuota, formatNumber } from '@/lib/format'

import type { RequestPluginReviewResult } from '../types'
import type { ReviewJudgment } from '../types'
import { ReviewStatusBadges } from './review-log-filter'

/** Shared full-result presentation for audit and ordinary log details. */
export function ReviewModelResult(props: {
  result: RequestPluginReviewResult
  failure?: string
  truncated?: boolean
  judgment?: ReviewJudgment
  released?: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = i18n.resolvedLanguage || i18n.language
  const result = props.result
  const failure = result.failure ?? props.failure
  const truncated = result.truncated === true || props.truncated === true

  return (
    <DetailSection
      icon={<ShieldAlert className='size-3.5' aria-hidden='true' />}
      iconTone={failure ? 'destructive' : 'info'}
      label={t('Review model result')}
      variant={failure ? 'danger' : 'default'}
    >
      {result.model && <DetailRow label={t('Review model')} value={result.model} mono />}
      {props.judgment && (
        <ReviewStatusBadges status={props.judgment} released={props.released} />
      )}
      {result.verdict && (
        <DetailRow
          label={t('Review verdict')}
          value={
            <StatusBadge
              label={result.verdict === 'allowed' ? t('Allowed') : result.verdict === 'violates' ? t('Violates') : result.verdict}
              variant={result.verdict === 'violates' ? 'danger' : result.verdict === 'allowed' ? 'success' : 'warning'}
              size='sm'
              copyable={false}
            />
          }
        />
      )}
      {result.category && <DetailRow label={t('Review category')} value={result.category} mono />}
      {failure && <DetailRow label={t('Review failure')} value={failure} mono />}
      {result.policy && <DetailRow label={t('Review policy')} value={result.policy} mono />}
      {result.duration_ms != null && (
        <DetailRow
          label={t('Review duration')}
          value={t('{{value}} ms', { value: formatNumber(result.duration_ms, locale) })}
          mono
        />
      )}
      {result.prompt_tokens != null && (
        <DetailRow label={t('Prompt tokens')} value={formatNumber(result.prompt_tokens, locale)} mono />
      )}
      {result.completion_tokens != null && (
        <DetailRow label={t('Completion tokens')} value={formatNumber(result.completion_tokens, locale)} mono />
      )}
      {result.quota != null && (
        <DetailRow label={t('Review quota')} value={formatLogQuota(result.quota)} mono />
      )}
      {result.reused && (
        <StatusBadge label={t('Reused review result')} variant='info' size='sm' copyable={false} />
      )}
      {truncated && (
        <StatusBadge label={t('Review input truncated')} variant='warning' size='sm' copyable={false} />
      )}
      {result.text != null && (
        <ReviewText label={t('Review input')} text={result.text} />
      )}
      {result.raw_output != null && (
        <ReviewText label={t('Review model output')} text={result.raw_output} />
      )}
    </DetailSection>
  )
}

function ReviewText(props: { label: string; text: string }) {
  return (
    <div className='min-w-0 space-y-1'>
      <h4 className='text-muted-foreground text-xs font-medium'>{props.label}</h4>
      <pre className='bg-background/60 max-h-64 overflow-auto rounded border p-2 font-mono text-[11px] leading-relaxed whitespace-pre-wrap break-all'>
        {props.text}
      </pre>
    </div>
  )
}
