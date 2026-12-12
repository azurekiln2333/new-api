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
import { useMutation } from '@tanstack/react-query'
import type { Row } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useCodeExport } from '@/components/code-export/code-export-provider'
import { CodeManagementRowActions } from '@/components/code-management/code-row-actions'
import { createServerError } from '@/lib/server-error-message'

import { updateRedemptionStatus } from '../api'
import { REDEMPTION_STATUS, SUCCESS_MESSAGES } from '../constants'
import { isRedemptionExpired } from '../lib'
import { redemptionSchema } from '../types'
import { useRedemptions } from './redemptions-provider'

interface DataTableRowActionsProps<TData> {
  row: Row<TData>
}

export function DataTableRowActions<TData>(
  props: DataTableRowActionsProps<TData>
) {
  const { t } = useTranslation()
  const redemption = redemptionSchema.parse(props.row.original)
  const { setOpen, setCurrentRow, triggerRefresh } = useRedemptions()
  const { exportIds } = useCodeExport()
  const enabled = redemption.status === REDEMPTION_STATUS.ENABLED
  const used = redemption.status === REDEMPTION_STATUS.USED
  const expired = isRedemptionExpired(
    redemption.expired_time,
    redemption.status
  )

  const statusUpdate = useMutation({
    mutationFn: async (status: number) => {
      const result = await updateRedemptionStatus(redemption.id, status)
      if (!result.success) throw createServerError(result)
    },
    onSuccess: (_, status) => {
      toast.success(
        t(
          status === REDEMPTION_STATUS.DISABLED
            ? SUCCESS_MESSAGES.REDEMPTION_DISABLED
            : SUCCESS_MESSAGES.REDEMPTION_ENABLED
        )
      )
      triggerRefresh()
    },
  })

  const edit = () => {
    setCurrentRow(redemption)
    setOpen('update')
  }
  const canEdit = !used && !expired
  const canToggle = !used && !expired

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
      enabled={enabled}
      editDisabled={!canEdit || statusUpdate.isPending}
      toggleDisabled={statusUpdate.isPending}
      onEdit={edit}
      onToggle={
        canToggle
          ? () =>
              statusUpdate.mutate(
                enabled ? REDEMPTION_STATUS.DISABLED : REDEMPTION_STATUS.ENABLED
              )
          : undefined
      }
      onDownload={() => exportIds([redemption.id])}
      onDelete={() => {
        setCurrentRow(redemption)
        setOpen('delete')
      }}
    />
  )
}
