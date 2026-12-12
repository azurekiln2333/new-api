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
import { getRouteApi } from '@tanstack/react-router'
import { Plus, Trash2, Download, History } from 'lucide-react'
import { useState } from 'react'
import { Trans, useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useCodeExport } from '@/components/code-export/code-export-provider'
import { CodeManagementToolbar } from '@/components/code-management/code-toolbar'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { handleServerError } from '@/lib/handle-server-error'

import { deleteInvalidRedemptions } from '../api'
import { ERROR_MESSAGES } from '../constants'
import { useRedemptions } from './redemptions-provider'

const route = getRouteApi('/_authenticated/redemption-codes/')

export function RedemptionsPrimaryButtons() {
  const { t } = useTranslation()
  const { setOpen, triggerRefresh } = useRedemptions()
  const { exportFiltered, openHistory } = useCodeExport()
  const search = route.useSearch()
  const [showDeleteInvalidConfirm, setShowDeleteInvalidConfirm] =
    useState(false)
  const [isDeleting, setIsDeleting] = useState(false)

  const handleDeleteInvalid = async () => {
    setIsDeleting(true)
    try {
      const result = await deleteInvalidRedemptions()
      if (result.success) {
        const count = result.data || 0
        toast.success(
          t('Successfully deleted {{count}} invalid redemption codes', {
            count,
          })
        )
        triggerRefresh()
        setShowDeleteInvalidConfirm(false)
      } else {
        handleServerError(result, t(ERROR_MESSAGES.DELETE_INVALID_FAILED))
      }
    } finally {
      setIsDeleting(false)
    }
  }

  return (
    <>
      <CodeManagementToolbar
        actions={[
          {
            key: 'history',
            label: t('Create history'),
            icon: <History aria-hidden='true' />,
            onClick: openHistory,
          },
          {
            key: 'export-filtered',
            label: t('Export filtered'),
            icon: <Download aria-hidden='true' />,
            onClick: () =>
              exportFiltered({
                keyword: search.filter ?? '',
                status: search.status?.[0] ?? '',
                redemptionKind: search.kind?.[0],
                subscriptionPlanId: search.subscription_plan_id?.[0]
                  ? Number(search.subscription_plan_id[0])
                  : undefined,
              }),
          },
          {
            key: 'clean-invalid',
            label: t('Delete Invalid'),
            icon: <Trash2 className='text-destructive' aria-hidden='true' />,
            onClick: () => setShowDeleteInvalidConfirm(true),
          },
          {
            key: 'create',
            label: t('Create Code'),
            icon: <Plus aria-hidden='true' />,
            variant: 'default',
            onClick: () => setOpen('create'),
          },
        ]}
      />

      <ConfirmDialog
        destructive
        open={showDeleteInvalidConfirm}
        onOpenChange={setShowDeleteInvalidConfirm}
        handleConfirm={handleDeleteInvalid}
        isLoading={isDeleting}
        className='max-w-md'
        title={t('Delete Invalid Redemption Codes?')}
        desc={
          <>
            <Trans
              t={t}
              i18nKey='This will delete all <strong>used</strong>, <strong>disabled</strong>, and <strong>expired</strong> redemption codes.'
              components={{ strong: <strong /> }}
            />
            <br />
            {t('This action cannot be undone.')}
          </>
        }
        confirmText={t('Delete Invalid')}
      />
    </>
  )
}
