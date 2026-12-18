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
import { zodResolver } from '@hookform/resolvers/zod'
import { Loader2 } from 'lucide-react'
import { useId } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import type { z } from 'zod'

import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'

import { keyRoutingPolicySchema } from '../../lib/key-routing-policy'

export function KeyRoutingPolicyEditor(props: {
  priority: number | null
  weight: number | null
  description: string
  priorityLabel?: string
  weightLabel?: string
  isSaving: boolean
  onCancel: () => void
  onSave: (priority: number | null, weight: number | null) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const form = useForm<z.infer<typeof keyRoutingPolicySchema>>({
    resolver: zodResolver(keyRoutingPolicySchema),
    mode: 'onChange',
    defaultValues: {
      priority: props.priority === null ? '' : String(props.priority),
      weight: props.weight === null ? '' : String(props.weight),
    },
  })
  const values = form.watch()
  const priority = values.priority === '' ? null : Number(values.priority)
  const weight = values.weight === '' ? null : Number(values.weight)
  const unchanged = priority === props.priority && weight === props.weight
  const errors = form.formState.errors

  return (
    <div className='space-y-4'>
      <p className='text-muted-foreground text-sm'>{props.description}</p>
      <FieldGroup className='gap-4'>
        <Field data-invalid={!!errors.priority} data-disabled={props.isSaving}>
          <FieldLabel htmlFor={`${id}-priority`}>
            {props.priorityLabel ?? t('Priority')}
          </FieldLabel>
          <Input
            {...form.register('priority')}
            id={`${id}-priority`}
            disabled={props.isSaving}
            aria-invalid={!!errors.priority}
            aria-describedby={
              errors.priority
                ? `${id}-priority-help ${id}-priority-error`
                : `${id}-priority-help`
            }
          />
          <FieldDescription id={`${id}-priority-help`} className='text-xs'>
            {t('Enter a safe integer or leave blank for the default.')}
          </FieldDescription>
          <FieldError id={`${id}-priority-error`}>
            {errors.priority && t('Priority must be a safe integer.')}
          </FieldError>
        </Field>
        <Field data-invalid={!!errors.weight} data-disabled={props.isSaving}>
          <FieldLabel htmlFor={`${id}-weight`}>
            {props.weightLabel ?? t('Weight')}
          </FieldLabel>
          <Input
            {...form.register('weight')}
            id={`${id}-weight`}
            inputMode='numeric'
            disabled={props.isSaving}
            aria-invalid={!!errors.weight}
            aria-describedby={
              errors.weight
                ? `${id}-weight-help ${id}-weight-error`
                : `${id}-weight-help`
            }
          />
          <FieldDescription id={`${id}-weight-help`} className='text-xs'>
            {t(
              'Enter an integer from 0 to 1000000, or leave blank for the default.'
            )}
          </FieldDescription>
          <FieldError id={`${id}-weight-error`}>
            {errors.weight &&
              t('Weight must be an integer between 0 and 1000000.')}
          </FieldError>
        </Field>
      </FieldGroup>
      <div className='flex flex-wrap justify-end gap-2'>
        <Button
          type='button'
          variant='outline'
          disabled={props.isSaving}
          onClick={props.onCancel}
        >
          {t('Cancel')}
        </Button>
        <Button
          type='button'
          disabled={props.isSaving || !form.formState.isValid || unchanged}
          onClick={() => {
            if (props.isSaving) return
            void form.handleSubmit((draft) => {
              props.onSave(
                draft.priority === '' ? null : Number(draft.priority),
                draft.weight === '' ? null : Number(draft.weight)
              )
            })()
          }}
        >
          {props.isSaving && (
            <Loader2 className='mr-2 size-4 animate-spin' aria-hidden />
          )}
          {t('Save')}
        </Button>
      </div>
    </div>
  )
}
