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
import type { ReactNode } from 'react'

import { Button } from '@/components/ui/button'

export type CodeToolbarAction = {
  key: string
  label: string
  onClick: () => void
  icon?: ReactNode
  disabled?: boolean
  variant?: 'default' | 'outline'
}

export function CodeManagementToolbar(props: { actions: CodeToolbarAction[] }) {
  return (
    <div className='flex flex-wrap gap-2'>
      {props.actions.map((action) => (
        <Button
          key={action.key}
          size='sm'
          variant={action.variant ?? 'outline'}
          disabled={action.disabled}
          onClick={action.onClick}
        >
          {action.icon}
          {action.label}
        </Button>
      ))}
    </div>
  )
}
