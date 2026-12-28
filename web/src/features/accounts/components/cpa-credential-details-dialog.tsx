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
import { Server } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { DetailItem } from '@/components/detail-item'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import {
  accountRowExpiry,
  accountRowPlan,
  accountRowStatus,
  accountRowType,
  accountRowUsage,
  accountRowUsageSupported,
} from '../lib/account-row'
import type { UnifiedAccountRow } from '../types'
import { canonicalPlatform, formatPlatformLabel } from './account-platform'
import { AccountStatusPill } from './account-status'
import { AccountUsageDisplay } from './account-usage-display'

function CopyableValue(props: { value: string; label: string }) {
  return (
    <span className='flex min-w-0 items-center gap-1'>
      <span className='min-w-0 break-all'>{props.value}</span>
      <CopyButton
        value={props.value}
        className='size-6'
        iconClassName='size-3.5'
        aria-label={props.label}
      />
    </span>
  )
}

/** Time reported by CPA; a value that is no time is shown as it came. */
function reportedTime(value: string | undefined): string {
  if (!value) return ''
  const parsed = Date.parse(value)
  return Number.isFinite(parsed)
    ? formatTimestampToDate(parsed, 'milliseconds')
    : value
}

/** Everything known about a credential kept by a CPA source. */
export function CpaCredentialDetailsDialog(props: {
  row: Extract<UnifiedAccountRow, { kind: 'cpa' }>
  /** Why the last usage refresh failed. */
  usageError?: string
  onManageSource: () => void
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { row } = props
  const credential = row.credential
  const status = accountRowStatus(row)
  const expiry = accountRowExpiry(row)
  const copyable = [
    { label: t('Credential file'), value: credential.name },
    { label: t('Auth index'), value: credential.auth_index },
    { label: t('Account ID'), value: credential.account_id },
  ]
  return (
    <Dialog
      open
      title={t('Account details')}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      footer={
        <>
          <Button variant='outline' onClick={props.onManageSource}>
            <Server aria-hidden='true' />
            {t('Manage source')}
          </Button>
          <Button variant='outline' onClick={props.onClose}>
            {t('Close')}
          </Button>
        </>
      }
    >
      <div className='space-y-4'>
        <dl className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
          <DetailItem label={t('Account')}>{row.name}</DetailItem>
          <DetailItem label={t('Status')}>
            <AccountStatusPill status={status} />
          </DetailItem>
          <DetailItem label={t('Status message')} wide>
            {credential.status_message}
          </DetailItem>
          <DetailItem label={t('Platform')}>
            {t(formatPlatformLabel(row.platform))}
          </DetailItem>
          <DetailItem label={t('Plan')}>{accountRowPlan(row)}</DetailItem>
          <DetailItem label={t('Type')}>{t(accountRowType(row))}</DetailItem>
          <DetailItem label={t('Source')}>{row.sourceName}</DetailItem>
          <DetailItem label={t('Group')}>{row.group_name}</DetailItem>
          <DetailItem label={t('Tags')}>
            {(row.tags ?? []).join(', ')}
          </DetailItem>
          <DetailItem label={t('Expires at')}>
            {expiry > 0 && formatTimestampToDate(expiry)}
          </DetailItem>
          <DetailItem label={t('Last refresh')}>
            {reportedTime(credential.last_refresh)}
          </DetailItem>
          <DetailItem label={t('Next retry')}>
            {reportedTime(credential.next_retry_after)}
          </DetailItem>
          <DetailItem label={t('Requests through CPA')}>
            {credential.success + credential.failed > 0 &&
              t('{{success}} succeeded, {{failed}} failed', {
                success: formatNumber(credential.success, locale),
                failed: formatNumber(credential.failed, locale),
              })}
          </DetailItem>
          {copyable.map((item) => (
            <DetailItem key={item.label} label={item.label} wide>
              {item.value && (
                <CopyableValue
                  value={item.value}
                  label={t('Copy {{field}}', { field: item.label })}
                />
              )}
            </DetailItem>
          ))}
        </dl>
        <section>
          <h3 className='mb-2 font-medium'>{t('Plan usage')}</h3>
          <AccountUsageDisplay
            provider={canonicalPlatform(credential.provider)}
            snapshot={accountRowUsage(row)}
            supported={accountRowUsageSupported(row)}
            errorMessage={props.usageError}
          />
        </section>
      </div>
    </Dialog>
  )
}
