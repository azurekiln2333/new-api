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
import { Download, MoreHorizontal, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Spinner } from '@/components/ui/spinner'

import {
  AddCredentialMenu,
  type AddCredentialActions,
} from './add-credential-menu'

export interface UsageRefreshProgress {
  running: boolean
  done: number
  total: number
  failed: number
}

/** Page actions: refresh what is listed, add a credential, and the rest. */
export function AccountsHeaderActions(props: {
  progress: UsageRefreshProgress | null
  refreshDisabled: boolean
  onRefresh: () => void
  add: AddCredentialActions
  exportDisabled: boolean
  onExport: () => void
}) {
  const { t } = useTranslation()
  const running = props.progress?.running === true
  return (
    <div className='flex flex-wrap items-center gap-2'>
      <Button
        size='sm'
        variant='outline'
        disabled={running || props.refreshDisabled}
        onClick={props.onRefresh}
      >
        {running ? (
          <Spinner aria-hidden='true' />
        ) : (
          <RefreshCw aria-hidden='true' />
        )}
        {running
          ? t('Refreshing usage {{done}}/{{total}}', {
              done: props.progress?.done,
              total: props.progress?.total,
            })
          : t('Refresh usage')}
      </Button>
      <AddCredentialMenu {...props.add} />
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger
          render={<Button size='sm' variant='outline' aria-label={t('More')} />}
        >
          <MoreHorizontal aria-hidden='true' />
        </DropdownMenuTrigger>
        <DropdownMenuContent align='end' className='w-48'>
          <DropdownMenuItem
            disabled={props.exportDisabled}
            onClick={props.onExport}
          >
            <Download className='size-4' aria-hidden='true' />
            {t('Export accounts')}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
