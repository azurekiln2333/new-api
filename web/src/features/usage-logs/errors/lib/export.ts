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
import { formatTimestampToDate } from '@/lib/format'

import type { ErrorMonitorGroup } from '../api'

type Translate = (key: string, options?: Record<string, unknown>) => string

/** Columns of the exported error-group file, shown as in the monitor table. */
export function getErrorGroupCsvHeader(t: Translate): string[] {
  return [
    t('Category'),
    t('Occurrences'),
    t('HTTP status'),
    t('Error code'),
    t('Protocol'),
    t('Phase'),
    t('Channels'),
    t('Models'),
    t('First seen'),
    t('Latest seen'),
  ]
}

/**
 * One error group as the cells under getErrorGroupCsvHeader. Channel and model
 * lists keep the code values, and a truncated list keeps the marker the table
 * shows so a partial list never reads as complete.
 */
export function getErrorGroupCsvRow(
  group: ErrorMonitorGroup,
  labels: {
    categories: ReadonlyMap<string, string>
    phases: ReadonlyMap<string, string>
    unknown: string
  },
  t: Translate
): string[] {
  const truncated = t('List truncated')
  const channels = group.channel_ids.map((id) => `#${id}`).join(', ')
  const models = group.model_names.join(', ')
  const status = group.status_code > 0 ? String(group.status_code) : ''
  return [
    labels.categories.get(group.category) ?? labels.unknown,
    String(group.count),
    status,
    group.code,
    group.protocol,
    labels.phases.get(group.phase) ?? labels.unknown,
    group.channel_ids_truncated ? `${channels} · ${truncated}` : channels,
    group.model_names_truncated ? `${models} · ${truncated}` : models,
    formatTimestampToDate(group.first_seen),
    formatTimestampToDate(group.latest_seen),
  ]
}
