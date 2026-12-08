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
import type { Table } from '@tanstack/react-table'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Combobox } from '@/components/ui/combobox'

import { CompactDateTimeRangePicker } from '../../components/compact-date-time-range-picker'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from '../../components/logs-filter-toolbar'
import type { ErrorMonitorFilters, ErrorMonitorGroup } from '../api'
import { useErrorMonitorLabels } from './error-monitor-columns'

export function ErrorMonitorFilterBar(props: {
  table: Table<ErrorMonitorGroup>
  filters: ErrorMonitorFilters
  onChange: (patch: Partial<ErrorMonitorFilters>) => void
  isFetching: boolean
  exportAction?: ReactNode
  onSearch: () => void
  onReset: () => void
}) {
  const { t } = useTranslation()
  const labels = useErrorMonitorLabels()
  const dateFilter = (
    <LogsFilterField wide>
      <CompactDateTimeRangePicker
        presets={['today', '7d', 'week']}
        pastOnly
        start={
          props.filters.start_timestamp === undefined
            ? undefined
            : new Date(props.filters.start_timestamp * 1000)
        }
        end={
          props.filters.end_timestamp === undefined
            ? undefined
            : new Date(props.filters.end_timestamp * 1000)
        }
        onChange={({ start, end }) =>
          props.onChange({
            start_timestamp: start
              ? Math.floor(start.getTime() / 1000)
              : undefined,
            end_timestamp: end ? Math.floor(end.getTime() / 1000) : undefined,
          })
        }
      />
    </LogsFilterField>
  )
  const fields = (
    <>
      <LogsFilterField>
        <Combobox
          aria-label={t('Category')}
          value={props.filters.category ?? 'all'}
          options={[
            { value: 'all', label: t('All categories') },
            ...Array.from(labels.categories, ([value, label]) => ({
              value,
              label,
            })),
          ]}
          onValueChange={(value) => {
            if (value !== null) {
              props.onChange({ category: value === 'all' ? undefined : value })
            }
          }}
          className='w-full'
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          aria-label={t('HTTP status')}
          placeholder={t('HTTP status')}
          type='number'
          min={100}
          max={599}
          step={1}
          value={props.filters.status_code ?? ''}
          onChange={(event) =>
            props.onChange({
              status_code:
                event.target.value === ''
                  ? undefined
                  : event.target.valueAsNumber,
            })
          }
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          aria-label={t('Channel ID')}
          placeholder={t('Channel ID')}
          type='number'
          min={1}
          step={1}
          value={props.filters.channel_id ?? ''}
          onChange={(event) =>
            props.onChange({
              channel_id:
                event.target.value === ''
                  ? undefined
                  : event.target.valueAsNumber,
            })
          }
        />
      </LogsFilterField>
      <LogsFilterField>
        <LogsFilterInput
          aria-label={t('Model name')}
          placeholder={t('Model name')}
          value={props.filters.model_name ?? ''}
          onChange={(event) =>
            props.onChange({ model_name: event.target.value || undefined })
          }
        />
      </LogsFilterField>
    </>
  )
  const filterCount = [
    props.filters.category,
    props.filters.status_code,
    props.filters.channel_id,
    props.filters.model_name,
  ].filter((value) => value !== undefined).length
  return (
    <LogsFilterToolbar
      table={props.table}
      primaryFilters={
        <>
          {dateFilter}
          {fields}
        </>
      }
      mobilePinnedFilters={dateFilter}
      mobileFilters={fields}
      mobileFilterCount={filterCount}
      hasActiveFilters={
        filterCount > 0 ||
        props.filters.start_timestamp !== undefined ||
        props.filters.end_timestamp !== undefined
      }
      searchLoading={props.isFetching}
      actionStart={props.exportAction}
      onSearch={props.onSearch}
      onReset={props.onReset}
    />
  )
}
