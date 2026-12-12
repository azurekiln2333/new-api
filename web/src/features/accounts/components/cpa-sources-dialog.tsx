import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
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
import { Switch } from '@/components/ui/switch'
import { AuthOperationError } from '@/lib/secure-verification'

import {
  createCpaSource,
  deleteCpaSource,
  testCpaSourceConnection,
  updateCpaSource,
} from '../cpa-api'
import type { CpaSource } from '../cpa-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'

export function cpaErrorMessageKey(code?: string): string {
  switch (code) {
    case 'CPA_AUTH_FAILED':
      return 'CPA rejected the management key'
    case 'CPA_OUTCOME_UNKNOWN':
      return 'CPA request outcome is unknown. Test the connection to resume.'
    case 'CPA_SETTINGS_INVALID':
      return 'Invalid parameters'
    case 'CPA_TIMEOUT':
      return 'Request failed'
    case 'CPA_RATE_LIMITED':
      return 'Too many requests'
    case 'CPA_BUSY':
      return 'Please try again later.'
    default:
      return 'Failed to load CPA credentials'
  }
}

// A bare host such as "cpa.example.com" is treated as HTTPS, matching the server.
export function normalizeCpaBaseUrl(value: string): string {
  const trimmed = value.trim()
  if (!trimmed || trimmed.includes('://')) return trimmed
  return `https://${trimmed}`
}

export function isValidCpaBaseUrl(value: string): boolean {
  const trimmed = normalizeCpaBaseUrl(value)
  if (!trimmed || trimmed.length > 2048) return false
  try {
    const url = new URL(trimmed)
    const local = ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)
    const unsafeCharacter = [...trimmed].some(
      (character) =>
        character === '\\' ||
        character.charCodeAt(0) < 32 ||
        character.charCodeAt(0) === 127
    )
    return (
      (url.protocol === 'https:' || (local && url.protocol === 'http:')) &&
      !url.username &&
      !url.password &&
      !url.search &&
      !url.hash &&
      !unsafeCharacter
    )
  } catch {
    return false
  }
}

function buildSourceSchema(editing: boolean, t: (key: string) => string) {
  return z
    .object({
      name: z.string().max(128),
      base_url: z
        .string()
        .max(2048)
        .refine(
          (value) => isValidCpaBaseUrl(value),
          t('CPA base URL must use HTTPS, except on localhost.')
        ),
      management_key: z
        .string()
        .max(4096)
        .refine(
          (value) => /^[\x21-\x7e]*$/.test(value),
          t(
            'The management key must contain printable ASCII characters without spaces.'
          )
        ),
      enabled: z.boolean(),
      clear_key: z.boolean(),
    })
    .refine((value) => !value.clear_key || !value.management_key, {
      message: t('Enter a management key or clear the saved key, not both.'),
      path: ['management_key'],
    })
    .refine((value) => editing || value.management_key.length > 0, {
      message: t('Management key is required.'),
      path: ['management_key'],
    })
}

type CpaSourceFormValues = {
  name: string
  base_url: string
  management_key: string
  enabled: boolean
  clear_key: boolean
}

export interface CpaSourcesDialogProps {
  sources: CpaSource[]
  initialSourceId?: number
  onClose: () => void
}

export function CpaSourcesDialog(props: CpaSourcesDialogProps) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const formID = useId()
  const initialEditing = props.initialSourceId
    ? (props.sources.find((source) => source.id === props.initialSourceId) ??
      null)
    : null
  const [mode, setMode] = useState<'list' | 'form'>(
    initialEditing || props.sources.length === 0 ? 'form' : 'list'
  )
  const [editing, setEditing] = useState<CpaSource | null>(initialEditing)
  const [deleteTarget, setDeleteTarget] = useState<CpaSource | null>(null)
  const [testFeedback, setTestFeedback] = useState<{
    kind: 'success' | 'error'
    sourceId?: number
    message: string
  } | null>(null)
  const [formError, setFormError] = useState('')

  const form = useForm<CpaSourceFormValues>({
    resolver: zodResolver(buildSourceSchema(editing !== null, t)),
    defaultValues: editing
      ? {
          name: editing.name,
          base_url: editing.base_url,
          management_key: '',
          enabled: editing.enabled,
          clear_key: false,
        }
      : {
          name: '',
          base_url: '',
          management_key: '',
          enabled: true,
          clear_key: false,
        },
  })

  const watchedBaseURL = form.watch('base_url')
  const watchedKey = form.watch('management_key')
  const watchedClearKey = form.watch('clear_key')

  const invalidateCpa = () => {
    void client.invalidateQueries({
      queryKey: [...scope.queryKey, 'cpa-sources'],
    })
    void client.invalidateQueries({
      queryKey: [...scope.queryKey, 'cpa-credentials'],
    })
  }

  const openAddForm = () => {
    setEditing(null)
    setFormError('')
    setTestFeedback(null)
    form.reset({
      name: '',
      base_url: '',
      management_key: '',
      enabled: true,
      clear_key: false,
    })
    setMode('form')
  }

  const openEditForm = (source: CpaSource) => {
    setEditing(source)
    setFormError('')
    setTestFeedback(null)
    form.reset({
      name: source.name,
      base_url: source.base_url,
      management_key: '',
      enabled: source.enabled,
      clear_key: false,
    })
    setMode('form')
  }

  const saveMutation = useMutation({
    mutationFn: async (values: CpaSourceFormValues) => {
      const owner = scope.begin()
      try {
        const payload = {
          name: values.name.trim(),
          base_url: normalizeCpaBaseUrl(values.base_url),
          enabled: values.enabled,
          ...(values.management_key
            ? { management_key: values.management_key }
            : {}),
          ...(values.clear_key ? { clear_key: true } : {}),
          ...(editing ? { revision: editing.revision } : {}),
        }
        const saved = editing
          ? await updateCpaSource(editing.id, payload, owner.signal)
          : await createCpaSource(payload, owner.signal)
        return { saved, owner }
      } finally {
        owner.finish()
      }
    },
    onSuccess: ({ owner }) => {
      if (!owner.isCurrent()) return
      setFormError('')
      setTestFeedback(null)
      form.setValue('management_key', '')
      invalidateCpa()
      setEditing(null)
      setMode('list')
    },
    onError: (failure) => {
      const parsed = AuthOperationError.from(failure)
      setFormError(t(cpaErrorMessageKey(parsed.code)))
    },
    retry: false,
    meta: { errorToast: false },
  })

  const testMutation = useMutation({
    mutationFn: async (input: {
      id?: number
      base_url?: string
      management_key?: string
    }) => {
      const owner = scope.begin()
      try {
        const result = await testCpaSourceConnection(input, owner.signal)
        return { result, id: input.id, owner }
      } finally {
        owner.finish()
      }
    },
    onSuccess: ({ result, id, owner }) => {
      if (!owner.isCurrent()) return
      setFormError('')
      setTestFeedback({
        kind: 'success',
        sourceId: id,
        message: t('Connected ({{count}} credentials)', {
          count: result.items.length,
        }),
      })
      if (id) invalidateCpa()
    },
    onError: (failure, variables) => {
      const parsed = AuthOperationError.from(failure)
      setTestFeedback({
        kind: 'error',
        sourceId: variables.id,
        message: t(cpaErrorMessageKey(parsed.code)),
      })
    },
    retry: false,
    meta: { errorToast: false },
  })

  const deleteMutation = useMutation({
    mutationFn: async (source: CpaSource) => {
      const owner = scope.begin()
      try {
        await deleteCpaSource(source.id, owner.signal)
        return { owner }
      } finally {
        owner.finish()
      }
    },
    onSuccess: ({ owner }) => {
      if (!owner.isCurrent()) return
      setDeleteTarget(null)
      setTestFeedback(null)
      invalidateCpa()
    },
    onError: (failure) => {
      const parsed = AuthOperationError.from(failure)
      setTestFeedback({
        kind: 'error',
        message: t(cpaErrorMessageKey(parsed.code)),
      })
      setDeleteTarget(null)
    },
    retry: false,
    meta: { errorToast: false },
  })

  const busy =
    saveMutation.isPending || testMutation.isPending || deleteMutation.isPending

  const canTestForm =
    !busy &&
    isValidCpaBaseUrl(watchedBaseURL) &&
    (watchedKey.length > 0 ||
      (editing !== null && editing.key_configured && !watchedClearKey))

  const handleTestForm = () => {
    if (!canTestForm) return
    setFormError('')
    setTestFeedback(null)
    testMutation.mutate({
      ...(editing ? { id: editing.id } : {}),
      base_url: normalizeCpaBaseUrl(watchedBaseURL),
      ...(watchedKey ? { management_key: watchedKey } : {}),
    })
  }

  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !busy) props.onClose()
        }}
        title={
          mode === 'list'
            ? t('CPA sources')
            : editing
              ? t('Edit CPA source')
              : t('Add CPA source')
        }
        description={t(
          'Connect one or more CPA servers. Management keys are encrypted and never returned to this browser.'
        )}
        contentClassName='sm:max-w-2xl'
        footer={
          mode === 'list' ? (
            <>
              <Button variant='outline' disabled={busy} onClick={props.onClose}>
                {t('Close')}
              </Button>
              <Button disabled={busy} onClick={openAddForm}>
                {t('Add CPA source')}
              </Button>
            </>
          ) : (
            <>
              <Button
                type='button'
                variant='outline'
                disabled={busy}
                onClick={() => {
                  if (props.sources.length > 0) {
                    setEditing(null)
                    setFormError('')
                    setTestFeedback(null)
                    setMode('list')
                  } else {
                    props.onClose()
                  }
                }}
              >
                {props.sources.length > 0 ? t('Back') : t('Cancel')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={!canTestForm}
                onClick={handleTestForm}
              >
                {testMutation.isPending
                  ? t('Loading...')
                  : t('Test CPA connection')}
              </Button>
              <Button type='submit' form={formID} disabled={busy}>
                {saveMutation.isPending ? t('Saving...') : t('Save changes')}
              </Button>
            </>
          )
        }
      >
        {mode === 'list' ? (
          <div className='space-y-3'>
            {testFeedback && (
              <Alert
                variant={
                  testFeedback.kind === 'error' ? 'destructive' : 'default'
                }
              >
                <AlertDescription>{testFeedback.message}</AlertDescription>
              </Alert>
            )}
            {props.sources.length === 0 ? (
              <p className='text-muted-foreground py-4 text-center text-sm'>
                {t('No CPA sources configured yet.')}
              </p>
            ) : (
              <div className='divide-y rounded-md border'>
                {props.sources.map((source) => {
                  const statusLabel = !source.enabled
                    ? t('Disabled')
                    : source.auth_failed_at > 0
                      ? t('Auth failed')
                      : t('Active')
                  const statusVariant = !source.enabled
                    ? 'neutral'
                    : source.auth_failed_at > 0
                      ? 'danger'
                      : 'success'
                  return (
                    <div
                      key={source.id}
                      className='flex flex-col gap-3 p-3 sm:flex-row sm:items-center sm:justify-between'
                    >
                      <div className='min-w-0 space-y-1'>
                        <div className='flex flex-wrap items-center gap-2'>
                          <span className='font-medium break-words'>
                            {source.name}
                          </span>
                          <StatusBadge
                            label={statusLabel}
                            variant={statusVariant}
                            copyable={false}
                          />
                        </div>
                        <p className='text-muted-foreground truncate text-xs'>
                          {source.base_url}
                        </p>
                      </div>
                      <div className='flex shrink-0 flex-wrap gap-1.5'>
                        <Button
                          size='sm'
                          variant='outline'
                          disabled={busy || !source.key_configured}
                          onClick={() => {
                            setTestFeedback(null)
                            testMutation.mutate({ id: source.id })
                          }}
                        >
                          {t('Test')}
                        </Button>
                        <Button
                          size='sm'
                          variant='outline'
                          disabled={busy}
                          onClick={() => openEditForm(source)}
                        >
                          {t('Edit')}
                        </Button>
                        <Button
                          size='sm'
                          variant='ghost'
                          disabled={busy}
                          onClick={() => setDeleteTarget(source)}
                        >
                          {t('Delete')}
                        </Button>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </div>
        ) : (
          <Form {...form}>
            <form
              id={formID}
              className='grid gap-4'
              autoComplete='off'
              onSubmit={form.handleSubmit((values) =>
                saveMutation.mutate(values)
              )}
            >
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Source name')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        disabled={busy}
                        placeholder={t('Optional, defaults to domain')}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='base_url'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Base URL')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        disabled={busy}
                        placeholder='cpa.example.com'
                      />
                    </FormControl>
                    <FormDescription>
                      {t('CPA base URL must use HTTPS, except on localhost.')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='management_key'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Management key')}</FormLabel>
                    <FormControl>
                      <PasswordInput
                        {...field}
                        disabled={busy || watchedClearKey}
                        placeholder={
                          editing?.key_configured ? t('Configured') : ''
                        }
                        autoComplete='new-password'
                      />
                    </FormControl>
                    {editing && (
                      <FormDescription>
                        {t('Leave blank to keep the saved key.')}
                      </FormDescription>
                    )}
                    <FormMessage />
                  </FormItem>
                )}
              />
              {editing?.key_configured && (
                <FormField
                  control={form.control}
                  name='clear_key'
                  render={({ field }) => (
                    <FormItem className='flex flex-row items-center gap-2'>
                      <FormControl>
                        <Checkbox
                          checked={field.value}
                          disabled={busy}
                          onCheckedChange={(checked) => {
                            field.onChange(Boolean(checked))
                            if (checked) form.setValue('management_key', '')
                          }}
                        />
                      </FormControl>
                      <FormLabel>{t('Clear saved management key')}</FormLabel>
                    </FormItem>
                  )}
                />
              )}
              <FormField
                control={form.control}
                name='enabled'
                render={({ field }) => (
                  <FormItem className='flex items-center justify-between gap-3'>
                    <FormLabel>{t('Enabled')}</FormLabel>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        disabled={busy}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                  </FormItem>
                )}
              />
              {testFeedback && (
                <Alert
                  variant={
                    testFeedback.kind === 'error' ? 'destructive' : 'default'
                  }
                >
                  <AlertDescription>{testFeedback.message}</AlertDescription>
                </Alert>
              )}
              {formError && (
                <p role='alert' className='text-destructive text-sm'>
                  {formError}
                </p>
              )}
            </form>
          </Form>
        )}
      </Dialog>
      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open && !deleteMutation.isPending) setDeleteTarget(null)
        }}
        destructive
        title={t('Delete CPA source {{name}}?', {
          name: deleteTarget?.name ?? '',
        })}
        desc={t('This action cannot be undone.')}
        isLoading={deleteMutation.isPending}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget)
        }}
      />
    </>
  )
}
