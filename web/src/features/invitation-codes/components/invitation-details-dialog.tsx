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
import { formatTimestampToDate } from '@/lib/format'

import type { Invitation } from '../api'

export function InvitationDetailsDialog(props: {
  invitation: Invitation
  onClose: () => void
}) {
  const { t } = useTranslation()
  const invitation = props.invitation
  let status = t('Unknown')
  if (invitation.status === 3) {
    status = t('Used')
  } else if (invitation.status === 2) {
    status = t('Disabled')
  } else if (invitation.status === 1) {
    status =
      invitation.expired_time > 0 &&
      invitation.expired_time <= Date.now() / 1000
        ? t('Expired')
        : t('Unused')
  }

  return (
    <CodeDetailsDialog
      title={t('Invitation code details')}
      code={invitation.key}
      copyLabel={t('Copy invitation code')}
      onClose={props.onClose}
      fields={[
        { label: t('ID'), value: String(invitation.id) },
        { label: t('Name'), value: invitation.name },
        { label: t('Status'), value: `${status} (${invitation.status})` },
        { label: t('Created by'), value: String(invitation.user_id) },,
        {
          label: t('Created time'),
          value: formatTimestampToDate(invitation.created_time),
        },
        {
          label: t('Expiration time'),
          value: invitation.expired_time
            ? formatTimestampToDate(invitation.expired_time)
            : t('Never'),
        },
        {
          label: t('Used by'),
          value: invitation.used_user_id
            ? String(invitation.used_user_id)
            : '-',
        },
        {
          label: t('Used time'),
          value: formatTimestampToDate(invitation.used_time),
        },
      ]}
    />
  )
}
