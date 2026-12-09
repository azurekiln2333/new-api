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

import { CodeDetailsDialog } from '@/components/code-export/code-details-dialog'
import { formatQuota, formatTimestampToDate } from '@/lib/format'

import { REDEMPTION_STATUSES } from '../constants'
import { isRedemptionExpired } from '../lib'
import type { Redemption } from '../types'

export function RedemptionsDetailsDialog(props: {
  redemption: Redemption
  onClose: () => void
}) {
  const { t } = useTranslation()
  const redemption = props.redemption
  const statusConfig = REDEMPTION_STATUSES[redemption.status]
  let status = statusConfig ? t(statusConfig.labelKey) : t('Unknown')
  if (isRedemptionExpired(redemption.expired_time, redemption.status)) {
    status = t('Expired')
  }

  return (
    <CodeDetailsDialog
      title={t('Redemption code details')}
      code={redemption.key}
      copyLabel={t('Copy redemption code')}
      onClose={props.onClose}
      fields={[
        { label: t('ID'), value: String(redemption.id) },
        { label: t('Name'), value: redemption.name },
        { label: t('Status'), value: `${status} (${redemption.status})` },
        {
          label: t('Type'),
          value: t(
            redemption.kind === 'subscription' ? 'Subscription' : 'Quota'
          ),
        },
        redemption.kind === 'subscription'
          ? {
              label: t('Subscription plan'),
              value:
                redemption.subscription_plan_title ||
                `#${redemption.subscription_plan_id}`,
            }
          : { label: t('Quota'), value: formatQuota(redemption.quota) },
        { label: t('Created by'), value: String(redemption.user_id) },
        {
          label: t('Created time'),
          value: formatTimestampToDate(redemption.created_time),
        },
        {
          label: t('Expiration time'),
          value: redemption.expired_time
            ? formatTimestampToDate(redemption.expired_time)
            : t('Never'),
        },
        {
          label: t('Redeemed By'),
          value: redemption.used_user_id
            ? String(redemption.used_user_id)
            : '-',
        },
        {
          label: t('Redeemed at'),
          value: formatTimestampToDate(redemption.redeemed_time),
        },
        { label: t('Redemption batch ID'), value: redemption.batch_id || '-' },
      ]}
    />
  )
}
