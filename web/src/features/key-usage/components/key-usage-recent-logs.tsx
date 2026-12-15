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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp, formatUseTime } from '@/lib/format'

import type { KeyUsageLogType, KeyUsageRecentLog } from '../types'

type KeyUsageRecentLogsProps = {
  logs: KeyUsageRecentLog[]
}

const TYPE_LABEL_KEYS: Record<KeyUsageLogType, string> = {
  2: 'Consume',
  5: 'Error',
  6: 'Refund',
}

/**
 * Recent retained rows are a separate diagnostic view, not a total source.
 *
 * Only the numeric allowlist from the server contract is rendered: no model,
 * channel, request id, content or owner identity is available here.
 */
export function KeyUsageRecentLogs(props: KeyUsageRecentLogsProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  if (props.logs.length === 0) {
    return <EmptyState title={t('No recent usage')} bordered />
  }

  return (
    <div className='min-w-0 overflow-x-auto'>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{t('Time')}</TableHead>
            <TableHead>{t('Type')}</TableHead>
            <TableHead className='text-right'>{t('Quota')}</TableHead>
            <TableHead className='text-right'>{t('Prompt tokens')}</TableHead>
            <TableHead className='text-right'>
              {t('Completion tokens')}
            </TableHead>
            <TableHead className='text-right'>{t('Duration')}</TableHead>
            <TableHead>{t('Stream')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {props.logs.map((log, index) => (
            <TableRow key={`${log.created_at}-${index}`}>
              <TableCell className='whitespace-nowrap'>
                {formatTimestamp(log.created_at)}
              </TableCell>
              <TableCell>{t(TYPE_LABEL_KEYS[log.type])}</TableCell>
              <TableCell className='text-right tabular-nums'>
                {formatNumber(log.quota, locale)}
              </TableCell>
              <TableCell className='text-right tabular-nums'>
                {formatNumber(log.prompt_tokens, locale)}
              </TableCell>
              <TableCell className='text-right tabular-nums'>
                {formatNumber(log.completion_tokens, locale)}
              </TableCell>
              <TableCell className='text-right tabular-nums'>
                {formatUseTime(log.use_time)}
              </TableCell>
              <TableCell>
                {log.is_stream ? t('Yes') : t('No')}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}
