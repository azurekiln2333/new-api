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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Boxes,
  Copy,
  DollarSign,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  Gauge,
  Key,
  Loader2,
  Pencil,
  PlugZap,
  Power,
  PowerOff,
  RefreshCw,
  Trash2,
  Wallet,
  type LucideIcon,
} from 'lucide-react'
import { Fragment, useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableRowActionMenu } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getChannelDefaultBaseURLs } from '../api'
import { CHANNEL_STATUS, CHANNEL_TYPE_OLLAMA } from '../constants'
import {
  useChannelBalanceQueryable,
  useChannelModelFetchable,
} from '../hooks/use-task-plugin-option'
import {
  channelsQueryKeys,
  handleDeleteChannel,
  handleTestChannel,
  handleToggleChannelStatus,
  handleToggleChannelHidden,
  isChannelEnabled,
  isMultiKeyChannel,
  parseChannelSettings,
  resolveChannelAddressUrl,
  supportsChannelUpstreamPool,
} from '../lib'
import type { Channel } from '../types'
import type { ChannelRowActionsLayout } from './channel-row-actions-context'
import { useChannels } from './channels-provider'

type ChannelAction = {
  id: string
  label: string
  menuLabel?: string
  icon: LucideIcon
  onAction: () => void | Promise<void>
  primary?: boolean
  menu?: boolean
  hidden?: boolean
  disabled?: boolean
  disabledHint?: string
  pending?: boolean
  destructive?: boolean
  buttonClassName?: string
  separatorBefore?: boolean
  keepMenuOpen?: boolean
}

/** One action list and handler set for table rows, cards, and drawer shortcuts. */
export function ChannelActions(props: {
  channel: Channel
  presentation: ChannelRowActionsLayout | 'details'
  children?: ReactNode
}) {
  const { t } = useTranslation()
  const channel = props.channel
  const details = props.presentation === 'details'
  const card = props.presentation === 'card'
  const modelFetchable = useChannelModelFetchable(channel)
  const balanceQueryable = useChannelBalanceQueryable(channel)
  const { setOpen, setCurrentRow, upstream } = useChannels()
  const queryClient = useQueryClient()
  const currentUser = useAuthStore((state) => state.auth.user)
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false)
  const [isTesting, setIsTesting] = useState(false)
  const [isTogglingStatus, setIsTogglingStatus] = useState(false)
  const [isTogglingHidden, setIsTogglingHidden] = useState(false)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  const isEnabled = isChannelEnabled(channel)
  const isMultiKey = isMultiKeyChannel(channel)
  const noHealthProbes =
    parseChannelSettings(channel.setting).no_health_probes === true
  const poolSupported = supportsChannelUpstreamPool(channel.type)
  const configuredAddress = resolveChannelAddressUrl(channel)
  const { data: defaultBaseURLs } = useQuery({
    queryKey: channelsQueryKeys.defaultBaseURLs(),
    queryFn: () => getChannelDefaultBaseURLs().catch(() => null),
    enabled: props.presentation !== 'table' && !configuredAddress,
    staleTime: Infinity,
    retry: false,
    meta: { errorToast: false },
  })
  const addressUrl = resolveChannelAddressUrl(
    channel,
    defaultBaseURLs?.[channel.type]
  )
  const canEditSensitive = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
  )
  const canOperate = hasPermission(
    currentUser,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.OPERATE
  )
  const canWrite = hasPermission(currentUser, 'channel', 'write')
  const canDelete = hasPermission(currentUser, 'channel', 'delete')
  const canManageKeys =
    canOperate && (isMultiKey || poolSupported || canEditSensitive)

  const actions: ChannelAction[] = [
    {
      id: 'edit',
      label: t('Edit'),
      icon: Pencil,
      primary: !card,
      menu: card,
      hidden: !canWrite,
      onAction: () => {
        setCurrentRow(channel)
        setOpen('update-channel')
      },
    },
    {
      id: 'quick-test',
      label: t('Test Connection'),
      icon: Gauge,
      primary: true,
      hidden: noHealthProbes || !canOperate,
      disabled: isTesting,
      pending: isTesting,
      onAction: async () => {
        setIsTesting(true)
        try {
          await handleTestChannel(
            channel.id,
            { channelName: channel.name },
            () => {
              void queryClient.invalidateQueries({
                queryKey: channelsQueryKeys.lists(),
              })
            }
          )
        } finally {
          setIsTesting(false)
        }
      },
    },
    {
      id: 'test-models',
      label: t('Test Channel Connection'),
      menuLabel: t('Test Connection'),
      icon: PlugZap,
      primary: card,
      menu: true,
      hidden: noHealthProbes || !canOperate,
      onAction: () => {
        setCurrentRow(channel)
        setOpen('test-channel')
      },
    },
    {
      id: 'address',
      label: t('Open Channel Address'),
      icon: ExternalLink,
      primary: true,
      hidden: !addressUrl,
      onAction: () => {
        if (addressUrl) {
          window.open(addressUrl, '_blank', 'noopener,noreferrer')
        }
      },
    },
    {
      id: 'status',
      label: isEnabled ? t('Disable') : t('Enable'),
      icon: isEnabled ? PowerOff : Power,
      primary: true,
      hidden: !canOperate,
      disabled: isTogglingStatus,
      pending: isTogglingStatus,
      buttonClassName: isEnabled
        ? 'text-destructive hover:text-destructive'
        : 'text-success hover:text-success',
      onAction: async () => {
        setIsTogglingStatus(true)
        try {
          await handleToggleChannelStatus(
            channel.id,
            channel.status,
            queryClient,
            () => {
              if (details && mounted.current) {
                setCurrentRow({
                  ...channel,
                  status: isEnabled
                    ? CHANNEL_STATUS.MANUAL_DISABLED
                    : CHANNEL_STATUS.ENABLED,
                })
              }
            }
          )
        } finally {
          setIsTogglingStatus(false)
        }
      },
    },
    {
      id: 'hidden',
      label: channel.hidden ? t('Unhide') : t('Hide'),
      icon: channel.hidden ? Eye : EyeOff,
      primary: true,
      menu: true,
      disabled: isTogglingHidden || !canOperate,
      pending: isTogglingHidden,
      onAction: async () => {
        if (!canOperate) return
        setIsTogglingHidden(true)
        try {
          await handleToggleChannelHidden(
            channel.id,
            channel.hidden === true,
            queryClient,
            () => {
              if (details && mounted.current) {
                setCurrentRow({ ...channel, hidden: !channel.hidden })
              }
            }
          )
        } finally {
          setIsTogglingHidden(false)
        }
      },
    },
    {
      id: 'balance',
      label: t('Query Balance'),
      icon: DollarSign,
      menu: true,
      hidden: !balanceQueryable || !canOperate,
      onAction: () => {
        setCurrentRow(channel)
        setOpen('balance-query')
      },
    },
    {
      id: 'local-budget',
      label: t('Local Budget'),
      hidden: !canOperate,
      icon: Wallet,
      menu: true,
      onAction: () => {
        setCurrentRow(channel)
        setOpen('channel-quota')
      },
    },
    {
      id: 'fetch-models',
      label: t('Fetch Models'),
      hidden: !canWrite,
      icon: Download,
      menu: true,
      onAction: () => {
        setCurrentRow(channel)
        setOpen('fetch-models')
      },
    },
    {
      id: 'upstream-updates',
      label: t('Upstream Updates'),
      icon: RefreshCw,
      menu: true,
      hidden: !modelFetchable || !canOperate,
      onAction: () => upstream.detectChannelUpdates(channel),
    },
    {
      id: 'ollama-models',
      label: t('Manage Ollama Models'),
      icon: Boxes,
      menu: true,
      hidden: channel.type !== CHANNEL_TYPE_OLLAMA || !canWrite,
      onAction: () => {
        setCurrentRow(channel)
        setOpen('ollama-models')
      },
    },
    {
      id: 'copy',
      label: t('Copy Channel'),
      icon: Copy,
      menu: true,
      separatorBefore: true,
      disabled: !canEditSensitive,
      disabledHint: !canEditSensitive
        ? t('No permission to perform this action')
        : undefined,
      onAction: () => {
        if (!canEditSensitive) return
        setCurrentRow(channel)
        setOpen('copy-channel')
      },
    },
    {
      id: 'keys',
      label: t('Manage Keys'),
      icon: Key,
      menu: true,
      hidden: !canManageKeys,
      onAction: () => {
        if (!canManageKeys) return
        setCurrentRow(channel)
        setOpen('multi-key-manage')
      },
    },
    {
      id: 'delete',
      label: t('Delete'),
      icon: Trash2,
      menu: true,
      separatorBefore: true,
      keepMenuOpen: true,
      destructive: true,
      disabled: !canDelete,
      hidden: !canDelete,
      onAction: () => {
        if (canDelete) setDeleteConfirmOpen(true)
      },
    },
  ]
  const visibleActions = actions.filter((action) => !action.hidden)

  return (
    <div
      role={details ? 'group' : undefined}
      aria-label={details ? t('Actions') : undefined}
      className={
        details
          ? 'flex min-w-0 flex-wrap items-center gap-1'
          : '-ml-1.5 flex items-center gap-1'
      }
    >
      {visibleActions
        .filter((action) => details || action.primary)
        .map((action) => {
          const Icon = action.pending ? Loader2 : action.icon
          return (
            <Tooltip key={action.id}>
              <TooltipTrigger
                render={
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    aria-label={action.label}
                    disabled={action.disabled}
                    className={cn(
                      action.buttonClassName,
                      action.destructive &&
                        'text-destructive hover:text-destructive'
                    )}
                    onClick={(event) => {
                      event.stopPropagation()
                      if (!action.disabled) void action.onAction()
                    }}
                  />
                }
              >
                <Icon
                  className={cn('size-4', action.pending && 'animate-spin')}
                  aria-hidden='true'
                />
              </TooltipTrigger>
              <TooltipContent>
                {action.label}
                {action.disabledHint ? ` · ${action.disabledHint}` : null}
              </TooltipContent>
            </Tooltip>
          )
        })}
      {!details && (
        <DataTableRowActionMenu ariaLabel={t('Open menu')}>
          <DropdownMenuGroup>
            {visibleActions
              .filter((action) => action.menu)
              .map((action) => {
                const Icon = action.icon
                return (
                  <Fragment key={action.id}>
                    {action.separatorBefore && <DropdownMenuSeparator />}
                    <DropdownMenuItem
                      disabled={action.disabled}
                      className={
                        action.destructive
                          ? 'text-destructive focus:text-destructive'
                          : undefined
                      }
                      onSelect={(event) => {
                        event.stopPropagation()
                        if (action.keepMenuOpen) event.preventDefault()
                        if (!action.disabled) void action.onAction()
                      }}
                    >
                      {action.menuLabel ?? action.label}
                      <DropdownMenuShortcut>
                        <Icon className='size-4' aria-hidden='true' />
                      </DropdownMenuShortcut>
                    </DropdownMenuItem>
                    {action.disabledHint && (
                      <DropdownMenuItem
                        disabled
                        className='text-xs normal-case'
                      >
                        {action.disabledHint}
                      </DropdownMenuItem>
                    )}
                  </Fragment>
                )
              })}
          </DropdownMenuGroup>
        </DataTableRowActionMenu>
      )}
      {props.children}
      <ConfirmDialog
        open={deleteConfirmOpen}
        onOpenChange={setDeleteConfirmOpen}
        title={t('Delete Channel')}
        desc={t(
          'Are you sure you want to delete channel "{{name}}"? This action cannot be undone.',
          { name: channel.name }
        )}
        confirmText={t('Delete')}
        destructive
        handleConfirm={() => {
          if (!canDelete) return
          void handleDeleteChannel(channel.id, queryClient, () => {
            if (details && mounted.current) setOpen(null)
          })
          setDeleteConfirmOpen(false)
        }}
      />
    </div>
  )
}
