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
import { getCodeVisualState } from '@/components/code-management/code-visual-state'
import { formatTimestampToDate } from '@/lib/format'

import type { Invitation } from '../api'
import { InvitationLinkCopyButton } from './invitation-link-copy-button'

export function InvitationDetailsDialog(props: {
  invitation: Invitation
  onClose: () => void
}) {
  const { t } = useTranslation()
  const invitation = props.invitation
  const status = t(getCodeVisualState(invitation, true).labelKey)

  return (
    <CodeDetailsDialog
      title={t('Invitation code details')}
      code={invitation.key}
      copyLabel={t('Copy invitation code')}
      codeActions={
        <InvitationLinkCopyButton
          code={invitation.key}
          tooltip={t('Copy invitation link')}
        />
      }
      onClose={props.onClose}
      fields={[
        { label: t('ID'), value: String(invitation.id) },
        { label: t('Name'), value: invitation.name },
        { label: t('Status'), value: `${status} (${invitation.status})` },
        { label: t('Created by'), value: String(invitation.user_id) },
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
