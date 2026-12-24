import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { markServerErrorHandled } from '@/lib/handle-server-error'

import {
  BATCH_ENABLE_LIMIT,
  batchSetProxyNodesEnabled,
  getAllProxyNodes,
  getMihomoSettings,
  importClash,
  previewClash,
} from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { ClashGroupPreview, ClashImportResult } from '../types'

const MAX_YAML_BYTES = 5 * 1024 * 1024

export function ClashImportDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onImported: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [source, setSource] = useState<'file' | 'url'>('file')
  const [name, setName] = useState('')
  const [url, setURL] = useState('')
  const [yaml, setYAML] = useState('')
  const [fileName, setFileName] = useState('')
  const [preview, setPreview] = useState<ClashGroupPreview | null>(null)
  const [previewing, setPreviewing] = useState(false)
  const [previewError, setPreviewError] = useState('')
  const [groupSelection, setGroupSelection] = useState<Set<string>>(new Set())
  const [enableAll, setEnableAll] = useState(true)
  const [submitting, setSubmitting] = useState(false)
  const [enableProgress, setEnableProgress] = useState<{
    done: number
    total: number
  } | null>(null)
  const [error, setError] = useState('')
  const fileVersion = useRef(0)
  const previewVersion = useRef(0)
  useEffect(
    () => () => {
      fileVersion.current++
    },
    []
  )
  const title = t('Import node subscription')

  const hasInput =
    !!name.trim() &&
    ((source === 'file' && !!yaml) || (source === 'url' && !!url.trim()))

  const resetPreview = () => {
    previewVersion.current++
    setPreview(null)
    setPreviewError('')
    setPreviewing(false)
  }

  // Preview whenever the source input is ready: the dialog shows node count,
  // unsupported nodes with reasons and the groups the import would create
  // before anything is written.
  useEffect(() => {
    if (!hasInput) {
      resetPreview()
      return
    }
    const version = ++previewVersion.current
    setPreviewing(true)
    setPreviewError('')
    const controller = new AbortController()
    const timer = window.setTimeout(async () => {
      try {
        const result = await previewClash(
          {
            name: name.trim(),
            source,
            ...(source === 'url' ? { url: url.trim() } : { data: yaml }),
          },
          controller.signal
        )
        if (previewVersion.current !== version) return
        setPreview(result)
        // Every planned group (new and already existing) is checked by default so
        // the preview matches what the import will do; unchecking an existing
        // group stops it from being synced.
        setGroupSelection(
          new Set(result.group_plan.map((entry) => entry.source_name))
        )
      } catch (failure) {
        if (previewVersion.current !== version) return
        markServerErrorHandled(failure)
        setPreview(null)
        setPreviewError(t('Invalid proxy data'))
      } finally {
        if (previewVersion.current === version) setPreviewing(false)
      }
    }, 350)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hasInput, name, source, url, yaml])

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setError('')
    if (!hasInput) return
    if (
      source === 'file' &&
      (!yaml || new TextEncoder().encode(yaml).byteLength > MAX_YAML_BYTES)
    ) {
      setError(t('Invalid proxy data'))
      return
    }
    setSubmitting(true)
    try {
      const authorized = await session.authorize('subscription_import', [])
      if (!authorized) return
      let imported: ClashImportResult | null = null
      try {
        const selectedGroups = preview
          ? preview.group_plan
              .filter((entry) => groupSelection.has(entry.source_name))
              .map((entry) => entry.source_name)
          : undefined
        imported = await importClash(
          {
            name: name.trim(),
            source,
            ...(source === 'url' ? { url: url.trim() } : { data: yaml }),
            ...(preview && selectedGroups
              ? { group_selection: selectedGroups }
              : {}),
          },
          authorized.proof,
          authorized.request.signal
        )
      } finally {
        authorized.request.finish()
      }
      if (!session.isCurrent()) return
      if (imported && enableAll && imported.subscription_id > 0) {
        try {
          // Enabling needs an active engine; when the engine is off the nodes
          // stay imported and the notice above explains what happens next.
          const settingsRequest = session.beginRequest()
          let engineEnabled = false
          try {
            const settings = await getMihomoSettings(settingsRequest.signal)
            engineEnabled = !!settings.controller_url.trim()
          } finally {
            settingsRequest.finish()
          }
          if (engineEnabled && session.isCurrent()) {
            const nodesRequest = session.beginRequest()
            let nodes: { id: number; supported: boolean }[] = []
            try {
              const all = await getAllProxyNodes(
                imported.subscription_id,
                nodesRequest.signal,
                { sort: 'name', order: 'asc' }
              )
              nodes = all.items
            } finally {
              nodesRequest.finish()
            }
            const ids = nodes
              .filter((node) => node.supported)
              .map((node) => node.id)
            if (ids.length > 0 && session.isCurrent()) {
              setEnableProgress({ done: 0, total: ids.length })
              for (
                let start = 0;
                start < ids.length && session.isCurrent();
                start += BATCH_ENABLE_LIMIT
              ) {
                const chunk = ids.slice(start, start + BATCH_ENABLE_LIMIT)
                const batch = await session.authorize(
                  'node_enable_batch',
                  chunk
                )
                if (!batch) break
                try {
                  await batchSetProxyNodesEnabled(
                    chunk,
                    true,
                    batch.proof,
                    batch.request.signal
                  )
                } finally {
                  batch.request.finish()
                }
                if (session.isCurrent()) {
                  setEnableProgress({
                    done: Math.min(start + chunk.length, ids.length),
                    total: ids.length,
                  })
                }
              }
            }
          }
        } catch {
          // The import itself succeeded; per-node failures stay visible in the
          // node list after the dialog closes.
        }
      }
      if (!session.isCurrent()) return
      toast.success(t('Node subscription imported'))
      props.onImported()
    } catch (failure) {
      if (!session.isCurrent()) return
      markServerErrorHandled(failure)
      setError(t('Failed to import node subscription'))
    } finally {
      if (session.isCurrent()) setSubmitting(false)
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!submitting) props.onOpenChange(open)
      }}
      title={title}
      description={t(
        'Import nodes and groups. Node credentials remain encrypted and are never shown here.'
      )}
      contentClassName='sm:max-w-xl'
    >
      <form onSubmit={(event) => void submit(event)} className='space-y-4'>
        <fieldset disabled={submitting} className='space-y-4'>
          <div className='space-y-2'>
            <Label htmlFor='clash-subscription-name'>{t('Name')}</Label>
            <Input
              id='clash-subscription-name'
              value={name}
              onChange={(event) => setName(event.target.value)}
              required
              maxLength={100}
            />
          </div>
          <Tabs
            value={source}
            onValueChange={(value) => setSource(value as 'file' | 'url')}
          >
            <TabsList>
              <TabsTrigger value='file'>{t('Upload a file')}</TabsTrigger>
              <TabsTrigger value='url'>{t('Use a URL')}</TabsTrigger>
            </TabsList>
            <TabsContent value='file' className='space-y-3 pt-3'>
              <div className='space-y-2'>
                <Label htmlFor='clash-file'>{t('Subscription file')}</Label>
                <Input
                  id='clash-file'
                  type='file'
                  accept='.yaml,.yml,application/yaml,text/yaml'
                  onChange={(event) => {
                    const file = event.currentTarget.files?.[0]
                    const version = ++fileVersion.current
                    setFileName(file?.name ?? '')
                    setYAML('')
                    if (!file || file.size > MAX_YAML_BYTES) {
                      if (file) setError(t('Invalid proxy data'))
                      return
                    }
                    void file
                      .text()
                      .then((text) => {
                        if (
                          session.isCurrent() &&
                          fileVersion.current === version
                        ) {
                          setYAML(text)
                        }
                      })
                      .catch(() => {
                        if (
                          session.isCurrent() &&
                          fileVersion.current === version
                        ) {
                          setError(t('Invalid proxy data'))
                        }
                      })
                  }}
                />
              </div>
              <p className='text-muted-foreground text-xs'>
                {fileName ||
                  t('Select a YAML subscription file or paste its contents.')}
              </p>
              <div className='space-y-2'>
                <Label htmlFor='clash-yaml'>
                  {t('Paste subscription YAML')}
                </Label>
                <Textarea
                  id='clash-yaml'
                  value={fileName ? '' : yaml}
                  onChange={(event) => {
                    fileVersion.current++
                    setFileName('')
                    setYAML(event.target.value)
                  }}
                  rows={8}
                  maxLength={MAX_YAML_BYTES}
                />
              </div>
            </TabsContent>
            <TabsContent value='url' className='space-y-2 pt-3'>
              <Label htmlFor='clash-url'>{t('Source URL')}</Label>
              <Input
                id='clash-url'
                type='url'
                value={url}
                onChange={(event) => setURL(event.target.value)}
                placeholder='https://…'
                required
              />
            </TabsContent>
          </Tabs>
        </fieldset>
        {previewing && (
          <p role='status' className='text-muted-foreground text-sm'>
            {t('Building preview...')}
          </p>
        )}
        {previewError && (
          <p role='alert' className='text-destructive text-sm'>
            {previewError}
          </p>
        )}
        {preview && !previewing && (
          <div className='space-y-2 rounded-lg border p-3 text-sm'>
            <p className='font-medium'>
              {t('{{count}} nodes will be imported', { count: preview.nodes })}
            </p>
            {preview.catalog &&
              preview.catalog.nodes.some((node) => node.dialer_proxy) && (
                <p className='text-muted-foreground text-xs'>
                  {t('Chains via front: {{count}}', {
                    count: preview.catalog.nodes.filter(
                      (node) => node.dialer_proxy
                    ).length,
                  })}
                </p>
              )}
            {preview.catalog &&
              preview.catalog.nodes.some((node) => node.dialer_proxy) && (
                <ul className='text-xs'>
                  {preview.catalog.nodes
                    .filter((node) => node.dialer_proxy)
                    .map((node) => (
                      <li key={node.name}>
                        {node.name} ({node.type}):
                        {` ${t('Via {{name}}', { name: node.dialer_proxy ?? '' })}`}
                      </li>
                    ))}
                </ul>
              )}
            {preview.unsupported.length > 0 && (
              <div className='space-y-1'>
                <p className='text-muted-foreground text-xs'>
                  {t('{{count}} nodes are not supported', {
                    count: preview.unsupported.length,
                  })}
                </p>
                <ul className='text-destructive list-inside list-disc text-xs'>
                  {preview.unsupported.map((node) => (
                    <li key={node.name}>
                      {node.name} ({node.type})
                      {node.reason ? `: ${t(node.reason)}` : ''}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {preview.group_plan.length > 0 && (
              <div className='space-y-1'>
                <p className='text-muted-foreground text-xs'>
                  {t('Groups to create or sync')}
                </p>
                <ul className='space-y-1'>
                  {preview.group_plan.map((entry) => (
                    <li
                      key={entry.source_name}
                      className='flex items-center gap-2'
                    >
                      <Checkbox
                        checked={groupSelection.has(entry.source_name)}
                        aria-label={t(
                          entry.exists
                            ? 'Sync group {{name}}'
                            : 'Create group {{name}}',
                          { name: entry.name }
                        )}
                        onCheckedChange={(value) =>
                          setGroupSelection((previous) => {
                            const next = new Set(previous)
                            if (value === true) next.add(entry.source_name)
                            else next.delete(entry.source_name)
                            return next
                          })
                        }
                      />
                      <span className='min-w-0 flex-1 truncate'>
                        {entry.name}
                        {entry.renamed && (
                          <span className='text-muted-foreground'>
                            {' '}
                            ({t('Renamed to avoid a conflict')})
                          </span>
                        )}
                        {entry.exists && (
                          <span className='text-muted-foreground'>
                            {' '}
                            ({t('Updates existing')})
                          </span>
                        )}
                      </span>
                      <span className='text-muted-foreground text-xs'>
                        {t('{{count}} members', { count: entry.members })}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {preview.catalog &&
              (preview.catalog.providers ?? []).length > 0 && (
                <div className='space-y-1'>
                  <p className='text-muted-foreground text-xs'>
                    {t('Providers')}
                  </p>
                  <ul className='space-y-1 text-xs'>
                    {(preview.catalog.providers ?? []).map((provider) => (
                      <li
                        key={provider.name}
                        className='flex flex-wrap items-center gap-2'
                      >
                        <span>
                          {provider.name} ({provider.type})
                          {provider.override_dialer_proxy
                            ? `: ${t('Via {{name}}', {
                                name: provider.override_dialer_proxy,
                              })}`
                            : ''}
                        </span>
                        <span className='text-muted-foreground'>
                          {t('{{count}} nodes', { count: provider.nodes })}
                        </span>
                        {provider.skipped && (
                          <span className='text-destructive'>
                            {t(provider.skipped)}
                          </span>
                        )}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            {preview.unsupported_groups.length > 0 && (
              <ul className='text-muted-foreground list-inside list-disc text-xs'>
                {preview.unsupported_groups.map((group) => (
                  <li key={group.name}>
                    {group.name}: {t(group.reason)}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
        <label className='flex items-center gap-2 text-sm'>
          <Checkbox
            checked={enableAll}
            onCheckedChange={(value) => setEnableAll(value === true)}
          />
          {t('Enable all supported nodes after import')}
        </label>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Nodes are imported first; enabling starts once the engine is enabled.'
          )}
        </p>
        {enableProgress && submitting && (
          <p
            role='status'
            aria-live='polite'
            className='text-muted-foreground text-sm'
          >
            {t('Updating {{done}} of {{total}}', {
              done: enableProgress.done,
              total: enableProgress.total,
            })}
          </p>
        )}
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
        <div className='flex justify-end gap-2'>
          <Button
            type='button'
            variant='outline'
            disabled={submitting}
            onClick={() => props.onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' disabled={submitting || !hasInput}>
            {t(submitting ? 'Importing...' : 'Import')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
