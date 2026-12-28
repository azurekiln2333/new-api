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
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { Loader2, Plus, X } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { ErrorState } from '@/components/error-state'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import {
  Combobox,
  ComboboxCollection,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxGroup,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  useComboboxAnchor,
} from '@/components/ui/combobox'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { getChannelOptions } from '@/features/channels/api'
import type { ChannelOption } from '@/features/channels/types'
import { useDebounce } from '@/hooks/use-debounce'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import {
  SettingsControlGroup,
  SettingsForm,
  SettingsFormGrid,
  SettingsSwitchField,
} from '../components/settings-form-layout'
import { SettingsSection } from '../components/settings-section'
import {
  getChannelFingerprintSettings,
  saveChannelFingerprintSettings,
  type ChannelFingerprintSettings,
  type ChannelFingerprintWhitelistPair,
} from './channel-fingerprint-api'

const MAX_WHITELIST = 100

const schema = z.object({
  enabled: z.boolean(),
  interval_hours: z.union([z.literal(12), z.literal(24)]),
  concurrency: z.union([z.literal(1), z.literal(2)]),
})

type FingerprintFormValues = z.output<typeof schema>

function normalizePairs(pairs: ChannelFingerprintWhitelistPair[]) {
  return pairs
    .map((pair) => ({
      channel_id: Number(pair.channel_id),
      model_name: pair.model_name.trim(),
    }))
    .filter(
      (pair) =>
        Number.isInteger(pair.channel_id) &&
        pair.channel_id > 0 &&
        pair.model_name.length > 0
    )
}

export function ChannelFingerprintSection() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [addError, setAddError] = useState('')
  const baselineRef = useRef<ChannelFingerprintSettings | null>(null)

  const query = useQuery({
    queryKey: ['channel-fingerprint-settings'],
    queryFn: ({ signal }) => getChannelFingerprintSettings(signal),
    retry: false,
    refetchOnWindowFocus: false,
  })

  const [pairs, setPairs] = useState<ChannelFingerprintWhitelistPair[]>([])
  // Edits stay local until saved: a background settings refetch must not
  // discard pairs the administrator has added or removed but not saved yet.
  const [pairsDirty, setPairsDirty] = useState(false)

  // Channel picker: searchable dropdown fed by the lightweight admin
  // projection, exactly like the service-status fingerprint console.
  const [channelOpen, setChannelOpen] = useState(false)
  const channelAnchor = useComboboxAnchor()
  const [keyword, setKeyword] = useState('')
  const debouncedKeyword = useDebounce(keyword, 300)
  const searchPending = keyword !== debouncedKeyword
  const [channelId, setChannelId] = useState('')
  const [selectedModels, setSelectedModels] = useState<string[]>([])

  const channelsQuery = useInfiniteQuery({
    queryKey: ['fingerprint-schedule-channels', debouncedKeyword],
    initialPageParam: 1,
    queryFn: async ({ signal, pageParam }) =>
      requireServerSuccess(
        await getChannelOptions(
          {
            p: pageParam,
            page_size: 30,
            include_models: true,
            ...(debouncedKeyword.trim()
              ? { keyword: debouncedKeyword.trim() }
              : {}),
          },
          signal
        )
      ),
    getNextPageParam: (lastPage) =>
      lastPage.data?.has_more ? lastPage.data.page + 1 : undefined,
    enabled: channelOpen && !searchPending,
    staleTime: 60_000,
    meta: { errorToast: false },
  })
  const channels = useMemo(() => {
    const byId = new Map<number, ChannelOption>()
    for (const page of channelsQuery.data?.pages ?? []) {
      for (const channel of page.data?.items ?? []) {
        byId.set(channel.id, channel)
      }
    }
    return [...byId.values()]
  }, [channelsQuery.data])

  // Resolve the names of every whitelisted channel, including ones outside
  // the current search page. Deleted channels stay removable by id.
  const whitelistIdsKey = useMemo(
    () =>
      [
        ...new Set(
          pairs
            .map((pair) => pair.channel_id)
            .filter((id) => Number.isInteger(id) && id > 0)
        ),
      ]
        .sort((a, b) => a - b)
        .join(','),
    [pairs]
  )
  const whitelistChannelsQuery = useQuery({
    queryKey: ['fingerprint-schedule-whitelist-channels', whitelistIdsKey],
    queryFn: async ({ signal }) =>
      requireServerSuccess(
        await getChannelOptions(
          {
            p: 1,
            page_size: 100,
            ids: whitelistIdsKey,
            include_models: false,
          },
          signal
        )
      ),
    enabled: whitelistIdsKey.length > 0,
    staleTime: 60_000,
    retry: false,
    meta: { errorToast: false },
  })
  const channelNames = useMemo(() => {
    const map = new Map<number, string>()
    for (const channel of channels) map.set(channel.id, channel.name)
    if (whitelistChannelsQuery.isSuccess) {
      for (const channel of whitelistChannelsQuery.data?.data?.items ?? []) {
        map.set(channel.id, channel.name)
      }
    }
    return map
  }, [channels, whitelistChannelsQuery.isSuccess, whitelistChannelsQuery.data])

  // A pair renders as deleted only after the whitelist lookup succeeded and
  // the id was absent. Loading or failed lookups show the bare #ID instead.
  const whitelistLookupDone =
    whitelistIdsKey.length === 0 || whitelistChannelsQuery.isSuccess

  const selectedChannelQuery = useQuery({
    queryKey: ['fingerprint-schedule-selected-channel', channelId],
    queryFn: async ({ signal }) =>
      requireServerSuccess(
        await getChannelOptions(
          {
            p: 1,
            page_size: 1,
            ids: channelId,
            keyword: channelId,
            include_models: true,
          },
          signal
        )
      ),
    enabled: !!channelId,
    staleTime: 60_000,
    retry: false,
    meta: { errorToast: false },
  })
  const selectedChannel =
    selectedChannelQuery.isSuccess && !selectedChannelQuery.isFetching
      ? selectedChannelQuery.data?.data?.items.find(
          (channel) => String(channel.id) === channelId
        )
      : undefined
  const selectedChannelLabel = selectedChannel
    ? `#${channelId} ${selectedChannel.name}`
    : `#${channelId}`

  const channelItems = useMemo(
    () =>
      (searchPending || channelsQuery.isError ? [] : channels).map(
        (channel) => ({
          value: String(channel.id),
          label: `#${channel.id} ${channel.name}`,
        })
      ),
    [channels, channelsQuery.isError, searchPending]
  )

  const channelModelOptions = useMemo(
    () =>
      [...new Set(selectedChannel?.models ?? [])].map((name) => ({
        label: name,
        value: name,
      })),
    [selectedChannel]
  )

  const form = useForm<FingerprintFormValues>({
    resolver: zodResolver(schema),
    defaultValues: {
      enabled: false,
      interval_hours: 24,
      concurrency: 1,
    },
  })

  const data = query.data
  const dataKey = useMemo(() => (data ? JSON.stringify(data) : null), [data])

  // Sync the whitelist list independently. Skipping only while the pairs are
  // dirty keeps unsaved pair edits; it must not gate the form fields.
  useEffect(() => {
    if (!data) return
    const normalized = normalizePairs(data.whitelist)
    baselineRef.current = {
      enabled: data.enabled,
      interval_hours: data.interval_hours,
      concurrency: data.concurrency,
      whitelist: normalized,
    }
    setPairs((current) => (pairsDirty ? current : normalized))
    // pairsDirty flips when a pair is added or removed; re-running then is a
    // no-op for clean state and must not reset the form fields.
  }, [data, pairsDirty])

  // Reset the form only when the server document actually changes and the
  // administrator has no unsaved switch/interval edits. A background refetch
  // returning the same document, or the pairsDirty flip above, leaves the
  // form untouched.
  useEffect(() => {
    if (!data || dataKey === null) return
    if (form.formState.isDirty) return
    form.reset({
      enabled: data.enabled,
      interval_hours: data.interval_hours as 12 | 24,
      concurrency: data.concurrency as 1 | 2,
    })
  }, [data, dataKey, form])

  const mutation = useMutation({
    mutationFn: (settings: ChannelFingerprintSettings) =>
      saveChannelFingerprintSettings(settings),
    onSuccess: (saved) => {
      queryClient.setQueryData(['channel-fingerprint-settings'], saved)
      toast.success(t('Saved successfully'))
      const normalized = normalizePairs(saved.whitelist)
      baselineRef.current = {
        enabled: saved.enabled,
        interval_hours: saved.interval_hours,
        concurrency: saved.concurrency,
        whitelist: normalized,
      }
      setPairs(normalized)
      setPairsDirty(false)
      form.reset({
        enabled: saved.enabled,
        interval_hours: saved.interval_hours as 12 | 24,
        concurrency: saved.concurrency as 1 | 2,
      })
    },
    onError: (error) => handleServerError(error),
  })

  const duplicatePair = useMemo(() => {
    const seen = new Set<string>()
    for (const pair of pairs) {
      const key = `${pair.channel_id}:${pair.model_name}`
      if (seen.has(key)) return key
      seen.add(key)
    }
    return null
  }, [pairs])

  const addPairs = () => {
    setAddError('')
    const id = Number(channelId)
    if (!Number.isInteger(id) || id <= 0 || !selectedChannel) {
      setAddError(t('Choose a channel first'))
      return
    }
    if (selectedModels.length === 0) {
      setAddError(t('Choose at least one model'))
      return
    }
    const incoming: ChannelFingerprintWhitelistPair[] = []
    const existing = new Set(
      pairs.map((pair) => `${pair.channel_id}:${pair.model_name}`)
    )
    for (const modelName of selectedModels) {
      const key = `${id}:${modelName}`
      if (existing.has(key)) continue
      existing.add(key)
      incoming.push({ channel_id: id, model_name: modelName })
    }
    if (incoming.length === 0) {
      setAddError(t('This channel and model pair is already in the whitelist'))
      return
    }
    if (pairs.length + incoming.length > MAX_WHITELIST) {
      setAddError(
        t('Whitelist cannot exceed {{max}} pairs', { max: MAX_WHITELIST })
      )
      return
    }
    setPairs([...pairs, ...incoming])
    setPairsDirty(true)
    setSelectedModels([])
  }

  const removePair = (index: number) => {
    setPairs(pairs.filter((_, i) => i !== index))
    setPairsDirty(true)
  }

  const onSubmit = async (values: FingerprintFormValues) => {
    const normalizedPairs = normalizePairs(pairs)
    const payload: ChannelFingerprintSettings = {
      enabled: values.enabled,
      interval_hours: values.interval_hours,
      concurrency: values.concurrency,
      whitelist: normalizedPairs,
    }
    const baseline = baselineRef.current
    const changed =
      !baseline ||
      baseline.enabled !== payload.enabled ||
      baseline.interval_hours !== payload.interval_hours ||
      baseline.concurrency !== payload.concurrency ||
      JSON.stringify(baseline.whitelist) !== JSON.stringify(payload.whitelist)
    if (!changed) {
      toast.info(t('No changes to save'))
      return
    }
    await mutation.mutateAsync(payload)
  }

  if (query.isError) {
    return (
      <SettingsSection title={t('Channel fingerprint schedule')}>
        <ErrorState
          title={t('Failed to load fingerprint settings')}
          description={getServerErrorMessage(query.error)}
          onRetry={() => void query.refetch()}
        />
      </SettingsSection>
    )
  }

  if (!data) {
    return (
      <SettingsSection title={t('Channel fingerprint schedule')}>
        <p className='text-muted-foreground text-sm'>{t('Loading...')}</p>
      </SettingsSection>
    )
  }

  return (
    <SettingsSection title={t('Channel fingerprint schedule')}>
      <div className='text-muted-foreground space-y-1 text-sm'>
        <p>
          {t(
            'Schedule periodic fingerprint probes for exact channel and model pairs. Each probe consumes upstream quota.'
          )}
        </p>
      </div>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsFormGrid>
            <FormField
              control={form.control}
              name='enabled'
              render={({ field }) => (
                <SettingsSwitchField
                  controlId='channel-fingerprint-enabled'
                  checked={field.value}
                  onCheckedChange={field.onChange}
                  label={t('Scheduled fingerprint checks')}
                  description={t(
                    'Run fingerprint probes for the whitelisted pairs on the schedule below'
                  )}
                />
              )}
            />
          </SettingsFormGrid>

          <SettingsControlGroup>
            <div className='grid gap-x-5 gap-y-4 lg:grid-cols-2'>
              <FormField
                control={form.control}
                name='interval_hours'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Interval (hours)')}</FormLabel>
                    <Select
                      items={[
                        { value: '12', label: '12' },
                        { value: '24', label: '24' },
                      ]}
                      value={String(field.value)}
                      onValueChange={(value) =>
                        field.onChange(Number(value) as 12 | 24)
                      }
                    >
                      <FormControl>
                        <SelectTrigger
                          className='w-full'
                          aria-label={t('Interval (hours)')}
                        >
                          <SelectValue />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent alignItemWithTrigger={false}>
                        <SelectGroup>
                          <SelectItem value='12'>12</SelectItem>
                          <SelectItem value='24'>24</SelectItem>
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <FormDescription>
                      {t('How often the scheduled probe runs (12 or 24 hours)')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='concurrency'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Probe concurrency')}</FormLabel>
                    <Select
                      items={[
                        { value: '1', label: '1' },
                        { value: '2', label: '2' },
                      ]}
                      value={String(field.value)}
                      onValueChange={(value) =>
                        field.onChange(Number(value) as 1 | 2)
                      }
                    >
                      <FormControl>
                        <SelectTrigger
                          className='w-full'
                          aria-label={t('Probe concurrency')}
                        >
                          <SelectValue />
                        </SelectTrigger>
                      </FormControl>
                      <SelectContent alignItemWithTrigger={false}>
                        <SelectGroup>
                          <SelectItem value='1'>1</SelectItem>
                          <SelectItem value='2'>2</SelectItem>
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                    <FormDescription>
                      {t(
                        'Maximum number of probes running at the same time (1-2)'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>
          </SettingsControlGroup>

          <div className='flex min-w-0 flex-col gap-3'>
            <h4 className='text-sm font-medium'>
              {t('Whitelist (channel + model)')}
            </h4>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Only these exact pairs are probed. Add up to {{max}} pairs.',
                { max: MAX_WHITELIST }
              )}
            </p>
            {pairs.length === 0 ? (
              <div className='text-muted-foreground rounded-lg border border-dashed p-4 text-center text-sm'>
                {t('No whitelist pairs. Add a channel and model below.')}
              </div>
            ) : (
              <ul className='space-y-2'>
                {pairs.map((pair, index) => {
                  const name = channelNames.get(pair.channel_id)
                  return (
                    <li
                      key={`${pair.channel_id}:${pair.model_name}`}
                      className='bg-muted/20 flex min-w-0 items-center gap-2 rounded-lg border px-3 py-2'
                    >
                      <span className='min-w-0 flex-1 truncate text-sm'>
                        <span className='font-medium'>
                          {name ??
                            (whitelistLookupDone
                              ? t('Deleted channel #{{id}}', {
                                  id: pair.channel_id,
                                })
                              : `#${pair.channel_id}`)}
                        </span>
                        <span className='text-muted-foreground'>{' · '}</span>
                        <span className='font-mono text-xs break-all'>
                          {pair.model_name}
                        </span>
                      </span>
                      <Button
                        type='button'
                        variant='ghost'
                        size='icon-sm'
                        aria-label={t('Remove pair {{index}}', {
                          index: index + 1,
                        })}
                        onClick={() => removePair(index)}
                      >
                        <X className='size-3.5' />
                      </Button>
                    </li>
                  )
                })}
              </ul>
            )}
            <div className='grid min-w-0 gap-3 lg:grid-cols-2'>
              <div className='space-y-2'>
                <FormLabel htmlFor='fingerprint-schedule-channel'>
                  {t('Channel')}
                </FormLabel>
                <Combobox
                  items={channelItems}
                  value={
                    channelId
                      ? { value: channelId, label: selectedChannelLabel }
                      : null
                  }
                  open={channelOpen}
                  filter={null}
                  isItemEqualToValue={(item, value) =>
                    item.value === value.value
                  }
                  onOpenChange={(open) => {
                    setChannelOpen(open)
                    if (!open) {
                      setKeyword('')
                      void queryClient.cancelQueries({
                        queryKey: ['fingerprint-schedule-channels'],
                      })
                    }
                  }}
                  onInputValueChange={(value, details) => {
                    if (details.reason !== 'input-change') return
                    setKeyword(value)
                    void queryClient.cancelQueries({
                      queryKey: ['fingerprint-schedule-channels'],
                    })
                  }}
                  onValueChange={(item) => {
                    if (!item || item.value === channelId) return
                    setChannelId(item.value)
                    setSelectedModels([])
                  }}
                >
                  <div ref={channelAnchor} className='min-w-0'>
                    <ComboboxInput
                      id='fingerprint-schedule-channel'
                      placeholder={t('Search channels')}
                      title={channelId ? selectedChannelLabel : undefined}
                      className='w-full'
                    />
                  </div>
                  <ComboboxContent
                    anchor={channelAnchor}
                    className='max-w-[calc(100vw-2rem)]'
                  >
                    {channelsQuery.isError && (
                      <ErrorState
                        className='min-h-0 p-3'
                        description={getServerErrorMessage(channelsQuery.error)}
                        onRetry={() => void channelsQuery.refetch()}
                      />
                    )}
                    {!channelsQuery.isError && (
                      <>
                        <ComboboxEmpty>
                          {t(
                            searchPending || channelsQuery.isFetching
                              ? 'Loading'
                              : 'No results found'
                          )}
                        </ComboboxEmpty>
                        <ComboboxList>
                          <ComboboxGroup>
                            <ComboboxCollection>
                              {(item: { value: string; label: string }) => (
                                <ComboboxItem key={item.value} value={item}>
                                  <span className='min-w-0 [overflow-wrap:anywhere] whitespace-normal'>
                                    {item.label}
                                  </span>
                                </ComboboxItem>
                              )}
                            </ComboboxCollection>
                          </ComboboxGroup>
                        </ComboboxList>
                      </>
                    )}
                    {channelsQuery.hasNextPage && !channelsQuery.isError && (
                      <div className='border-t p-2'>
                        <Button
                          variant='outline'
                          size='sm'
                          className='w-full'
                          onClick={() => {
                            if (!searchPending && !channelsQuery.isFetching) {
                              void channelsQuery.fetchNextPage()
                            }
                          }}
                          disabled={searchPending || channelsQuery.isFetching}
                        >
                          {channelsQuery.isFetchingNextPage && (
                            <Loader2
                              className='animate-spin'
                              aria-hidden='true'
                            />
                          )}
                          {t('Load more')}
                        </Button>
                      </div>
                    )}
                  </ComboboxContent>
                </Combobox>
              </div>
              <div className='space-y-2'>
                <FormLabel htmlFor='fingerprint-schedule-models'>
                  {t('Models')}
                </FormLabel>
                <MultiSelect
                  id='fingerprint-schedule-models'
                  options={channelModelOptions}
                  selected={selectedModels}
                  onChange={setSelectedModels}
                  placeholder={
                    channelId
                      ? t('Select models...')
                      : t('Choose a channel to list its models')
                  }
                  disabled={!selectedChannel}
                  ariaLabel={t('Models')}
                />
              </div>
            </div>
            <div>
              <Button
                type='button'
                variant='outline'
                onClick={addPairs}
                disabled={!selectedChannel || selectedModels.length === 0}
              >
                <Plus className='mr-1 size-3.5' />
                {t('Add pair')}
              </Button>
            </div>
            {addError && (
              <p className='text-destructive text-xs' role='alert'>
                {addError}
              </p>
            )}
            {duplicatePair && (
              <p className='text-destructive text-xs' role='alert'>
                {t('This channel and model pair is already in the whitelist')}
              </p>
            )}
          </div>

          <div>
            <Button
              type='submit'
              disabled={mutation.isPending || !!duplicatePair}
              aria-label={t('Save fingerprint settings')}
            >
              {t('Save fingerprint settings')}
            </Button>
          </div>
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
