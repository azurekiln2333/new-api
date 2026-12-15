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
import { useQuery } from '@tanstack/react-query'
import { Ban, Eye, ShieldAlert, TriangleAlert } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { RequestContentDialog } from '@/features/usage-logs/components/dialogs/request-content-dialog'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { getInterceptions } from '../api'
import type {
  InterceptionEntry,
  InterceptionKind,
  InterceptionOutcome,
  ReviewJudgment,
} from '../types'
import { AuditEvidencePanel } from './audit-evidence-panel'
import { EmptyPanel } from './audit-primitives'

/**
 * The category filter. `all` is the absence of a filter; every other value is a
 * server-side kind, so the page and its counts stay consistent.
 */
type InterceptionFilter = 'all' | InterceptionKind

type JudgmentFilter = 'all' | ReviewJudgment

type ReleasedFilter = 'all' | 'true' | 'false'

const PAGE_SIZE = 50

const OUTCOME_BADGE: Record<
  InterceptionOutcome,
  { variant: 'danger' | 'warning' | 'neutral' | 'success'; label: string }
> = {
  passed: { variant: 'success', label: 'Passed' },
  blocked: { variant: 'danger', label: 'Blocked' },
  observed: { variant: 'warning', label: 'Observed' },
  error: { variant: 'neutral', label: 'Review failed' },
}

function kindLabel(kind: InterceptionKind, t: (key: string) => string) {
  switch (kind) {
    case 'keyword_blocked':
      return t('Blocked keyword')
    case 'keyword_observed':
      return t('Observed keyword')
    case 'review_rejected':
      return t('Rejected by review')
    case 'prehash_blocked':
      return t('Previously flagged message')
    case 'async_flagged':
      return t('Flagged after delivery')
    case 'auto_banned':
      return t('Automatic ban')
    default:
      return t('Review failed')
  }
}

/**
 * Interception log: one list over the administrator request-plugin steps that
 * the usage log already stores. It asks the server, which is the only place that
 * can see every hit: a rejection is an error row, but an observe hit is recorded
 * on a successful consume row, so filtering the log list by error type would
 * silently drop exactly the cases the operator needs to review.
 *
 * Each entry links to its request, where the existing detail view renders the
 * full step record. No request content is copied here.
 */
export function AuditInterceptionTab() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [filter, setFilter] = useState<InterceptionFilter>('all')
  const [judgment, setJudgment] = useState<JudgmentFilter>('all')
  const [released, setReleased] = useState<ReleasedFilter>('all')
  const [source, setSource] = useState('')
  const [category, setCategory] = useState('')
  const [page, setPage] = useState(1)
  const [requestId, setRequestId] = useState<string | null>(null)
  const sourceFilter = source.trim()
  const categoryFilter = category.trim()

  const query = useQuery({
    queryKey: [
      'security-audit-interception',
      filter,
      judgment,
      released,
      sourceFilter,
      categoryFilter,
      page,
    ],
    queryFn: ({ signal }) =>
      getInterceptions(
        {
          ...(filter === 'all' ? {} : { kind: filter }),
          ...(judgment === 'all' ? {} : { judgment }),
          ...(released === 'all' ? {} : { released: released === 'true' }),
          ...(sourceFilter ? { source: sourceFilter } : {}),
          ...(categoryFilter ? { category: categoryFilter } : {}),
          p: page,
          page_size: PAGE_SIZE,
        },
        signal
      ),
    retry: false,
  })

  const counts = query.data?.counts ?? {}
  const total = query.data?.total ?? 0
  // Several retries can record the same hit for one request and stage.
  const occurrences = new Map<string, number>()
  const items = (query.data?.items ?? []).map((item) => {
    const hit = JSON.stringify([
      item.request_id,
      item.created_at,
      item.kind,
      item.instance,
      item.plugin,
      item.stage,
      item.outcome,
    ])
    const occurrence = (occurrences.get(hit) ?? 0) + 1
    occurrences.set(hit, occurrence)
    return { item, key: `${hit}:${occurrence}` }
  })
  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE))

  const tabs = useMemo(
    () =>
      (
        [
          ['all', 'All cases', ShieldAlert],
          ['keyword_blocked', 'Blocked keyword', Ban],
          ['keyword_observed', 'Observed keyword', Eye],
          ['review_rejected', 'Rejected by review', Ban],
          ['prehash_blocked', 'Previously flagged message', Ban],
          ['async_flagged', 'Flagged after delivery', Eye],
          ['auto_banned', 'Automatic ban', Ban],
          ['review_error', 'Review failed', TriangleAlert],
        ] as const
      ).map(([value, label, Icon]) => ({ value, label, Icon })),
    []
  )

  return (
    <div className='space-y-3' aria-busy={query.isFetching}>
      <div className='flex min-w-0 flex-wrap items-center justify-between gap-2'>
        <Combobox
          aria-label={t('Interception category')}
          className='w-56'
          value={filter}
          onValueChange={(value: string | null) => {
            if (!value) return
            setFilter(value as InterceptionFilter)
            setPage(1)
          }}
          options={tabs.map(({ value, label }) => ({
            value,
            label: value === 'all' ? t(label) : `${kindLabel(value, t)}`,
          }))}
        />
        {query.isSuccess && (
          <p className='text-muted-foreground text-xs tabular-nums'>
            {t('{{count}} cases', { count: formatNumber(total, locale) })}
          </p>
        )}
      </div>

      <div className='flex min-w-0 flex-wrap items-center gap-2'>
        <Combobox
          aria-label={t('Review judgment')}
          className='w-56'
          value={judgment}
          onValueChange={(value: string | null) => {
            if (!value) return
            setJudgment(value as JudgmentFilter)
            setPage(1)
          }}
          options={[
            ['all', 'All judgments'],
            ['confirmed', 'Confirmed violation'],
            ['review_failed', 'Suspected · review failed'],
            ['invalid_verdict', 'Suspected · invalid verdict'],
            ['review_passed', 'Suspected · review passed'],
            ['unreviewed', 'Suspected · not reviewed'],
          ].map(([value, label]) => ({ value, label: t(label) }))}
        />
        <Combobox
          aria-label={t('Released status')}
          className='w-44'
          value={released}
          onValueChange={(value: string | null) => {
            if (!value) return
            setReleased(value as ReleasedFilter)
            setPage(1)
          }}
          options={[
            ['all', 'All release states'],
            ['true', 'Released'],
            ['false', 'Blocked'],
          ].map(([value, label]) => ({ value, label: t(label) }))}
        />
        <Input
          aria-label={t('Rule instance or plugin')}
          autoComplete='off'
          className='h-8 w-56 text-sm'
          placeholder={t('Rule instance or plugin')}
          value={source}
          onChange={(event) => {
            setSource(event.target.value)
            setPage(1)
          }}
        />
        <Input
          aria-label={t('Matched category')}
          autoComplete='off'
          className='h-8 w-48 text-sm'
          placeholder={t('Matched category')}
          value={category}
          onChange={(event) => {
            setCategory(event.target.value)
            setPage(1)
          }}
        />
      </div>

      <p className='text-muted-foreground text-xs'>
        {t(
          'Blocked requests were rejected by a request processing rule. Observed cases matched a rule that was configured to let them through.'
        )}
      </p>

      {query.isPending && (
        <Skeleton
          role='status'
          aria-label={t('Loading...')}
          className='h-72 w-full rounded-xl'
        />
      )}
      {query.isError && (
        <ErrorState
          title={t('Failed to load interception records')}
          onRetry={() => void query.refetch()}
        />
      )}
      {query.isSuccess && items.length === 0 && (
        <EmptyPanel message={t('No interception records in this period')} />
      )}
      {query.isSuccess && items.length > 0 && (
        <ul className='bg-card divide-y rounded-xl border'>
          {items.map(({ item, key }) => (
            <InterceptionRow
              key={key}
              item={item}
              onOpenRequest={setRequestId}
            />
          ))}
        </ul>
      )}

      {query.isSuccess && query.data.truncated ? (
        <p className='text-muted-foreground text-xs'>
          {t(
            'The scan stopped at its limit, so the counts cover the newest records only.'
          )}
        </p>
      ) : null}

      {query.isSuccess && pageCount > 1 ? (
        <nav
          aria-label={t('Page')}
          className='flex min-w-0 items-center justify-between gap-2 text-sm'
        >
          <span className='text-muted-foreground tabular-nums'>
            {page} / {pageCount}
          </span>
          <div className='flex items-center gap-2'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={page <= 1}
              onClick={() => setPage((previous) => Math.max(1, previous - 1))}
            >
              {t('Previous')}
            </Button>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={page >= pageCount}
              onClick={() =>
                setPage((previous) => Math.min(pageCount, previous + 1))
              }
            >
              {t('Next')}
            </Button>
          </div>
        </nav>
      ) : null}

      {query.isSuccess && total > 0 && items.length > 0 ? (
        <p className='text-muted-foreground text-xs tabular-nums'>
          {t('{{count}} usage logs were scanned', {
            count: formatNumber(query.data?.scanned_logs ?? 0, locale),
          })}
        </p>
      ) : null}

      {query.isSuccess && Object.keys(counts).length > 0 ? (
        <ul className='flex min-w-0 flex-wrap gap-1.5'>
          {tabs.map(({ value }) => {
            if (value === 'all') return null
            const count = counts[value]
            if (!count) return null
            return (
              <li key={value}>
                <StatusBadge
                  label={`${kindLabel(value, t)} · ${formatNumber(count, locale)}`}
                  variant='neutral'
                  copyable={false}
                />
              </li>
            )
          })}
        </ul>
      ) : null}
      <RequestContentDialog
        requestId={requestId ?? undefined}
        extraContent={requestId ? <AuditEvidencePanel requestId={requestId} /> : undefined}
        open={requestId !== null}
        onOpenChange={(open) => {
          if (!open) setRequestId(null)
        }}
      />
    </div>
  )
}

function InterceptionRow(props: {
  item: InterceptionEntry
  onOpenRequest: (requestId: string) => void
}) {
  const { t } = useTranslation()
  const item = props.item
  const badge = OUTCOME_BADGE[item.outcome]
  return (
    <li className='min-w-0 p-3'>
      <div className='flex min-w-0 flex-wrap items-center gap-2'>
        {item.judgment && (
          <StatusBadge
            label={t(
              item.judgment === 'confirmed'
                ? 'Confirmed violation'
                : item.judgment === 'review_failed'
                  ? 'Suspected · review failed'
                  : item.judgment === 'invalid_verdict'
                    ? 'Suspected · invalid verdict'
                    : item.judgment === 'review_passed'
                      ? 'Suspected · review passed'
                      : 'Suspected · not reviewed'
            )}
            variant={item.judgment === 'confirmed' ? 'danger' : 'warning'}
            copyable={false}
          />
        )}
        {item.released && item.judgment !== 'confirmed' && (
          <StatusBadge
            label={t('Released · suspected violation')}
            variant='warning'
            copyable={false}
          />
        )}
        <StatusBadge
          label={t(badge.label)}
          variant={badge.variant}
          copyable={false}
        />
        <span className='text-muted-foreground text-xs'>
          {kindLabel(item.kind, t)}
        </span>
        <span className='min-w-0 truncate font-mono text-xs'>
          {item.model_name || t('Unknown model')}
        </span>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {formatTimestamp(item.created_at)}
        </span>
        {item.request_id && (
          <span className='text-muted-foreground inline-flex min-w-0 items-center gap-1 font-mono text-xs'>
            <Button
              type='button'
              variant='link'
              size='sm'
              aria-label={`${t('Original Request')}: ${item.request_id}`}
              aria-haspopup='dialog'
              className='h-auto min-w-0 p-0 font-mono text-xs'
              onClick={() => props.onOpenRequest(item.request_id)}
            >
              {item.request_id}
            </Button>
            <CopyButton
              value={item.request_id}
              variant='ghost'
              size='sm'
              tooltip={t('Copy request ID')}
              aria-label={t('Copy request ID')}
            />
          </span>
        )}
      </div>
      <dl className='text-muted-foreground mt-1.5 grid gap-1 text-xs sm:grid-cols-2'>
        <div className='flex min-w-0 gap-1'>
          <dt className='shrink-0'>{t('Instance')}:</dt>
          <dd className='min-w-0 truncate font-mono'>
            {item.name ? `${item.name} (${item.instance})` : item.instance}
          </dd>
        </div>
        <div className='flex min-w-0 gap-1'>
          <dt className='shrink-0'>{t('Plugin')}:</dt>
          <dd className='min-w-0 truncate font-mono'>{item.plugin}</dd>
        </div>
        <div className='flex min-w-0 gap-1'>
          <dt className='shrink-0'>{t('Stage')}:</dt>
          <dd className='min-w-0 truncate'>{item.stage}</dd>
        </div>
        {item.username ? (
          <div className='flex min-w-0 gap-1'>
            <dt className='shrink-0'>{t('User')}:</dt>
            <dd className='min-w-0 truncate'>{item.username}</dd>
          </div>
        ) : null}
      </dl>
      {item.categories?.length ? (
        <p className='mt-1 flex min-w-0 flex-wrap items-center gap-1 text-xs'>
          <span className='text-muted-foreground'>
            {t('Matched category')}:
          </span>
          {item.categories.map((category) => (
            <StatusBadge
              key={category}
              label={category}
              variant='neutral'
              copyable={false}
            />
          ))}
          {item.match_count > 0 ? (
            <span className='text-muted-foreground tabular-nums'>
              {t('{{count}} matches', { count: item.match_count })}
            </span>
          ) : null}
        </p>
      ) : null}
      {item.review_failure ? (
        <p className='text-warning mt-1 font-mono text-xs break-words'>
          {t('Review failure')}: {item.review_failure}
        </p>
      ) : item.error_class ? (
        <p className='text-muted-foreground mt-1 font-mono text-xs break-words'>
          {t('Error')}: {item.error_class}
        </p>
      ) : null}
      {item.review_truncated && (
        <p className='text-warning mt-1 text-xs'>{t('Review input truncated')}</p>
      )}
    </li>
  )
}
