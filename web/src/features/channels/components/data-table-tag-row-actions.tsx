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
import { Power, PowerOff, Pencil, Tag } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { RowIconActions } from '@/components/data-table'

import { handleEnableTagChannels, handleDisableTagChannels } from '../lib'
import type { Channel } from '../types'
import { useChannels } from './channels-provider'

interface DataTableTagRowActionsProps {
  row: Row<Channel & { tag?: string }>
}

export function DataTableTagRowActions({ row }: DataTableTagRowActionsProps) {
  const { t } = useTranslation()
  const tag = row.original.tag
  const { setOpen, setCurrentTag } = useChannels()
  const queryClient = useQueryClient()

  if (!tag) return null

  const handleEnableAll = () => {
    handleEnableTagChannels(tag, queryClient)
  }

  const handleDisableAll = () => {
    handleDisableTagChannels(tag, queryClient)
  }

  const handleBatchEdit = () => {
    setCurrentTag(tag)
    setOpen('tag-batch-edit')
  }

  const handleEditTag = () => {
    setCurrentTag(tag)
    setOpen('edit-tag')
  }

  return (
    <RowIconActions
      menuLabel={t('Open menu')}
      actions={[
        {
          id: 'edit-tag',
          label: t('Edit Tag'),
          icon: <Tag className='size-4' aria-hidden='true' />,
          onSelect: handleEditTag,
        },
        {
          id: 'batch-edit',
          label: t('Batch Edit'),
          icon: <Pencil className='size-4' aria-hidden='true' />,
          onSelect: handleBatchEdit,
        },
        {
          id: 'enable-all',
          label: t('Enable All'),
          icon: <Power className='size-4' aria-hidden='true' />,
          onSelect: handleEnableAll,
        },
        {
          id: 'disable-all',
          label: t('Disable All'),
          icon: <PowerOff className='size-4' aria-hidden='true' />,
          destructive: true,
          onSelect: handleDisableAll,
        },
      ]}
    />
  )
}
