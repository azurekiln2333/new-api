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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, X } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { handleServerError } from '@/lib/handle-server-error'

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
  const [newChannelId, setNewChannelId] = useState('')
  const [newModelName, setNewModelName] = useState('')
  const [addError, setAddError] = useState('')
  const baselineRef = useRef<ChannelFingerprintSettings | null>(null)

  const query = useQuery({
    queryKey: ['channel-fingerprint-settings'],
    queryFn: ({ signal }) => getChannelFingerprintSettings(signal),
    retry: false,
  })

  const [pairs, setPairs] = useState<ChannelFingerprintWhitelistPair[]>([])

  const form = useForm<FingerprintFormValues>({
    resolver: zodResolver(schema),
    defaultValues: {
      enabled: false,
      interval_hours: 24,
      concurrency: 1,
    },
  })

  const formDefaults = useMemo(() => {
    if (!query.data) return undefined
    return {
      enabled: query.data.enabled,
      interval_hours: query.data.interval_hours as 12 | 24,
      concurrency: query.data.concurrency as 1 | 2,
    }
  }, [query.data])

  useEffect(() => {
    if (!formDefaults || !query.data) return
    form.reset(formDefaults)
    const normalized = normalizePairs(query.data.whitelist)
    setPairs(normalized)
    baselineRef.current = {
      ...formDefaults,
      whitelist: normalized,
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [formDefaults, query.data])

  const mutation = useMutation({
    mutationFn: (settings: ChannelFingerprintSettings) =>
      saveChannelFingerprintSettings(settings),
    onSuccess: (data) => {
      queryClient.setQueryData(['channel-fingerprint-settings'], data)
      toast.success(t('Saved successfully'))
      baselineRef.current = {
        ...data,
        whitelist: normalizePairs(data.whitelist),
      }
      setPairs(normalizePairs(data.whitelist))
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

  const addPair = () => {
    setAddError('')
    const channelId = Number(newChannelId.trim())
    const modelName = newModelName.trim()
    if (!Number.isInteger(channelId) || channelId <= 0) {
      setAddError(t('Enter a positive channel ID'))
      return
    }
    if (!modelName) {
      setAddError(t('Enter a model name'))
      return
    }
    if (pairs.length >= MAX_WHITELIST) {
      setAddError(
        t('Whitelist cannot exceed {{max}} pairs', { max: MAX_WHITELIST })
      )
      return
    }
    if (
      pairs.some(
        (pair) => pair.channel_id === channelId && pair.model_name === modelName
      )
    ) {
      setAddError(t('This channel and model pair is already in the whitelist'))
      return
    }
    setPairs([...pairs, { channel_id: channelId, model_name: modelName }])
    setNewChannelId('')
    setNewModelName('')
  }

  const removePair = (index: number) => {
    setPairs(pairs.filter((_, i) => i !== index))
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
        <p className='text-destructive text-sm'>
          {query.error instanceof Error
            ? query.error.message
            : t('Failed to load fingerprint settings')}
        </p>
      </SettingsSection>
    )
  }

  if (!query.data) {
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
                    <FormLabel>{t('Concurrency')}</FormLabel>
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
                          aria-label={t('Concurrency')}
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
                      {t('Maximum number of probes running at the same time (1-2)')}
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
              <div className='space-y-2'>
                {pairs.map((pair, index) => (
                  <div
                    key={`${pair.channel_id}:${pair.model_name}`}
                    className='flex items-center gap-2'
                  >
                    <Input
                      aria-label={t('Whitelist channel ID {{index}}', {
                        index: index + 1,
                      })}
                      value={String(pair.channel_id)}
                      readOnly
                      className='w-28 font-mono'
                    />
                    <Input
                      aria-label={t('Whitelist model name {{index}}', {
                        index: index + 1,
                      })}
                      value={pair.model_name}
                      readOnly
                      className='min-w-0 flex-1 font-mono'
                    />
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
                  </div>
                ))}
              </div>
            )}
            <div className='flex flex-col gap-2 sm:flex-row sm:items-end'>
              <div className='w-full sm:w-32'>
                <label
                  htmlFor='fingerprint-new-channel'
                  className='text-muted-foreground mb-1 block text-xs'
                >
                  {t('Channel ID')}
                </label>
                <Input
                  id='fingerprint-new-channel'
                  type='number'
                  min={1}
                  step={1}
                  placeholder={t('Channel ID')}
                  value={newChannelId}
                  onChange={(event) => setNewChannelId(event.target.value)}
                />
              </div>
              <div className='min-w-0 flex-1'>
                <label
                  htmlFor='fingerprint-new-model'
                  className='text-muted-foreground mb-1 block text-xs'
                >
                  {t('Model name')}
                </label>
                <Input
                  id='fingerprint-new-model'
                  placeholder={t('Model name')}
                  value={newModelName}
                  onChange={(event) => setNewModelName(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter') {
                      event.preventDefault()
                      addPair()
                    }
                  }}
                />
              </div>
              <Button
                type='button'
                variant='outline'
                onClick={addPair}
                disabled={!newChannelId.trim() || !newModelName.trim()}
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
