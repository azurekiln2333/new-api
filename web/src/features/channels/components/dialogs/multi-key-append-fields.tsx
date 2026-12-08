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

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

export type KeyAppendDraft = {
  id: number
  key: string
  name: string
  remark: string
}

export function MultiKeyAppendFields(props: {
  drafts: KeyAppendDraft[]
  disabled: boolean
  onChange: (
    id: number,
    field: 'key' | 'name' | 'remark',
    value: string
  ) => void
  onAdd: () => void
  onRemove: (id: number) => void
}) {
  const { t } = useTranslation()
  return (
    <div className='grid max-h-[55dvh] gap-4 overflow-y-auto pr-1'>
      {props.drafts.map((draft, index) => (
        <fieldset
          key={draft.id}
          className='grid gap-2 rounded-md border p-3'
          disabled={props.disabled}
        >
          <legend className='px-1 text-sm'>
            {t('Upstream Key')} {index + 1}
          </legend>
          <Label htmlFor={`append-key-${draft.id}`}>{t('Upstream Key')}</Label>
          <Textarea
            id={`append-key-${draft.id}`}
            autoComplete='off'
            spellCheck={false}
            rows={2}
            value={draft.key}
            onChange={(event) =>
              props.onChange(draft.id, 'key', event.target.value)
            }
          />
          <Label htmlFor={`append-name-${draft.id}`}>
            {t('Name')} · {t('Optional')}
          </Label>
          <Input
            id={`append-name-${draft.id}`}
            value={draft.name}
            onChange={(event) =>
              props.onChange(draft.id, 'name', event.target.value)
            }
          />
          <Label htmlFor={`append-remark-${draft.id}`}>
            {t('Remark')} · {t('Optional')}
          </Label>
          <Textarea
            id={`append-remark-${draft.id}`}
            rows={2}
            value={draft.remark}
            onChange={(event) =>
              props.onChange(draft.id, 'remark', event.target.value)
            }
          />
          <Button
            type='button'
            variant='ghost'
            className='justify-self-end'
            disabled={props.disabled || props.drafts.length === 1}
            aria-label={`${t('Remove')} ${index + 1}`}
            onClick={() => props.onRemove(draft.id)}
          >
            {t('Remove')}
          </Button>
        </fieldset>
      ))}
      <Button
        type='button'
        variant='outline'
        disabled={props.disabled || props.drafts.length >= 100}
        onClick={props.onAdd}
      >
        {t('Add Row')}
      </Button>
    </div>
  )
}
