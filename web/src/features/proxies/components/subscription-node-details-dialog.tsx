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
import { useTranslation } from 'react-i18next'

import { DetailItem } from '@/components/detail-item'
import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import type { ProxyQuality } from '../hooks/use-proxy-quality'
import { exitLocation, probeText, proxyProbe } from '../lib/proxy-probe'
import {
  subscriptionNodeReason,
  testableProxyId,
  type SubscriptionNodeRow,
} from '../lib/subscription-nodes'
import { ProxyQualityCheck } from './proxy-quality-check'
import { NodeStatusTag } from './subscription-node-cells'

export function SubscriptionNodeDetailsDialog(props: {
  node: SubscriptionNodeRow
  quality: ProxyQuality
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const node = props.node
  const proxyId = testableProxyId(node)
  const reason = subscriptionNodeReason(node, node.status)
  const groups = node.group_names ?? []
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={node.name}
      contentClassName='sm:max-w-xl'
    >
      <dl className='grid gap-4 sm:grid-cols-2'>
        <DetailItem label={t('Status')}>
          <NodeStatusTag node={node} status={node.status} />
        </DetailItem>
        <DetailItem label={t('Failure reason')} className='text-destructive'>
          {reason && t(reason)}
        </DetailItem>
        <DetailItem label={t('Subscription')}>
          {node.subscription.name}
        </DetailItem>
        <DetailItem label={t('Type')}>{node.type}</DetailItem>
        <DetailItem label={t('Server')} className='font-mono break-all'>
          {node.server && `${node.server}:${node.port}`}
        </DetailItem>
        <DetailItem label={t('Chain')}>{node.chain}</DetailItem>
        <DetailItem label={t('Groups')} wide className='flex flex-wrap gap-1'>
          {groups.length > 0 &&
            groups.map((group) => (
              <Badge key={group} variant='secondary'>
                {group}
              </Badge>
            ))}
        </DetailItem>
        <DetailItem label={t('Latency')}>
          {probeText({ ...proxyProbe(node), country: '' }, locale)}
        </DetailItem>
        <DetailItem label={t('Exit IP')} className='font-mono'>
          {node.last_exit_ip}
        </DetailItem>
        <DetailItem label={t('Country')}>{exitLocation(node)}</DetailItem>
        <DetailItem label={t('Last checked')}>
          {node.last_checked_at
            ? formatTimestampToDate(node.last_checked_at)
            : ''}
        </DetailItem>
        <DetailItem label={t('Bound accounts')}>
          {node.bound_account_count
            ? formatNumber(node.bound_account_count, locale)
            : ''}
        </DetailItem>
        <DetailItem label={t('Internal port')} wide>
          {node.listener_port !== null && (
            <>
              <p className='font-mono'>{String(node.listener_port)}</p>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'The engine listens on this local port so requests can be routed through this node. It is not the server address.'
                )}
              </p>
            </>
          )}
        </DetailItem>
      </dl>
      {proxyId !== null && (
        <div className='mt-4'>
          <ProxyQualityCheck quality={props.quality} proxyId={proxyId} />
        </div>
      )}
    </Dialog>
  )
}
