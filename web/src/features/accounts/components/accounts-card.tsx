import { flexRender, type Row } from '@tanstack/react-table'
import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { ProviderBadge } from '@/components/provider-badge'
import { StatusBadge } from '@/components/status-badge'
import { cn } from '@/lib/utils'

import type { UnifiedAccountRow } from '../types'
import { formatPlatformLabel, platformIconKey } from './account-platform'

const labelClass = 'text-muted-foreground text-[11px] font-medium select-none'

/**
 * Bespoke account card for the card view. Reuses the existing cell renderers
 * via `flexRender`, so metadata actions, usage refresh, status and per-kind
 * actions stay identical to the table. The platform uses the shared
 * `ProviderBadge` logo instead of plain text.
 */
export function AccountsCard(props: {
  row: Row<UnifiedAccountRow>
  isSelected: boolean
  interactive?: boolean
  rowProps?: ComponentProps<'div'>
}) {
  const { t } = useTranslation()
  const { row } = props
  const original = row.original
  const renderCell = (id: string) => {
    const cell = row
      .getAllCells()
      .find((candidate) => candidate.column.id === id)
    if (!cell || !cell.column.columnDef.cell) return null
    return flexRender(cell.column.columnDef.cell, cell.getContext())
  }

  return (
    <div
      {...props.rowProps}
      role={props.rowProps?.role ?? (props.interactive ? 'button' : undefined)}
      data-state={props.isSelected ? 'selected' : undefined}
      data-account-card={original.rowId}
      tabIndex={props.interactive ? 0 : undefined}
      className={cn(
        'focus-visible:ring-ring flex min-w-0 flex-col gap-2 focus-visible:ring-2 focus-visible:outline-none',
        props.rowProps?.className
      )}
    >
      <div className='flex min-w-0 items-start justify-between gap-2'>
        <div className='flex min-w-0 flex-1 items-start gap-1.5'>
          <span className='shrink-0 pt-0.5'>{renderCell('select')}</span>
          <div className='min-w-0 flex-1 overflow-hidden'>
            <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
              <ProviderBadge
                iconKey={platformIconKey(original.platform)}
                iconSize={18}
                label={formatPlatformLabel(original.platform)}
                copyable={false}
                className='min-w-0'
              />
              {original.hidden && (
                <StatusBadge
                  label={t('Hidden')}
                  variant='warning'
                  size='sm'
                  copyable={false}
                />
              )}
              {original.pinned && (
                <StatusBadge
                  label={t('Pinned')}
                  variant='info'
                  size='sm'
                  copyable={false}
                />
              )}
            </div>
            <div className='min-w-0 text-sm'>{renderCell('name')}</div>
            <div className='min-w-0 text-xs'>{renderCell('source')}</div>
          </div>
        </div>
        <div className='flex min-w-0 shrink-0 items-center gap-1'>
          {renderCell('status')}
        </div>
      </div>

      <div className='flex min-w-0 flex-wrap gap-x-6 gap-y-2'>
        <div className='flex min-w-0 flex-1 basis-[8rem] flex-col gap-1'>
          <span className={labelClass}>{t('Plan usage')}</span>
          <div className='min-w-0'>{renderCell('usage')}</div>
        </div>
        <dl className='flex min-w-0 flex-1 basis-[8rem] flex-col gap-1.5'>
          <div className='flex min-w-0 flex-wrap items-baseline justify-between gap-x-1.5 gap-y-0.5'>
            <dt className={labelClass}>{t('Group')}</dt>
            <dd className='min-w-0 text-sm break-words'>
              {original.group_name || '-'}
            </dd>
          </div>
          <div className='flex min-w-0 flex-wrap items-baseline justify-between gap-x-1.5 gap-y-0.5'>
            <dt className={labelClass}>{t('Type')}</dt>
            <dd className='min-w-0 text-sm break-words'>
              {original.type || '-'}
            </dd>
          </div>
          <div className='flex min-w-0 flex-wrap items-baseline justify-between gap-x-1.5 gap-y-0.5'>
            <dt className={labelClass}>{t('Expires')}</dt>
            <dd className='min-w-0 text-sm break-words'>
              {renderCell('expires_at')}
            </dd>
          </div>
          <div className='flex min-w-0 flex-wrap items-baseline justify-between gap-x-1.5 gap-y-0.5'>
            <dt className={labelClass}>{t('Concurrency')}</dt>
            <dd className='min-w-0 text-sm break-words'>
              {renderCell('concurrency')}
            </dd>
          </div>
        </dl>
      </div>

      {original.tags && original.tags.length > 0 && (
        <div className='flex min-w-0 flex-wrap gap-1'>
          {original.tags.map((tag) => (
            <StatusBadge
              key={tag}
              label={tag}
              variant='neutral'
              size='sm'
              copyable={false}
            />
          ))}
        </div>
      )}

      <div className='flex min-w-0 flex-wrap items-center justify-end gap-1'>
        {renderCell('actions')}
      </div>
    </div>
  )
}
