import type { ColumnDef } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import type { Account } from '../types'
import { AccountUsageCell } from './account-usage-cell'

export function useAccountsColumns(props: {
  onEdit: (account: Account) => void
  onDelete: (account: Account) => void
  onTest: (account: Account) => void
}): ColumnDef<Account>[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  function platformLabel(account: Account): string {
    if (account.platform === 'anthropic') return 'Claude'
    if (account.platform === 'openai') return 'Codex'
    return account.platform
  }
  function statusLabel(account: Account): string {
    if (account.status === 'active') return t('Active')
    if (account.status === 'disabled') return t('Disabled')
    return t('Error')
  }
  return [
    {
      id: 'select',
      size: 40,
      enableHiding: false,
      header: ({ table }) => (
        <Checkbox
          checked={table.getIsAllPageRowsSelected()}
          indeterminate={table.getIsSomePageRowsSelected()}
          onCheckedChange={(checked) =>
            table.toggleAllPageRowsSelected(Boolean(checked))
          }
          aria-label={t('Select all')}
        />
      ),
      cell: ({ row }) => (
        <Checkbox
          checked={row.getIsSelected()}
          onCheckedChange={(checked) => row.toggleSelected(Boolean(checked))}
          aria-label={t('Select row')}
        />
      ),
    },
    {
      accessorKey: 'name',
      header: t('Name'),
      size: 180,
      meta: { mobileTitle: true },
      cell: ({ row }) => (
        <span className='block max-w-64 font-medium break-words'>
          {row.original.name}
        </span>
      ),
    },
    {
      accessorKey: 'platform',
      header: t('Platform'),
      size: 110,
      cell: ({ row }) => platformLabel(row.original),
    },
    { accessorKey: 'type', header: t('Type'), size: 110 },
    {
      accessorKey: 'status',
      header: t('Status'),
      size: 110,
      meta: { mobileBadge: true },
      cell: ({ row }) => (
        <StatusBadge
          label={statusLabel(row.original)}
          variant={row.original.status === 'active' ? 'success' : 'neutral'}
          copyable={false}
        />
      ),
    },
    {
      id: 'usage',
      header: t('Plan usage'),
      size: 260,
      cell: ({ row }) => <AccountUsageCell account={row.original} />,
    },
    {
      accessorKey: 'expires_at',
      header: t('Expires'),
      size: 155,
      cell: ({ row }) =>
        row.original.expires_at
          ? formatTimestampToDate(row.original.expires_at)
          : t('Never'),
    },
    {
      accessorKey: 'concurrency',
      header: t('Concurrency'),
      size: 120,
      cell: ({ row }) => formatNumber(row.original.concurrency, locale),
    },
    {
      accessorKey: 'priority',
      header: t('Priority'),
      size: 100,
      meta: { mobileHidden: true },
      cell: ({ row }) => formatNumber(row.original.priority, locale),
    },
    {
      accessorKey: 'rate_multiplier',
      header: t('Rate multiplier'),
      size: 130,
      meta: { mobileHidden: true },
      cell: ({ row }) => formatNumber(row.original.rate_multiplier, locale),
    },
    {
      id: 'actions',
      header: t('Actions'),
      size: 225,
      meta: { pinned: 'right' },
      cell: ({ row }) => (
        <div className='flex flex-wrap gap-1'>
          <Button
            size='sm'
            variant='ghost'
            onClick={() => props.onEdit(row.original)}
          >
            {t('Edit')}
          </Button>
          <Button
            size='sm'
            variant='ghost'
            onClick={() => props.onTest(row.original)}
          >
            {t('Test')}
          </Button>
          <Button
            size='sm'
            variant='ghost'
            onClick={() => props.onDelete(row.original)}
          >
            {t('Delete')}
          </Button>
        </div>
      ),
    },
  ]
}
