import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { DetailItem } from '@/components/detail-item'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { useProxyDisplayLabel } from '@/features/proxies/hooks/use-proxy-display-label'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import type { CNBOrganization } from '../cnb-types'
import {
  accountPlanLabel,
  accountTypeLabel,
  localAccountStatus,
} from '../lib/account-row'
import type { Account } from '../types'
import { formatPlatformLabel } from './account-platform'
import { AccountStatusPill } from './account-status'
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
  const cnb = props.cnb
  const proxyLabel = useProxyDisplayLabel(account.proxy_id)
  let proxy = ''
  if (account.proxy_pending) proxy = t('Pending')
  else if (account.proxy_id !== null) {
    proxy = proxyLabel.label || formatNumber(account.proxy_id, locale)
  }
  const switched = (on: boolean) => (on ? t('Enabled') : t('Disabled'))
  const email = (account.email ?? '').trim()
  // The name is already the email for most credentials; one fact shows once.
  const emailAdds =
    email && email.toLowerCase() !== account.name.trim().toLowerCase()
  // An empty metadata object says nothing, so the whole section stays away.
  const metadataText = account.extra_json ?? JSON.stringify(account.extra)
  const hasMetadata =
    Boolean(metadataText?.trim()) && metadataText.trim() !== '{}'
  const times = [
    { label: t('Expires at'), value: account.expires_at },
    { label: t('Last used'), value: account.last_used_at },
    { label: t('Rate limited at'), value: account.rate_limited_at },
    { label: t('Rate limit reset'), value: account.rate_limit_reset_at },
    { label: t('Overload until'), value: account.overload_until },
    {
      label: t('Temporarily unavailable until'),
      value: account.temp_unschedulable_until,
    },
    { label: t('Usage updated'), value: account.usage_fetched_at },
    { label: t('Created'), value: account.created_time },
    { label: t('Updated'), value: account.updated_time },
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
      <dl className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
        <DetailItem label={t('Name')}>{account.name}</DetailItem>
        <DetailItem label={t('Status')}>
          <AccountStatusPill status={localAccountStatus(account, cnb)} />
        </DetailItem>
        <DetailItem
          label={t('Status message')}
          wide
          className='text-destructive'
        >
          {account.error_message}
        </DetailItem>
        <DetailItem label={t('Reason')} wide>
          {account.temp_unschedulable_reason}
        </DetailItem>
        {emailAdds && (
          <DetailItem label={t('Email')}>{email}</DetailItem>
        )}
        <DetailItem label={t('Plan')}>
          {accountPlanLabel(account.plan_type)}
        </DetailItem>
        <DetailItem label={t('Platform')}>
          {t(formatPlatformLabel(account.platform))}
        </DetailItem>
        <DetailItem label={t('Type')}>
          {t(accountTypeLabel(account.type))}
        </DetailItem>
        <DetailItem label={t('Notes')} wide>
          {account.notes}
        </DetailItem>
        <DetailItem label={t('Proxy')}>{proxy}</DetailItem>
        <DetailItem label={t('Schedulable')}>
          {switched(account.schedulable)}
        </DetailItem>
        <DetailItem label={t('Priority')}>
          {formatNumber(account.priority, locale)}
        </DetailItem>
        <DetailItem label={t('Concurrency')}>
          {formatNumber(account.concurrency, locale)}
        </DetailItem>
        <DetailItem label={t('Rate multiplier')}>
          {formatNumber(account.rate_multiplier, locale)}
        </DetailItem>
        <DetailItem label={t('Pause on account expiry')}>
          {switched(account.auto_pause_on_expired)}
        </DetailItem>
        {times.map((time) => (
          <DetailItem key={time.label} label={time.label}>
            {time.value ? formatTimestampToDate(time.value) : ''}
          </DetailItem>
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
      {hasMetadata && (
        <section className='mt-4 space-y-2'>
          <h3 className='font-medium'>{t('Metadata')}</h3>
          <pre className='bg-muted max-h-64 overflow-y-auto rounded-md p-3 font-mono text-xs break-all whitespace-pre-wrap'>
            {metadataText}
          </pre>
        </section>
      )}
      <section className='mt-4'>
        <h3 className='mb-2 font-medium'>{t('Plan usage')}</h3>
        <AccountUsageCell account={account} />
      </section>
      {cnb ? (
        <section className='mt-4 space-y-2' aria-label={t('CNB organization')}>
          <h3 className='font-medium'>{t('CNB organization')}</h3>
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
    </Dialog>
  )
}
