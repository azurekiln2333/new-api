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
import { Loader2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import dayjs from '@/lib/dayjs'
import { handleServerError } from '@/lib/handle-server-error'

import { CompactDateTimeRangePicker } from '../../components/compact-date-time-range-picker'
import { downloadCsv, toCsvLine } from '../../lib/export'
import type { ErrorMonitorFilters, ErrorMonitorGroup } from '../api'
import { useErrorMonitorLabels } from './error-monitor-columns'
import { getErrorGroupCsvHeader, getErrorGroupCsvRow } from '../lib/export'

// One monitor page is capped at 100 groups; the request keeps a safe ceiling.
const EXPORT_PAGE_SIZE = 100
// The monitor retains seven days, so an export never needs a wider window.
const RETENTION_DAYS = 7
const RETENTION_SECONDS = RETENTION_DAYS * 24 * 60 * 60
const DAY_MS = 24 * 60 * 60 * 1000

/**
 * Export button for the error monitor. It reuses the searched filters of the
 * page, asks for the window to export and writes the same grouped rows the
 * monitor list shows. Grouping, categories, channels and models are read by
 * the shared `/api/log/errors` reader, so the file cannot disagree with the
 * list. The current view window is offered by default.
 */
export function ErrorMonitorExportDialog(props: {
  filters: ErrorMonitorFilters
  onLoad: (
    filters: ErrorMonitorFilters,
    signal: AbortSignal
  ) => Promise<{ items: ErrorMonitorGroup[]; total: number }>
}) {
  const { t } = useTranslation()
  const labels = useErrorMonitorLabels()
  const [open, setOpen] = useState(false)
  const [range, setRange] = useState<{ start?: Date; end?: Date }>({})
  const [exportedCount, setExportedCount] = useState<number | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  // Match the whole-second timestamps used by the monitor and default range.
  const now = Math.floor(Date.now() / 1000) * 1000
  const startMs = range.start?.getTime()
  const endMs = range.end?.getTime()
  let rangeError: string | null = null
  if (startMs !== undefined && endMs !== undefined) {
    if (endMs < startMs) {
      rangeError = t('End time must be after start time')
    } else if (Math.min(endMs, now) - startMs > RETENTION_DAYS * DAY_MS) {
      rangeError = t('The time range cannot exceed {{days}} days', {
        days: RETENTION_DAYS,
      })
    } else if (startMs < now - RETENTION_DAYS * DAY_MS) {
      rangeError = t('The time range cannot start before {{days}} days ago', {
        days: RETENTION_DAYS,
      })
    }
  }
  const exporting = exportedCount !== null
  const canExport =
    startMs !== undefined && endMs !== undefined && !rangeError && !exporting

  // The searched window, not the unsaved draft, is what the list shows.
  const defaultRange = () => {
    const { start_timestamp: start, end_timestamp: end } = props.filters
    const current = Math.floor(Date.now() / 1000)
    return {
      start: new Date((start ?? current - RETENTION_SECONDS) * 1000),
      end: new Date((end ?? current) * 1000),
    }
  }

  const handleOpenChange = (nextOpen: boolean) => {
    if (nextOpen) setRange(defaultRange())
    else abortRef.current?.abort()
    setOpen(nextOpen)
  }

  const handleExport = async () => {
    if (!range.start || !range.end) return
    const controller = new AbortController()
    abortRef.current = controller
    const lines = [toCsvLine(getErrorGroupCsvHeader(t))]
    setExportedCount(0)
    try {
      const windowFilters: ErrorMonitorFilters = {
        ...props.filters,
        start_timestamp: Math.floor(range.start.getTime() / 1000),
        end_timestamp: Math.floor(range.end.getTime() / 1000),
      }
      let total = Number.POSITIVE_INFINITY
      for (let page = 1; (page - 1) * EXPORT_PAGE_SIZE < total; page++) {
        const result = await props.onLoad(
          { ...windowFilters, page, page_size: EXPORT_PAGE_SIZE },
          controller.signal
        )
        if (controller.signal.aborted) return
        for (const group of result.items) {
          lines.push(toCsvLine(getErrorGroupCsvRow(group, labels, t)))
        }
        setExportedCount(lines.length - 1)
        // A page that adds nothing ends the loop even if the total says more.
        if (result.items.length === 0) break
        total = result.total
      }
      downloadCsv(
        `error-groups-${dayjs(range.start).format('YYYYMMDD')}-${dayjs(range.end).format('YYYYMMDD')}.csv`,
        lines
      )
      toast.success(
        t('Exported {{count}} error groups', { count: lines.length - 1 })
      )
      setOpen(false)
    } catch (error) {
      handleServerError(error, t('Failed to export error groups'))
    } finally {
      abortRef.current = null
      setExportedCount(null)
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={handleOpenChange}
      trigger={
        <Button type='button' variant='outline'>
          {t('Export')}
        </Button>
      }
      title={t('Export error groups')}
      description={t(
        'Choose a window of up to {{days}} days. The searched filters of this page also apply.',
        { days: RETENTION_DAYS }
      )}
      contentClassName='sm:max-w-md'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => handleOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            onClick={handleExport}
            disabled={!canExport}
            aria-busy={exporting}
          >
            {exporting && <Loader2 className='animate-spin' />}
            {t('Export')}
          </Button>
        </>
      }
    >
      <div className='space-y-2'>
        <CompactDateTimeRangePicker
          start={range.start}
          end={range.end}
          onChange={setRange}
          presets={['today', '7d']}
          pastOnly
        />
        {rangeError && (
          <p role='alert' className='text-destructive text-sm'>
            {rangeError}
          </p>
        )}
        {exporting && (
          <p aria-live='polite' className='text-muted-foreground text-sm'>
            {t('Exported {{count}} error groups', { count: exportedCount })}
          </p>
        )}
      </div>
    </Dialog>
  )
}
