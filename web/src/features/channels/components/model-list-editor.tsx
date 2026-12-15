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
import {
  type ComponentProps,
  useEffect,
  useId,
  useLayoutEffect,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { MultiSelect } from '@/components/multi-select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

type ModelListEditorProps = ComponentProps<typeof MultiSelect> & {
  onInvalidChange: (invalid: boolean) => void
  rejectCommas?: boolean
  'aria-describedby'?: string
  'aria-invalid'?: boolean
  'data-form-root'?: string
}

type ModelListValidation =
  | { valid: true; models: string[] }
  | {
      valid: false
      error:
        | 'Invalid JSON'
        | 'Models must be a JSON array of unique non-empty strings'
        | 'Model names cannot contain commas'
    }

function validateModelListJson(
  value: string,
  rejectCommas: boolean
): ModelListValidation {
  let parsed: unknown
  try {
    parsed = JSON.parse(value)
  } catch {
    return { valid: false, error: 'Invalid JSON' }
  }
  if (!Array.isArray(parsed)) {
    return {
      valid: false,
      error: 'Models must be a JSON array of unique non-empty strings',
    }
  }
  const models: string[] = []
  for (const model of parsed) {
    if (typeof model !== 'string' || !model.trim()) {
      return {
        valid: false,
        error: 'Models must be a JSON array of unique non-empty strings',
      }
    }
    models.push(model.trim())
  }
  if (new Set(models).size !== models.length) {
    return {
      valid: false,
      error: 'Models must be a JSON array of unique non-empty strings',
    }
  }
  if (rejectCommas && models.some((model) => model.includes(','))) {
    return { valid: false, error: 'Model names cannot contain commas' }
  }
  return { valid: true, models }
}

/** Both modes edit the same ordered list; invalid JSON never replaces it. */
export function ModelListEditor(props: ModelListEditorProps) {
  const { t } = useTranslation()
  const {
    onInvalidChange,
    rejectCommas = false,
    'aria-describedby': describedBy,
    'aria-invalid': fieldInvalid,
    'data-form-root': formRoot,
    ...pickerProps
  } = props
  const errorId = useId()
  const [mode, setMode] = useState<'picker' | 'json'>('picker')
  const [draft, setDraft] = useState<{
    value: string
    models: string
  } | null>(null)
  const modelsSnapshot = JSON.stringify(props.selected)
  const draftMatchesSelection = draft?.models === modelsSnapshot
  // Discovery, mapping and other list actions replace the canonical selection.
  // Ignore a stale raw draft immediately, then clear it after the committed
  // selection has rendered so state is not updated during render.
  const jsonValue = draftMatchesSelection
    ? draft.value
    : JSON.stringify(props.selected, null, 2)

  useEffect(() => {
    if (draft && !draftMatchesSelection) {
      setDraft(null)
    }
  }, [draft, draftMatchesSelection])

  const validation = validateModelListJson(jsonValue, rejectCommas)
  const invalid = mode === 'json' && !validation.valid
  const description = [describedBy, invalid ? errorId : undefined]
    .filter(Boolean)
    .join(' ')

  useLayoutEffect(() => {
    onInvalidChange(invalid)
  }, [invalid, onInvalidChange])

  return (
    <Tabs
      value={mode}
      onValueChange={(value) => {
        if (value !== 'picker' && value !== 'json') return
        if (value === mode || props.disabled || (value === 'picker' && invalid)) {
          return
        }
        setDraft(null)
        setMode(value)
      }}
      className='space-y-2'
    >
      <TabsList aria-label={t('Models')}>
        <TabsTrigger value='picker' disabled={props.disabled || invalid}>
          {t('Picker')}
        </TabsTrigger>
        <TabsTrigger value='json' disabled={props.disabled}>
          {t('JSON')}
        </TabsTrigger>
      </TabsList>
      <TabsContent value='picker'>
        <MultiSelect {...pickerProps} />
      </TabsContent>
      <TabsContent value='json' className='space-y-2'>
        <JsonCodeEditor
          id={props.id}
          value={jsonValue}
          onChange={(value) => {
            const next = validateModelListJson(value, rejectCommas)
            onInvalidChange(!next.valid)
            setDraft({
              value,
              models: next.valid ? JSON.stringify(next.models) : modelsSnapshot,
            })
            if (next.valid && JSON.stringify(next.models) !== modelsSnapshot) {
              props.onChange(next.models)
            }
          }}
          disabled={props.disabled}
          ariaLabel={t('Models')}
          aria-invalid={invalid || fieldInvalid}
          aria-describedby={description || undefined}
          data-form-root={formRoot}
          placeholder='["gpt-4o", "claude-sonnet-4"]'
          heightClassName='h-48 min-h-48 max-h-48'
        />
        {invalid && !validation.valid && (
          <p id={errorId} role='alert' className='text-destructive text-sm'>
            {t(validation.error)}
          </p>
        )}
      </TabsContent>
    </Tabs>
  )
}
