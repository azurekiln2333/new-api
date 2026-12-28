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
import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestampRelative } from '@/lib/format'

import type { SubscriptionRefresh } from '../hooks/use-subscription-refresh'
import type { ProxySubscription } from '../types'

const ALL = 'all'

/** Which subscriptions the lists below cover, how old they are, and their
 * update from the same link. A file has to be picked again. */
export function SubscriptionBar(props: {
  subscriptions: readonly ProxySubscription[]
  /** Null covers all of them. */
  selected: ProxySubscription | null
  onSelect: (id: number | null) => void
  refresh: SubscriptionRefresh
  onImportAgain: (subscription: ProxySubscription) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const subscriptions = props.subscriptions
  const refresh = props.refresh
  const single = subscriptions.length === 1 ? subscriptions[0] : props.selected
  const shown = single ? [single] : subscriptions
  const linked = shown.filter((subscription) => subscription.source === 'url')
  const oldest = Math.min(...shown.map((item) => item.last_fetched_at))
  const options = [
    { value: ALL, label: t('All subscriptions') },
    ...subscriptions.map((item) => ({
      value: String(item.id),
      label: item.name,
    })),
  ]
  const update = () => {
    if (single?.source === 'file') props.onImportAgain(single)
    else void refresh.run(linked)
  }
  return (
    <div className='space-y-1.5'>
      <div className='flex flex-wrap items-center gap-2 text-sm'>
        <span className='text-muted-foreground'>{t('Subscription')}</span>
        {subscriptions.length === 1 ? (
          <span
            className='max-w-60 truncate font-medium'
            title={subscriptions[0].name}
          >
            {subscriptions[0].name}
          </span>
        ) : (
          <Select
            value={props.selected ? String(props.selected.id) : ALL}
            items={options}
            onValueChange={(value) =>
              props.onSelect(value === ALL ? null : Number(value))
            }
          >
            <SelectTrigger
              aria-label={t('Subscription')}
              className='bg-background max-w-60 min-w-40'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              {options.map((option) => (
                <SelectItem key={option.value} value={option.value}>
                  {option.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
        {single && (
          <Badge variant='outline'>
            {t(single.source === 'url' ? 'URL' : 'File')}
          </Badge>
        )}
        <span className='text-muted-foreground text-xs'>
          {t('{{count}} nodes', {
            count: shown.reduce((sum, item) => sum + item.node_count, 0),
          })}
          {oldest > 0 &&
            ` · ${t('Updated {{time}}', {
              time: formatTimestampRelative(oldest, 'seconds', locale),
            })}`}
        </span>
        <Button
          size='sm'
          variant='outline'
          disabled={refresh.running || (!single && linked.length === 0)}
          title={
            !single && linked.length === 0
              ? t('Choose one subscription to update it from a file')
              : undefined
          }
          onClick={update}
        >
          {refresh.running ? (
            <Spinner aria-hidden='true' />
          ) : (
            <RefreshCw className='size-4' aria-hidden='true' />
          )}
          {t(refresh.running ? 'Updating...' : 'Update')}
        </Button>
      </div>
      {shown.map((subscription) => (
        <RefreshResult
          key={subscription.id}
          subscription={subscription}
          named={!single}
          refresh={refresh}
          onImportAgain={() => props.onImportAgain(subscription)}
        />
      ))}
    </div>
  )
}

function RefreshResult(props: {
  subscription: ProxySubscription
  /** Several results need the name of the subscription they belong to. */
  named: boolean
  refresh: SubscriptionRefresh
  onImportAgain: () => void
}) {
  const { t } = useTranslation()
  const subscription = props.subscription
  const refresh = props.refresh
  const result = refresh.results[subscription.id]
  if (!result) return null
  const prefix = props.named ? `${subscription.name}: ` : ''
  if (!result.error) {
    return (
      <p role='status' className='text-muted-foreground text-xs'>
        {prefix}
        {t('{{created}} nodes added, {{updated}} nodes updated', {
          created: result.created,
          updated: result.updated,
        })}
      </p>
    )
  }
  return (
    <p
      role='alert'
      className='flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'
    >
      <span className='text-destructive'>
        {prefix}
        {result.error}
      </span>
      <Button
        size='sm'
        variant='link'
        className='h-auto p-0 text-xs'
        disabled={refresh.running}
        onClick={() => void refresh.run([subscription])}
      >
        {t('Retry')}
      </Button>
      <Button
        size='sm'
        variant='link'
        className='h-auto p-0 text-xs'
        onClick={props.onImportAgain}
      >
        {t('Change the link')}
      </Button>
    </p>
  )
}
