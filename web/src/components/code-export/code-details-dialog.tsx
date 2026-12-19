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
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'

/** Read-only code details shared by redemption and invitation management. */
export function CodeDetailsDialog(props: {
  title: string
  code: string
  copyLabel: string
  fields: { label: string; value: string }[]
  /** Extra control rendered beside the copy button, e.g. a share link. */
  codeActions?: ReactNode
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={props.title}
      contentClassName='sm:max-w-xl'
    >
      <dl className='grid min-w-0 gap-4 sm:grid-cols-2'>
        <div className='min-w-0 sm:col-span-2'>
          <dt className='text-muted-foreground text-xs'>{t('Full Code')}</dt>
          <dd className='mt-1 flex min-w-0 items-start gap-2'>
            <span className='min-w-0 flex-1 font-mono text-sm wrap-anywhere'>
              {props.code}
            </span>
            <CopyButton value={props.code} aria-label={props.copyLabel} />
            {props.codeActions}
          </dd>
        </div>
        {props.fields.map((field) => (
          <div key={field.label} className='min-w-0'>
            <dt className='text-muted-foreground text-xs'>{field.label}</dt>
            <dd className='mt-1 text-sm wrap-anywhere whitespace-pre-wrap'>
              {field.value}
            </dd>
          </div>
        ))}
      </dl>
    </Dialog>
  )
}
