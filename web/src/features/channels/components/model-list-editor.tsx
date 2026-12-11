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
  useEffect,
  useEffectEvent,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
} from 'react'
import { useTranslation } from 'react-i18next'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { MultiSelect } from '@/components/multi-select'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { FieldSet } from '@/components/ui/field'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { cn } from '@/lib/utils'

export type ModelListEditorProps = ComponentProps<typeof MultiSelect> &
  Pick<ComponentProps<'input'>, 'aria-describedby' | 'aria-invalid'> & {
    onInvalidChange: (invalid: boolean) => void
    ariaLabel?: string
    rejectCommas?: boolean
    'data-form-root'?: string
    'data-slot'?: string
  }

type ModelListValidation =
  | { models: string[]; error: null }
  | { models: null; error: 'syntax' | 'models' | 'commas' }

function parseModelListJson(
  value: string,
  rejectCommas: boolean
): ModelListValidation {
  let parsed: unknown
  try {
    parsed = JSON.parse(value)
  } catch {
    return { models: null, error: 'syntax' }
  }
  if (!Array.isArray(parsed)) {
    return { models: null, error: 'models' }
  }

  const models: string[] = []
  const seen = new Set<string>()
  for (const value of parsed) {
    if (typeof value !== 'string') {
      return { models: null, error: 'models' }
    }
    const model = value.trim()
    if (!model || seen.has(model)) {
      return { models: null, error: 'models' }
    }
    if (rejectCommas && model.includes(',')) {
      return { models: null, error: 'commas' }
    }
    seen.add(model)
    models.push(model)
  }
  return { models, error: null }
}

/** Alternate views of the same controlled, ordered model selection. */
export function ModelListEditor(props: ModelListEditorProps) {
  const { t } = useTranslation()
  const editorId = useId()
  const inputId = props.id ?? `${editorId}-models`
  const errorId = `${editorId}-error`
  const dataFormRoot = props['data-form-root']
  const rootRef = useRef<HTMLFieldSetElement>(null)
  const [mode, setMode] = useState<'picker' | 'json'>('picker')
  const [draft, setDraft] = useState<{
    selection: string
    value: string
  } | null>(null)
  const selection = JSON.stringify(props.selected)
  // Equal arrays from a refetch are not external edits. A genuinely changed
  // selection wins immediately, without rendering the previous draft/error.
  const effectiveDraft = draft?.selection === selection ? draft : null
  const jsonValue =
    effectiveDraft?.value ?? JSON.stringify(props.selected, null, 2)
  const validation = useMemo(
    () => parseModelListJson(jsonValue, props.rejectCommas === true),
    [jsonValue, props.rejectCommas]
  )
  const invalid = validation.error !== null
  const ariaInvalid = invalid || props['aria-invalid']
  const describedBy =
    [props['aria-describedby'], invalid ? errorId : undefined]
      .filter(Boolean)
      .join(' ') || undefined
  const label = props.ariaLabel ?? t('Models')

  useEffect(() => {
    // Discard obsolete drafts so changing the selection back cannot revive one.
    setDraft((current) => (current?.selection === selection ? current : null))
  }, [selection])

  const notifyInvalidChange = useEffectEvent((next: boolean) => {
    props.onInvalidChange(next)
  })
  useEffect(() => {
    notifyInvalidChange(invalid)
  }, [invalid])
  useEffect(() => {
    return () => notifyInvalidChange(false)
  }, [])

  useLayoutEffect(() => {
    // MultiSelect exposes its input ID, but not these form attributes. Keep
    // the feature's validation on the real input without changing shared UI.
    const input = rootRef.current?.querySelector<HTMLInputElement>(
      '[data-slot="combobox-chip-input"]'
    )
    if (!input) return
    const attributes = {
      'aria-describedby': describedBy,
      'aria-invalid': ariaInvalid,
      'data-form-root': dataFormRoot,
    }
    for (const [name, value] of Object.entries(attributes)) {
      if (value) {
        input.setAttribute(name, String(value))
      } else {
        input.removeAttribute(name)
      }
    }
  }, [mode, describedBy, ariaInvalid, dataFormRoot])

  const handleJsonChange = (value: string): void => {
    if (props.disabled) return
    const result = parseModelListJson(value, props.rejectCommas === true)
    const nextSelection =
      result.models === null ? selection : JSON.stringify(result.models)
    setDraft({ selection: nextSelection, value })
    if (result.models !== null && nextSelection !== selection) {
      props.onChange(result.models)
    }
  }

  const handlePickerChange = (models: string[]): void => {
    if (props.disabled || JSON.stringify(models) === selection) return
    setDraft(null)
    props.onChange(models)
  }

  const handleModeChange = (nextMode: unknown): void => {
    if (
      props.disabled ||
      nextMode === mode ||
      (nextMode !== 'picker' && nextMode !== 'json')
    ) {
      return
    }
    // Leaving valid JSON formats the next visit. Invalid raw text and its
    // save guard survive a visit to the last valid picker selection.
    if (nextMode === 'picker' && !invalid) setDraft(null)
    setMode(nextMode)
  }

  let errorMessage: string | null = null
  switch (validation.error) {
    case 'syntax':
      errorMessage = t('Invalid JSON')
      break
    case 'models':
      errorMessage = t(
        'Models must be a JSON array of unique non-empty strings'
      )
      break
    case 'commas':
      errorMessage = t('Model names must not contain commas')
      break
  }

  return (
    <FieldSet
      ref={rootRef}
      disabled={props.disabled}
      data-form-root={dataFormRoot}
      data-slot={props['data-slot']}
      className='block max-w-full min-w-0'
    >
      <Tabs
        value={mode}
        onValueChange={handleModeChange}
        className='max-w-full min-w-0'
      >
        <TabsList aria-label={label} className='max-w-full'>
          <TabsTrigger value='picker' disabled={props.disabled}>
            {t('Picker')}
          </TabsTrigger>
          <TabsTrigger value='json' disabled={props.disabled}>
            {t('JSON')}
          </TabsTrigger>
        </TabsList>
        <TabsContent value='picker' className='max-w-full min-w-0'>
          <MultiSelect
            {...props}
            id={inputId}
            placeholder={props.placeholder ?? label}
            onChange={handlePickerChange}
            className={cn(
              'min-w-0 max-w-full [&_[data-slot=combobox-chip]]:max-w-full [&_[data-slot=combobox-chip]]:min-w-0 [&_[data-slot=combobox-chip]>.truncate]:min-w-0',
              props.className
            )}
          />
        </TabsContent>
        <TabsContent value='json' className='max-w-full min-w-0'>
          <JsonCodeEditor
            id={inputId}
            value={jsonValue}
            onChange={handleJsonChange}
            ariaLabel={label}
            aria-describedby={describedBy}
            aria-invalid={ariaInvalid}
            data-form-root={dataFormRoot}
            disabled={props.disabled}
            className='max-w-full min-w-0 [&>div:first-child]:h-auto [&>div:first-child]:min-h-8 [&>div:first-child]:flex-wrap [&>div:first-child]:gap-1 [&>div:first-child]:py-1 [&>div:first-child>div:last-child]:min-w-0 [&>div:first-child>div:last-child]:flex-wrap'
          />
        </TabsContent>
        {errorMessage && (
          <Alert
            id={errorId}
            variant='destructive'
            className='max-w-full min-w-0'
          >
            <AlertDescription>{errorMessage}</AlertDescription>
          </Alert>
        )}
      </Tabs>
    </FieldSet>
  )
}
