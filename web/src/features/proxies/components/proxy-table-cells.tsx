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
import { Gauge, Pencil, ShieldCheck, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { RowIconActions } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampRelative } from '@/lib/format'

import { useProxyRowActions } from '../hooks/use-proxy-row-actions'
import {
  PROXY_STATUS_KEYS,
  proxyStatus,
  type ProxyStatus,
} from '../lib/proxy-availability'
import { proxyEndpointLabel } from '../lib/proxy-display'
import { probeText, proxyProbe } from '../lib/proxy-probe'
import type { ProxyView } from '../types'
import { StatusNote, StatusTag, type StatusTone } from './status-tag'

const STATUS_TONES: Record<ProxyStatus, StatusTone> = {
  available: 'good',
  test_failed: 'bad',
  expired: 'warn',
  disabled: 'idle',
}

export function ProxyNameCell(props: { proxy: ProxyView }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { onDetails } = useProxyRowActions()
  const { name, protocol, bound_account_count: bound } = props.proxy
  const address = proxyEndpointLabel(props.proxy)
  // A phone card has no columns, so the numbers get a line of their own.
  const numbers = [
    probeText(proxyProbe(props.proxy), locale),
    bound > 0 ? `${t('Bound accounts')} ${formatNumber(bound, locale)}` : '',
  ].filter(Boolean)
  return (
    <div className='flex min-h-9 w-0 min-w-full flex-col items-start justify-center'>
      <Button
        variant='link'
        className='text-foreground block h-auto max-w-full truncate p-0 text-start text-sm font-medium'
        aria-label={t('Details {{name}}', { name })}
        title={name}
        onClick={() => onDetails(props.proxy)}
      >
        {name}
      </Button>
      <span
        data-table-text='secondary'
        className='text-muted-foreground max-w-full truncate text-xs'
        title={address}
      >
        <span className='sm:hidden'>{protocol.toUpperCase()} </span>
        {address}
      </span>
      {numbers.length > 0 && (
        <span className='text-muted-foreground max-w-full truncate text-xs tabular-nums sm:hidden'>
          {numbers.join(' · ')}
        </span>
      )}
    </div>
  )
}

/** Status word, then latency and exit country, or why the test failed. */
export function ProxyStatusCell(props: { proxy: ProxyView }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { tests } = useProxyRowActions()
  const proxy = props.proxy
  const status = proxyStatus(proxy)
  const probe = proxyProbe(proxy)
  const running = tests.running.has(proxy.id)
  let detail = ''
  if (running) detail = t('Testing...')
  else if (status === 'available') detail = probeText(probe, locale)
  const reason =
    tests.errors[proxy.id]?.message ??
    (status === 'test_failed' ? t(probe.failure) : '')
  return (
    <div className='flex min-h-9 flex-col items-end justify-center sm:w-0 sm:min-w-full sm:items-start'>
      <span className='flex max-w-full items-center gap-1.5'>
        <StatusTag tone={STATUS_TONES[status]}>
          {t(PROXY_STATUS_KEYS[status])}
        </StatusTag>
        {detail && (
          <span
            data-table-text='secondary'
            className='text-muted-foreground text-xs tabular-nums max-sm:hidden'
            title={t('Last checked: {{time}}', {
              time: formatTimestampRelative(
                proxy.last_checked_at,
                'seconds',
                locale
              ),
            })}
          >
            {detail}
          </span>
        )}
        {proxy.expiring_soon && (
          <Badge variant='warning'>{t('Expiring soon')}</Badge>
        )}
      </span>
      {reason && !running && (
        <StatusNote
          text={reason}
          action={{
            label: t('Retry'),
            name: t('Retry {{name}}', { name: proxy.name }),
            onClick: () => void tests.test(proxy.id),
          }}
        />
      )}
    </div>
  )
}

export function ProxyActionsCell(props: { proxy: ProxyView }) {
  const { t } = useTranslation()
  const { tests, quality, onDetails, onEdit, onDelete } = useProxyRowActions()
  const proxy = props.proxy
  const name = proxy.name
  const running = tests.running.has(proxy.id)
  const checking = quality.checks[proxy.id]?.running === true
  const blocked = proxy.selectable
    ? undefined
    : t(PROXY_STATUS_KEYS[proxyStatus(proxy)])
  const bound = proxy.bound_account_count > 0
  return (
    <RowIconActions
      menuLabel={t('Actions for {{name}}', { name })}
      actions={[
        {
          id: 'test',
          label: t('Test {{name}}', { name }),
          icon: running ? (
            <Spinner aria-hidden='true' />
          ) : (
            <Gauge className='size-4' aria-hidden='true' />
          ),
          pending: running,
          disabled: blocked !== undefined,
          disabledHint: blocked,
          onSelect: () => void tests.test(proxy.id),
        },
        {
          id: 'quality',
          label: t('Check quality {{name}}', { name }),
          icon: checking ? (
            <Spinner aria-hidden='true' />
          ) : (
            <ShieldCheck className='size-4' aria-hidden='true' />
          ),
          pending: checking,
          disabled: blocked !== undefined,
          disabledHint: blocked,
          // The result has many parts, so it is shown in the details.
          onSelect: () => {
            void quality.check(proxy.id)
            onDetails(proxy)
          },
        },
        {
          id: 'edit',
          label: t('Edit {{name}}', { name }),
          icon: <Pencil className='size-4' aria-hidden='true' />,
          onSelect: () => onEdit(proxy),
        },
        {
          id: 'delete',
          label: t('Delete {{name}}', { name }),
          icon: <Trash2 className='size-4' aria-hidden='true' />,
          destructive: true,
          disabled: bound,
          disabledHint: bound
            ? t(
                'This proxy cannot be deleted while it is used by accounts or backups.'
              )
            : undefined,
          onSelect: () => onDelete(proxy),
        },
      ]}
    />
  )
}
