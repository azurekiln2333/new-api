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

import { GroupBadge } from '@/components/group-badge'

import { resolveGroupModelVisibility } from '../../lib/channel-group-models'
import type { Channel } from '../../types'

/**
 * Models each channel group reaches through this channel, mirroring the
 * abilities the server derives: a group without a `group_models` entry sees
 * every public model, and a restricted group shows only the models that
 * survive the channel's own model list.
 */
export function ChannelGroupModels(props: { channel: Channel }) {
  const { t } = useTranslation()
  const rows = resolveGroupModelVisibility({
    models: props.channel.models,
    group: props.channel.group,
    settings: props.channel.settings,
    channel_info: props.channel.channel_info,
  })
  const rowsByGroup = new Map(rows.map((row) => [row.group, row]))
  const bucketsByModels = new Map<
    string,
    { groups: string[]; models: string[] }
  >()
  // The shared resolver sorts groups. Consume each once in saved CSV order
  // while retaining its effective models in the channel's original order.
  for (const rawGroup of props.channel.group.split(',')) {
    const group = rawGroup.trim()
    const row = rowsByGroup.get(group)
    if (!row) continue
    rowsByGroup.delete(group)
    const key = JSON.stringify(row.models)
    const bucket = bucketsByModels.get(key)
    if (bucket) {
      bucket.groups.push(group)
    } else {
      bucketsByModels.set(key, { groups: [group], models: row.models })
    }
  }
  const buckets = [...bucketsByModels.values()]
  const allGroups = buckets.length === 1 && buckets[0].groups.length > 1

  return (
    <section className='space-y-3' aria-label={t('Groups')}>
      <h3 className='text-muted-foreground text-xs font-semibold tracking-wider uppercase'>
        {t('Groups')}
      </h3>
      {buckets.length > 0 ? (
        <dl className='divide-border divide-y rounded-lg border'>
          {buckets.map((bucket) => (
            <div
              key={bucket.groups[0]}
              data-group-model-row={bucket.groups.join(',')}
              className='grid gap-1.5 px-3 py-2.5 sm:grid-cols-[minmax(0,10rem)_minmax(0,1fr)] sm:items-start sm:gap-3'
            >
              <dt className='flex min-w-0 flex-wrap gap-1'>
                {allGroups ? (
                  <GroupBadge label={t('All')} size='sm' copyable={false} />
                ) : (
                  bucket.groups.map((group) => (
                    <GroupBadge
                      key={group}
                      group={group}
                      size='sm'
                      copyable={false}
                    />
                  ))
                )}
              </dt>
              <dd className='min-w-0'>
                {bucket.models.length > 0 ? (
                  <ul className='flex min-w-0 flex-wrap gap-1'>
                    {bucket.models.map((model) => (
                      <li
                        key={model}
                        className='bg-muted/50 min-w-0 max-w-full rounded-md px-1.5 py-0.5 font-mono text-xs break-all'
                      >
                        {model}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <span className='text-muted-foreground text-xs'>-</span>
                )}
              </dd>
            </div>
          ))}
        </dl>
      ) : (
        <p className='text-muted-foreground text-sm'>-</p>
      )}
    </section>
  )
}
