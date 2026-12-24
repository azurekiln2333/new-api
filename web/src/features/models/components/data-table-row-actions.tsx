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
import { useQueryClient } from '@tanstack/react-query'
import type { Row } from '@tanstack/react-table'
import {
  CircleDollarSign,
  Eye,
  EyeOff,
  Pencil,
  Plus,
  Trash2,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { RowIconActions } from '@/components/data-table'
import { useCanEditModelPricing } from '@/features/model-pricing/api'

import { handleToggleModelStatus, isModelEnabled } from '../lib'
import type { Model } from '../types'
import { ModelDeleteDialog } from './dialogs/model-delete-dialog'
import { useModels } from './models-provider'

interface DataTableRowActionsProps {
  row: Row<Model>
}

export function DataTableRowActions({ row }: DataTableRowActionsProps) {
  const { t } = useTranslation()
  const canPrice = useCanEditModelPricing()
  const model = row.original
  const { setOpen, setCurrentRow } = useModels()
  const queryClient = useQueryClient()
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false)

  const isEnabled = isModelEnabled(model)

  const handleEdit = () => {
    setCurrentRow(model)
    setOpen('update-model')
  }

  const handleToggleStatus = () => {
    handleToggleModelStatus(model.id, model.status, queryClient)
  }

  const toggleLabel = isEnabled
    ? t('Hide from model square')
    : t('Show in model square')

  const editLabel = model.id > 0 ? t('Edit') : t('Add metadata')

  return (
    <>
      <RowIconActions
        menuLabel={t('Open menu')}
        menuContentClassName='w-52'
        actions={[
          {
            id: 'edit',
            label: editLabel,
            icon:
              model.id > 0 ? (
                <Pencil className='size-4' aria-hidden='true' />
              ) : (
                <Plus className='size-4' aria-hidden='true' />
              ),
            onSelect: handleEdit,
          },
          {
            id: 'pricing',
            label: t('Pricing'),
            icon: <CircleDollarSign className='size-4' aria-hidden='true' />,
            onSelect: () => {
              setCurrentRow(model)
              setOpen('price-model')
            },
          },
          {
            id: 'toggle',
            label: toggleLabel,
            icon: isEnabled ? (
              <EyeOff className='size-4' aria-hidden='true' />
            ) : (
              <Eye className='size-4' aria-hidden='true' />
            ),
            onSelect: handleToggleStatus,
          },
          {
            id: 'delete',
            label: t('Delete'),
            icon: <Trash2 className='size-4' aria-hidden='true' />,
            destructive: true,
            onSelect: () => setDeleteConfirmOpen(true),
          },
        ].filter((action) =>
          action.id === 'delete'
            ? model.id > 0
            : action.id !== 'pricing' || canPrice
        )}
      />

      {deleteConfirmOpen && (
        <ModelDeleteDialog
          models={[model]}
          onClose={() => setDeleteConfirmOpen(false)}
        />
      )}
    </>
  )
}
