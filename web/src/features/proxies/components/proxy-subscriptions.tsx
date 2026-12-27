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

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { getServerErrorMessage } from '@/lib/server-error-message'

import type { SubscriptionWork } from '../hooks/use-node-row-actions'
import {
  useMihomoSettings,
  useProxyCluster,
  useProxySubscriptions,
} from '../hooks/use-proxy-data'
import type { ProxySubscription } from '../types'
import { ProxyClusterEngineRow } from './proxy-cluster-engine-row'
import { SubscriptionNodes } from './subscription-nodes'

/** The "Subscription nodes" tab: the engine the nodes run on, then the nodes
 * and groups of the imported subscriptions. */
export function ProxySubscriptions(props: {
  work: SubscriptionWork
  /** Opens the import. With a subscription it replaces the content of it. */
  onImport: (subscription?: ProxySubscription) => void
  onOpenEngine: () => void
}) {
  const { t } = useTranslation()
  const subscriptions = useProxySubscriptions()
  const settings = useMihomoSettings()
  const cluster = useProxyCluster()
  const engineConfigured = Boolean(settings.data?.controller_url.trim())
  const externalEngine =
    engineConfigured && cluster.data?.local_enabled === false
  let content = (
    <SubscriptionNodes
      subscriptions={subscriptions.data}
      work={props.work}
      engineConfigured={engineConfigured}
      externalEngine={externalEngine}
      onImport={props.onImport}
      onOpenEngine={props.onOpenEngine}
    />
  )
  if (subscriptions.isLoadingError) {
    content = (
      <ErrorState
        title={t('Failed to load subscriptions')}
        description={getServerErrorMessage(subscriptions.error)}
        onRetry={() => void subscriptions.refetch()}
      />
    )
  } else if (subscriptions.data?.length === 0) {
    content = (
      <EmptyState
        title={t('No node subscriptions found')}
        action={
          <Button size='sm' onClick={() => props.onImport()}>
            {t('Import node subscription')}
          </Button>
        }
      />
    )
  }
  return (
    <div className='flex min-h-full flex-col gap-3 sm:h-full'>
      <ProxyClusterEngineRow
        externalEngine={externalEngine}
        onOpen={props.onOpenEngine}
      />
      {settings.isLoadingError && (
        <div
          role='alert'
          className='text-destructive flex flex-wrap items-center gap-2 text-sm'
        >
          {[
            t('Failed to load engine settings'),
            getServerErrorMessage(settings.error),
          ].join(' · ')}
          <Button
            size='sm'
            variant='outline'
            onClick={() => void settings.refetch()}
          >
            {t('Retry')}
          </Button>
        </div>
      )}
      {content}
    </div>
  )
}
