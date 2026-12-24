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
import { Pencil, Trash2 } from 'lucide-react'

import { RowIconButton } from '../core/row-icon-actions'

type StaticRowActionsProps = {
  editLabel: string
  deleteLabel: string
  /** Kept for existing call sites; edit and delete are always inline icons. */
  menuLabel?: string
  onEdit: () => void
  /** Without it the row has nothing to delete and shows only the edit button. */
  onDelete?: () => void
  editDisabled?: boolean
  deleteDisabled?: boolean
  editDisabledHint?: string
  deleteDisabledHint?: string
}

export function StaticRowActions(props: StaticRowActionsProps) {
  const editBlocked = props.editDisabled === true
  const deleteBlocked = props.deleteDisabled === true
  const editTooltip =
    editBlocked && props.editDisabledHint
      ? props.editDisabledHint
      : props.editLabel
  const deleteTooltip =
    deleteBlocked && props.deleteDisabledHint
      ? props.deleteDisabledHint
      : props.deleteLabel
  return (
    <div className='-ml-1.5 flex min-w-0 flex-nowrap items-center justify-end gap-1'>
      <RowIconButton
        label={props.editLabel}
        tooltip={editTooltip}
        blocked={editBlocked}
        icon={<Pencil className='size-4' aria-hidden='true' />}
        onSelect={props.onEdit}
      />
      {props.onDelete && (
        <RowIconButton
          label={props.deleteLabel}
          tooltip={deleteTooltip}
          blocked={deleteBlocked}
          destructive
          icon={<Trash2 className='size-4' aria-hidden='true' />}
          onSelect={props.onDelete}
        />
      )}
    </div>
  )
}
