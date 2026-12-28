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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Spinner } from '@/components/ui/spinner'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { importClash, previewClash } from '../api'
import { useMihomoSettings } from '../hooks/use-proxy-data'
import { runInSession, useProxySession } from '../hooks/use-proxy-session'
import type {
  ClashGroupPreview,
  ClashImportInput,
  ClashImportResult,
  ProxySubscription,
} from '../types'
import { ClashImportPreview } from './clash-import-preview'
import {
  ClashImportSource,
  MAX_YAML_BYTES,
  type ClashSource,
} from './clash-import-source'

const SOURCE_FORM_ID = 'clash-import-source'

/**
 * Imports a subscription in two steps: its source, then a preview of what will
 * be created. Enabling the nodes takes long, so the page does it after the
 * dialog is closed and shows the progress next to them.
 */
export function ClashImportDialog(props: {
  /** Replaces the content of this one instead of adding a subscription. */
  subscription?: ProxySubscription
  onClose: () => void
  onImported: (result: ClashImportResult, enableNodes: boolean) => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const settings = useMihomoSettings()
  const [source, setSource] = useState<ClashSource>({
    name: props.subscription?.name ?? '',
    kind: props.subscription?.source ?? 'file',
    url: '',
    yaml: '',
    fileName: '',
  })
  const [preview, setPreview] = useState<ClashGroupPreview | null>(null)
  const [selection, setSelection] = useState<ReadonlySet<string>>(new Set())
  // An update keeps nodes off that were switched off on purpose.
  const [enableNodes, setEnableNodes] = useState(!props.subscription)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const previewRequest = useRef<AbortController | null>(null)
  useEffect(() => () => previewRequest.current?.abort(), [])

  const engineConfigured =
    settings.isSuccess && settings.data.controller_url.trim() !== ''
  const complete =
    source.name.trim() !== '' &&
    (source.kind === 'url' ? source.url.trim() : source.yaml) !== ''
  const input: ClashImportInput = {
    name: source.name.trim(),
    source: source.kind,
    ...(source.kind === 'url'
      ? { url: source.url.trim() }
      : { data: source.yaml }),
    ...(props.subscription && { subscription_id: props.subscription.id }),
  }

  const run = async (work: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try {
      await work()
    } catch (failure) {
      if (!session.isCurrent()) return
      markServerErrorHandled(failure)
      setError(
        getServerErrorMessage(failure, t('Failed to import node subscription'))
      )
    }
    setBusy(false)
  }

  const showPreview = () => {
    if (
      source.kind === 'file' &&
      new TextEncoder().encode(source.yaml).byteLength > MAX_YAML_BYTES
    ) {
      setError(t('The subscription is too large'))
      return
    }
    const controller = new AbortController()
    previewRequest.current = controller
    void run(async () => {
      const result = await runInSession(session, controller.signal, (signal) =>
        previewClash(input, signal)
      )
      setSelection(
        new Set(
          result.group_plan
            .filter((entry) => entry.selected || entry.exists)
            .map((entry) => entry.source_name)
        )
      )
      setPreview(result)
    })
  }

  const importNow = (plan: ClashGroupPreview) =>
    run(async () => {
      const result = await runInSession(session, undefined, (signal) =>
        importClash(
          {
            ...input,
            group_selection: plan.group_plan
              .map((entry) => entry.source_name)
              .filter((name) => selection.has(name)),
          },
          signal
        )
      )
      props.onImported(result, engineConfigured && enableNodes)
    })

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        // Only a preview can be given up; an import is already being saved.
        if (!open && !(busy && preview)) props.onClose()
      }}
      title={
        props.subscription
          ? t('Update {{name}}', { name: props.subscription.name })
          : t('Import node subscription')
      }
      description={t(
        'Import nodes and groups. Node credentials remain encrypted and are never shown here.'
      )}
      contentClassName='sm:max-w-xl'
      footer={
        preview ? (
          <>
            <Button
              type='button'
              variant='outline'
              disabled={busy}
              onClick={() => {
                setError('')
                setPreview(null)
              }}
            >
              {t('Back')}
            </Button>
            <Button
              type='button'
              disabled={busy}
              onClick={() => void importNow(preview)}
            >
              {busy && <Spinner aria-hidden='true' />}
              {t(busy ? 'Importing...' : 'Import')}
            </Button>
          </>
        ) : (
          <>
            <Button type='button' variant='outline' onClick={props.onClose}>
              {t('Cancel')}
            </Button>
            <Button
              type='submit'
              form={SOURCE_FORM_ID}
              disabled={busy || !complete}
            >
              {busy && <Spinner aria-hidden='true' />}
              {t(busy ? 'Building preview...' : 'Next')}
            </Button>
          </>
        )
      }
    >
      {preview ? (
        <fieldset disabled={busy} className='min-w-0 space-y-4'>
          <ClashImportPreview
            preview={preview}
            selection={selection}
            onSelectionChange={setSelection}
          />
          <div className='space-y-1'>
            <label className='flex items-center gap-2 text-sm'>
              <Checkbox
                checked={engineConfigured && enableNodes}
                disabled={!engineConfigured}
                onCheckedChange={(value) => setEnableNodes(value === true)}
              />
              {t('Enable all supported nodes after import')}
            </label>
            {settings.isSuccess && !engineConfigured && (
              <p className='text-muted-foreground text-xs'>
                {t('Nodes need the cluster engine before they can be used.')}
              </p>
            )}
          </div>
        </fieldset>
      ) : (
        <form
          id={SOURCE_FORM_ID}
          onSubmit={(event) => {
            event.preventDefault()
            showPreview()
          }}
        >
          <fieldset disabled={busy} className='min-w-0 space-y-4'>
            <ClashImportSource
              source={source}
              onChange={(change) =>
                setSource((previous) => ({ ...previous, ...change }))
              }
              onError={setError}
            />
          </fieldset>
        </form>
      )}
      {error && (
        <p role='alert' className='text-destructive mt-4 text-sm'>
          {error}
        </p>
      )}
    </Dialog>
  )
}
