import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  Loader2,
  Power,
  PowerOff,
  RefreshCw,
  ServerCog,
  Trash2,
} from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { ResourceUsage } from '@/components/resource-usage'
import {
  Alert,
  AlertAction,
  AlertDescription,
  AlertTitle,
} from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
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
import { useMediaQuery } from '@/hooks/use-media-query'
import { usePollingVisibility } from '@/hooks/use-polling-visibility'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import {
  formatNumber,
  formatTimestampRelative,
  formatTimestampToDate,
} from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  deleteStaleSystemInstance,
  deleteStaleSystemInstances,
  getNodeUpdateTargets,
  getSecretBoxStatus,
  listSystemInstances,
  setEdgeInstanceDisabled,
} from '../api'
import { useNodeSync } from '../hooks/use-node-sync'
import {
  getInstanceName,
  isInstanceLocal,
  isInstanceMaster,
  isInstanceOnline,
  readShowStaleInstances,
  sortSystemInstances,
  writeShowStaleInstances,
} from '../lib/instance-order'
import {
  nodeSyncState,
  registeredSyncTopics,
  syncTopicLabel,
  type NodeSyncState,
} from '../lib/node-sync'
import type {
  NodeSync,
  SecretBoxStatusResponse,
  SystemInstance,
  SystemInstanceStatus,
} from '../types'
import {
  InstanceRotationAction,
  InstanceRotationStatus,
} from './instance-rotation-controls'
import { NodeUpdateDialog } from './node-update-dialog'

const INSTANCE_POLL_INTERVAL_MS = 30_000
const INFINITE_STALE_TIME = Number.POSITIVE_INFINITY
const SECRET_BOX_QUERY_KEY = ['system-info', 'secret-box-status'] as const
const INSTANCE_SKELETON_KEYS = [
  'system-instance-skeleton-1',
  'system-instance-skeleton-2',
  'system-instance-skeleton-3',
]

const STATUS_CLASS_NAME: Record<SystemInstanceStatus, string> = {
  online:
    'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300',
  stale: 'bg-amber-50 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300',
}

const STATUS_DOT_CLASS_NAME: Record<SystemInstanceStatus, string> = {
  online: 'bg-emerald-500',
  stale: 'bg-amber-500',
}

/** Where an instance found its public address, and what to do when it did not. */
const IP_SOURCE_TEXT: Record<string, string> = {
  env: 'Set by INSTANCE_PUBLIC_IP',
  trace: 'Detected through the trace URL',
  unavailable: 'Not detected: set INSTANCE_PUBLIC_IP or check the trace URL',
  invalid_override: 'INSTANCE_PUBLIC_IP is not a public IPv4 address',
}

const DISABLED_BADGE_CLASS =
  'bg-muted text-muted-foreground dark:bg-input/30 dark:text-muted-foreground border-transparent'

// Segmented status filter: the chosen item is raised on a muted track.

function roleLabel(instance: SystemInstance) {
  if (isInstanceMaster(instance)) return 'master'
  return 'worker'
}

function roleDescriptionKey(instance: SystemInstance) {
  if (isInstanceMaster(instance)) {
    return 'Master instances run scheduled background tasks.'
  }
  return 'Worker instances do not run master-only background tasks.'
}

function runtimeLabel(instance: SystemInstance) {
  const runtime = instance.info?.runtime
  if (!runtime?.goos && !runtime?.goarch) return '-'

  const parts: string[] = []
  if (runtime.goos || runtime.goarch) {
    parts.push([runtime.goos, runtime.goarch].filter(Boolean).join('/'))
  }
  return parts.join(' · ')
}

function getNodeName(instance: SystemInstance) {
  return getInstanceName(instance)
}

function formatBytes(bytes?: number): string {
  if (typeof bytes !== 'number' || Number.isNaN(bytes)) return '-'
  if (bytes === 0) return '0 B'
  if (bytes < 0) return `-${formatBytes(-bytes)}`

  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const index = Math.min(
    Math.floor(Math.log(bytes) / Math.log(1024)),
    units.length - 1
  )
  const value = bytes / 1024 ** index
  return `${new Intl.NumberFormat(undefined, {
    maximumFractionDigits: index === 0 ? 0 : 1,
  }).format(value)} ${units[index]}`
}

const SYNC_BADGE_CLASS_NAME: Record<NodeSyncState, string> = {
  synced: STATUS_CLASS_NAME.online,
  updating: '',
  failed: 'bg-destructive/10 text-destructive dark:bg-destructive/20',
}

type SyncCellProps = {
  instance: SystemInstance
  sync?: NodeSync
}

/** Whether a node has loaded the latest settings, channels, plugins and so on. */
function SyncCell(props: SyncCellProps) {
  const { t } = useTranslation()
  const node = props.sync?.nodes.find(
    (item) => item.node_name === props.instance.node_name
  )
  if (
    !props.sync ||
    !node ||
    props.instance.status !== 'online' ||
    !props.instance.info?.sync
  ) {
    return <span className='text-muted-foreground text-xs'>-</span>
  }
  const stateText: Record<NodeSyncState, string> = {
    synced: t('Synced'),
    updating: t('Updating'),
    failed: t('Update failed'),
  }
  const topics = registeredSyncTopics(props.sync)
  const state = nodeSyncState(node, topics)

  return (
    <TooltipProvider delay={100}>
      <Tooltip>
        <TooltipTrigger className='inline-flex shrink-0 rounded-full focus-visible:ring-2 focus-visible:outline-none'>
          <Badge
            variant='secondary'
            className={cn('gap-1.5', SYNC_BADGE_CLASS_NAME[state])}
          >
            {state === 'updating' ? (
              <Spinner aria-hidden='true' />
            ) : (
              <span
                className={cn(
                  'size-1.5 rounded-full',
                  state === 'failed'
                    ? 'bg-destructive'
                    : STATUS_DOT_CLASS_NAME.online
                )}
                aria-hidden='true'
              />
            )}
            {stateText[state]}
          </Badge>
        </TooltipTrigger>
        <TooltipContent className='max-w-80'>
          <ul className='space-y-1.5 text-xs'>
            {topics.map((topic) => {
              const entry = node.topics[topic]
              return (
                <li key={topic}>
                  <div className='flex justify-between gap-6'>
                    <span>{syncTopicLabel(topic, t)}</span>
                    <span className='font-medium'>
                      {stateText[nodeSyncState(node, [topic])]}
                    </span>
                  </div>
                  {entry?.error && (
                    <div className='break-words opacity-70'>{entry.error}</div>
                  )}
                  {Object.entries(entry?.errors ?? {}).map(([key, message]) => (
                    <div key={key} className='break-words opacity-70'>
                      {key}: {message}
                    </div>
                  ))}
                </li>
              )
            })}
          </ul>
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

type SecretBoxStatusAlertProps = {
  status?: SecretBoxStatusResponse
  error: unknown
  isPending: boolean
  onRetry: () => void
}

/**
 * Tells the root user when live nodes encrypt with a different secret-box key
 * or have not reported a key fingerprint yet.
 */
function SecretBoxStatusAlert(props: SecretBoxStatusAlertProps) {
  const { t } = useTranslation()

  if (props.error) {
    return (
      <Alert variant='destructive'>
        <AlertTriangle aria-hidden='true' />
        <AlertTitle>
          {t('We could not load the secret-box key status.')}
        </AlertTitle>
        <AlertDescription>
          {t(
            'Instance key mismatches are not checked right now. Restart instances with the current key after checking this status again.'
          )}
        </AlertDescription>
        <AlertAction>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={props.onRetry}
          >
            {t('Retry')}
          </Button>
        </AlertAction>
      </Alert>
    )
  }
  if (props.isPending || !props.status?.configured) return null

  const mismatched = props.status.mismatched_nodes
  const unreported = props.status.unreported_nodes
  if (mismatched.length === 0 && unreported.length === 0) return null

  const showList = (label: string, nodes: string[]) => (
    <div className='flex flex-wrap items-baseline gap-x-2 gap-y-0.5'>
      <span className='font-medium'>{label}</span>
      <span className='min-w-0 break-all'>{nodes.join(', ')}</span>
    </div>
  )

  return (
    <Alert variant='destructive'>
      <AlertTriangle aria-hidden='true' />
      <AlertTitle>{t('Instance secret-box keys need attention')}</AlertTitle>
      <AlertDescription className='space-y-1.5'>
        <p>
          {t(
            'Nodes encrypt account credentials with this master node\u2019s secret-box key. Restart a mismatched node with the same key or re-save its credentials.'
          )}
        </p>
        {mismatched.length > 0 &&
          showList(
            t('Key mismatch ({{count}})', { count: mismatched.length }),
            mismatched
          )}
        {unreported.length > 0 &&
          showList(
            t('Not reported ({{count}})', { count: unreported.length }),
            unreported
          )}
      </AlertDescription>
    </Alert>
  )
}

type SystemInstancesTableProps = {
  canWrite: boolean
  isRoot: boolean
  isLocalMaster: (instance: SystemInstance) => boolean
  instances: SystemInstance[]
  selfNodeName: string
  sync?: NodeSync
  deletingNodeName: string | null
  isDeletingInstance: boolean
  isTogglingInstance: boolean
  onDeleteStaleInstance: (instance: SystemInstance) => void
  onToggleDisabled: (instance: SystemInstance) => void
}

function InstanceDisableButton(props: {
  instance: SystemInstance
  isBusy: boolean
  isLocalMaster: boolean
  onToggle: (instance: SystemInstance) => void
}) {
  const { t } = useTranslation()
  const disabled = props.instance.disabled === true
  const label = disabled ? t('Restore instance') : t('Disable instance')
  const blocked = props.isLocalMaster && !disabled
  const tone = disabled
    ? 'text-emerald-600 hover:text-emerald-600 dark:text-emerald-400 dark:hover:text-emerald-400'
    : 'text-destructive hover:text-destructive'
  let icon = <PowerOff className='size-4' aria-hidden='true' />
  if (props.isBusy) {
    icon = <Loader2 className='size-4 animate-spin' aria-hidden='true' />
  } else if (disabled) {
    icon = <Power className='size-4' aria-hidden='true' />
  }
  return (
    <TooltipProvider delay={100}>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              onClick={() => props.onToggle(props.instance)}
              disabled={props.isBusy || blocked}
              aria-label={label}
              className={tone}
            >
              {icon}
            </Button>
          }
        />
        <TooltipContent>
          {blocked ? t('The local master cannot be disabled') : label}
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

function InstanceIdentity({
  instance,
  selfNodeName,
}: {
  instance: SystemInstance
  selfNodeName: string
}) {
  const { t } = useTranslation()
  const shouldConfigure =
    instance.info?.node?.should_configure_manually === true
  const master = isInstanceMaster(instance)
  const local = isInstanceLocal(instance, selfNodeName)
  return (
    <div className='flex min-w-0 items-center gap-2'>
      <span
        className={cn(
          'size-2 shrink-0 rounded-full',
          STATUS_DOT_CLASS_NAME[instance.status]
        )}
        aria-hidden='true'
      />
      <div className='min-w-0'>
        <div className='flex min-w-0 items-center gap-1.5'>
          <span className='truncate text-sm font-medium'>
            {getNodeName(instance)}
          </span>
          {instance.disabled && (
            <Badge
              variant='secondary'
              className={cn('shrink-0', DISABLED_BADGE_CLASS)}
            >
              {t('Disabled')}
            </Badge>
          )}
          {master && (
            <Badge
              variant='outline'
              className='h-5 shrink-0 px-1.5 text-[11px]'
            >
              {t('Master')}
            </Badge>
          )}
          {local && (
            <Badge
              variant='outline'
              className='h-5 shrink-0 px-1.5 text-[11px]'
            >
              {t('Local')}
            </Badge>
          )}
          {shouldConfigure && (
            <Popover>
              <PopoverTrigger
                className='inline-flex shrink-0 rounded-full focus-visible:ring-2 focus-visible:outline-none'
                aria-label={t('Configure NODE_NAME')}
              >
                <Badge
                  variant='outline'
                  className='border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300'
                >
                  <AlertTriangle className='size-3' aria-hidden='true' />
                </Badge>
              </PopoverTrigger>
              <PopoverContent align='start' className='w-80'>
                <PopoverHeader>
                  <PopoverTitle>{t('Configure NODE_NAME')}</PopoverTitle>
                  <PopoverDescription>
                    {t(
                      'This instance is using an automatic hostname. Set NODE_NAME to a stable unique value for multi-instance management.'
                    )}
                  </PopoverDescription>
                </PopoverHeader>
                <div className='space-y-2 text-xs'>
                  <div>
                    <div className='mb-1 font-medium'>{t('Example')}</div>
                    <code className='bg-muted block rounded-md px-2 py-1.5 font-mono text-[11px] break-all'>
                      NODE_NAME=new-api-master-1
                    </code>
                  </div>
                  <p className='text-muted-foreground'>
                    {t(
                      'Use a different stable value for each instance, then restart the service.'
                    )}
                  </p>
                </div>
              </PopoverContent>
            </Popover>
          )}
        </div>
        <div className='text-muted-foreground truncate font-mono text-[11px]'>
          {instance.info?.host?.hostname || '-'}
        </div>
      </div>
    </div>
  )
}

function InstanceRole({ instance }: { instance: SystemInstance }) {
  const { t } = useTranslation()
  return (
    <TooltipProvider delay={100}>
      <Tooltip>
        <TooltipTrigger
          className='inline-flex shrink-0 rounded-full focus-visible:ring-2 focus-visible:outline-none'
          aria-label={t('Node role')}
        >
          <Badge variant='outline'>{roleLabel(instance)}</Badge>
        </TooltipTrigger>
        <TooltipContent>{t(roleDescriptionKey(instance))}</TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

function InstanceUpdateCapability(props: { instance: SystemInstance }) {
  const { t } = useTranslation()
  const capable =
    props.instance.status === 'online' && props.instance.update_capable === true
  return (
    <Badge
      variant='secondary'
      className={cn(
        'gap-1.5 whitespace-nowrap',
        capable ? STATUS_CLASS_NAME.online : 'bg-muted text-muted-foreground'
      )}
    >
      <span
        className={cn(
          'size-1.5 rounded-full',
          capable ? STATUS_DOT_CLASS_NAME.online : 'bg-muted-foreground/50'
        )}
        aria-hidden='true'
      />
      {capable ? t('Manual update ready') : t('Updater not configured')}
    </Badge>
  )
}

function SystemInstancesList(props: SystemInstancesTableProps) {
  const { t, i18n } = useTranslation()

  return (
    <div className='overflow-x-auto rounded-md border'>
      <Table className='min-w-[1720px]'>
        <TableHeader>
          <TableRow className='bg-muted/40 hover:bg-muted/40'>
            <TableHead className='h-9 w-[100px] text-xs'>{t('Role')}</TableHead>
            <TableHead className='h-9 min-w-[240px] px-4 text-xs'>
              {t('Instances')}
            </TableHead>
            <TableHead className='h-9 w-[96px] text-xs'>{t('CPU')}</TableHead>
            <TableHead className='h-9 w-[96px] text-xs'>
              {t('Memory')}
            </TableHead>
            <TableHead className='h-9 w-[96px] text-xs'>
              {t('Storage')}
            </TableHead>
            <TableHead className='h-9 w-[100px] text-xs'>
              {t('Version')}
            </TableHead>
            <TableHead className='h-9 w-[110px] text-xs'>
              {t('Status')}
            </TableHead>
            <TableHead className='h-9 w-[150px] text-xs'>
              {t('Manual update')}
            </TableHead>
            <TableHead className='h-9 w-[110px] text-xs'>
              {t('Sync status')}
            </TableHead>
            <TableHead className='h-9 w-[150px] text-xs'>
              {t('Public IPv4')}
            </TableHead>
            <TableHead className='h-9 min-w-[230px] text-xs'>
              {t('DNS rotation')}
            </TableHead>
            <TableHead className='h-9 w-[100px] text-xs'>
              {t('Queue')}
            </TableHead>
            <TableHead className='h-9 w-[140px] text-xs'>
              {t('Runtime')}
            </TableHead>
            <TableHead className='h-9 w-[170px] text-xs'>
              {t('Started')}
            </TableHead>
            <TableHead className='h-9 w-[170px] text-xs'>
              {t('Last Seen')}
            </TableHead>
            <TableHead className='h-9 w-[90px] pr-4 text-right text-xs'>
              {t('Actions')}
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {props.instances.map((instance) => {
            const resources = instance.info?.resources
            const storage = resources?.storage
            const isDeletingThisInstance =
              props.isDeletingInstance &&
              props.deletingNodeName === instance.node_name
            return (
              <TableRow key={instance.node_name} className='hover:bg-muted/30'>
                <TableCell className='py-2.5 align-middle'>
                  <InstanceRole instance={instance} />
                </TableCell>
                <TableCell className='px-4 py-2.5 align-middle'>
                  <InstanceIdentity
                    instance={instance}
                    selfNodeName={props.selfNodeName}
                  />
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <ResourceUsage value={resources?.cpu?.usage_percent} />
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <ResourceUsage value={resources?.memory?.usage_percent} />
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <ResourceUsage
                    value={storage?.used_percent}
                    tooltip={
                      storage ? (
                        <div className='space-y-1 text-xs'>
                          <div className='grid grid-cols-[auto_1fr] gap-x-3 gap-y-1'>
                            <span className='text-muted-foreground'>
                              {t('Used')}
                            </span>
                            <span className='font-mono'>
                              {formatBytes(storage.used_bytes)}
                            </span>
                            <span className='text-muted-foreground'>
                              {t('Free')}
                            </span>
                            <span className='font-mono'>
                              {formatBytes(storage.free_bytes)}
                            </span>
                            <span className='text-muted-foreground'>
                              {t('Total')}
                            </span>
                            <span className='font-mono'>
                              {formatBytes(storage.total_bytes)}
                            </span>
                          </div>
                        </div>
                      ) : undefined
                    }
                  />
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <div className='truncate font-mono text-xs'>
                    {instance.info?.runtime?.version || '-'}
                  </div>
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <Badge
                    variant='secondary'
                    className={cn(
                      'gap-1.5',
                      STATUS_CLASS_NAME[instance.status]
                    )}
                  >
                    <span
                      className={cn(
                        'size-1.5 rounded-full',
                        STATUS_DOT_CLASS_NAME[instance.status]
                      )}
                      aria-hidden='true'
                    />
                    {t(instance.status)}
                  </Badge>
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <InstanceUpdateCapability instance={instance} />
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <SyncCell instance={instance} sync={props.sync} />
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <div className='font-mono text-xs'>
                    {instance.info?.host?.public_ip || '-'}
                  </div>
                  {instance.info?.host?.ip_source && (
                    <div className='text-muted-foreground text-[11px]'>
                      {t(
                        IP_SOURCE_TEXT[instance.info.host.ip_source] ??
                          instance.info.host.ip_source
                      )}
                    </div>
                  )}
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  {props.canWrite && (
                    <InstanceRotationStatus rotation={instance.rotation} />
                  )}
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <span className='text-muted-foreground text-xs'>
                    {t('Not enabled')}
                  </span>
                </TableCell>
                <TableCell className='py-2.5 align-middle'>
                  <div className='truncate font-mono text-xs'>
                    {runtimeLabel(instance)}
                  </div>
                </TableCell>
                <TableCell className='text-muted-foreground py-2.5 align-middle text-xs whitespace-nowrap'>
                  {formatTimestampToDate(instance.started_at)}
                </TableCell>
                <TableCell
                  className='text-muted-foreground py-2.5 align-middle text-xs whitespace-nowrap'
                  title={formatTimestampToDate(instance.last_seen_at)}
                >
                  {formatTimestampRelative(
                    instance.last_seen_at,
                    'seconds',
                    toIntlLocale(i18n.language)
                  )}
                </TableCell>
                <TableCell className='py-2.5 pr-4 text-right align-middle'>
                  <div className='flex items-center justify-end gap-1'>
                    {props.canWrite && (
                      <InstanceRotationAction
                        nodeName={instance.node_name}
                        rotation={instance.rotation}
                      />
                    )}
                    {props.canWrite && props.isRoot && (
                      <InstanceDisableButton
                        instance={instance}
                        isBusy={
                          props.isDeletingInstance ||
                          isDeletingThisInstance ||
                          props.isTogglingInstance
                        }
                        isLocalMaster={props.isLocalMaster(instance)}
                        onToggle={props.onToggleDisabled}
                      />
                    )}
                    {props.canWrite && instance.status === 'stale' ? (
                      <TooltipProvider delay={100}>
                        <Tooltip>
                          <TooltipTrigger
                            render={
                              <Button
                                type='button'
                                variant='ghost'
                                size='icon-sm'
                                onClick={() =>
                                  props.onDeleteStaleInstance(instance)
                                }
                                disabled={
                                  props.isDeletingInstance ||
                                  isDeletingThisInstance
                                }
                                aria-label={t('Delete stale instance')}
                                className='text-destructive hover:text-destructive'
                              />
                            }
                          >
                            {isDeletingThisInstance ? (
                              <Loader2
                                className='size-4 animate-spin'
                                aria-hidden='true'
                              />
                            ) : (
                              <Trash2 className='size-4' aria-hidden='true' />
                            )}
                          </TooltipTrigger>
                          <TooltipContent>
                            {t('Delete stale instance')}
                          </TooltipContent>
                        </Tooltip>
                      </TooltipProvider>
                    ) : (
                      !(props.canWrite && props.isRoot) && (
                        <span className='text-muted-foreground text-xs'>-</span>
                      )
                    )}
                  </div>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </div>
  )
}

function SystemInstancesMobileCards(props: SystemInstancesTableProps) {
  const { t, i18n } = useTranslation()

  return (
    <div className='space-y-3'>
      {props.instances.map((instance) => {
        const resources = instance.info?.resources
        const storage = resources?.storage
        const isDeletingThisInstance =
          props.isDeletingInstance &&
          props.deletingNodeName === instance.node_name
        return (
          <article
            key={instance.node_name}
            className='bg-background space-y-3 rounded-lg border p-3'
          >
            <div className='flex items-start justify-between gap-3'>
              <InstanceIdentity
                instance={instance}
                selfNodeName={props.selfNodeName}
              />
              <Badge
                variant='secondary'
                className={cn('shrink-0', STATUS_CLASS_NAME[instance.status])}
              >
                {t(instance.status)}
              </Badge>
            </div>
            <dl className='grid min-w-0 grid-cols-2 gap-x-3 gap-y-2 text-xs'>
              <div>
                <dt className='text-muted-foreground'>{t('Role')}</dt>
                <dd>
                  <InstanceRole instance={instance} />
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Manual update')}</dt>
                <dd>
                  <InstanceUpdateCapability instance={instance} />
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('CPU')}</dt>
                <dd>
                  <ResourceUsage value={resources?.cpu?.usage_percent} />
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Memory')}</dt>
                <dd>
                  <ResourceUsage value={resources?.memory?.usage_percent} />
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Storage')}</dt>
                <dd>
                  {storage ? (
                    <ResourceUsage
                      value={storage.used_percent}
                      tooltip={
                        <div className='space-y-1 text-xs'>
                          {t('Used')}: {formatBytes(storage.used_bytes)} ·{' '}
                          {t('Free')}: {formatBytes(storage.free_bytes)} ·{' '}
                          {t('Total')}: {formatBytes(storage.total_bytes)}
                        </div>
                      }
                    />
                  ) : (
                    '-'
                  )}
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Version')}</dt>
                <dd className='font-mono break-all'>
                  {instance.info?.runtime?.version || '-'}
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Public IPv4')}</dt>
                <dd className='font-mono break-all'>
                  {instance.info?.host?.public_ip || '-'}
                  {instance.info?.host?.ip_source && (
                    <div>
                      {t(
                        IP_SOURCE_TEXT[instance.info.host.ip_source] ??
                          instance.info.host.ip_source
                      )}
                    </div>
                  )}
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Sync status')}</dt>
                <dd>
                  <SyncCell instance={instance} sync={props.sync} />
                </dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Queue')}</dt>
                <dd>{t('Not enabled')}</dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Runtime')}</dt>
                <dd className='break-all'>{runtimeLabel(instance)}</dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Started')}</dt>
                <dd>{formatTimestampToDate(instance.started_at)}</dd>
              </div>
              <div>
                <dt className='text-muted-foreground'>{t('Last Seen')}</dt>
                <dd>
                  {formatTimestampRelative(
                    instance.last_seen_at,
                    'seconds',
                    toIntlLocale(i18n.language)
                  )}
                </dd>
              </div>
            </dl>
            <div className='border-t pt-3'>
              <div className='flex items-center justify-between gap-2'>
                <div className='min-w-0'>
                  <div className='mb-2 text-xs font-medium'>
                    {t('DNS rotation')}
                  </div>
                  {props.canWrite && (
                    <InstanceRotationStatus
                      rotation={instance.rotation}
                      compact
                    />
                  )}
                </div>
                {props.canWrite && (
                  <InstanceRotationAction
                    nodeName={instance.node_name}
                    rotation={instance.rotation}
                  />
                )}
              </div>
            </div>
            {props.canWrite && props.isRoot && (
              <InstanceDisableButton
                instance={instance}
                isBusy={props.isDeletingInstance || props.isTogglingInstance}
                isLocalMaster={props.isLocalMaster(instance)}
                onToggle={props.onToggleDisabled}
              />
            )}
            {instance.status === 'stale' && (
              <div className='flex items-center justify-end gap-1 border-t pt-3'>
                <TooltipProvider delay={100}>
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <Button
                          type='button'
                          variant='ghost'
                          size='icon-sm'
                          className='text-destructive hover:text-destructive'
                          disabled={
                            props.isDeletingInstance || isDeletingThisInstance
                          }
                          onClick={() => props.onDeleteStaleInstance(instance)}
                          aria-label={t('Delete stale instance')}
                        />
                      }
                    >
                      {isDeletingThisInstance ? (
                        <Loader2
                          className='size-4 animate-spin'
                          aria-hidden='true'
                        />
                      ) : (
                        <Trash2 className='size-4' aria-hidden='true' />
                      )}
                    </TooltipTrigger>
                    <TooltipContent>
                      {t('Delete stale instance')}
                    </TooltipContent>
                  </Tooltip>
                </TooltipProvider>
              </div>
            )}
          </article>
        )
      })}
    </div>
  )
}

export function SystemInstancesPanel() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const canRead = hasPermission(user, 'instance', 'read')
  const canWrite = hasPermission(user, 'instance', 'write')
  const mobile = useMediaQuery('(max-width: 639px)')
  const visibility = usePollingVisibility<HTMLElement>()
  const queryClient = useQueryClient()
  const [deleteTarget, setDeleteTarget] = useState<SystemInstance | null>(null)
  const [toggleTarget, setToggleTarget] = useState<SystemInstance | null>(null)
  const [togglingNodeName, setTogglingNodeName] = useState<string | null>(null)
  const [updateDialogOpen, setUpdateDialogOpen] = useState(false)
  const isRoot =
    useAuthStore((state) => state.auth.user?.role) === ROLE.SUPER_ADMIN
  const [deleteAllConfirmOpen, setDeleteAllConfirmOpen] = useState(false)
  const [deletingNodeName, setDeletingNodeName] = useState<string | null>(null)
  const [showStale, setShowStale] = useState<boolean>(() =>
    readShowStaleInstances()
  )
  const selfTargetsQuery = useQuery({
    queryKey: ['system-info', 'node-update', 'targets'],
    queryFn: getNodeUpdateTargets,
    enabled: visibility.visible && canRead,
    staleTime: INFINITE_STALE_TIME,
    retry: false,
    meta: { errorToast: false },
  })
  const selfNodeName = selfTargetsQuery.data?.data?.self ?? ''
  const instancesQuery = useQuery({
    queryKey: ['system-info', 'instances'],
    queryFn: async () => {
      const res = await listSystemInstances()
      if (!res.success || !Array.isArray(res.data)) {
        throw createServerError(res, t('We could not load instances.'))
      }
      return res.data
    },
    enabled: visibility.visible && canRead,
    refetchIntervalInBackground: false,
    staleTime: 30 * 1000,
    retry: false,
    refetchInterval: INSTANCE_POLL_INTERVAL_MS,
  })
  const syncQuery = useNodeSync(undefined, visibility.visible && canRead)
  const secretBoxQuery = useQuery({
    queryKey: SECRET_BOX_QUERY_KEY,
    queryFn: getSecretBoxStatus,
    enabled: visibility.visible && canRead,
    refetchIntervalInBackground: false,
    staleTime: INSTANCE_POLL_INTERVAL_MS,
    retry: false,
    meta: { errorToast: false, handleInternalServerError: true },
    refetchOnWindowFocus: true,
    refetchInterval: INSTANCE_POLL_INTERVAL_MS,
  })

  const instances = instancesQuery.data ?? []
  const sortedInstances = sortSystemInstances(instances)
  const staleInstances = sortedInstances.filter(
    (instance) => !isInstanceOnline(instance)
  )
  const visibleInstances = showStale
    ? sortedInstances
    : sortedInstances.filter((instance) => isInstanceOnline(instance))
  const hasStaleInstances = staleInstances.length > 0
  const filteredToEmpty = instances.length > 0 && visibleInstances.length === 0
  const changeShowStale = (next: boolean) => {
    setShowStale(next)
    writeShowStaleInstances(next)
  }
  const loading = instancesQuery.isPending
  const refreshing = instancesQuery.isFetching && !instancesQuery.isLoading

  const invalidateInstances = async () => {
    await queryClient.invalidateQueries({
      queryKey: ['system-info', 'instances'],
    })
  }

  const deleteStaleInstanceMutation = useMutation({
    mutationFn: async (nodeName: string) => {
      const res = await deleteStaleSystemInstance(nodeName)
      if (!res.success) {
        throw createServerError(res, t('Delete failed'))
      }
      return res
    },
    onMutate: (nodeName) => {
      setDeletingNodeName(nodeName)
    },
    onSuccess: async () => {
      toast.success(t('Deleted stale instance'))
      await invalidateInstances()
      setDeleteTarget(null)
    },
    onError: (error) => {
      handleServerError(error, t('Delete failed'))
      void invalidateInstances()
    },
    onSettled: () => {
      setDeletingNodeName(null)
    },
  })

  const deleteStaleInstancesMutation = useMutation({
    mutationFn: async () => {
      const res = await deleteStaleSystemInstances()
      if (!res.success) {
        throw createServerError(res, t('Delete failed'))
      }
      return res
    },
    onSuccess: async (res) => {
      toast.success(
        t('Deleted {{count}} stale instances', {
          count: res.data?.deleted_count ?? 0,
        })
      )
      await invalidateInstances()
      setDeleteAllConfirmOpen(false)
    },
    onError: (error) => {
      handleServerError(error, t('Delete failed'))
    },
  })

  const toggleDisabledMutation = useMutation({
    mutationFn: async (target: SystemInstance) => {
      const nextDisabled = !(target.disabled === true)
      const res = await setEdgeInstanceDisabled(target.node_name, nextDisabled)
      if (!res.success) {
        throw createServerError(res, t('Operation failed'))
      }
      return nextDisabled
    },
    onMutate: (target) => {
      setTogglingNodeName(target.node_name)
    },
    onSuccess: async (nextDisabled) => {
      toast.success(
        nextDisabled ? t('Instance disabled') : t('Instance restored')
      )
      await invalidateInstances()
      setToggleTarget(null)
    },
    onError: (error) => {
      handleServerError(error, t('Operation failed'))
      void invalidateInstances()
    },
    onSettled: () => {
      setTogglingNodeName(null)
    },
  })

  const isMutatingInstance =
    deletingNodeName !== null || deleteStaleInstanceMutation.isPending

  const isLocalMaster = (instance: SystemInstance) =>
    instance.info?.role?.is_master === true

  const toggleName = toggleTarget ? getNodeName(toggleTarget) : ''
  let toggleDesc = ''
  if (toggleTarget) {
    toggleDesc =
      toggleTarget.disabled === true
        ? t(
            'Restore instance "{{name}}"? Edge-node calls from this instance will be accepted again.',
            { name: toggleName }
          )
        : t(
            'Disable instance "{{name}}"? Every edge-node call from this instance will be refused immediately.',
            { name: toggleName }
          )
  }
  const requestToggleDisabled = (instance: SystemInstance) => {
    if (instance.disabled !== true && isLocalMaster(instance)) return
    setToggleTarget(instance)
  }

  const InstanceList = mobile ? SystemInstancesMobileCards : SystemInstancesList
  let instancesContent: ReactNode
  if (loading) {
    instancesContent = (
      <div className='space-y-2 p-4 sm:p-5'>
        {INSTANCE_SKELETON_KEYS.map((key) => (
          <Skeleton key={key} className='h-9 w-full rounded-md' />
        ))}
      </div>
    )
  } else if (instancesQuery.isError) {
    instancesContent = (
      <ErrorState
        title={t('We could not load instances.')}
        description={
          instancesQuery.error instanceof Error
            ? instancesQuery.error.message
            : undefined
        }
        onRetry={() => {
          void instancesQuery.refetch()
        }}
        className='min-h-[220px]'
      />
    )
  } else if (instances.length === 0) {
    instancesContent = (
      <div className='px-4 py-10 text-center sm:px-5'>
        <div className='bg-muted mx-auto mb-3 flex size-10 items-center justify-center rounded-lg'>
          <ServerCog
            className='text-muted-foreground size-5'
            aria-hidden='true'
          />
        </div>
        <p className='text-muted-foreground text-sm'>
          {t('No instances have reported yet.')}
        </p>
      </div>
    )
  } else if (filteredToEmpty) {
    instancesContent = (
      <div className='px-4 py-10 text-center sm:px-5'>
        <div className='bg-muted mx-auto mb-3 flex size-10 items-center justify-center rounded-lg'>
          <ServerCog
            className='text-muted-foreground size-5'
            aria-hidden='true'
          />
        </div>
        <p className='text-muted-foreground text-sm'>
          {t('All instances are stale.')}
        </p>
        <Button
          type='button'
          variant='outline'
          size='sm'
          className='mt-3'
          onClick={() => changeShowStale(true)}
        >
          {t('Show all instances')}
        </Button>
      </div>
    )
  } else {
    instancesContent = (
      <div className='p-4 sm:p-5'>
        <InstanceList
          canWrite={canWrite}
          isRoot={isRoot}
          isLocalMaster={isLocalMaster}
          instances={visibleInstances}
          selfNodeName={selfNodeName}
          sync={syncQuery.data}
          deletingNodeName={deletingNodeName}
          isDeletingInstance={
            isMutatingInstance || deleteStaleInstancesMutation.isPending
          }
          isTogglingInstance={togglingNodeName !== null}
          onDeleteStaleInstance={setDeleteTarget}
          onToggleDisabled={requestToggleDisabled}
        />
      </div>
    )
  }

  return (
    <>
      <SecretBoxStatusAlert
        status={secretBoxQuery.data}
        error={secretBoxQuery.isError ? secretBoxQuery.error : null}
        isPending={secretBoxQuery.isPending}
        onRetry={() => {
          void secretBoxQuery.refetch()
        }}
      />
      <section
        ref={visibility.ref}
        aria-busy={instancesQuery.isFetching}
        className='bg-card overflow-hidden rounded-lg border shadow-none'
      >
        <div className='flex flex-col gap-3 border-b px-4 py-3 sm:flex-row sm:items-center sm:justify-between sm:px-5'>
          <div className='min-w-0'>
            <div className='flex items-center gap-2'>
              <span className='bg-muted text-muted-foreground inline-flex size-7 items-center justify-center rounded-md'>
                <ServerCog className='size-4' aria-hidden='true' />
              </span>
              <div className='min-w-0'>
                <h3 className='text-sm font-semibold'>{t('Instances')}</h3>
                <p className='text-muted-foreground mt-0.5 text-xs'>
                  {t(
                    'Nodes reporting from this deployment and their latest heartbeat.'
                  )}
                </p>
              </div>
            </div>
          </div>
          <div className='flex shrink-0 flex-wrap items-center gap-2 sm:justify-end'>
            {instances.length > 0 ? (
              <Button
                type='button'
                variant='outline'
                size='sm'
                aria-pressed={showStale}
                onClick={() => changeShowStale(!showStale)}
              >
                {showStale
                  ? t('Hide stale instances')
                  : t('Show stale ({{count}})', {
                      count: formatNumber(staleInstances.length, locale),
                    })}
              </Button>
            ) : null}
            {isRoot && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => setUpdateDialogOpen(true)}
              >
                <RefreshCw
                  data-icon='inline-start'
                  className='size-3.5'
                  aria-hidden='true'
                />
                {t('Update nodes')}
              </Button>
            )}
            <span className='text-muted-foreground text-xs' aria-live='polite'>
              {t('Auto-refreshing every {{seconds}}s', {
                seconds: INSTANCE_POLL_INTERVAL_MS / 1000,
              })}
            </span>
            {hasStaleInstances && canWrite ? (
              <Button
                type='button'
                variant='destructive'
                size='sm'
                onClick={() => setDeleteAllConfirmOpen(true)}
                disabled={
                  isMutatingInstance || deleteStaleInstancesMutation.isPending
                }
              >
                {deleteStaleInstancesMutation.isPending ? (
                  <Loader2
                    data-icon='inline-start'
                    className='size-3.5 animate-spin'
                    aria-hidden='true'
                  />
                ) : (
                  <Trash2
                    data-icon='inline-start'
                    className='size-3.5'
                    aria-hidden='true'
                  />
                )}
                {t('Delete all stale')}
              </Button>
            ) : null}
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => {
                void instancesQuery.refetch()
                void syncQuery.refetch()
                void secretBoxQuery.refetch()
              }}
              disabled={instancesQuery.isFetching}
              aria-label={t('Refresh')}
            >
              <RefreshCw
                data-icon='inline-start'
                className={cn('size-3.5', refreshing && 'animate-spin')}
                aria-hidden='true'
              />
              {refreshing ? t('Refreshing...') : t('Refresh')}
            </Button>
          </div>
        </div>

        {instancesContent}
      </section>

      {canWrite && (
        <ConfirmDialog
          open={deleteAllConfirmOpen}
          onOpenChange={setDeleteAllConfirmOpen}
          title={t('Delete stale instances')}
          desc={t(
            'Delete {{count}} stale instance records? Online instances will not be deleted.',
            { count: staleInstances.length }
          )}
          destructive
          isLoading={deleteStaleInstancesMutation.isPending}
          confirmText={
            deleteStaleInstancesMutation.isPending
              ? t('Deleting...')
              : t('Delete')
          }
          handleConfirm={() => deleteStaleInstancesMutation.mutate()}
        />
      )}

      {canWrite && (
        <ConfirmDialog
          open={deleteTarget !== null}
          onOpenChange={(open) => {
            if (!open) setDeleteTarget(null)
          }}
          title={t('Delete stale instance')}
          desc={
            deleteTarget
              ? t(
                  'Delete stale instance "{{name}}"? If it has reported again, it will not be deleted.',
                  { name: getNodeName(deleteTarget) }
                )
              : ''
          }
          destructive
          isLoading={deleteStaleInstanceMutation.isPending}
          confirmText={
            deleteStaleInstanceMutation.isPending
              ? t('Deleting...')
              : t('Delete')
          }
          handleConfirm={() => {
            if (!deleteTarget) return
            deleteStaleInstanceMutation.mutate(deleteTarget.node_name)
          }}
        />
      )}
      {canWrite && (
        <ConfirmDialog
          open={toggleTarget !== null}
          onOpenChange={(open) => {
            if (!open) setToggleTarget(null)
          }}
          title={
            toggleTarget?.disabled
              ? t('Restore instance')
              : t('Disable instance')
          }
          desc={toggleDesc}
          destructive={toggleTarget ? toggleTarget.disabled !== true : false}
          isLoading={toggleDisabledMutation.isPending}
          confirmText={toggleTarget?.disabled ? t('Restore') : t('Disable')}
          handleConfirm={() => {
            if (!toggleTarget) return
            toggleDisabledMutation.mutate(toggleTarget)
          }}
        />
      )}
      {isRoot && (
        <NodeUpdateDialog
          open={updateDialogOpen}
          onOpenChange={setUpdateDialogOpen}
          onTriggered={() => {
            void invalidateInstances()
          }}
        />
      )}
    </>
  )
}
