import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import { proxyAvailabilityLabel } from '../lib/proxy-availability'
import {
  isManagedEngineListener,
  proxyEndpointLabel,
} from '../lib/proxy-display'
import type { ProxyView } from '../types'

export function ProxyDetailsDialog(props: {
  proxy: ProxyView
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const proxy = props.proxy
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const status = t(proxyAvailabilityLabel(proxy))
  const managed = isManagedEngineListener(proxy)
  const displayName = managed
    ? t('Engine listener #{{id}}', { id: proxy.node_id ?? 0 })
    : proxy.name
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
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Name')}</dt>
          <dd className='mt-1 font-medium'>{displayName}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Status')}</dt>
          <dd className='mt-1'>{status}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Proxy')}</dt>
          <dd className='mt-1 flex items-center gap-1 font-mono text-sm break-all'>
            <span>{proxyEndpointLabel(proxy)}</span>
            <CopyButton
              value={proxyEndpointLabel(proxy)}
              aria-label={t('Copy proxy address')}
            />
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Protocol')}</dt>
          <dd className='mt-1'>{proxy.protocol}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Username')}</dt>
          <dd className='mt-1'>
            {proxy.username_configured ? t('Configured') : t('Not configured')}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Password')}</dt>
          <dd className='mt-1'>
            {proxy.password_configured ? t('Configured') : t('Not configured')}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>
            {t('Bound accounts')}
          </dt>
          <dd className='mt-1'>
            {formatNumber(proxy.bound_account_count, locale)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Last checked')}</dt>
          <dd className='mt-1'>
            {proxy.last_checked_at
              ? formatTimestampToDate(proxy.last_checked_at)
              : t('Never')}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Latency')}</dt>
          <dd className='mt-1'>
            {proxy.last_latency_ms === null
              ? t('Not checked')
              : `${formatNumber(proxy.last_latency_ms, locale)} ms`}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Exit IP')}</dt>
          <dd className='mt-1 font-mono'>{proxy.last_exit_ip || '—'}</dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>{t('Country')}</dt>
          <dd className='mt-1'>
            {[proxy.last_country, proxy.last_region, proxy.last_city]
              .filter(Boolean)
              .join(', ') || '—'}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>
            {t('Expiration time')}
          </dt>
          <dd className='mt-1'>
            {proxy.expires_at
              ? formatTimestampToDate(proxy.expires_at)
              : t('Never')}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground text-xs'>
            {t('Fallback mode')}
          </dt>
          <dd className='mt-1'>
            {t(
              { proxy: 'Backup proxy', direct: 'Direct', none: 'None' }[
                proxy.fallback_mode
              ] ?? 'None'
            )}
          </dd>
        </div>
      </dl>
      <p className='text-muted-foreground text-xs'>
        {managed
          ? t(
              'Generated from a node subscription and managed by the proxy engine.'
            )
          : t('No credentials are returned by this page.')}
      </p>
    </Dialog>
  )
}
