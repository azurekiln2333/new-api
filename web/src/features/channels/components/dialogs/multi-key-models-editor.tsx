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
import { Loader2, RefreshCw } from 'lucide-react'
import { useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Switch } from '@/components/ui/switch'
import { handleServerError } from '@/lib/handle-server-error'
import { compareModelOptions } from '@/lib/model-options'

import { fetchMultiKeyModels } from '../../api'
import {
  extractMappingSourceModels,
  findExposedTargetModels,
  findMissingModelsInMapping,
  getEffectiveKeyModelMapping,
  validateModelMappingJson,
} from '../../lib/model-mapping-validation'
import { isQuotaConflict } from '../../lib/quota-operation'
import type { KeyModelMappingMode } from '../../types'
import { ModelListEditor } from '../model-list-editor'

type MultiKeyModelsEditorProps = {
  channelId: number
  keyIndex: number
  keyEntryId?: string
  expectedRev?: number
  initialScopeMode?: 'all' | 'allowlist'
  channelModels: string[]
  /** A nonempty saved list always takes precedence over a legacy all mode. */
  initialModels: string[]
  /** Sources committed by a mapping save; merge without resetting the draft. */
  mappingModelAdditions?: {
    revision: number
    models: string[]
    replace?: boolean
  }
  channelModelMapping?: string
  keyModelMapping?: string
  keyModelMappingMode?: KeyModelMappingMode
  effectiveModelMapping?: string
  embedded?: boolean
  invalid?: boolean
  onDraftChange?: (
    models: string[],
    scopeMode: 'all' | 'allowlist',
    invalid: boolean,
    fetching: boolean
  ) => void
  isSaving: boolean
  onCancel: () => void
  onConflict: () => void
  onUpstreamModelsChange?: (models: string[]) => void
  onEditMapping?: (models: string[]) => void
  onHintClick?: (value: string, target: string, models: string[]) => void
  onSave: (models: string[], scopeMode: 'all' | 'allowlist') => void
}

/** Per-key model scope editor, with discovery of the models one key serves. */
export function MultiKeyModelsEditor(props: MultiKeyModelsEditorProps) {
  const { t } = useTranslation()
  const [allModels, setAllModels] = useState(
    props.initialModels.length === 0 && props.initialScopeMode === 'all'
  )
  const [models, setModels] = useState<string[]>(props.initialModels)
  const [modelListInvalid, setModelListInvalid] = useState(false)
  const [candidates, setCandidates] = useState<{
    source: 'upstream' | 'channel'
    models: string[]
  } | null>(null)
  const [isFetching, setIsFetching] = useState(false)
  const discoveryRequest = useRef(0)
  const notifyDraftChange = useEffectEvent(() => {
    props.onDraftChange?.(
      allModels ? [] : models,
      allModels ? 'all' : 'allowlist',
      modelListInvalid,
      isFetching
    )
  })
  useLayoutEffect(() => {
    notifyDraftChange()
  }, [models, allModels, modelListInvalid, isFetching])

  useLayoutEffect(() => {
    const additions = props.mappingModelAdditions
    if (!additions || (!additions.replace && additions.models.length === 0)) {
      return
    }
    setModels((current) =>
      additions.replace
        ? additions.models
        : [...new Set([...current, ...additions.models])]
    )
    setAllModels(false)
  }, [props.mappingModelAdditions])

  useLayoutEffect(() => {
    setCandidates(null)
    setIsFetching(false)
    return () => {
      // A late conflict must not close another editor or reload an old channel.
      discoveryRequest.current += 1
    }
  }, [props.channelId, props.keyEntryId, props.keyIndex, props.expectedRev])

  const fetchUpstreamModels = async () => {
    if (isFetching || props.isSaving) return
    const requestId = ++discoveryRequest.current
    setCandidates(null)
    setIsFetching(true)
    try {
      const response = await fetchMultiKeyModels(
        props.channelId,
        props.keyIndex,
        props.keyEntryId,
        props.expectedRev
      )
      if (requestId !== discoveryRequest.current) return
      if (!response.success) {
        if (isQuotaConflict(response)) props.onConflict()
        else handleServerError(response, t('Failed to fetch models'))
        return
      }
      const responseKeyEntryId = response.data?.key_entry_id
      const responseRevision = response.data?.rev
      const discoveryIdentityChanged =
        (props.keyEntryId !== undefined &&
          responseKeyEntryId !== undefined &&
          responseKeyEntryId !== props.keyEntryId) ||
        (props.expectedRev !== undefined &&
          responseRevision !== undefined &&
          responseRevision !== props.expectedRev)
      if (discoveryIdentityChanged) {
        props.onConflict()
        return
      }
      const normalizedModels = [
        ...new Set(
          (response.data?.models ?? [])
            .map((model) => model.trim())
            .filter(Boolean)
        ),
      ]
      setCandidates({ source: 'upstream', models: normalizedModels })
      props.onUpstreamModelsChange?.(normalizedModels)
    } catch (error: unknown) {
      if (requestId !== discoveryRequest.current) return
      if (isQuotaConflict(error)) props.onConflict()
      else handleServerError(error, t('Failed to fetch models'))
    } finally {
      if (requestId === discoveryRequest.current) setIsFetching(false)
    }
  }

  const mappingHints = new Map<string, string>()
  const resolvedMapping =
    props.effectiveModelMapping ??
    getEffectiveKeyModelMapping(
      props.channelModelMapping ?? '',
      props.keyModelMapping ?? '',
      props.keyModelMappingMode
    )
  for (const mappingText of [resolvedMapping]) {
    if (!mappingText?.trim()) continue
    try {
      const mapping: unknown = JSON.parse(mappingText)
      if (!mapping || typeof mapping !== 'object' || Array.isArray(mapping)) {
        continue
      }
      for (const [source, target] of Object.entries(mapping)) {
        if (typeof target === 'string' && source.trim() && target.trim()) {
          mappingHints.set(source, target)
        }
      }
    } catch {
      // The mapping editor owns validation; an invalid saved value has no hint.
    }
  }

  const effectiveMapping = JSON.stringify(Object.fromEntries(mappingHints))
  const requestModels = new Set(extractMappingSourceModels(effectiveMapping))
  const scopeModels = allModels ? props.channelModels : models
  const selectedModels = new Set([...scopeModels, ...models])
  const hasCandidateAdditions =
    !!candidates?.models.length &&
    (allModels || candidates.models.some((model) => !models.includes(model)))
  const missingMappingModels =
    resolvedMapping && validateModelMappingJson(resolvedMapping).valid
      ? findMissingModelsInMapping(effectiveMapping, [...selectedModels])
      : []
  const removableTargets = findExposedTargetModels(
    effectiveMapping,
    scopeModels
  ).filter((model) => !requestModels.has(model))
  const options = [...new Set([...models, ...(candidates?.models ?? [])])].map(
    (model) => ({
      value: model,
      label: model,
      hint: mappingHints.get(model),
    })
  )

  return (
    <div
      className={
        props.embedded
          ? 'flex min-w-0 flex-col gap-2 rounded-md border p-3'
          : 'flex h-full min-h-0 flex-col gap-2 rounded-md border p-3'
      }
    >
      <div className='flex shrink-0 flex-wrap items-center justify-between gap-2'>
        <p className='text-sm font-medium'>
          {t('Allowed Models')} #{props.keyEntryId ?? props.keyIndex + 1}
        </p>
        <div className='flex min-w-0 flex-wrap items-center gap-2'>
          {props.onEditMapping && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={props.isSaving || isFetching}
              onClick={() => props.onEditMapping?.([...scopeModels])}
            >
              {t('Model Mapping')}
            </Button>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => void fetchUpstreamModels()}
            disabled={isFetching || props.isSaving}
          >
            {isFetching ? (
              <Loader2 className='mr-2 h-4 w-4 animate-spin' aria-hidden />
            ) : (
              <RefreshCw className='mr-2 h-4 w-4' aria-hidden />
            )}
            {t('Fetch from upstream')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={props.isSaving || isFetching}
            onClick={() => {
              setCandidates({
                source: 'channel',
                models: [
                  ...new Set(
                    props.channelModels
                      .map((model) => model.trim())
                      .filter(Boolean)
                  ),
                ],
              })
            }}
          >
            {t('Fetch from channel')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={
              props.isSaving || isFetching || missingMappingModels.length === 0
            }
            onClick={() => {
              setModels((current) => [
                ...new Set([
                  ...(allModels ? props.channelModels : []),
                  ...current,
                  ...missingMappingModels,
                ]),
              ])
              setAllModels(false)
            }}
          >
            {t('Add missing models')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={props.isSaving || isFetching}
            onClick={() => {
              setAllModels(false)
              setModels([])
            }}
          >
            {t('Clear all')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={
              props.isSaving || isFetching || removableTargets.length === 0
            }
            onClick={() => {
              const targets = new Set(removableTargets)
              setModels(scopeModels.filter((model) => !targets.has(model)))
              setAllModels(false)
            }}
          >
            {t('Remove mapped targets')}
          </Button>
          {!props.embedded && (
            <>
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={props.isSaving}
                onClick={props.onCancel}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                size='sm'
                disabled={props.isSaving || isFetching || modelListInvalid}
                onClick={() => {
                  if (props.isSaving || isFetching || modelListInvalid) return
                  props.onSave(
                    allModels ? [] : models,
                    allModels ? 'all' : 'allowlist'
                  )
                }}
              >
                {props.isSaving && (
                  <Loader2 className='mr-2 h-4 w-4 animate-spin' aria-hidden />
                )}
                {t('Save')}
              </Button>
            </>
          )}
        </div>
      </div>

      <ScrollArea className={props.embedded ? 'min-w-0' : 'min-h-0 flex-1'}>
        <div className='space-y-3 pr-3'>
          <div className='flex items-center gap-2'>
            <Switch
              id='allocation-all-models'
              checked={allModels}
              onCheckedChange={setAllModels}
              disabled={props.isSaving}
            />
            <Label htmlFor='allocation-all-models'>{t('All models')}</Label>
          </div>
          <ModelListEditor
            options={options}
            aria-invalid={props.invalid}
            compareOptions={compareModelOptions}
            selected={models}
            onInvalidChange={setModelListInvalid}
            rejectCommas
            onChange={(next) => {
              setAllModels(false)
              setModels(next)
            }}
            onHintClick={
              props.onHintClick
                ? (value) => {
                    const target = mappingHints.get(value)
                    if (target) {
                      props.onHintClick?.(value, target, [...scopeModels])
                    }
                  }
                : undefined
            }
            copyChipOnClick
            placeholder={allModels ? t('All models') : t('Select models')}
            emptyText={
              candidates?.source === 'channel'
                ? t('No channel models yet')
                : t('No matching items')
            }
            disabled={props.isSaving || isFetching}
          />

          {candidates && !isFetching && (
            <div className='space-y-1 text-xs'>
              {candidates.models.length > 0 && (
                <div>
                  <div className='mb-1 flex flex-wrap items-center justify-between gap-2'>
                    <p className='text-muted-foreground'>
                      {candidates.source === 'upstream'
                        ? t('Models this key serves upstream:')
                        : t('Channel models')}
                    </p>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      disabled={
                        props.isSaving || isFetching || !hasCandidateAdditions
                      }
                      onClick={() => {
                        if (
                          props.isSaving ||
                          isFetching ||
                          !candidates.models.length
                        ) {
                          return
                        }
                        setModels((current) => [
                          ...new Set([...current, ...candidates.models]),
                        ])
                        setAllModels(false)
                      }}
                    >
                      {t('Add all')}
                    </Button>
                  </div>
                  <div className='flex flex-wrap gap-1'>
                    {candidates.models.map((model) => (
                      <Button
                        key={model}
                        type='button'
                        variant={
                          !allModels && models.includes(model)
                            ? 'secondary'
                            : 'outline'
                        }
                        size='sm'
                        className='h-6'
                        aria-pressed={!allModels && models.includes(model)}
                        disabled={props.isSaving}
                        onClick={() => {
                          setAllModels(false)
                          setModels((current) => {
                            if (!allModels && current.includes(model)) {
                              return current.filter((name) => name !== model)
                            }
                            return current.includes(model)
                              ? current
                              : [...current, model]
                          })
                        }}
                      >
                        {model}
                      </Button>
                    ))}
                  </div>
                </div>
              )}
              {candidates.models.length === 0 && (
                <p className='text-muted-foreground'>
                  {candidates.source === 'upstream'
                    ? t('No models returned by the upstream')
                    : t('No channel models yet')}
                </p>
              )}
            </div>
          )}

          <p className='text-muted-foreground text-xs'>
            {allModels
              ? t('This key can use every channel model.')
              : t(
                  'Only selected models are allowed. An empty selection blocks all models.'
                )}
          </p>
        </div>
      </ScrollArea>
    </div>
  )
}
