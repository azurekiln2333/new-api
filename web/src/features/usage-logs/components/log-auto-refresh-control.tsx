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

import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import {
  isLogAutoRefreshOption,
  LOG_AUTO_REFRESH_OPTIONS,
  type LogAutoRefreshOption,
} from '../lib/auto-refresh'

export function LogAutoRefreshControl(props: {
  option: LogAutoRefreshOption
  onChange: (option: LogAutoRefreshOption) => void
  refreshing?: boolean
  failed?: boolean
}) {
  const { t } = useTranslation()
  const items = [
    { value: LOG_AUTO_REFRESH_OPTIONS.OFF, label: t('Off') },
    { value: LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE, label: t('1 minute') },
    { value: LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES, label: t('5 minutes') },
  ]
  return (
    <div className='flex min-w-0 flex-wrap items-center gap-2'>
      <Select
        items={items}
        value={props.option}
        onValueChange={(value) => {
          if (isLogAutoRefreshOption(value)) props.onChange(value)
        }}
      >
        <SelectTrigger
          size='sm'
          aria-label={t('Auto refresh')}
          className='max-sm:min-h-9'
        >
          {props.option !== LOG_AUTO_REFRESH_OPTIONS.OFF && (
            <span
              aria-hidden='true'
              className='bg-primary size-1.5 shrink-0 rounded-full'
            />
          )}
          <span className='text-muted-foreground'>{t('Auto refresh')}</span>
          <SelectValue />
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          {items.map((item) => (
            <SelectItem key={item.value} value={item.value}>
              {item.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {(props.refreshing || props.failed) && (
        <span role='status' className='text-muted-foreground text-xs'>
          {props.refreshing ? t('Refreshing...') : t('Failed to load logs')}
        </span>
      )}
    </div>
  )
}

export function LogManualRefreshButton(props: {
  refreshing?: boolean
  onRefresh: () => void
}) {
  const { t } = useTranslation()
  return (
    <Button
      type='button'
      variant='ghost'
      size='icon'
      aria-label={t('Refresh')}
      aria-busy={props.refreshing}
      disabled={props.refreshing}
      className='size-7 max-sm:size-9'
      onClick={props.onRefresh}
    >
      <RefreshCw aria-hidden='true' className='size-4' />
    </Button>
  )
}
