import { useQuery } from '@tanstack/react-query'
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Combobox,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  useComboboxAnchor,
} from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { getProxies } from '@/features/proxies/api'

import {
  GROUP_NAME_MAX_LENGTH,
  TAGS_MAX_COUNT,
  TAG_MAX_LENGTH,
} from '../lib/account-metadata'
import type {
  AccountBatchUpdatePatch,
  AccountMetadataPatch,
} from '../types'
import type { AccountCredentialIdentity } from '../types'

export type TagEditMode = 'append' | 'remove' | 'replace'

export interface BatchEditTarget {
  id: AccountCredentialIdentity
  rowId: string
  name: string
  kind: 'local' | 'cpa'
  /** Positive local account id; present only for `kind === 'local'`. */
  accountId?: number
  groupName: string
  tags: string[]
}

export interface BatchEditSubmission {
  metadata: {
    items: AccountCredentialIdentity[]
    patch: AccountMetadataPatch
  } | null
  update: {
    ids: number[]
    patch: AccountBatchUpdatePatch
  } | null
  /** All checked metadata targets, for reporting per-item failures. */
  metadataTargets: BatchEditTarget[]
}

export interface BatchEditFieldChecks {
  group: boolean
  tags: boolean
  pinned: boolean
  hidden: boolean
  status: boolean
  priority: boolean
  weight: boolean
  concurrency: boolean
  rateMultiplier: boolean
  proxy: boolean
}

export type BatchEditField = keyof BatchEditFieldChecks

export interface AccountsBatchEditDialogProps {
  targets: BatchEditTarget[]
  initialField?: BatchEditField
  /** Per-item failures from the previous submission; failed rows stay checked. */
  failures?: { rowId: string; name: string; message: string }[]
  isPending: boolean
  onClose: () => void
  onSubmit: (submission: BatchEditSubmission) => void
}

const EMPTY_CHECKS: BatchEditFieldChecks = {
  group: false,
  tags: false,
  pinned: false,
  hidden: false,
  status: false,
  priority: false,
  weight: false,
  concurrency: false,
  rateMultiplier: false,
  proxy: false,
}

function parseTagInput(raw: string): string[] {
  return raw
    .split(/[\n,]/)
    .map((value) => value.trim())
    .filter(Boolean)
}

function validateTags(
  tags: string[]
): { ok: true } | { ok: false; reason: 'too_many' | 'too_long' | 'duplicate' } {
  const seen = new Set<string>()
  for (const tag of tags) {
    if ([...tag].length > TAG_MAX_LENGTH) return { ok: false, reason: 'too_long' }
    if (seen.has(tag)) return { ok: false, reason: 'duplicate' }
    seen.add(tag)
  }
  if (tags.length > TAGS_MAX_COUNT) return { ok: false, reason: 'too_many' }
  return { ok: true }
}

export function AccountsBatchEditDialog(props: AccountsBatchEditDialogProps) {
  const { t } = useTranslation()
  const groupId = useId()
  const tagsId = useId()
  const [checks, setChecks] = useState<BatchEditFieldChecks>(() =>
    props.initialField
      ? { ...EMPTY_CHECKS, [props.initialField]: true }
      : EMPTY_CHECKS
  )
  const [group, setGroup] = useState('')
  const [tagMode, setTagMode] = useState<TagEditMode>('append')
  const [tags, setTags] = useState('')
  const [pinned, setPinned] = useState(true)
  const [hidden, setHidden] = useState(false)
  const [status, setStatus] = useState('')
  const [priority, setPriority] = useState('')
  const [weight, setWeight] = useState('')
  const [concurrency, setConcurrency] = useState('')
  const [rateMultiplier, setRateMultiplier] = useState('')
  const [proxyId, setProxyId] = useState<string | null>('none')
  const [error, setError] = useState('')
  const proxyAnchor = useComboboxAnchor()

  const localTargets = props.targets.filter((target) => target.kind === 'local')
  const localCount = localTargets.length
  const hasCpa = localCount < props.targets.length

  const proxiesQuery = useQuery({
    queryKey: ['batch-edit', 'proxies'],
    queryFn: ({ signal }) => getProxies({ p: 1, page_size: 100 }, signal),
    enabled: checks.proxy && localCount > 0,
    retry: false,
    staleTime: 60_000,
    meta: { errorToast: false },
  })

  useEffect(() => {
    if (!status && localCount > 0) setStatus('active')
  }, [localCount, status])

  const toggle = (field: BatchEditField, checked: boolean) => {
    setChecks((previous) => ({ ...previous, [field]: checked }))
    setError('')
  }

  const buildSubmission = (): BatchEditSubmission | null => {
    const metadataPatch: AccountMetadataPatch = {}
    if (checks.group) {
      const value = group.trim()
      if ([...value].length > GROUP_NAME_MAX_LENGTH) {
        setError(
          t('Group name must be at most {{count}} characters', {
            count: GROUP_NAME_MAX_LENGTH,
          })
        )
        return null
      }
      metadataPatch.group_name = value
    }
    if (checks.tags) {
      const items = parseTagInput(tags)
      const parsed = items.length === 0 ? null : validateTags(items)
      if (parsed && !parsed.ok) {
        if (parsed.reason === 'too_many') {
          setError(
            t('At most {{count}} tags are allowed', { count: TAGS_MAX_COUNT })
          )
        } else if (parsed.reason === 'duplicate') {
          setError(t('Tags must be unique'))
        } else {
          setError(
            t('Each tag must be at most {{count}} characters', {
              count: TAG_MAX_LENGTH,
            })
          )
        }
        return null
      }
      metadataPatch.tags = items
    }
    if (checks.pinned) metadataPatch.pinned = pinned
    if (checks.hidden) metadataPatch.hidden = hidden

    const patch: AccountBatchUpdatePatch = {}
    if (checks.status) {
      if (!status) {
        setError(t('Choose a status'))
        return null
      }
      patch.status = status
    }
    if (checks.priority) {
      const value = Number(priority)
      if (priority.trim() === '' || !Number.isInteger(value) || value < 0) {
        setError(t('Priority must be a non-negative whole number'))
        return null
      }
      patch.priority = value
    }
    if (checks.weight) {
      const value = Number(weight)
      if (weight.trim() === '' || !Number.isInteger(value) || value < 0) {
        setError(t('Weight must be a non-negative whole number'))
        return null
      }
      patch.weight = value
    }
    if (checks.concurrency) {
      const value = Number(concurrency)
      if (concurrency.trim() === '' || !Number.isInteger(value) || value < 0) {
        setError(t('Concurrency must be a non-negative whole number'))
        return null
      }
      patch.concurrency = value
    }
    if (checks.rateMultiplier) {
      const value = Number(rateMultiplier)
      if (rateMultiplier.trim() === '' || !Number.isFinite(value) || value < 0) {
        setError(t('Rate multiplier must be a non-negative number'))
        return null
      }
      patch.rate_multiplier = value
    }
    if (checks.proxy) {
      patch.proxy_id = proxyId && proxyId !== 'none' ? Number(proxyId) : null
    }

    const metadataKeys = Object.keys(metadataPatch)
    const updateKeys = Object.keys(patch)
    return {
      metadata:
        metadataKeys.length > 0
          ? {
              items: props.targets.map((target) => target.id),
              patch: metadataPatch,
            }
          : null,
      update:
        updateKeys.length > 0 && localCount > 0
          ? {
              ids: localTargets.flatMap((target) =>
                target.accountId ? [target.accountId] : []
              ),
              patch,
            }
          : null,
      metadataTargets: props.targets,
    }
  }

  const submit = () => {
    setError('')
    if (!Object.values(checks).some(Boolean)) {
      setError(t('Select at least one field to edit'))
      return
    }
    const submission = buildSubmission()
    if (submission) props.onSubmit(submission)
  }

  const localFieldDisabled = localCount === 0
  const proxyOptions = proxiesQuery.data?.items ?? []
  const proxyComboboxOptions = [
    { value: 'none', label: t('None') },
    ...proxyOptions.map((proxy) => ({
      value: String(proxy.id),
      label: proxy.name ? `${proxy.name} (#${proxy.id})` : `#${proxy.id}`,
    })),
  ]
  const selectedProxy =
    proxyComboboxOptions.find((option) => option.value === proxyId) ?? null

  return (
    <Dialog
      open
      title={t('Batch edit')}
      description={t('Checked fields apply to {{count}} selected accounts.', {
        count: props.targets.length,
      })}
      onOpenChange={(open) => {
        if (!open && !props.isPending) props.onClose()
      }}
      footer={
        <>
          <Button
            variant='outline'
            disabled={props.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button disabled={props.isPending} onClick={submit}>
            {t('Save changes')}
          </Button>
        </>
      }
    >
      <div className='space-y-4'>
        <fieldset className='space-y-3'>
          <legend className='text-muted-foreground text-xs font-medium'>
            {t('Common fields')}
          </legend>
          <div className='space-y-2'>
            <label className='flex items-center gap-2 text-sm font-medium'>
              <Checkbox
                checked={checks.group}
                onCheckedChange={(value) => toggle('group', Boolean(value))}
                aria-label={t('Apply {{field}}', { field: t('Group') })}
              />
              {t('Group')}
            </label>
            <Input
              id={groupId}
              aria-label={t('Group name')}
              disabled={!checks.group || props.isPending}
              value={group}
              placeholder={t('Group name')}
              onChange={(event) => setGroup(event.target.value)}
            />
            <p className='text-muted-foreground text-xs'>
              {t('Leave empty to clear the group.')}
            </p>
          </div>

          <div className='space-y-2'>
            <label className='flex items-center gap-2 text-sm font-medium'>
              <Checkbox
                checked={checks.tags}
                onCheckedChange={(value) => toggle('tags', Boolean(value))}
                aria-label={t('Apply {{field}}', { field: t('Tags') })}
              />
              {t('Tags')}
            </label>
            <div className='flex flex-wrap items-center gap-2'>
              <Select
                value={tagMode}
                onValueChange={(value) => setTagMode(value as TagEditMode)}
                disabled={!checks.tags || props.isPending}
                items={[
                  { value: 'append', label: t('Append') },
                  { value: 'remove', label: t('Remove') },
                  { value: 'replace', label: t('Replace') },
                ]}
              >
                <SelectTrigger
                  aria-label={t('Tag operation')}
                  className='w-[140px]'
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='append'>{t('Append')}</SelectItem>
                  <SelectItem value='remove'>{t('Remove')}</SelectItem>
                  <SelectItem value='replace'>{t('Replace')}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <Textarea
              id={tagsId}
              aria-label={t('Tags value')}
              rows={2}
              disabled={!checks.tags || props.isPending}
              value={tags}
              placeholder={t('One tag per item')}
              onChange={(event) => setTags(event.target.value)}
            />
            <p className='text-muted-foreground text-xs'>
              {t('Separate tags with commas or new lines.')}
            </p>
          </div>

          <div className='flex flex-wrap items-center gap-4'>
            <label className='flex items-center gap-2 text-sm'>
              <Checkbox
                checked={checks.pinned}
                onCheckedChange={(value) => toggle('pinned', Boolean(value))}
                aria-label={t('Apply {{field}}', { field: t('Pinned') })}
              />
              {t('Pinned')}
            </label>
            <Select
              value={pinned ? 'true' : 'false'}
              onValueChange={(value) => setPinned(value === 'true')}
              disabled={!checks.pinned || props.isPending}
              items={[
                { value: 'true', label: t('Pinned') },
                { value: 'false', label: t('Unpinned') },
              ]}
            >
              <SelectTrigger aria-label={t('Pinned value')} className='w-[140px]'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='true'>{t('Pinned')}</SelectItem>
                <SelectItem value='false'>{t('Unpinned')}</SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div className='flex flex-wrap items-center gap-4'>
            <label className='flex items-center gap-2 text-sm'>
              <Checkbox
                checked={checks.hidden}
                onCheckedChange={(value) => toggle('hidden', Boolean(value))}
                aria-label={t('Apply {{field}}', { field: t('Visibility') })}
              />
              {t('Visibility')}
            </label>
            <Select
              value={hidden ? 'hidden' : 'visible'}
              onValueChange={(value) => setHidden(value === 'hidden')}
              disabled={!checks.hidden || props.isPending}
              items={[
                { value: 'visible', label: t('Visible') },
                { value: 'hidden', label: t('Hidden') },
              ]}
            >
              <SelectTrigger
                aria-label={t('Visibility value')}
                className='w-[140px]'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='visible'>{t('Visible')}</SelectItem>
                <SelectItem value='hidden'>{t('Hidden')}</SelectItem>
              </SelectContent>
            </Select>
          </div>
        </fieldset>

        <fieldset className='space-y-3'>
          <legend className='text-muted-foreground text-xs font-medium'>
            {t('Local account fields')}
          </legend>
          {hasCpa && (
            <p className='text-muted-foreground text-xs'>
              {t('Applies only to {{count}} local accounts', {
                count: localCount,
              })}
            </p>
          )}

          <div className='space-y-2'>
            <label className='flex items-center gap-2 text-sm font-medium'>
              <Checkbox
                checked={checks.status}
                disabled={localFieldDisabled}
                onCheckedChange={(value) => toggle('status', Boolean(value))}
                aria-label={t('Apply {{field}}', { field: t('Status') })}
              />
              {t('Status')}
            </label>
            <Select
              value={status}
              onValueChange={(value) => setStatus(value ?? '')}
              disabled={!checks.status || props.isPending}
              items={[
                { value: 'active', label: t('Active') },
                { value: 'disabled', label: t('Disabled') },
                { value: 'error', label: t('Error') },
              ]}
            >
              <SelectTrigger aria-label={t('Status')} className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='active'>{t('Active')}</SelectItem>
                <SelectItem value='disabled'>{t('Disabled')}</SelectItem>
                <SelectItem value='error'>{t('Error')}</SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div className='grid gap-3 sm:grid-cols-2'>
            {(
              [
                ['priority', priority, setPriority, t('Priority')],
                ['weight', weight, setWeight, t('Weight')],
                ['concurrency', concurrency, setConcurrency, t('Concurrency')],
                [
                  'rateMultiplier',
                  rateMultiplier,
                  setRateMultiplier,
                  t('Rate multiplier'),
                ],
              ] as const
            ).map(([field, value, setValue, label]) => (
              <div key={field} className='space-y-2'>
                <label className='flex items-center gap-2 text-sm font-medium'>
                  <Checkbox
                    checked={checks[field]}
                    disabled={localFieldDisabled}
                    onCheckedChange={(checked) =>
                      toggle(field, Boolean(checked))
                    }
                  />
                  {label}
                </label>
                <Input
                  aria-label={t('{{field}} value', { field: label })}
                  inputMode='decimal'
                  disabled={
                    !checks[field] || props.isPending || localFieldDisabled
                  }
                  value={value}
                  onChange={(event) => setValue(event.target.value)}
                />
              </div>
            ))}
          </div>

          <div className='space-y-2'>
            <label className='flex items-center gap-2 text-sm font-medium'>
              <Checkbox
                checked={checks.proxy}
                disabled={localFieldDisabled}
                onCheckedChange={(value) => toggle('proxy', Boolean(value))}
                aria-label={t('Apply {{field}}', { field: t('Proxy') })}
              />
              {t('Proxy')}
            </label>
            <div ref={proxyAnchor} className='min-w-0'>
              <Combobox
                items={proxyComboboxOptions}
                value={selectedProxy}
                onValueChange={(option) => {
                  if (option) setProxyId((option as { value: string }).value)
                }}
                disabled={!checks.proxy || props.isPending || localFieldDisabled}
                isItemEqualToValue={(item, value) =>
                  (item as { value: string }).value ===
                  (value as { value: string }).value
                }
              >
                <ComboboxInput
                  aria-label={t('Proxy')}
                  placeholder={t('None')}
                  disabled={!checks.proxy || props.isPending || localFieldDisabled}
                />
                <ComboboxContent anchor={proxyAnchor}>
                  <ComboboxEmpty>{t('No results found')}</ComboboxEmpty>
                  <ComboboxList>
                    {(option) => (
                      <ComboboxItem
                        key={(option as { value: string }).value}
                        value={option}
                      >
                        {(option as { label: string }).label}
                      </ComboboxItem>
                    )}
                  </ComboboxList>
                </ComboboxContent>
              </Combobox>
            </div>
          </div>
        </fieldset>

        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
        {props.failures && props.failures.length > 0 && (
          <div role='alert' className='space-y-1'>
            <p className='text-destructive text-sm font-medium'>
              {t('{{count}} accounts were not updated', {
                count: props.failures.length,
              })}
            </p>
            <ul className='text-destructive space-y-1 text-xs'>
              {props.failures.map((failure) => (
                <li key={`${failure.rowId}:${failure.message}`}>
                  <span className='font-medium'>
                    {failure.name || failure.rowId}
                  </span>
                  <span className='block break-words'>{failure.message}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </Dialog>
  )
}
