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
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import type { RequestPluginAdminStep } from '../types'
import { getRequestReviewResults, type RequestReviewJudgment } from '../lib/request-review'

const JUDGMENT_LABELS: Record<RequestReviewJudgment, string> = {
  confirmed: 'Confirmed violation',
  review_failed: 'Suspected · review failed',
  invalid_verdict: 'Suspected · invalid verdict',
  review_passed: 'Suspected · review passed',
  unreviewed: 'Suspected · not reviewed',
}

const JUDGMENT_VARIANTS: Record<
  RequestReviewJudgment,
  'success' | 'warning' | 'danger' | 'neutral'
> = {
  confirmed: 'danger',
  review_failed: 'warning',
  invalid_verdict: 'warning',
  review_passed: 'warning',
  unreviewed: 'warning',
}

export type ReviewJudgmentFilter = RequestReviewJudgment | 'all'
export type ReleasedReviewFilter = 'all' | 'true' | 'false'

export function ReviewLogFilter(props: {
  judgment: ReviewJudgmentFilter
  released: ReleasedReviewFilter
  onJudgmentChange: (value: ReviewJudgmentFilter) => void
  onReleasedChange: (value: ReleasedReviewFilter) => void
}) {
  const { t } = useTranslation()
  return (
    <div className='flex min-w-0 flex-wrap gap-2'>
      <Select
        value={props.judgment}
        onValueChange={(value) => {
          if (
            value === 'all' ||
            value === 'confirmed' ||
            value === 'review_failed' ||
            value === 'invalid_verdict' ||
            value === 'review_passed' ||
            value === 'unreviewed'
          ) {
            props.onJudgmentChange(value)
          }
        }}
      >
        <SelectTrigger aria-label={t('Review judgment')} className='min-w-44'>
          <SelectValue>{t(props.judgment === 'all' ? 'All judgments' : JUDGMENT_LABELS[props.judgment])}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectItem value='all'>{t('All judgments')}</SelectItem>
          <SelectItem value='confirmed'>{t('Confirmed violation')}</SelectItem>
          <SelectItem value='review_failed'>{t('Suspected · review failed')}</SelectItem>
          <SelectItem value='invalid_verdict'>{t('Suspected · invalid verdict')}</SelectItem>
          <SelectItem value='review_passed'>{t('Suspected · review passed')}</SelectItem>
          <SelectItem value='unreviewed'>{t('Suspected · not reviewed')}</SelectItem>
        </SelectContent>
      </Select>
      <Select
        value={props.released}
        onValueChange={(value) => {
          if (value === 'all' || value === 'true' || value === 'false') {
            props.onReleasedChange(value)
          }
        }}
      >
        <SelectTrigger aria-label={t('Released status')} className='min-w-36'>
          <SelectValue>{t(props.released === 'all' ? 'All release states' : props.released === 'true' ? 'Released' : 'Blocked')}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          <SelectItem value='all'>{t('All release states')}</SelectItem>
          <SelectItem value='true'>{t('Released')}</SelectItem>
          <SelectItem value='false'>{t('Blocked')}</SelectItem>
        </SelectContent>
      </Select>
    </div>
  )
}

export function ReviewStatusBadges(props: {
  status: RequestReviewJudgment
  released?: boolean
}) {
  const { t } = useTranslation()
  return (
    <div className='flex min-w-0 flex-wrap items-center gap-1'>
      <StatusBadge
        label={t(JUDGMENT_LABELS[props.status])}
        variant={JUDGMENT_VARIANTS[props.status]}
        size='sm'
        copyable={false}
      />
      {props.released && props.status !== 'confirmed' && (
        <StatusBadge
          label={t('Released · suspected violation')}
          variant='warning'
          size='sm'
          copyable={false}
        />
      )}
    </div>
  )
}

export function RequestReviewBadges(props: {
  steps: RequestPluginAdminStep[]
}) {
  const { t } = useTranslation()
  return (
    <div className='flex min-w-0 flex-wrap gap-1'>
      {getRequestReviewResults(props.steps).map((result) => (
        <span
          key={`${result.model}:${result.judgment}:${result.released}`}
          className='inline-flex min-w-0 flex-wrap items-center gap-1'
        >
          <ReviewStatusBadges status={result.judgment} released={result.released} />
          {result.failure && (
            <span className='text-warning max-w-full truncate font-mono text-[11px]' title={result.failure}>
              {result.failure}
            </span>
          )}
          {result.truncated && (
            <StatusBadge label={t('Review input truncated')} variant='warning' size='sm' copyable={false} />
          )}
          {result.model && (
            <span className='text-muted-foreground max-w-full truncate font-mono text-[11px]' title={result.model}>
              {result.model}
            </span>
          )}
        </span>
      ))}
    </div>
  )
}
