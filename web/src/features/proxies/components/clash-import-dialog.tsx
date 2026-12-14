import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { handleServerError } from '@/lib/handle-server-error'

import { importClash } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { ProxySubscription } from '../types'

const MAX_YAML_BYTES = 5 * 1024 * 1024

export function ClashImportDialog(props: {
  open: boolean
  subscription?: ProxySubscription
  onOpenChange: (open: boolean) => void
  onImported: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const { subscription } = props
  const [source, setSource] = useState<'file' | 'url'>(
    subscription?.source ?? 'file'
  )
  const [name, setName] = useState(subscription?.name ?? '')
  const [url, setURL] = useState('')
  const [yaml, setYAML] = useState('')
  const [fileName, setFileName] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')
  const fileVersion = useRef(0)
  useEffect(
    () => () => {
      fileVersion.current++
    },
    []
  )
  const title = t('Import Clash subscription')

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setError('')
    if (!name.trim() || (source === 'url' && !url.trim())) return
    if (
      source === 'file' &&
      (!yaml || new TextEncoder().encode(yaml).byteLength > MAX_YAML_BYTES)
    ) {
      setError(t('Invalid proxy data'))
      return
    }
    setSubmitting(true)
    try {
      const authorized = await session.authorize(
        'subscription_import',
        subscription ? [subscription.id] : []
      )
      if (!authorized) return
      try {
        await importClash(
          {
            ...(subscription && { subscription_id: subscription.id }),
            name: name.trim(),
            source,
            ...(source === 'url' ? { url: url.trim() } : { data: yaml }),
          },
          authorized.proof,
          authorized.request.signal
        )
        if (!session.isCurrent()) return
        toast.success(t('Clash subscription imported'))
        props.onImported()
      } finally {
        authorized.request.finish()
      }
    } catch (failure) {
      if (!session.isCurrent()) return
      setError(t('Failed to import Clash subscription'))
      handleServerError(failure, t('Failed to import Clash subscription'))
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
        'Import Clash nodes and groups. Node credentials remain encrypted and are never shown here.'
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
                <Label htmlFor='clash-file'>{t('Clash file')}</Label>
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
                  t('Select a Clash YAML file or paste its contents.')}
              </p>
              <div className='space-y-2'>
                <Label htmlFor='clash-yaml'>{t('Paste Clash YAML')}</Label>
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
          <Button
            type='submit'
            disabled={
              submitting ||
              !name.trim() ||
              (source === 'file' && !yaml) ||
              (source === 'url' && !url.trim())
            }
          >
            {t(submitting ? 'Importing...' : 'Import')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
