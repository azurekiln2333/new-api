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

import type { RequestPluginAdminStep, RequestReviewStatus, ReviewFilterValue } from '../types'
import { getRequestReviewResults } from '../lib/request-review'

const STATUS_LABELS: Record<RequestReviewStatus, string> = {
  passed: 'Passed',
  flagged: 'Flagged',
  failed: 'Review failed',
}

const STATUS_VARIANTS: Record<RequestReviewStatus, 'success' | 'danger' | 'neutral'> = {
  passed: 'success',
  flagged: 'danger',
  failed: 'neutral',
}

export function ReviewLogFilter(props: {
  value: ReviewFilterValue
  onValueChange: (value: ReviewFilterValue) => void
}) {
  const { t } = useTranslation()
  return (
    <Select
      value={props.value}
      onValueChange={(value) => {
        if (value === 'all' || value === 'reviewed' || value === 'flagged') {
          props.onValueChange(value)
        }
      }}
    >
      <SelectTrigger aria-label={t('Review status')}>
        <SelectValue>{t(props.value === 'all' ? 'All review statuses' : props.value === 'reviewed' ? 'Model reviewed' : 'Review flagged')}</SelectValue>
      </SelectTrigger>
      <SelectContent>
        <SelectItem value='all'>{t('All review statuses')}</SelectItem>
        <SelectItem value='reviewed'>{t('Model reviewed')}</SelectItem>
        <SelectItem value='flagged'>{t('Review flagged')}</SelectItem>
      </SelectContent>
    </Select>
  )
}

export function ReviewStatusBadges(props: {
  status: RequestReviewStatus
}) {
  const { t } = useTranslation()
  return (
    <div className='flex min-w-0 flex-wrap items-center gap-1'>
      <StatusBadge
        label={t('Model reviewed')}
        variant='info'
        size='sm'
        copyable={false}
      />
      <StatusBadge
        label={t(STATUS_LABELS[props.status])}
        variant={STATUS_VARIANTS[props.status]}
        size='sm'
        copyable={false}
      />
    </div>
  )
}

export function RequestReviewBadges(props: {
  steps: RequestPluginAdminStep[]
}) {
  return (
    <div className='flex min-w-0 flex-wrap gap-1'>
      {getRequestReviewResults(props.steps).map((result) => (
        <span key={`${result.model}:${result.status}`} className='inline-flex min-w-0 flex-wrap items-center gap-1'>
          <ReviewStatusBadges status={result.status} />
          <span className='text-muted-foreground max-w-full truncate font-mono text-[11px]' title={result.model}>
            {result.model}
          </span>
        </span>
      ))}
    </div>
  )
}
