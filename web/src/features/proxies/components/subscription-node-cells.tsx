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
import { Gauge, Info, ShieldCheck } from 'lucide-react'
import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { RowIconActions } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampRelative } from '@/lib/format'

import { useNodeRowActions } from '../hooks/use-node-row-actions'
import { probeText, proxyProbe } from '../lib/proxy-probe'
import {
  NODE_STATUS_KEYS,
  subscriptionNodeReason,
  testableProxyId,
  type SubscriptionNodeRow,
  type SubscriptionNodeStatus,
} from '../lib/subscription-nodes'
import type { ProxyNode } from '../types'
import { ProxyNodeSwitch } from './proxy-node-switch'
import { StatusNote, StatusTag, type StatusTone } from './status-tag'

const STATUS_TONES: Record<SubscriptionNodeStatus, StatusTone> = {
  available: 'good',
  test_failed: 'bad',
  waiting: 'warn',
  failed: 'bad',
  engine_off: 'warn',
  not_enabled: 'idle',
  unsupported: 'idle',
}

const MAX_GROUP_BADGES = 2

/** Status of a node or a group. With several instances an available one tells
 * on how many of them it works. */
export function NodeStatusTag(props: {
  node: ProxyNode
  status: SubscriptionNodeStatus
}) {
  const { t } = useTranslation()
  const { engine_applied: applied = 0, engine_total: total = 0 } = props.node
  return (
    <StatusTag tone={STATUS_TONES[props.status]}>
      {props.status === 'available' && total > 1
        ? t('Available on {{applied}}/{{total}} instances', { applied, total })
        : t(NODE_STATUS_KEYS[props.status])}
    </StatusTag>
  )
}

export function NodeNameCell(props: { node: SubscriptionNodeRow }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { onDetails } = useNodeRowActions()
  const node = props.node
  return (
    <div className='flex min-h-9 w-0 min-w-full flex-col items-start justify-center'>
      <Button
        variant='link'
        className='text-foreground block h-auto max-w-full truncate p-0 text-start text-sm font-medium'
        aria-label={t('Details {{name}}', { name: node.name })}
        title={node.name}
        onClick={() => onDetails(node)}
      >
        {node.name}
      </Button>
      <span className='text-muted-foreground max-w-full truncate text-xs sm:hidden'>
        {[node.type, probeText(proxyProbe(node), locale)]
          .filter(Boolean)
          .join(' · ')}
      </span>
      {node.chain && (
        <span
          data-table-text='secondary'
          className='text-muted-foreground max-w-full truncate text-xs'
          title={node.chain}
        >
          {node.chain}
        </span>
      )}
    </div>
  )
}

/** Status word, then why it is so and what to do about it. */
export function NodeStatusCell(props: { node: SubscriptionNodeRow }) {
  const { t } = useTranslation()
  const { tests, switches, onOpenEngine } = useNodeRowActions()
  const node = props.node
  const proxyId = node.proxy_id ?? 0
  const running = tests.running.has(proxyId)
  const reason = subscriptionNodeReason(node, node.status)
  const testError = tests.errors[proxyId]
  const retry = {
    label: t('Retry'),
    name: t('Retry {{name}}', { name: node.name }),
    onClick: () => void tests.test(proxyId),
  }
  let note: ComponentProps<typeof StatusNote> | null = null
  if (switches.errors[node.id]) {
    note = { text: switches.errors[node.id] }
  } else if (testError?.unavailable) {
    note = {
      text: node.status === 'engine_off' ? '' : t('Engine is not running'),
      action: { label: t('Enable the engine'), onClick: onOpenEngine },
    }
  } else if (testError) {
    note = { text: testError.message, action: retry }
  } else if (reason) {
    note = {
      text: t(reason),
      action: node.status === 'test_failed' ? retry : undefined,
    }
  }
  return (
    <div className='flex min-h-9 flex-col items-end justify-center sm:w-0 sm:min-w-full sm:items-start'>
      <NodeStatusTag node={node} status={node.status} />
      {note && !running && <StatusNote {...note} />}
    </div>
  )
}

export function NodeLatencyCell(props: { node: SubscriptionNodeRow }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { tests } = useNodeRowActions()
  const node = props.node
  if (node.proxy_id && tests.running.has(node.proxy_id)) {
    return (
      <span data-table-text='secondary' className='text-muted-foreground'>
        {t('Testing...')}
      </span>
    )
  }
  const text = probeText(proxyProbe(node), locale)
  if (!text) return null
  return (
    <span
      className='tabular-nums'
      title={t('Last checked: {{time}}', {
        time: formatTimestampRelative(
          node.last_checked_at ?? 0,
          'seconds',
          locale
        ),
      })}
    >
      {text}
    </span>
  )
}

export function NodeGroupsCell(props: { groups: readonly string[] }) {
  const hidden = props.groups.length - MAX_GROUP_BADGES
  return (
    <span className='flex items-center gap-1'>
      {props.groups.slice(0, MAX_GROUP_BADGES).map((group) => (
        <Badge key={group} variant='secondary' className='max-w-28'>
          <span className='truncate' title={group}>
            {group}
          </span>
        </Badge>
      ))}
      {hidden > 0 && (
        <Badge variant='outline' title={props.groups.join(', ')}>
          +{hidden}
        </Badge>
      )}
    </span>
  )
}

export function NodeActionsCell(props: { node: SubscriptionNodeRow }) {
  const { t } = useTranslation()
  const { tests, quality, onDetails } = useNodeRowActions()
  const node = props.node
  const name = node.name
  const proxyId = testableProxyId(node)
  const running = proxyId !== null && tests.running.has(proxyId)
  const checking = proxyId !== null && quality.checks[proxyId]?.running === true
  const blockedHint =
    proxyId === null ? t(NODE_STATUS_KEYS[node.status]) : undefined
  return (
    <span className='flex items-center justify-end gap-2'>
      <ProxyNodeSwitch node={node} />
      <RowIconActions
        className='ml-0'
        maxInline={1}
        menuLabel={t('Actions for {{name}}', { name })}
        actions={[
          {
            id: 'test',
            label: t('Test {{name}}', { name }),
            icon: running ? (
              <Spinner aria-hidden='true' />
            ) : (
              <Gauge className='size-4' aria-hidden='true' />
            ),
            pending: running,
            disabled: proxyId === null,
            disabledHint: blockedHint,
            onSelect: () => {
              if (proxyId !== null) void tests.test(proxyId)
            },
          },
          {
            id: 'quality',
            label: t('Check quality {{name}}', { name }),
            icon: <ShieldCheck className='size-4' aria-hidden='true' />,
            disabled: proxyId === null || checking,
            disabledHint: blockedHint,
            // The result has many parts, so it is shown in the details.
            onSelect: () => {
              if (proxyId !== null) void quality.check(proxyId)
              onDetails(node)
            },
          },
          {
            id: 'details',
            label: t('Details {{name}}', { name }),
            icon: <Info className='size-4' aria-hidden='true' />,
            onSelect: () => onDetails(node),
          },
        ]}
      />
    </span>
  )
}
