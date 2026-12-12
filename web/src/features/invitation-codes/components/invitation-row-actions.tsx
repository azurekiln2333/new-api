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

import { CodeManagementRowActions } from '@/components/code-management/code-row-actions'

import type { Invitation } from '../api'

export function InvitationRowActions(props: {
  invitation: Invitation
  updatePending: boolean
  onEdit: () => void
  onToggle: () => void
  onDownload: () => void
  onDelete: () => void
}) {
  const { t } = useTranslation()
  const used = props.invitation.status === 3
  return (
    <CodeManagementRowActions
      labels={{
        edit: t('Edit'),
        enable: t('Enable'),
        disable: t('Disable'),
        download: t('Download'),
        delete: t('Delete'),
        menu: t('Open menu'),
      }}
      enabled={props.invitation.status === 1}
      editDisabled={used || props.updatePending}
      toggleDisabled={used || props.updatePending}
      onEdit={props.onEdit}
      onToggle={props.onToggle}
      onDownload={props.onDownload}
      onDelete={props.onDelete}
    />
  )
}
