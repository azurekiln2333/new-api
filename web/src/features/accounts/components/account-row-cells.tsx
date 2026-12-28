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
import {
  Eye,
  EyeOff,
  FlaskConical,
  Layers,
  Pencil,
  Pin,
  PinOff,
  RefreshCw,
  Server,
  Tags,
  Trash2,
  Wrench,
} from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  BadgeListCell,
  RowIconActions,
  type RowIconAction,
} from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { useAccountRowActions } from '../hooks/use-account-row-actions'
import { rowIdentityKey } from '../lib/account-metadata'
import {
  accountRowExpiry,
  accountRowUsage,
  accountRowUsageSupported,
  awaitsFirstUsage,
} from '../lib/account-row'
import type { Account, UnifiedAccountRow } from '../types'
import { AccountIdentity } from './account-identity'
import { AccountUsageMeter } from './account-usage-meter'
import { cpaErrorMessageKey } from './cpa-source-utils'

/**
 * In the auto-layout table a cell keeps the width the colgroup gives it only
 * when its content does not take part in sizing: `w-0 min-w-full` shrinks the
 * wrapper to zero and stretches it back to the cell, so long text truncates
 * instead of pushing the column wider. Only the table columns get this; the
 * card view renders the same cells inside flex rows that must size to their
 * content.
 */
export function CellContent(props: { children: ReactNode }) {
  return (
    <div data-cell-clamped='true' className='w-0 min-w-full'>
      {props.children}
    </div>
  )
}

export function AccountRowIdentity(props: { row: UnifiedAccountRow }) {
  const { marks } = useAccountRowActions()
  return <AccountIdentity row={props.row} mark={marks.get(props.row.rowId)} />
}

/** Scheduler numbers of a local account, each named in its tooltip. */
export function AccountRowScheduling(props: { account: Account }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const account = props.account
  const values = [
    { mark: t('P'), label: t('Priority'), value: account.priority },
    { mark: t('W'), label: t('Weight'), value: account.weight ?? 0 },
    { mark: t('C'), label: t('Concurrency'), value: account.concurrency },
    { mark: '×', label: t('Rate multiplier'), value: account.rate_multiplier },
  ]
  return (
    <dl
      data-table-text='secondary'
      className='flex min-w-0 flex-wrap gap-x-2 gap-y-0 text-xs tabular-nums'
    >
      {values.map((item) => (
        <div key={item.label} title={item.label} className='flex gap-0.5'>
          <dt aria-label={item.label} className='text-muted-foreground'>
            {item.mark}
          </dt>
          <dd>{formatNumber(item.value, locale)}</dd>
        </div>
      ))}
    </dl>
  )
}

export function AccountRowUsage(props: {
  row: UnifiedAccountRow
  stacked?: boolean
}) {
  const { row } = props
  const { enabledSourceIds, refreshing, usageErrors } = useAccountRowActions()
  const key = rowIdentityKey(row)
  let snapshot = accountRowUsage(row)
  if (snapshot && !accountRowUsageSupported(row)) {
    // "Not supported" is no failure; the refresh button already says so.
    snapshot = { ...snapshot, message: undefined }
  }
  let error = usageErrors.get(key)
  if (!error && row.kind === 'cpa') {
    const code = row.credential.usage_snapshot?.error_code
    if (code) error = cpaErrorMessageKey(code)
  }
  return (
    <AccountUsageMeter
      snapshot={snapshot}
      errorMessage={error}
      waiting={awaitsFirstUsage(row, enabledSourceIds)}
      stacked={props.stacked}
      className={cn(refreshing.has(key) && 'opacity-60')}
    />
  )
}

/** Where a credential comes from: a CPA source by its name, or this gateway. */
export function AccountRowSource(props: { row: UnifiedAccountRow }) {
  const { row } = props
  const label = row.kind === 'cpa' ? row.sourceName : row.sourceLabel
  return (
    <span className='block max-w-full truncate' title={row.sourceLabel}>
      {label}
    </span>
  )
}

export function AccountRowGroupTags(props: {
  row: UnifiedAccountRow
  max: number
}) {
  const { t } = useTranslation()
  const group = props.row.group_name?.trim()
  const badges = (props.row.tags ?? []).map((tag) => (
    <Badge key={`tag:${tag}`} variant='outline' className='max-w-28'>
      <span className='truncate' title={tag}>
        {tag}
      </span>
    </Badge>
  ))
  if (group) {
    badges.unshift(
      <Badge key='group' variant='secondary' className='max-w-28'>
        <span className='truncate' title={group}>
          {group}
        </span>
      </Badge>
    )
  }
  if (badges.length === 0) return null
  return (
    <BadgeListCell
      items={badges}
      max={props.max}
      expandable
      expandLabel={t('Show all tags')}
    />
  )
}

/** The day a credential stops working; the exact time is in the tooltip. */
export function AccountRowExpiry(props: { row: UnifiedAccountRow }) {
  const expiry = accountRowExpiry(props.row)
  if (!expiry) return null
  const now = new Date()
  const time = formatTimestampToDate(expiry)
  const day = time.slice(0, 10)
  return (
    <time
      dateTime={new Date(expiry * 1000).toISOString()}
      title={time}
      className={cn(
        'tabular-nums',
        expiry * 1000 <= now.getTime() && 'text-destructive'
      )}
    >
      {day.startsWith(`${now.getFullYear()}-`) ? day.slice(5) : day}
    </time>
  )
}

export function AccountRowIconActions(props: { row: UnifiedAccountRow }) {
  const { t } = useTranslation()
  const page = useAccountRowActions()
  const { row } = props
  const refreshing = page.refreshing.has(rowIdentityKey(row))
  let refreshHint: string | undefined
  if (!accountRowUsageSupported(row)) {
    refreshHint = t('This platform does not offer a usage query')
  } else if (row.kind === 'cpa' && page.stoppedSourceIds.has(row.sourceId)) {
    refreshHint = t('Fix the connection of this CPA source first')
  }
  const actions: RowIconAction[] = [
    {
      id: 'refresh',
      label: t('Refresh usage for {{name}}', { name: row.name }),
      icon: (
        <RefreshCw
          className={cn('size-4', refreshing && 'animate-spin')}
          aria-hidden='true'
        />
      ),
      pending: refreshing,
      disabled: refreshHint !== undefined,
      disabledHint: refreshHint,
      onSelect: () => page.onRefreshUsage(row),
    },
  ]
  if (row.kind === 'cpa') {
    actions.push({
      id: 'source',
      label: t('Manage source'),
      icon: <Server className='size-4' aria-hidden='true' />,
      onSelect: () => page.onManageCpaSource(row.sourceId),
    })
  } else {
    actions.push(
      {
        id: 'edit',
        label: t('Edit'),
        icon: <Pencil className='size-4' aria-hidden='true' />,
        onSelect: () => page.onEdit(row.account),
      },
      row.cnb
        ? {
            id: 'manage',
            label: t('Manage'),
            icon: <Wrench className='size-4' aria-hidden='true' />,
            onSelect: () => page.onManageCnb(row.account),
          }
        : {
            id: 'test',
            label: t('Test'),
            icon: <FlaskConical className='size-4' aria-hidden='true' />,
            onSelect: () => page.onTest(row.account),
          }
    )
  }
  actions.push(
    {
      id: 'group',
      label: t('Change group'),
      icon: <Layers className='size-4' aria-hidden='true' />,
      onSelect: () => page.onEditGroup(row),
    },
    {
      id: 'tags',
      label: t('Edit tags'),
      icon: <Tags className='size-4' aria-hidden='true' />,
      onSelect: () => page.onEditTags(row),
    },
    {
      id: 'pin',
      label: row.pinned ? t('Unpin') : t('Pin'),
      icon: row.pinned ? (
        <PinOff className='size-4' aria-hidden='true' />
      ) : (
        <Pin className='size-4' aria-hidden='true' />
      ),
      onSelect: () => page.onTogglePin(row),
    },
    {
      id: 'visibility',
      label: row.hidden ? t('Restore') : t('Hide'),
      icon: row.hidden ? (
        <Eye className='size-4' aria-hidden='true' />
      ) : (
        <EyeOff className='size-4' aria-hidden='true' />
      ),
      onSelect: () => page.onToggleHidden(row),
    }
  )
  if (row.kind === 'native') {
    actions.push({
      id: 'delete',
      label: t('Delete'),
      icon: <Trash2 className='size-4' aria-hidden='true' />,
      destructive: true,
      onSelect: () => page.onDelete(row.account),
    })
  }
  return (
    <RowIconActions
      maxInline={2}
      menuLabel={t('More actions for {{name}}', { name: row.name })}
      menuDisabled={page.metadataPending.has(rowIdentityKey(row))}
      actions={actions}
    />
  )
}
