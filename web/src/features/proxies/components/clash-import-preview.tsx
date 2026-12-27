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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Checkbox } from '@/components/ui/checkbox'

import type { ClashGroupPlanEntry, ClashGroupPreview } from '../types'

/** Second step of an import: what it will create, before anything is saved. */
export function ClashImportPreview(props: {
  preview: ClashGroupPreview
  /** Source names of the groups to import. */
  selection: ReadonlySet<string>
  onSelectionChange: (selection: ReadonlySet<string>) => void
}) {
  const { t } = useTranslation()
  const preview = props.preview
  const chained = (preview.catalog?.nodes ?? []).filter(
    (node) => node.dialer_proxy
  )
  const providers = preview.catalog?.providers ?? []
  return (
    <div className='space-y-4 text-sm'>
      <p className='font-medium'>
        {t('{{count}} nodes will be imported', { count: preview.nodes })}
      </p>
      {preview.group_plan.length > 0 && (
        <GroupPlan
          entries={preview.group_plan}
          selection={props.selection}
          onSelectionChange={props.onSelectionChange}
        />
      )}
      {chained.length > 0 && (
        <PreviewList
          title={t('Chains via front: {{count}}', { count: chained.length })}
        >
          {chained.map((node) => (
            <li key={node.name} className='break-words'>
              {node.name} ({node.type}):{' '}
              {t('Via {{name}}', { name: node.dialer_proxy ?? '' })}
            </li>
          ))}
        </PreviewList>
      )}
      {preview.unsupported.length > 0 && (
        <PreviewList
          title={t('{{count}} nodes are not supported', {
            count: preview.unsupported.length,
          })}
        >
          {preview.unsupported.map((node) => (
            <li key={node.name} className='text-destructive break-words'>
              {node.name} ({node.type})
              {node.reason ? `: ${t(node.reason)}` : ''}
            </li>
          ))}
        </PreviewList>
      )}
      {providers.length > 0 && (
        <PreviewList title={t('Providers')}>
          {providers.map((provider) => (
            <li key={provider.name} className='flex flex-wrap gap-x-2'>
              <span>
                {provider.name} ({provider.type})
                {provider.override_dialer_proxy &&
                  `: ${t('Via {{name}}', {
                    name: provider.override_dialer_proxy,
                  })}`}
              </span>
              <span className='text-muted-foreground'>
                {t('{{count}} nodes', { count: provider.nodes })}
              </span>
              {provider.skipped && (
                <span className='text-destructive'>{t(provider.skipped)}</span>
              )}
            </li>
          ))}
        </PreviewList>
      )}
      {preview.unsupported_groups.length > 0 && (
        <PreviewList
          title={t('{{count}} groups are not supported', {
            count: preview.unsupported_groups.length,
          })}
        >
          {preview.unsupported_groups.map((group) => (
            <li key={group.name} className='break-words'>
              {group.name}: {t(group.reason)}
            </li>
          ))}
        </PreviewList>
      )}
    </div>
  )
}

function PreviewList(props: { title: string; children: ReactNode }) {
  return (
    <section className='space-y-1'>
      <h3 className='text-muted-foreground text-xs'>{props.title}</h3>
      <ul className='max-h-32 space-y-1 overflow-y-auto rounded-md border p-2 text-xs'>
        {props.children}
      </ul>
    </section>
  )
}

/** A group that exists already is always kept in step with the subscription,
 * so only new ones can be left out. */
function GroupPlan(props: {
  entries: readonly ClashGroupPlanEntry[]
  selection: ReadonlySet<string>
  onSelectionChange: (selection: ReadonlySet<string>) => void
}) {
  const { t } = useTranslation()
  const optional = props.entries.filter((entry) => !entry.exists)
  const chosen = optional.filter((entry) =>
    props.selection.has(entry.source_name)
  )
  const change = (entries: readonly ClashGroupPlanEntry[], add: boolean) => {
    const next = new Set(props.selection)
    for (const entry of entries) {
      if (add) next.add(entry.source_name)
      else next.delete(entry.source_name)
    }
    props.onSelectionChange(next)
  }
  return (
    <section className='space-y-1'>
      <div className='flex items-center justify-between gap-2'>
        <h3 className='text-muted-foreground text-xs'>
          {t('Groups to create or sync')}
        </h3>
        {optional.length > 1 && (
          <label className='flex items-center gap-2 text-xs'>
            <Checkbox
              checked={chosen.length === optional.length}
              indeterminate={
                chosen.length > 0 && chosen.length < optional.length
              }
              onCheckedChange={(value) => change(optional, value === true)}
            />
            {t('Select all')}
          </label>
        )}
      </div>
      <ul className='max-h-52 space-y-1.5 overflow-y-auto rounded-md border p-2'>
        {props.entries.map((entry) => (
          <li key={entry.source_name} className='flex items-center gap-2'>
            <Checkbox
              checked={entry.exists || props.selection.has(entry.source_name)}
              disabled={entry.exists}
              aria-label={t(
                entry.exists ? 'Sync group {{name}}' : 'Create group {{name}}',
                { name: entry.name }
              )}
              onCheckedChange={(value) => change([entry], value === true)}
            />
            <span className='min-w-0 flex-1 truncate' title={entry.name}>
              {entry.name}
              <GroupPlanMark entry={entry} />
            </span>
            <span className='text-muted-foreground text-xs'>
              {t('{{count}} members', { count: entry.members })}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

function GroupPlanMark(props: { entry: ClashGroupPlanEntry }) {
  const { t } = useTranslation()
  const marks = [
    props.entry.renamed ? t('Renamed to avoid a conflict') : '',
    props.entry.exists ? t('Updates existing') : '',
  ].filter(Boolean)
  if (marks.length === 0) return null
  return (
    <span className='text-muted-foreground text-xs'> ({marks.join(', ')})</span>
  )
}
