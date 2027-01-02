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
import { ChevronDown, KeyRound, Plus, Server, Upload } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

export interface AddCredentialActions {
  onCreateLocal: () => void
  onImport: () => void
  onAddCpaSource: () => void
}

/** Every way to get a credential into the list, behind one button. */
export function AddCredentialMenu(props: AddCredentialActions) {
  const { t } = useTranslation()
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger render={<Button size='sm' />}>
        <Plus aria-hidden='true' />
        {t('Add credential')}
        <ChevronDown aria-hidden='true' />
      </DropdownMenuTrigger>
      <DropdownMenuContent align='end' className='w-48'>
        <DropdownMenuItem onClick={props.onCreateLocal}>
          <KeyRound className='size-4' aria-hidden='true' />
          {t('Local account')}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={props.onImport}>
          <Upload className='size-4' aria-hidden='true' />
          {t('Import accounts')}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={props.onAddCpaSource}>
          <Server className='size-4' aria-hidden='true' />
          {t('CPA source')}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
