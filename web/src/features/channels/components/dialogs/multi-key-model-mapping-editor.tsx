import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { ScrollArea } from '@/components/ui/scroll-area'

import { validateModelMappingJson } from '../../lib/model-mapping-validation'
import type { KeyModelMappingMode } from '../../types'
import {
  ModelMappingEditor,
  type ModelMappingDraftRequest,
} from '../model-mapping-editor'

type MultiKeyModelMappingEditorProps = {
  value: string
  mode: KeyModelMappingMode
  channelMapping: string
  sourceModelOptions: string[]
  targetModelOptions: string[]
  models?: readonly string[]
  draftRequest?: ModelMappingDraftRequest
  isSaving: boolean
  onSave: (
    value: string,
    mode: 'inherit' | 'replace',
    models?: string[],
    preserveModels?: boolean
  ) => void
  onCancel: () => void
}

/** Draft the full effective map; only explicit actions persist a policy. */
export function MultiKeyModelMappingEditor(
  props: MultiKeyModelMappingEditorProps
) {
  const { t } = useTranslation()
  const [value, setValue] = useState(props.value)
  const [modelDraft, setModelDraft] = useState<string[] | undefined>()
  const [sortOnly, setSortOnly] = useState(false)
  const validation = validateModelMappingJson(value)
  let modeLabel = t('Inherited')
  if (props.mode === 'overlay') modeLabel = t('Merge')
  if (props.mode === 'replace') modeLabel = t('Replace')

  return (
    <div className='flex min-h-0 flex-1 flex-col gap-4'>
      <ScrollArea className='min-h-0 flex-1'>
        <div className='space-y-4 pr-3'>
          <p className='text-sm'>
            {t('Mode')}: {modeLabel}
          </p>
          <p className='text-muted-foreground text-sm'>
            {t(
              "Saving replaces this key's mapping. An empty map disables mapping."
            )}
          </p>
          <Button
            type='button'
            variant='outline'
            disabled={props.isSaving}
            onClick={() => {
              setValue(props.channelMapping)
              setSortOnly(false)
            }}
          >
            {t('Copy channel mapping')}
          </Button>
          <ModelMappingEditor
            value={value}
            onChange={(next) => {
              if (next !== value) setSortOnly(false)
              setValue(next)
            }}
            onSort={(sortedValue) => {
              try {
                const initial = JSON.parse(
                  props.value.trim() || '{}'
                ) as Record<string, string>
                const current = JSON.parse(
                  sortedValue.trim() || '{}'
                ) as Record<string, string>
                const entries = Object.entries(current)
                setSortOnly(
                  entries.length === Object.keys(initial).length &&
                    entries.every(
                      ([source, target]) =>
                        Object.hasOwn(initial, source) &&
                        initial[source] === target
                    )
                )
              } catch {
                setSortOnly(false)
              }
            }}
            allowSort
            models={modelDraft ?? props.models}
            onModelsChange={props.models ? setModelDraft : undefined}
            sourceModelOptions={props.sourceModelOptions}
            targetModelOptions={props.targetModelOptions}
            disabled={props.isSaving}
            draftRequest={props.draftRequest}
          />
          {!validation.valid && validation.error && (
            <p role='alert' className='text-destructive text-sm'>
              {t(validation.error)}
            </p>
          )}
        </div>
      </ScrollArea>
      <div className='flex shrink-0 flex-wrap justify-end gap-2'>
        <Button
          type='button'
          variant='outline'
          disabled={props.isSaving}
          onClick={() => props.onSave('', 'inherit')}
        >
          {t('Restore inheritance')}
        </Button>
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
          disabled={props.isSaving || !validation.valid}
          onClick={() => {
            if (modelDraft) props.onSave(value, 'replace', modelDraft)
            else if (sortOnly) props.onSave(value, 'replace', undefined, true)
            else props.onSave(value, 'replace')
          }}
        >
          {t('Save')}
        </Button>
      </div>
    </div>
  )
}
