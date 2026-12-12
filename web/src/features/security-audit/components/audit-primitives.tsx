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

import { CopyButton } from '@/components/copy-button'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampRelative } from '@/lib/format'

import type { ChangedSetting } from '../types'

/** A before/after diff. A secret key shows only that it changed. */
export function ChangedSettingsDiff(props: {
  settings: ChangedSetting[]
  className?: string
}) {
  const { t } = useTranslation()
  if (!props.settings.length) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t('No setting values were recorded for this change')}
      </p>
    )
  }
  return (
    <ul className={props.className}>
      {props.settings.map((setting) => (
        <li
          key={setting.key}
          className='border-b py-2 last:border-b-0'
          data-secret={setting.secret ? 'true' : undefined}
        >
          <div className='flex min-w-0 items-center gap-1.5'>
            <span className='min-w-0 truncate font-mono text-xs'>
              {setting.key}
            </span>
            <CopyButton
              value={setting.key}
              variant='ghost'
              size='sm'
              tooltip={t('Copy setting key')}
              aria-label={t('Copy setting key')}
            />
          </div>
          {setting.secret ? (
            <p className='text-muted-foreground mt-1 text-xs'>
              {t('Secret value changed; the value is not recorded')}
            </p>
          ) : (
            <div className='mt-1 grid gap-1 text-xs wrap-break-word sm:grid-cols-2'>
              <div className='bg-muted/40 min-w-0 rounded border p-1.5'>
                <div className='text-muted-foreground text-[11px]'>
                  {t('Before')}
                </div>
                <div className='font-mono whitespace-pre-wrap'>
                  {setting.before ?? '—'}
                </div>
              </div>
              <div className='min-w-0 rounded border p-1.5'>
                <div className='text-muted-foreground text-[11px]'>
                  {t('After')}
                </div>
                <div className='font-mono whitespace-pre-wrap'>
                  {setting.after ?? '—'}
                </div>
              </div>
            </div>
          )}
        </li>
      ))}
    </ul>
  )
}

export function RelativeTime(props: { timestamp?: number }) {
  const { i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  if (!props.timestamp) return <span>—</span>
  return (
    <span>{formatTimestampRelative(props.timestamp, 'seconds', locale)}</span>
  )
}

export function CountValue(props: { value: number | null | undefined }) {
  const { i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <span className='tabular-nums'>{formatNumber(props.value, locale)}</span>
  )
}

export function EmptyPanel(props: { message: string }) {
  return (
    <div className='text-muted-foreground flex min-h-40 items-center justify-center rounded-xl border border-dashed px-4 text-center text-sm'>
      {props.message}
    </div>
  )
}

export function EvidenceLinks(props: {
  eventIds: string[]
  onOpen: (eventId: string) => void
}) {
  const { t } = useTranslation()
  if (!props.eventIds.length) return null
  return (
    <div className='flex min-w-0 flex-wrap items-center gap-1'>
      <span className='text-muted-foreground text-xs'>{t('Evidence')}:</span>
      {props.eventIds.slice(0, 6).map((eventId) => (
        <Button
          key={eventId}
          type='button'
          variant='link'
          size='sm'
          className='h-auto px-0 font-mono text-xs'
          onClick={() => props.onOpen(eventId)}
        >
          {eventId}
        </Button>
      ))}
      {props.eventIds.length > 6 && (
        <StatusBadge
          label={`+${props.eventIds.length - 6}`}
          variant='neutral'
          copyable={false}
        />
      )}
    </div>
  )
}
