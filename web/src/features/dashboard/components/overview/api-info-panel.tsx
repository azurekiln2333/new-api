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
import { Route } from 'lucide-react'
import { useCallback, useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ResourceUsage } from '@/components/resource-usage'
import { IconBadge } from '@/components/ui/icon-badge'
import { ScrollArea } from '@/components/ui/scroll-area'
import { useInstanceResourceSummary } from '@/features/dashboard/hooks/use-instance-resources'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import {
  testUrlLatency,
  getDefaultPingStatus,
} from '@/features/dashboard/lib/api-info'
import type {
  ApiInfoItem,
  InstanceResourceSummary,
  PingStatusMap,
} from '@/features/dashboard/types'
import { usePollingVisibility } from '@/hooks/use-polling-visibility'

import { PanelWrapper } from '../ui/panel-wrapper'
import { ApiInfoItemComponent, ApiInstanceStatus } from './api-info-item'

/** Only the approved public summary fields enter this API-specific detail. */
function NodeDetailPanel(props: {
  item: ApiInfoItem
  instance?: InstanceResourceSummary
  domains: string[]
}) {
  const { t } = useTranslation()
  const instance = props.instance

  return (
    <dl className='flex flex-col gap-3 text-sm'>
      <DetailRow label={t('API URL')} value={props.item.url} mono />
      <DetailRow label={t('Route')} value={props.item.route} mono />
      <DetailRow
        label={t('Status')}
        value={<ApiInstanceStatus instance={instance} />}
      />
      {instance && (
        <>
          <DetailRow
            label={t('CPU')}
            value={
              <ResourceUsage
                value={instance.resources.cpu_percent}
                unknownLabel={t('Unknown')}
              />
            }
          />
          <DetailRow
            label={t('Memory')}
            value={
              <ResourceUsage
                value={instance.resources.memory_percent}
                unknownLabel={t('Unknown')}
              />
            }
          />
          <DetailRow
            label={t('Storage')}
            value={
              <ResourceUsage
                value={instance.resources.storage_percent}
                unknownLabel={t('Unknown')}
              />
            }
          />
        </>
      )}
      <DetailRow
        label={t('Domains')}
        value={props.domains.length ? props.domains.join('\n') : t('Unknown')}
        mono
      />
    </dl>
  )
}

function DetailRow(props: { label: string; value: ReactNode; mono?: boolean }) {
  return (
    <div className='flex flex-col gap-0.5'>
      <dt className='text-muted-foreground text-xs font-medium'>
        {props.label}
      </dt>
      <dd
        className={
          props.mono ? 'font-mono text-xs break-all whitespace-pre-line' : ''
        }
      >
        {props.value}
      </dd>
    </div>
  )
}

export function ApiInfoPanel() {
  const { t } = useTranslation()
  const { items: list, loading } = useApiInfo()
  const visibility = usePollingVisibility<HTMLDivElement>()
  const [pingStatus, setPingStatus] = useState<PingStatusMap>({})
  const [detailKey, setDetailKey] = useState<string | null>(null)
  const { instances } = useInstanceResourceSummary(
    list.length > 0 && (visibility.visible || detailKey !== null)
  )
  // Saved entries have persistent ids. Legacy entries use their public content
  // so routes sharing a URL remain distinct and selection survives reordering.
  const entries = useMemo(() => {
    const occurrences = new Map<string, number>()
    return list.map((item) => {
      const identity =
        item.id > 0
          ? `api-${item.id}`
          : JSON.stringify([item.url, item.route, item.description, item.color])
      const occurrence = occurrences.get(identity) ?? 0
      occurrences.set(identity, occurrence + 1)
      return { item, key: `${identity}:${occurrence}` }
    })
  }, [list])

  // Map by configured API entry id, never by public domain, so an unbound
  // entry sharing a URL with a bound one never receives that node's resource
  // readings. Legacy entries without a persistent id have no entry id here
  // and stay unbound.
  const instanceByEntryId = useMemo(() => {
    const map = new Map<number, InstanceResourceSummary>()
    for (const instance of instances) {
      for (const entryId of instance.entry_ids ?? []) {
        if (entryId > 0) map.set(entryId, instance)
      }
    }
    return map
  }, [instances])

  // Keep configured order: each instance and the Other group occupy their
  // first visible entry's slot. Membership still comes only from entry ids.
  const groups = useMemo(() => {
    const grouped = new Map<
      string,
      {
        key: string
        entries: typeof entries
        instance?: InstanceResourceSummary
      }
    >()
    for (const entry of entries) {
      const instance =
        entry.item.id > 0 ? instanceByEntryId.get(entry.item.id) : undefined
      const key = instance ? `instance:${instance.key}` : 'other'
      const group = grouped.get(key)
      if (group) {
        group.entries.push(entry)
      } else {
        // A cached summary may still name a route removed from the current
        // public list. Use its label only if that bound entry is still visible.
        let visibleInstanceName = entry.item.route
        if (
          instance &&
          entries.some(
            (candidate) =>
              candidate.item.id > 0 &&
              candidate.item.route === instance.name &&
              instanceByEntryId.get(candidate.item.id)?.key === instance.key
          )
        ) {
          visibleInstanceName = instance.name
        }
        grouped.set(key, {
          key,
          entries: [entry],
          instance: instance
            ? { ...instance, name: visibleInstanceName }
            : undefined,
        })
      }
    }
    return [...grouped.values()]
  }, [entries, instanceByEntryId])

  const detailItem = entries.find((entry) => entry.key === detailKey)?.item
  // Use the newest sample, but only list domains still in the public payload:
  // an older resource-summary cache must not resurrect a newly hidden address.
  const detailGroup = groups.find((group) =>
    group.entries.some((entry) => entry.key === detailKey)
  )
  const detailDomains = detailGroup?.instance
    ? detailGroup.entries.map((entry) => entry.item.url)
    : []

  const handleTest = useCallback(async (url: string) => {
    setPingStatus((prev) => ({
      ...prev,
      [url]: { latency: null, testing: true, error: false },
    }))

    const result = await testUrlLatency(url)
    setPingStatus((prev) => ({ ...prev, [url]: result }))
  }, [])

  return (
    <div
      ref={visibility.ref}
      role='region'
      aria-label={t('API Info')}
      className='@container/api-info h-full min-w-0'
    >
      <PanelWrapper
        title={
          <span className='flex items-center gap-2'>
            <IconBadge tone='info' size='sm'>
              <Route />
            </IconBadge>
            {t('API Info')}
          </span>
        }
        description={t('Configured routes, latency checks, and node resources')}
        loading={loading}
        empty={!list.length}
        emptyMessage={t('No API routes configured')}
        height='h-72'
        className='flex h-full flex-col'
        contentClassName='p-0 sm:p-0'
      >
        <ScrollArea className='h-72 min-h-0 grow'>
          <div className='grid grid-cols-1 items-start gap-2.5 p-3 @xl/api-info:grid-cols-2 @4xl/api-info:grid-cols-3'>
            {groups.map((group) => (
              <ApiInfoItemComponent
                key={group.key}
                entries={group.entries.map((entry) => ({
                  ...entry,
                  status: pingStatus[entry.item.url] || getDefaultPingStatus(),
                }))}
                onTest={handleTest}
                instance={group.instance}
                onOpenDetail={setDetailKey}
              />
            ))}
          </div>
        </ScrollArea>
      </PanelWrapper>
      <Dialog
        open={detailItem !== undefined}
        onOpenChange={(next) => {
          if (!next) setDetailKey(null)
        }}
        title={detailItem?.route ?? t('API Info')}
        description={detailItem?.description}
      >
        {detailItem && (
          <NodeDetailPanel
            item={detailItem}
            instance={detailGroup?.instance}
            domains={detailDomains}
          />
        )}
      </Dialog>
    </div>
  )
}
