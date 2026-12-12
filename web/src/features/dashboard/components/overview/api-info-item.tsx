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
import { ArrowDown01Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { Zap, Gauge } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { ResourceUsage } from '@/components/resource-usage'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  getLatencyColorClass,
  openExternalSpeedTest,
} from '@/features/dashboard/lib/api-info'
import type {
  ApiInfoItem,
  InstanceResourceSummary,
  InstanceResourceUsage,
  PingStatus,
} from '@/features/dashboard/types'
import { getBgColorClass } from '@/lib/colors'
import { cn } from '@/lib/utils'

interface ApiInfoItemProps {
  entries: {
    key: string
    item: ApiInfoItem
    status: PingStatus
  }[]
  onTest: (url: string) => void
  /** Approved summary with independent heartbeat freshness and resource state. */
  instance?: InstanceResourceSummary
  /** Opens the filtered node detail for the selected API entry. */
  onOpenDetail: (key: string) => void
}

export function ApiInfoItemComponent(props: ApiInfoItemProps) {
  const { t } = useTranslation()
  // Each instance starts compact. Only an explicit user toggle expands routes.
  const [open, setOpen] = useState(false)
  const first = props.entries[0]
  if (!first) return null
  const name = props.instance
    ? props.instance.name || first.item.route
    : t('Other')

  return (
    <Card
      role='article'
      aria-label={name}
      size='sm'
      className={cn(
        'min-w-0',
        props.instance?.stale &&
          (props.instance.observed_at ?? 0) > 0 &&
          'border border-destructive/40'
      )}
    >
      <CardHeader className='gap-3'>
        <div className='flex items-start justify-between gap-2'>
          <CardTitle className='min-w-0 break-words'>{name}</CardTitle>
          <ApiInstanceStatus instance={props.instance} />
        </div>
        {props.instance && (
          <ResourceMeters resources={props.instance.resources} />
        )}
      </CardHeader>
      <CardContent>
        <TooltipProvider delay={100}>
          <Collapsible open={open} onOpenChange={setOpen}>
            <CollapsibleTrigger
              render={
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  className='mb-1 w-full justify-between px-1'
                  aria-label={`${t('Routes')}: ${t(open ? 'Collapse' : 'Expand')}`}
                />
              }
            >
              <span>
                {t('Routes')} ({props.entries.length})
              </span>
              <HugeiconsIcon
                icon={ArrowDown01Icon}
                aria-hidden='true'
                data-icon='inline-end'
                className={cn('transition-transform', open && 'rotate-180')}
              />
            </CollapsibleTrigger>
            <CollapsibleContent>
              <div className='flex min-w-0 flex-col gap-1'>
                {props.entries.map((entry) => (
                  <div
                    key={entry.key}
                    role='group'
                    aria-label={entry.item.route}
                    className='flex min-h-8 min-w-0 items-center gap-1'
                  >
                    <span
                      className={cn(
                        'size-2 shrink-0 rounded-full',
                        getBgColorClass(entry.item.color)
                      )}
                      aria-hidden='true'
                    />
                    <Button
                      type='button'
                      variant='ghost'
                      size='sm'
                      className='min-w-0 flex-1 justify-start px-1 font-mono'
                      title={t('View details')}
                      aria-label={entry.item.route}
                      aria-haspopup='dialog'
                      onClick={() => props.onOpenDetail(entry.key)}
                    >
                      <span className='truncate'>{entry.item.route}</span>
                    </Button>
                    <ApiAddressControls
                      item={entry.item}
                      status={entry.status}
                      onTest={props.onTest}
                    />
                  </div>
                ))}
              </div>
            </CollapsibleContent>
          </Collapsible>
        </TooltipProvider>
      </CardContent>
    </Card>
  )
}

function ApiAddressControls(props: {
  item: ApiInfoItem
  status: PingStatus
  onTest: (url: string) => void
}) {
  const { t } = useTranslation()
  const item = props.item
  const status = props.status
  let failureLabel = t('Unable to measure')
  if (status.reason === 'mixed-content') {
    failureLabel = t('Unable to measure (insecure target)')
  } else if (status.reason === 'timeout') {
    failureLabel = t('Timed out')
  }

  return (
    <div className='flex shrink-0 items-center gap-0.5'>
      {status.testing && (
        <StatusBadge
          label={t('Testing...')}
          variant='warning'
          className='max-w-20 animate-pulse text-xs'
          copyable={false}
        />
      )}
      {status.latency !== null && !status.testing && (
        <StatusBadge
          variant='success'
          label={`${status.latency}${t('ms')}`}
          className={cn(
            'max-w-20 font-mono text-xs font-medium',
            getLatencyColorClass(status.latency)
          )}
          copyable={false}
        />
      )}
      {status.error && (
        <StatusBadge
          label={failureLabel}
          variant='neutral'
          className='max-w-20 text-xs'
          copyable={false}
        />
      )}
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              onClick={() => props.onTest(item.url)}
              disabled={status.testing}
              title={t('Test Latency')}
              aria-label={t('Test Latency')}
            />
          }
        >
          <Zap
            className={cn('size-3.5', status.testing && 'animate-pulse')}
            aria-hidden='true'
          />
        </TooltipTrigger>
        <TooltipContent>{t('Test Latency')}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              onClick={() => openExternalSpeedTest(item.url)}
              title={t('External Speed Test')}
              aria-label={t('External Speed Test')}
            />
          }
        >
          <Gauge className='size-3.5' aria-hidden='true' />
        </TooltipTrigger>
        <TooltipContent>{t('External Speed Test')}</TooltipContent>
      </Tooltip>
      <CopyButton
        value={item.url}
        variant='ghost'
        size='sm'
        className='size-7 p-0'
        iconClassName='size-3.5'
        tooltip={t('Copy URL')}
        aria-label={t('Copy URL')}
      />
    </div>
  )
}

/** The card and detail share server-computed freshness, never metric availability. */
export function ApiInstanceStatus(props: {
  instance?: InstanceResourceSummary
}) {
  const { t } = useTranslation()
  const instance = props.instance
  let stateLabel = t('Unknown')
  let stateVariant: 'success' | 'danger' | 'neutral' = 'neutral'
  if (instance?.observed_at != null && instance.observed_at > 0) {
    if (instance.stale) {
      stateLabel = t('Offline')
      stateVariant = 'danger'
    } else {
      stateLabel = t('Online')
      stateVariant = 'success'
    }
  }

  let monitoringLabel: string | undefined
  if (instance?.disabled || instance?.status === 'disabled') {
    monitoringLabel = t('Monitoring disabled')
  } else if (instance?.status === 'unknown') {
    monitoringLabel = t('Monitoring unknown')
  }

  return (
    <div className='flex min-w-0 flex-wrap items-center gap-1'>
      <StatusBadge
        variant={stateVariant}
        label={stateLabel}
        showDot
        copyable={false}
      />
      {monitoringLabel && (
        <StatusBadge
          label={monitoringLabel}
          variant='neutral'
          copyable={false}
        />
      )}
    </div>
  )
}

/** One compact CPU/memory/storage row; missing values stay explicitly unknown. */
function ResourceMeters(props: { resources: InstanceResourceUsage | null }) {
  const { t } = useTranslation()

  return (
    <div className='grid min-w-0 grid-cols-3 gap-2'>
      {[
        { label: t('CPU'), value: props.resources?.cpu_percent },
        { label: t('Memory'), value: props.resources?.memory_percent },
        { label: t('Storage'), value: props.resources?.storage_percent },
      ].map((resource) => (
        <div
          key={resource.label}
          role='group'
          aria-label={resource.label}
          className='flex min-w-0 flex-col gap-1'
        >
          <span className='text-muted-foreground text-xs'>
            {resource.label}
          </span>
          <ResourceUsage value={resource.value} unknownLabel={t('Unknown')} />
        </div>
      ))}
    </div>
  )
}
