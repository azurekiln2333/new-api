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
import { RefreshCw, Server, Waypoints } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { ProviderBadge } from '@/components/provider-badge'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { useChannelUsageDetail } from '../../hooks/use-channel-usage'
import {
  getChannelStatusBadge,
  getChannelTypeIcon,
  getChannelTypeLabel,
  parseModelsList,
} from '../../lib/channel-utils'
import type { Channel } from '../../types'
import { ChannelActions } from '../channel-actions'
import { ChannelConcurrencyRefreshButton } from '../channel-concurrency-refresh-button'
import { ChannelGroupWarning } from '../channel-group-warning'
import { useChannels } from '../channels-provider'
import { ChannelCheckinPanel } from './channel-checkin-panel'
import { ChannelConcurrencySummary } from './channel-concurrency-summary'
import { ChannelFingerprintSection } from './channel-fingerprint-section'
import { ChannelGroupModels } from './channel-group-models'
import { ChannelKeyConcurrencyList } from './channel-key-concurrency-list'
import { ChannelModelAvailability } from './channel-model-availability'
import { ChannelUsageSummary } from './channel-usage-summary'

export interface ChannelDetailsDrawerProps {
  channel: Channel | null
  open: boolean
  onOpenChange: (open: boolean) => void
}

/**
 * Channel identity under the title. It stays outside `SheetDescription`
 * because that slot renders a `<p>`, which cannot host the badges.
 */
function ChannelIdentity(props: { channel: Channel }) {
  const { t } = useTranslation()
  const statusBadge = getChannelStatusBadge(props.channel.status)

  return (
    <div className='flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1'>
      <span className='font-mono text-xs tabular-nums'>
        #{props.channel.id}
      </span>
      <ProviderBadge
        iconKey={`${getChannelTypeIcon(props.channel.type)}.Color`}
        iconSize={14}
        label={t(getChannelTypeLabel(props.channel.type))}
        colorText={false}
        copyable={false}
        showDot={false}
      />
      <StatusBadge
        label={t(statusBadge.label)}
        variant={statusBadge.variant}
        size='sm'
        copyable={false}
        showDot={false}
      />
    </div>
  )
}

/**
 * Check-in slot in the details drawer. A configured site type renders the
 * live panel; an empty one only deserves a hint when the channel points at a
 * self-hosted upstream (custom base URL), because an official endpoint has
 * nothing to check into.
 */
function ChannelCheckinSlot(props: { channel: Channel; open: boolean }) {
  const { t } = useTranslation()
  const siteType = props.channel.site_type
  if (siteType === 'sub2api' || siteType === 'newapi') {
    return <ChannelCheckinPanel channel={props.channel} open={props.open} />
  }
  if (!props.channel.base_url?.trim()) return null
  return (
    <section
      aria-label={t('Channel check-in')}
      className='min-w-0 space-y-3 rounded-lg border p-3'
    >
      <h3 className='text-sm font-medium'>{t('Channel check-in')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Check-in is off while Site type is None. Edit the channel and set Site type to Sub2API or New API to enable it.'
        )}
      </p>
    </section>
  )
}

export function ChannelDetailsDrawer(props: ChannelDetailsDrawerProps) {
  const { t } = useTranslation()
  const { sensitiveVisible, setCurrentRow } = useChannels()
  // A closed drawer must not fetch, so the channel id only reaches the hook
  // while the details are actually visible.
  const channelId = props.open ? (props.channel?.id ?? null) : null
  const usageQuery = useChannelUsageDetail(channelId)

  let body: React.ReactNode = null
  if (channelId !== null) {
    if (usageQuery.isPending) {
      body = <LoadingState message={t('Loading...')} />
    } else if (usageQuery.isError) {
      body = (
        <ErrorState
          icon={Waypoints}
          title={t('Failed to load channel usage')}
          description={getServerErrorMessage(usageQuery.error)}
          onRetry={() => void usageQuery.refetch()}
        />
      )
    } else if (usageQuery.data) {
      body = (
        <ChannelUsageSummary
          usage={usageQuery.data}
          usedQuota={props.channel?.used_quota ?? 0}
        />
      )
    }
  }

  const refreshButton = (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type='button'
            variant='outline'
            size='icon-sm'
            aria-label={t('Refresh')}
            disabled={channelId === null || usageQuery.isFetching}
            onClick={() => void usageQuery.refetch()}
          />
        }
      >
        <RefreshCw
          className={cn('size-3.5', usageQuery.isFetching && 'animate-spin')}
          aria-hidden='true'
        />
      </TooltipTrigger>
      <TooltipContent>{t('Refresh')}</TooltipContent>
    </Tooltip>
  )

  return (
    <Sheet open={props.open} onOpenChange={props.onOpenChange}>
      <SheetContent
        side='right'
        className={sideDrawerContentClassName('sm:max-w-2xl lg:max-w-3xl')}
      >
        <SheetHeader
          className={sideDrawerHeaderClassName('shrink-0 pr-12 sm:pr-14')}
        >
          <div className='flex min-w-0 items-start gap-3'>
            <IconBadge tone='info' size='title'>
              <Server className='size-4' aria-hidden='true' />
            </IconBadge>
            <div className='min-w-0 flex-1 space-y-1'>
              <SheetTitle className='truncate'>
                {props.channel?.name ?? t('Channel details')}
              </SheetTitle>
              <SheetDescription className='sr-only'>
                {t('Channel details')}
              </SheetDescription>
              {props.channel ? (
                <ChannelIdentity channel={props.channel} />
              ) : null}
            </div>
          </div>
          <div className='min-w-0 pt-3'>
            {props.open && props.channel ? (
              <ChannelActions
                key={props.channel.id}
                channel={props.channel}
                presentation='details'
              >
                {refreshButton}
              </ChannelActions>
            ) : (
              refreshButton
            )}
          </div>
        </SheetHeader>

        <div className='min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-4 sm:px-6 sm:py-5'>
          {props.channel ? (
            <div className='space-y-6'>
              <div className='flex flex-wrap justify-end'>
                <ChannelConcurrencyRefreshButton />
              </div>
              <ChannelConcurrencySummary channelId={props.channel.id} />
              {props.open ? (
                <ChannelKeyConcurrencyList channelId={props.channel.id} />
              ) : null}
              <div className='space-y-3'>
                <ChannelGroupWarning
                  group={props.channel.group}
                  sensitiveVisible={sensitiveVisible}
                />
                <ChannelGroupModels channel={props.channel} />
              </div>
              {props.open ? (
                <ChannelModelAvailability
                  key={props.channel.id}
                  channel={props.channel}
                />
              ) : null}
              {props.open ? (
                <>
                  <ChannelFingerprintSection
                    key={`fingerprint-${props.channel.id}`}
                    channelId={props.channel.id}
                    models={parseModelsList(props.channel.models ?? '')}
                    onMappingApplied={(saved) => {
                      if (!props.channel) return
                      setCurrentRow({
                        ...props.channel,
                        models: saved.models.join(','),
                        model_mapping: JSON.stringify(saved.model_mapping),
                      })
                    }}
                  />
                  <ChannelCheckinSlot
                    channel={props.channel}
                    open={props.open}
                  />
                </>
              ) : null}
              {body}
            </div>
          ) : (
            body
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}
