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
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Switch } from '@/components/ui/switch'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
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
  keyIndex?: number
  keyEntryId?: string
  expectedRev?: number
  initialScopeMode?: 'all' | 'allowlist'
  channelModels: string[]
  /** A nonempty saved list always takes precedence over a legacy all mode. */
  initialModels: string[]
  /** Sources committed by a mapping save; merge without resetting the draft. */
  mappingModelAdditions?: { revision: number; models: string[] }
  channelModelMapping?: string
  keyModelMapping?: string
  keyModelMappingMode?: KeyModelMappingMode
  effectiveModelMapping?: string
  isSaving: boolean
  onCancel: () => void
  onConflict: () => void
  onInvalidChange?: (invalid: boolean) => void
  onDraftChange?: (models: string[], scopeMode: 'all' | 'allowlist') => void
  hideSaveActions?: boolean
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
  // Picked models from the latest fetched list; applying either appends them
  // to the current list or replaces the whole list with them.
  const [applyMode, setApplyMode] = useState<'append' | 'replace'>('append')
  const discoveryRequest = useRef(0)
  const { onInvalidChange, onDraftChange } = props

  useLayoutEffect(() => {
    const additions = props.mappingModelAdditions
    if (!additions || additions.models.length === 0) return
    setModels((current) => [...new Set([...current, ...additions.models])])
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

  useLayoutEffect(() => {
    // Each discovery result starts with every fetched model picked and the
    // append action selected. A refetch keeps the same length but is a new
    // list, so reset both with it.
    if (!candidates) return
    setApplyMode('append')
  }, [candidates])

  useLayoutEffect(() => {
    onInvalidChange?.(modelListInvalid)
  }, [modelListInvalid, onInvalidChange])

  useLayoutEffect(() => {
    onDraftChange?.(allModels ? [] : models, allModels ? 'all' : 'allowlist')
  }, [allModels, models, onDraftChange])

  const fetchUpstreamModels = async () => {
    if (isFetching || props.isSaving) return
    const requestId = ++discoveryRequest.current
    setCandidates(null)
    setIsFetching(true)
    try {
      const response = await fetchMultiKeyModels(
        props.channelId,
        props.keyIndex ?? 0,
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
  // Applying a replacement keeps the draft models the upstream still serves,
  // plus the upstream models the operator added, so a deleted model leaves.
  const replacementModels = candidates
    ? [
        ...models.filter((model) => candidates.models.includes(model)),
        ...candidates.models.filter((model) => !models.includes(model)),
      ]
    : []
  const hasCandidateAdditions =
    !!candidates?.models.length &&
    candidates.models.some((model) => !models.includes(model))
  const hasCandidateReplacement =
    !!candidates?.models.length &&
    replacementModels.length > 0 &&
    (replacementModels.length !== models.length ||
      replacementModels.some((model, index) => models[index] !== model))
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
    <div className='flex h-full min-h-0 w-full min-w-0 flex-col gap-2 rounded-md border p-3'>
      <div className='flex min-w-0 shrink-0 flex-wrap items-center justify-between gap-2'>
        <p className='text-sm font-medium'>
          {t('Allowed Models')} #{props.keyEntryId ?? (props.keyIndex ?? 0) + 1}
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
              const channelCandidates = [
                ...new Set(
                  props.channelModels
                    .map((model) => model.trim())
                    .filter(Boolean)
                ),
              ]
              setCandidates({ source: 'channel', models: channelCandidates })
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
          {!props.hideSaveActions && (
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

      <ScrollArea className='min-h-0 min-w-0 flex-1 overflow-x-hidden [&_[data-slot=scroll-area-viewport]]:overflow-x-hidden'>
        <div className='min-w-0 space-y-3 pr-3'>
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
            <div className='min-w-0 space-y-1 text-xs'>
              {candidates.models.length > 0 && (
                <div className='min-w-0 space-y-1'>
                  <div className='flex min-w-0 flex-wrap items-center justify-between gap-2'>
                    <p className='text-muted-foreground min-w-0'>
                      {candidates.source === 'upstream'
                        ? t('Models this key serves upstream:')
                        : t('Channel models')}
                    </p>
                    <ToggleGroup
                      aria-label={t('Apply fetched models')}
                      className='max-w-full'
                      size='sm'
                      variant='outline'
                      value={[applyMode]}
                      onValueChange={(value) => {
                        const next = value[0]
                        if (next === 'append' || next === 'replace') {
                          setApplyMode(next)
                        }
                      }}
                    >
                      <ToggleGroupItem
                        className='min-w-0 text-xs'
                        value='append'
                        disabled={
                          props.isSaving || isFetching || !hasCandidateAdditions
                        }
                      >
                        {t('Append to list')}
                      </ToggleGroupItem>
                      <ToggleGroupItem
                        className='min-w-0 text-xs'
                        value='replace'
                        disabled={
                          props.isSaving ||
                          isFetching ||
                          !hasCandidateReplacement
                        }
                      >
                        {t('Replace all')}
                      </ToggleGroupItem>
                    </ToggleGroup>
                  </div>
                  <p className='text-muted-foreground min-w-0 text-xs'>
                    {applyMode === 'replace'
                      ? t(
                          'Replaces the whole list with the models the upstream still serves.'
                        )
                      : t(
                          'Adds the upstream models to the current model list.'
                        )}
                  </p>
                  <div className='flex flex-wrap gap-1'>
                    {candidates.models.map((model) => {
                      const isSelected = models.includes(model)
                      return (
                        <Button
                          key={model}
                          type='button'
                          variant={
                            !allModels && isSelected ? 'secondary' : 'outline'
                          }
                          size='sm'
                          className='h-6 max-w-full min-w-0'
                          aria-pressed={!allModels && isSelected}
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
                      )
                    })}
                  </div>
                  {applyMode === 'replace' ? (
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      className='max-w-full min-w-0 whitespace-normal'
                      disabled={
                        props.isSaving || isFetching || !hasCandidateReplacement
                      }
                      onClick={() => {
                        if (
                          props.isSaving ||
                          isFetching ||
                          !candidates.models.length
                        ) {
                          return
                        }
                        // Keep only the models the upstream still serves.
                        setModels(replacementModels)

                        setAllModels(false)
                      }}
                    >
                      {t('Replace with selected')}
                    </Button>
                  ) : (
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      className='max-w-full min-w-0 whitespace-normal'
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
                  )}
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

          <p className='text-muted-foreground min-w-0 text-xs break-words'>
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
