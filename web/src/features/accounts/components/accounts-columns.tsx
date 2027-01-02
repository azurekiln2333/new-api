import type { ColumnDef } from '@tanstack/react-table'
import {
  Eye,
  EyeOff,
  FlaskConical,
  Pencil,
  Layers,
  Pin,
  PinOff,
  RefreshCw,
  Tags,
  Trash2,
  Wrench,
} from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTableRowActionMenu, TruncatedCell } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { cnbStatusPresentation } from '../cnb-presentation'
import { resolveAccountStatus } from '../lib/account-status'
import { summarizeAccountUsage } from '../lib/usage-summary'
import type { Account, UnifiedAccountRow } from '../types'
import { formatPlatformLabel, canonicalPlatform } from './account-platform'
import { AccountPlatformIcon } from './account-platform-icon'
import { AccountStatusPill } from './account-status'
import { AccountUsageMeter } from './account-usage-meter'
import { cpaErrorMessageKey } from './cpa-source-utils'

/**
 * Icon-only row action. Every row control is the same 32px square with an
 * accurate accessible name, so a row never mixes text buttons with icons and
 * the action cluster stays on one line at every width.
 */
function renderRowAction(props: {
  label: string
  icon: ReactNode
  pressed?: boolean
  destructive?: boolean
  disabled?: boolean
  onSelect: () => void
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type='button'
            size='icon'
            variant='ghost'
            className={cn(
              'text-muted-foreground',
              props.destructive &&
                'hover:bg-destructive/10 hover:text-destructive focus-visible:text-destructive'
            )}
            aria-label={props.label}
            aria-pressed={props.pressed}
            disabled={props.disabled}
            onClick={(event) => {
              event.stopPropagation()
              props.onSelect()
            }}
          >
            {props.icon}
          </Button>
        }
      />
      <TooltipContent>{props.label}</TooltipContent>
    </Tooltip>
  )
}

/** Title is the account identity, subtitle the platform, file and plan. */
export function accountRowTitles(row: {
  kind: 'native' | 'cpa'
  platform: string
  name: string
  type: string
  account?: { name: string; type: string; platform: string; notes: string }
  credential?: {
    name?: string
    email?: string
    account?: string
    label?: string
    plan_type?: string
    account_type?: string
  }
}): { title: string; subtitle: string } {
  const platform = formatPlatformLabel(row.platform)
  if (row.kind === 'native') {
    const account = row.account
    const title = (account?.name || row.name).trim()
    const type = (account?.type || row.type || '').toLowerCase()
    let typeLabel = type
    if (type === 'apikey') typeLabel = 'API Key'
    else if (type === 'oauth') typeLabel = 'OAuth'
    return {
      title,
      subtitle: [platform, typeLabel].filter(Boolean).join(' · '),
    }
  }
  const credential = row.credential ?? {}
  const title =
    credential.email?.trim() ||
    credential.account?.trim() ||
    credential.label?.trim() ||
    row.name
  const file = credential.name?.trim()
  const subtitle = [
    platform,
    file === title ? '' : file,
    credential.plan_type?.trim(),
  ]
    .filter(Boolean)
    .join(' · ')
  return { title: title || row.name, subtitle }
}

/** Real expiry of a CPA credential; `last_refresh` is never used as expiry. */
export function cpaExpiry(credential: {
  expires_at?: string | number
  access_token_expires_at?: string
  siwc_expires_at?: string
}): string {
  for (const value of [
    credential.expires_at,
    credential.access_token_expires_at,
    credential.siwc_expires_at,
  ]) {
    if (value === undefined || value === null || value === '') continue
    if (typeof value === 'number') {
      const seconds = value > 1e12 ? value / 1000 : value
      if (seconds > 0) return formatTimestampToDate(seconds)
      continue
    }
    const parsed = Date.parse(value)
    if (Number.isFinite(parsed)) {
      return formatTimestampToDate(parsed, 'milliseconds')
    }
  }
  return '—'
}

export function useAccountsColumns(props: {
  sourceRevisionMap: Map<number, string>
  refreshingRowIds: Set<string>
  /** CPA sources whose last usage refresh failed; their rows cannot retry. */
  stoppedSourceIds: Set<number>
  /** Per-credential refresh failure message key, keyed by `cpa:<source_id>:<auth_index>`. */
  cpaRowErrors: Map<string, string>
  onRefreshUsage: (row: UnifiedAccountRow) => void
  onEdit: (account: Account) => void
  onDelete: (account: Account) => void
  onTest: (account: Account) => void
  /** Opens the CNB organization management dialog for a CNB account row. */
  onManageCnb?: (account: Account) => void
  onManageCpaSource: (sourceId: number) => void
  onTogglePin: (row: UnifiedAccountRow) => void
  onToggleHidden: (row: UnifiedAccountRow) => void
  onEditGroup: (row: UnifiedAccountRow) => void
  onEditTags: (row: UnifiedAccountRow) => void
}): ColumnDef<UnifiedAccountRow>[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  void props.sourceRevisionMap

  return [
    // Filter-only columns: never rendered (hidden via columnVisibility), they
    // give the shared toolbar faceted filters a column to bind to.
    {
      id: 'group_name',
      header: t('Group'),
      enableHiding: false,
      accessorFn: (row) => row.group_name ?? '',
    },
    {
      id: 'pinned',
      header: t('Pinned'),
      enableHiding: false,
      accessorFn: (row) => (row.pinned ? 'true' : 'false'),
    },
    {
      id: 'visibility',
      header: t('Visibility'),
      enableHiding: false,
      accessorFn: (row) => (row.hidden ? 'hidden' : 'visible'),
    },
    {
      id: 'sort',
      header: t('Sort'),
      enableHiding: false,
    },
    // Platform and type are shown as the account icon and subtitle rather than
    // their own columns, but the toolbar filters still bind to these
    // filter-only columns.
    {
      id: 'platform',
      header: t('Platform'),
      enableHiding: false,
      accessorFn: (row) => canonicalPlatform(row.platform ?? ''),
    },
    {
      id: 'type',
      header: t('Type'),
      enableHiding: false,
      accessorFn: (row) => (row.type ?? '').toLowerCase(),
    },
    {
      id: 'select',
      size: 36,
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
      id: 'account',
      header: t('Account'),
      size: 250,
      meta: { mobileTitle: true },
      accessorFn: (row) =>
        accountRowTitles(
          row.kind === 'native'
            ? {
                kind: 'native',
                platform: row.platform,
                name: row.name,
                type: row.type,
                account: row.account,
              }
            : {
                kind: 'cpa',
                platform: row.platform,
                name: row.name,
                type: row.type,
                credential: row.credential,
              }
        ).title,
      cell: ({ row }) => {
        const original = row.original
        const { title, subtitle } = accountRowTitles(
          original.kind === 'native'
            ? {
                kind: 'native',
                platform: original.platform,
                name: original.name,
                type: original.type,
                account: original.account,
              }
            : {
                kind: 'cpa',
                platform: original.platform,
                name: original.name,
                type: original.type,
                credential: original.credential,
              }
        )
        return (
          <div className='flex min-w-0 items-start gap-2'>
            <AccountPlatformIcon platform={original.platform} />
            <div className='min-w-0 flex-1 space-y-0.5'>
              <div className='flex min-w-0 items-center gap-1'>
                {original.pinned && (
                  <Pin
                    aria-label={t('Pinned')}
                    className='text-primary size-3 shrink-0'
                  />
                )}
                <p
                  className='min-w-0 truncate text-sm font-medium'
                  title={title}
                >
                  {title}
                </p>
              </div>
              {subtitle && (
                <p
                  className='text-muted-foreground min-w-0 truncate text-xs'
                  title={subtitle}
                >
                  {subtitle}
                </p>
              )}
            </div>
          </div>
        )
      },
    },
    {
      id: 'source',
      accessorKey: 'sourceKey',
      header: t('Source'),
      size: 110,
      cell: ({ row }) => (
        <TruncatedCell className='text-muted-foreground text-xs'>
          {row.original.sourceLabel}
        </TruncatedCell>
      ),
    },
    {
      accessorKey: 'status',
      header: t('Status'),
      size: 120,
      meta: { mobileBadge: true },
      cell: ({ row }) => {
        const original = row.original
        if (original.kind === 'native' && original.cnb) {
          const presentation = cnbStatusPresentation(
            original.cnb.status,
            original.cnb.enabled,
            original.cnb.conflict === true
          )
          // CNB rows reuse the account pill styling with the CNB label and an
          // explicit absence of the account "abnormal" count.
          return (
            <AccountStatusPill
              label={t(presentation.label)}
              status={{
                code: 'active',
                label: presentation.label,
                variant: presentation.variant,
                abnormal: false,
                detail: '',
              }}
            />
          )
        }
        const account = original.kind === 'native' ? original.account : null
        const credential =
          original.kind === 'cpa' ? original.credential : undefined
        const status = resolveAccountStatus(
          original.kind === 'native'
            ? { kind: 'native', status: original.status }
            : {
                kind: 'cpa',
                status: credential?.status ?? original.status,
                disabled: credential?.disabled,
                unavailable: credential?.unavailable,
                statusMessage: credential?.status_message,
              },
          {
            errorMessage: account?.error_message,
            rateLimitResetAt: account?.rate_limit_reset_at,
            tempUnschedulableReason: account?.temp_unschedulable_reason,
            tempUnschedulableUntil: account?.temp_unschedulable_until,
            quotaPaused: (account as { quota_paused?: boolean } | null)
              ?.quota_paused,
          }
        )
        return (
          <div className='min-w-0 space-y-0.5'>
            <AccountStatusPill status={status} />
            {status.detail && (
              <Tooltip>
                <TooltipTrigger
                  render={
                    <p className='text-muted-foreground line-clamp-1 max-w-40 text-[11px] break-all'>
                      {status.detail}
                    </p>
                  }
                />
                <TooltipContent className='max-w-[320px] break-words whitespace-pre-wrap'>
                  {status.detail}
                </TooltipContent>
              </Tooltip>
            )}
          </div>
        )
      },
    },
    {
      id: 'usage',
      header: t('Plan usage'),
      size: 200,
      accessorFn: (row) =>
        summarizeAccountUsage(
          row.kind === 'native'
            ? row.account.usage_snapshot
            : (row.usage_snapshot?.usage ??
                row.credential.usage_snapshot?.usage)
        ).windows.map((window) => `${window.label}:${window.percent ?? ''}`),
      cell: ({ row }) => {
        const original = row.original
        const refreshing = props.refreshingRowIds.has(original.rowId)
        if (original.kind === 'native') {
          return (
            <AccountUsageMeter
              snapshot={original.account.usage_snapshot}
              className={refreshing ? 'opacity-60' : undefined}
            />
          )
        }
        const supported =
          original.usage_supported ?? original.credential.usage_supported
        return (
          <AccountUsageMeter
            snapshot={
              original.usage_snapshot?.usage ??
              original.credential.usage_snapshot?.usage
            }
            supported={
              typeof supported === 'boolean'
                ? supported
                : original.credential.provider === 'claude' ||
                  original.credential.provider === 'codex'
            }
            errorMessage={
              props.cpaRowErrors.get(
                `cpa:${original.sourceId}:${original.credential.auth_index}`
              ) ??
              (original.credential.usage_snapshot?.error_code
                ? cpaErrorMessageKey(
                    original.credential.usage_snapshot.error_code
                  )
                : undefined)
            }
            className={refreshing ? 'opacity-60' : undefined}
          />
        )
      },
    },
    {
      id: 'group_tags',
      header: t('Group & tags'),
      size: 140,
      accessorFn: (row) =>
        [row.group_name ?? '', ...(row.tags ?? [])].filter(Boolean).join(' '),
      cell: ({ row }) => {
        const groupName = row.original.group_name?.trim()
        const tags = row.original.tags ?? []
        if (!groupName && tags.length === 0) {
          return <span className='text-muted-foreground text-xs'>—</span>
        }
        return (
          <div className='flex min-w-0 flex-wrap items-center gap-1'>
            {groupName && (
              <Badge variant='secondary' className='max-w-32' title={groupName}>
                <span className='truncate'>{groupName}</span>
              </Badge>
            )}
            {tags.map((tag) => (
              <Badge
                key={tag}
                variant='outline'
                className='max-w-24'
                title={tag}
              >
                <span className='truncate'>{tag}</span>
              </Badge>
            ))}
          </div>
        )
      },
    },
    {
      id: 'scheduling',
      header: t('Scheduling'),
      size: 120,
      accessorFn: (row) =>
        row.kind === 'native'
          ? `${row.account.priority}/${row.account.weight ?? 0}/${row.account.concurrency}`
          : '',
      cell: ({ row }) => {
        if (row.original.kind !== 'native') {
          return <span className='text-muted-foreground text-xs'>—</span>
        }
        const account = row.original.account
        return (
          <dl className='text-muted-foreground flex min-w-0 flex-wrap gap-x-2 gap-y-0.5 text-[11px] tabular-nums'>
            <div className='flex items-center gap-0.5'>
              <dt title={t('Priority')}>{t('P')}</dt>
              <dd className='text-foreground/80'>
                {formatNumber(account.priority, locale)}
              </dd>
            </div>
            <div className='flex items-center gap-0.5'>
              <dt title={t('Weight')}>{t('W')}</dt>
              <dd className='text-foreground/80'>
                {formatNumber(account.weight ?? 0, locale)}
              </dd>
            </div>
            <div className='flex items-center gap-0.5'>
              <dt title={t('Concurrency')}>{t('C')}</dt>
              <dd className='text-foreground/80'>
                {formatNumber(account.concurrency, locale)}
              </dd>
            </div>
            <div className='flex items-center gap-0.5'>
              <dt title={t('Rate multiplier')}>×</dt>
              <dd className='text-foreground/80'>
                {formatNumber(account.rate_multiplier, locale)}
              </dd>
            </div>
          </dl>
        )
      },
    },
    {
      id: 'expires_at',
      header: t('Expires'),
      size: 100,
      accessorFn: (row) =>
        row.kind === 'native'
          ? (row.account.expires_at ?? '')
          : cpaExpiry(row.credential),
      cell: ({ row }) => {
        if (row.original.kind === 'native') {
          return (
            <span className='text-xs tabular-nums'>
              {row.original.account.expires_at
                ? formatTimestampToDate(row.original.account.expires_at)
                : t('Never')}
            </span>
          )
        }
        return (
          <span className='text-xs tabular-nums'>
            {cpaExpiry(row.original.credential)}
          </span>
        )
      },
    },
    {
      id: 'actions',
      header: t('Actions'),
      size: 118,
      enableHiding: false,
      meta: { pinned: 'right' },
      cell: ({ row }) => {
        const original = row.original
        const pinned = Boolean(original.pinned)
        const hidden = Boolean(original.hidden)
        const refreshing = props.refreshingRowIds.has(original.rowId)
        let primaryMenuItem: ReactNode
        let primaryAction: ReactNode
        if (original.kind === 'native') {
          primaryAction = renderRowAction({
            label: t('Edit'),
            icon: <Pencil className='size-4' aria-hidden='true' />,
            onSelect: () => props.onEdit(original.account),
          })
          if (original.cnb && props.onManageCnb) {
            primaryMenuItem = (
              <DropdownMenuItem
                onClick={(event) => {
                  event.stopPropagation()
                  props.onManageCnb?.(original.account)
                }}
              >
                <Wrench className='size-4' aria-hidden='true' />
                {t('Manage')}
              </DropdownMenuItem>
            )
          } else {
            primaryMenuItem = (
              <DropdownMenuItem
                onClick={(event) => {
                  event.stopPropagation()
                  props.onTest(original.account)
                }}
              >
                <FlaskConical className='size-4' aria-hidden='true' />
                {t('Test')}
              </DropdownMenuItem>
            )
          }
        } else {
          primaryAction = renderRowAction({
            label: t('Manage source'),
            icon: <Wrench className='size-4' aria-hidden='true' />,
            onSelect: () => props.onManageCpaSource(original.sourceId),
          })
          primaryMenuItem = (
            <DropdownMenuItem
              onClick={(event) => {
                event.stopPropagation()
                props.onManageCpaSource(original.sourceId)
              }}
            >
              <Wrench className='size-4' aria-hidden='true' />
              {t('Manage source')}
            </DropdownMenuItem>
          )
        }
        const menuItems = (
          <>
            {primaryMenuItem}
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onClick={(event) => {
                event.stopPropagation()
                props.onEditGroup(original)
              }}
            >
              <Layers className='size-4' aria-hidden='true' />
              {t('Change group')}
            </DropdownMenuItem>
            <DropdownMenuItem
              onClick={(event) => {
                event.stopPropagation()
                props.onEditTags(original)
              }}
            >
              <Tags className='size-4' aria-hidden='true' />
              {t('Edit tags')}
            </DropdownMenuItem>
            <DropdownMenuItem
              onClick={(event) => {
                event.stopPropagation()
                props.onTogglePin(original)
              }}
            >
              {pinned ? (
                <PinOff className='size-4' aria-hidden='true' />
              ) : (
                <Pin className='size-4' aria-hidden='true' />
              )}
              {pinned ? t('Unpin') : t('Pin')}
            </DropdownMenuItem>
            <DropdownMenuItem
              onClick={(event) => {
                event.stopPropagation()
                props.onToggleHidden(original)
              }}
            >
              {hidden ? (
                <Eye className='size-4' aria-hidden='true' />
              ) : (
                <EyeOff className='size-4' aria-hidden='true' />
              )}
              {hidden ? t('Restore') : t('Hide')}
            </DropdownMenuItem>
            {original.kind === 'native' && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  variant='destructive'
                  onClick={(event) => {
                    event.stopPropagation()
                    props.onDelete(original.account)
                  }}
                >
                  <Trash2 className='size-4' aria-hidden='true' />
                  {t('Delete')}
                </DropdownMenuItem>
              </>
            )}
          </>
        )
        return (
          <div className='flex min-w-0 items-center justify-end gap-0.5'>
            {renderRowAction({
              label: t('Refresh usage for {{name}}', {
                name: original.name,
              }),
              icon: (
                <RefreshCw
                  className={cn('size-4', refreshing && 'animate-spin')}
                  aria-hidden='true'
                />
              ),
              disabled:
                refreshing ||
                (original.kind === 'cpa' &&
                  props.stoppedSourceIds.has(original.sourceId)),
              onSelect: () => props.onRefreshUsage(original),
            })}
            {primaryAction}
            <DataTableRowActionMenu
              ariaLabel={t('More actions for {{name}}', {
                name: original.name,
              })}
            >
              {menuItems}
            </DataTableRowActionMenu>
          </div>
        )
      },
    },
  ]
}
