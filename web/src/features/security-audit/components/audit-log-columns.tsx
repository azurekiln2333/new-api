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
import type { ColumnDef } from '@tanstack/react-table'
import { FileText } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { TruncatedCell } from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { formatTimestamp } from '@/lib/format'

import { categoryLabel } from '../lib/labels'
import type { AuditRow } from '../types'

export function useAuditColumns(
  onOpenDetail: (eventId: string) => void
): ColumnDef<AuditRow>[] {
  const { t } = useTranslation()
  return useMemo(
    () => [
      {
        accessorKey: 'created_at',
        header: t('Time'),
        size: 165,
        cell: ({ row }) => (
          <span className='font-mono text-xs tabular-nums'>
            {formatTimestamp(row.original.created_at)}
          </span>
        ),
        meta: { label: t('Time'), mobileTitle: true },
      },
      {
        accessorKey: 'username',
        header: t('Actor'),
        size: 130,
        cell: ({ row }) => (
          <div className='min-w-0'>
            <TruncatedCell className='font-medium'>
              {row.original.username || '—'}
            </TruncatedCell>
            {row.original.actor_email && (
              <TruncatedCell className='text-muted-foreground text-xs'>
                {row.original.actor_email}
              </TruncatedCell>
            )}
          </div>
        ),
        meta: { label: t('Actor') },
      },
      {
        accessorKey: 'action',
        header: t('Event'),
        size: 260,
        cell: ({ row }) => (
          <div className='min-w-0 space-y-0.5'>
            <TruncatedCell className='font-mono text-xs font-medium'>
              {row.original.action || '—'}
            </TruncatedCell>
            <TruncatedCell className='text-muted-foreground text-xs'>
              {row.original.content || row.original.route || ''}
            </TruncatedCell>
          </div>
        ),
        meta: { label: t('Event') },
      },
      {
        accessorKey: 'category',
        header: t('Category'),
        size: 110,
        cell: ({ row }) => (
          <StatusBadge
            label={categoryLabel(row.original.category, t)}
            variant='neutral'
            copyable={false}
          />
        ),
        meta: { label: t('Category') },
      },
      {
        id: 'client_ip',
        accessorFn: (row) => row.client_ip || row.ip,
        header: 'IP',
        size: 130,
        cell: ({ row }) => (
          <span className='font-mono text-xs'>
            {row.original.client_ip || row.original.ip || '—'}
          </span>
        ),
        meta: { label: 'IP' },
      },
      {
        accessorKey: 'request_id',
        header: t('Request ID'),
        size: 140,
        cell: ({ row }) => (
          <TruncatedCell className='font-mono text-xs'>
            {row.original.request_id || '—'}
          </TruncatedCell>
        ),
        meta: { label: t('Request ID'), mobileHidden: true },
      },
      {
        accessorKey: 'success',
        header: t('Result'),
        size: 96,
        cell: ({ row }) => (
          <StatusBadge
            label={row.original.success ? t('Success') : t('Failed')}
            variant={row.original.success ? 'success' : 'danger'}
            copyable={false}
          />
        ),
        meta: { label: t('Result'), mobileBadge: true },
      },
      {
        id: 'details',
        header: t('Details'),
        size: 76,
        enableHiding: false,
        cell: ({ row }) => (
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  type='button'
                  variant='ghost'
                  size='icon-sm'
                  aria-label={t('Details')}
                  onClick={() => onOpenDetail(row.original.event_id)}
                >
                  <FileText className='size-4' aria-hidden='true' />
                </Button>
              }
            />
            <TooltipContent>{t('Details')}</TooltipContent>
          </Tooltip>
        ),
        meta: { label: t('Details') },
      },
    ],
    [onOpenDetail, t]
  )
}
