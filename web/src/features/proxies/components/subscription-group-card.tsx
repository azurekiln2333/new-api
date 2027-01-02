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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Check, ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { selectEgressGroupMember, type EgressGroup } from '../egress-api'
import { runInSession, useProxySession } from '../hooks/use-proxy-session'
import { proxyProbe } from '../lib/proxy-probe'
import {
  selectedMember,
  subscriptionNodeReason,
  type SubscriptionNodeStatus,
} from '../lib/subscription-nodes'
import type { ProxyNode } from '../types'
import { ProxyNodeSwitch } from './proxy-node-switch'
import { NodeStatusTag } from './subscription-node-cells'

const DIRECT = 'DIRECT'

const GROUP_KIND_KEYS: Record<string, string> = {
  select: 'Manual selection',
  'url-test': 'Automatic speed test',
  fallback: 'Failover',
  'load-balance': 'Load balancing',
}

/** A proxy group of a subscription. Imports store it as a row that can be
 * enabled; very old ones only kept its name and members. */
export interface SubscriptionGroupEntry {
  key: string
  name: string
  kind: string
  members: readonly string[]
  subscription: string
  row?: { node: ProxyNode; status: SubscriptionNodeStatus }
  /** The exit group it became. Without one its member cannot be changed. */
  exit?: EgressGroup
  /** Last measured latency of the members, by name. */
  latencies: ReadonlyMap<string, number>
}

export function SubscriptionGroupCard(props: {
  group: SubscriptionGroupEntry
  showSubscription: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [open, setOpen] = useState(false)
  const group = props.group
  const row = group.row
  const reason = row ? subscriptionNodeReason(row.node, row.status) : ''
  const channels = group.exit?.bound_channel_count ?? 0
  return (
    <article
      aria-label={group.name}
      className='bg-card min-w-0 space-y-2 rounded-lg border p-3'
    >
      <div className='flex items-center gap-2'>
        <p
          className='min-w-0 flex-1 truncate text-sm font-medium'
          title={group.name}
        >
          {group.name}
        </p>
        {row && row.status !== 'not_enabled' && (
          <NodeStatusTag node={row.node} status={row.status} />
        )}
        {row && <ProxyNodeSwitch node={row.node} />}
      </div>
      <p className='text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'>
        <Badge variant='outline'>
          {t(GROUP_KIND_KEYS[group.kind] ?? group.kind)}
        </Badge>
        {props.showSubscription && <span>{group.subscription}</span>}
        {channels > 0 && (
          <span>{t('{{count}} channels bound', { count: channels })}</span>
        )}
      </p>
      {reason && <p className='text-destructive text-xs'>{t(reason)}</p>}
      <CurrentMember group={group} locale={locale} />
      <Button
        size='sm'
        variant='ghost'
        className='-ms-2'
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
      >
        {t('{{count}} members', { count: group.members.length })}
        <ChevronDown
          className={cn('size-4 transition-transform', open && 'rotate-180')}
          aria-hidden='true'
        />
      </Button>
      {open && <GroupMembers group={group} locale={locale} />}
    </article>
  )
}

/** Who carries the traffic right now, and how fast it was. Automatic groups
 * decide inside the engine, so only their own latency is known. */
function CurrentMember(props: {
  group: SubscriptionGroupEntry
  locale?: string
}) {
  const { t } = useTranslation()
  const group = props.group
  const member = group.exit ? selectedMember(group.exit) : ''
  const latency =
    group.latencies.get(member) ??
    (group.row ? proxyProbe(group.row.node).latency : null)
  const text = [
    member === DIRECT ? t('Direct connection') : member,
    latency === null ? '' : `${formatNumber(latency, props.locale)} ms`,
  ]
    .filter(Boolean)
    .join(' · ')
  if (!text) return null
  return (
    <p className='truncate text-sm' title={text}>
      <span className='text-muted-foreground me-2 text-xs'>
        {t('Current selection')}
      </span>
      {text}
    </p>
  )
}

function GroupMembers(props: {
  group: SubscriptionGroupEntry
  locale?: string
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const group = props.group
  const exit = group.exit
  const manual = exit?.kind === 'select' ? exit : undefined
  const current = exit ? selectedMember(exit) : ''
  const select = useMutation({
    mutationFn: (input: { groupId: string; member: string }) =>
      runInSession(session, undefined, (signal) =>
        selectEgressGroupMember(
          input.groupId,
          input.member,
          input.member === DIRECT,
          signal
        )
      ),
    // The mark moves together with the reloaded state, never ahead of it.
    onSuccess: () =>
      Promise.all([
        client.invalidateQueries({ queryKey: ['egress-catalog'] }),
        client.invalidateQueries({
          queryKey: [...session.queryKey, 'subscription-nodes'],
        }),
      ]),
    meta: { errorToast: false },
  })
  const members = group.members.filter((member) => member !== DIRECT)
  const latencyText = (member: string) => {
    const latency = group.latencies.get(member)
    return latency === undefined
      ? ''
      : `${formatNumber(latency, props.locale)} ms`
  }
  if (!manual) {
    return (
      <ul className='max-h-64 space-y-1 overflow-y-auto text-sm'>
        {group.members.map((member) => (
          <li key={member} className='flex items-center gap-2 px-2 py-1'>
            <span className='min-w-0 flex-1 truncate' title={member}>
              {member === DIRECT ? t('Direct connection') : member}
            </span>
            <span className='text-muted-foreground text-xs tabular-nums'>
              {latencyText(member)}
            </span>
          </li>
        ))}
      </ul>
    )
  }
  return (
    <div className='space-y-1.5'>
      <p className='text-muted-foreground text-xs'>
        {t('Pick a member to switch to it on every instance.')}
      </p>
      {select.isError && (
        <p role='alert' className='text-destructive text-xs'>
          {getServerErrorMessage(select.error, t('Failed to switch the group'))}
        </p>
      )}
      <ul className='max-h-64 space-y-1 overflow-y-auto'>
        {[DIRECT, ...members].map((member) => {
          const active = member === current
          const switching =
            select.isPending && select.variables.member === member
          return (
            <li key={member}>
              <Button
                size='sm'
                variant={active ? 'secondary' : 'ghost'}
                className='w-full justify-start'
                aria-pressed={active}
                disabled={select.isPending}
                onClick={() => {
                  if (!active) select.mutate({ groupId: manual.id, member })
                }}
              >
                <MemberMark active={active} switching={switching} />
                <span className='min-w-0 flex-1 truncate text-start'>
                  {member === DIRECT ? t('Direct connection') : member}
                </span>
                <span className='text-muted-foreground text-xs tabular-nums'>
                  {latencyText(member)}
                </span>
              </Button>
            </li>
          )
        })}
      </ul>
    </div>
  )
}

function MemberMark(props: { active: boolean; switching: boolean }) {
  if (props.switching) return <Spinner className='size-4' aria-hidden='true' />
  return (
    <Check
      className={cn('size-4', !props.active && 'invisible')}
      aria-hidden='true'
    />
  )
}
