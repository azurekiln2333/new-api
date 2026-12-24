import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { useProxyDisplayLabel } from '@/features/proxies/hooks/use-proxy-display-label'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import { cnbStatusPresentation } from '../cnb-presentation'
import type { CNBOrganization } from '../cnb-types'
import type { Account } from '../types'
import { AccountUsageCell } from './account-usage-cell'
import { CNBOrganizationDetails } from './cnb-organization-details'

export function AccountsDetailsDialog(props: {
  account: Account
  /** CNB organization projection; present only for platform='cnb' accounts. */
  cnb?: CNBOrganization
  onEditCnb?: (organization: CNBOrganization) => void
  onDeleteCnb?: (organization: CNBOrganization) => void
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const account = props.account
  let status = t('Error')
  if (account.status === 'active') status = t('Active')
  if (account.status === 'disabled') status = t('Disabled')
  let proxy = t('None')
  const proxyLabel = useProxyDisplayLabel(account.proxy_id)
  if (account.proxy_pending) proxy = t('Pending')
  else if (account.proxy_id !== null) {
    proxy = proxyLabel.label || formatNumber(account.proxy_id, locale)
  }
  const cnb = props.cnb
  const cnbStatus = cnb
    ? cnbStatusPresentation(cnb.status, cnb.enabled, cnb.conflict === true)
    : undefined
  if (cnbStatus) {
    status = t(cnbStatus.label)
  }
  const fields = [
    { label: t('Name'), value: account.name },
    { label: t('Platform'), value: account.platform },
    { label: t('Type'), value: account.type },
    { label: t('Status'), value: status },
    { label: t('Notes'), value: account.notes || '-' },
    {
      label: t('Concurrency'),
      value: formatNumber(account.concurrency, locale),
    },
    { label: t('Priority'), value: formatNumber(account.priority, locale) },
    {
      label: t('Rate multiplier'),
      value: formatNumber(account.rate_multiplier, locale),
    },
    {
      label: t('Schedulable'),
      value: account.schedulable ? t('Enabled') : t('Disabled'),
    },
    { label: t('Proxy'), value: proxy },
    {
      label: t('Pause on account expiry'),
      value: account.auto_pause_on_expired ? t('Enabled') : t('Disabled'),
    },
    { label: t('Created'), value: formatTimestampToDate(account.created_time) },
    { label: t('Updated'), value: formatTimestampToDate(account.updated_time) },
    {
      label: t('Expires'),
      value: account.expires_at
        ? formatTimestampToDate(account.expires_at)
        : t('Never'),
    },
    {
      label: t('Last used'),
      value: account.last_used_at
        ? formatTimestampToDate(account.last_used_at)
        : '-',
    },
    {
      label: t('Rate limited at'),
      value: account.rate_limited_at
        ? formatTimestampToDate(account.rate_limited_at)
        : '-',
    },
    {
      label: t('Rate limit reset'),
      value: account.rate_limit_reset_at
        ? formatTimestampToDate(account.rate_limit_reset_at)
        : '-',
    },
    {
      label: t('Overload until'),
      value: account.overload_until
        ? formatTimestampToDate(account.overload_until)
        : '-',
    },
    {
      label: t('Temporarily unavailable until'),
      value: account.temp_unschedulable_until
        ? formatTimestampToDate(account.temp_unschedulable_until)
        : '-',
    },
    {
      label: t('Usage updated'),
      value: account.usage_fetched_at
        ? formatTimestampToDate(account.usage_fetched_at)
        : '-',
    },
  ]
  return (
    <Dialog
      open
      title={t('Account details')}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      footer={
        <Button variant='outline' onClick={props.onClose}>
          {t('Close')}
        </Button>
      }
    >
      <dl className='grid grid-cols-1 gap-3 text-sm sm:grid-cols-2'>
        {fields.map((field) => (
          <div key={field.label} className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{field.label}</dt>
            <dd className='mt-1 break-words'>{field.value}</dd>
          </div>
        ))}
      </dl>
      <div className='mt-4 flex items-center gap-2 text-sm'>
        <span>
          {t('ID')}: {account.id}
        </span>
        <CopyButton
          value={String(account.id)}
          aria-label={t('Copy account ID')}
        />
      </div>
      <section className='mt-4 space-y-2'>
        <h3 className='font-medium'>{t('Credentials')}</h3>
        <dl className='grid grid-cols-1 gap-2 text-sm sm:grid-cols-2'>
          {Object.keys(account.credentials_masked).map((key) => (
            <div key={key} className='min-w-0'>
              <dt className='text-muted-foreground break-all'>{key}</dt>
              <dd>{t('Configured')}</dd>
            </div>
          ))}
        </dl>
      </section>
      <section className='mt-4 space-y-2'>
        <h3 className='font-medium'>{t('Metadata')}</h3>
        <pre className='bg-muted max-h-64 overflow-y-auto rounded-md p-3 font-mono text-xs break-all whitespace-pre-wrap'>
          {account.extra_json ?? JSON.stringify(account.extra)}
        </pre>
      </section>
      <section className='mt-4'>
        <h3 className='mb-2 font-medium'>{t('Plan usage')}</h3>
        <AccountUsageCell account={account} />
      </section>
      {cnb && cnbStatus ? (
        <section className='mt-4 space-y-2' aria-label={t('CNB organization')}>
          <div className='flex flex-wrap items-center gap-2'>
            <h3 className='font-medium'>{t('CNB organization')}</h3>
            <StatusBadge
              label={t(cnbStatus.label)}
              variant={cnbStatus.variant}
              copyable={false}
            />
          </div>
          {cnb.repo ? (
            <p className='text-muted-foreground text-sm break-all'>
              {t('Repository')}: {cnb.repo}
            </p>
          ) : null}
          <CNBOrganizationDetails
            organization={cnb}
            callbackURL={`${window.location.origin}/api/account/cnb/register`}
            onEdit={props.onEditCnb}
            onDelete={props.onDeleteCnb}
          />
        </section>
      ) : null}
      {account.temp_unschedulable_reason && (
        <p className='text-muted-foreground mt-3 break-words'>
          {account.temp_unschedulable_reason}
        </p>
      )}
      {account.error_message && (
        <p role='alert' className='text-destructive mt-3 break-words'>
          {account.error_message}
        </p>
      )}
    </Dialog>
  )
}
