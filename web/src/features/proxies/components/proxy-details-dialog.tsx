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
import { DetailItem } from '@/components/detail-item'
import { Dialog } from '@/components/dialog'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import type { ProxyQuality } from '../hooks/use-proxy-quality'
import { PROXY_STATUS_KEYS, proxyStatus } from '../lib/proxy-availability'
import { proxyEndpointLabel } from '../lib/proxy-display'
import { exitLocation, probeText, proxyProbe } from '../lib/proxy-probe'
import type { ProxyView } from '../types'
import { ProxyQualityCheck } from './proxy-quality-check'

const FALLBACK_MODE_KEYS: Record<ProxyView['fallback_mode'], string> = {
  proxy: 'Backup proxy',
  direct: 'Direct',
  none: 'None',
}

export function ProxyDetailsDialog(props: {
  proxy: ProxyView
  quality: ProxyQuality
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const proxy = props.proxy
  const address = proxyEndpointLabel(proxy)
  const probe = proxyProbe(proxy)
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Proxy details')}
      contentClassName='sm:max-w-xl'
    >
      <dl className='grid gap-4 sm:grid-cols-2'>
        <DetailItem label={t('Name')} className='font-medium'>
          {proxy.name}
        </DetailItem>
        <DetailItem label={t('Status')}>
          {t(PROXY_STATUS_KEYS[proxyStatus(proxy)])}
        </DetailItem>
        <DetailItem
          label={t('Proxy')}
          className='flex items-center gap-1 font-mono break-all'
        >
          <span>{address}</span>
          <CopyButton value={address} aria-label={t('Copy proxy address')} />
        </DetailItem>
        <DetailItem label={t('Protocol')}>{proxy.protocol}</DetailItem>
        <DetailItem label={t('Username')}>
          {t(proxy.username_configured ? 'Configured' : 'Not configured')}
        </DetailItem>
        <DetailItem label={t('Password')}>
          {t(proxy.password_configured ? 'Configured' : 'Not configured')}
        </DetailItem>
        <DetailItem label={t('Bound accounts')}>
          {formatNumber(proxy.bound_account_count, locale)}
        </DetailItem>
        <DetailItem label={t('Last checked')}>
          {proxy.last_checked_at
            ? formatTimestampToDate(proxy.last_checked_at)
            : t('Never')}
        </DetailItem>
        <DetailItem label={t('Latency')}>
          {probeText({ ...probe, country: '' }, locale)}
        </DetailItem>
        <DetailItem label={t('Failure reason')} className='text-destructive'>
          {probe.failure && t(probe.failure)}
        </DetailItem>
        <DetailItem label={t('Exit IP')} className='font-mono'>
          {proxy.last_exit_ip}
        </DetailItem>
        <DetailItem label={t('Country')}>{exitLocation(proxy)}</DetailItem>
        <DetailItem label={t('Expiration time')}>
          {proxy.expires_at
            ? formatTimestampToDate(proxy.expires_at)
            : t('Never')}
        </DetailItem>
        <DetailItem label={t('Fallback mode')}>
          {t(FALLBACK_MODE_KEYS[proxy.fallback_mode] ?? 'None')}
        </DetailItem>
      </dl>
      <p className='text-muted-foreground mt-4 text-xs'>
        {t('No credentials are returned by this page.')}
      </p>
      {proxy.selectable && (
        <div className='mt-4'>
          <ProxyQualityCheck quality={props.quality} proxyId={proxy.id} />
        </div>
      )}
    </Dialog>
  )
}
