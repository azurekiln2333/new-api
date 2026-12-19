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
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { hasPermission } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { isServerErrorCancelled } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  downloadCodeExport,
  fetchCodeExport,
  type CodeExportFilters,
  type CodeExportFormat,
  type CodeExportRequest,
  type CodeExportScope,
} from './code-export-api'

export type CodeExportSelection =
  | { kind: 'ids'; ids: number[] }
  | { kind: 'batch'; operationId: string }
  | ({ kind: 'filter' } & CodeExportFilters)

export type CodeExportDialogProps = {
  scope: CodeExportScope
  selection: CodeExportSelection
  onClose: () => void
}

function selectionCountLabel(
  selection: CodeExportSelection,
  t: (key: string, options?: Record<string, unknown>) => string
): string {
  if (selection.kind === 'ids') {
    return t('{{count}} selected codes', { count: selection.ids.length })
  }
  if (selection.kind === 'batch') {
    return t('Every code in this create batch')
  }
  return t('Every code matching the current filters, across all pages')
}

/**
 * Shared Copy/Download dialog for invitation and redemption codes. Both actions
 * use the complete server selection and the same field/format options.
 */
export function CodeExportDialog(props: CodeExportDialogProps) {
  const { t } = useTranslation()
  const id = useId()
  const user = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const [format, setFormat] = useState<CodeExportFormat>('txt')
  const [includeName, setIncludeName] = useState(true)
  const [includeQuota, setIncludeQuota] = useState(props.scope === 'redemption')
  const [pending, setPending] = useState<'copy' | 'download' | null>(null)
  const activeRequest = useRef<AbortController | null>(null)
  const { copyToClipboard } = useCopyToClipboard()

  useEffect(() => {
    return () => activeRequest.current?.abort()
  }, [])

  const handleExport = async (action: 'copy' | 'download') => {
    if (activeRequest.current) return
    const controller = new AbortController()
    activeRequest.current = controller
    setPending(action)
    const assertCurrentViewer = () => {
      controller.signal.throwIfAborted()
      const current = useAuthStore.getState().auth
      if (
        !current.user ||
        (props.scope === 'redemption'
          ? !hasPermission(current.user, 'redemption', 'read')
          : !hasPermission(current.user, 'invitation', 'read')) ||
        current.user.id !== user?.id ||
        current.user.role !== user?.role ||
        current.session?.sid !== sessionID ||
        (props.scope === 'invitation' &&
          !hasPermission(current.user, 'invitation', 'read'))
      ) {
        throw new DOMException('Aborted', 'AbortError')
      }
    }
    try {
      assertCurrentViewer()
      const request: CodeExportRequest = {
        scope: props.scope,
        format,
        includeName,
        includeQuota: props.scope === 'redemption' ? includeQuota : false,
      }
      if (props.selection.kind === 'ids') {
        request.ids = props.selection.ids
      } else if (props.selection.kind === 'batch') {
        request.operationId = props.selection.operationId
      } else {
        request.keyword = props.selection.keyword
        request.status = props.selection.status
        request.redemptionKind = props.selection.redemptionKind
        request.subscriptionPlanId = props.selection.subscriptionPlanId
      }
      const blob = await fetchCodeExport(request, controller.signal)
      assertCurrentViewer()
      if (action === 'copy') {
        const text = await blob.text()
        assertCurrentViewer()
        await copyToClipboard(text)
      } else {
        downloadCodeExport(request, blob)
        props.onClose()
      }
    } catch (error) {
      if (!controller.signal.aborted && !isServerErrorCancelled(error)) {
        handleServerError(error, t('Failed to export codes'))
      }
    } finally {
      if (activeRequest.current === controller) {
        activeRequest.current = null
        if (!controller.signal.aborted) setPending(null)
      }
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && pending === null) props.onClose()
      }}
      title={t('Export codes')}
      description={selectionCountLabel(props.selection, t)}
      contentClassName='sm:max-w-md'
      bodyClassName='space-y-5'
      footer={
        <>
          <Button
            variant='outline'
            disabled={pending !== null}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button
            variant='outline'
            disabled={pending !== null}
            onClick={() => void handleExport('copy')}
          >
            {pending === 'copy' ? t('Copying...') : t('Copy')}
          </Button>
          <Button
            disabled={pending !== null}
            onClick={() => void handleExport('download')}
          >
            {pending === 'download' ? t('Exporting...') : t('Download')}
          </Button>
        </>
      }
    >
      <RadioGroup
        value={format}
        onValueChange={(value) => {
          if (value === 'txt' || value === 'md') setFormat(value)
        }}
        aria-label={t('File format')}
        disabled={pending !== null}
        className='flex flex-wrap gap-x-5 gap-y-3'
      >
        {[
          { value: 'txt', label: t('Save as TXT') },
          { value: 'md', label: t('Save as Markdown') },
        ].map((option) => (
          <div key={option.value} className='flex items-center gap-2'>
            <RadioGroupItem value={option.value} id={`${id}-${option.value}`} />
            <Label htmlFor={`${id}-${option.value}`}>{option.label}</Label>
          </div>
        ))}
      </RadioGroup>
      <div className='flex flex-wrap gap-6'>
        <div className='flex items-center gap-2'>
          <Checkbox
            id={`${id}-name`}
            checked={includeName}
            disabled={pending !== null}
            onCheckedChange={setIncludeName}
          />
          <Label htmlFor={`${id}-name`}>{t('Include name')}</Label>
        </div>
        {props.scope === 'redemption' && (
          <div className='flex items-center gap-2'>
            <Checkbox
              id={`${id}-quota`}
              checked={includeQuota}
              disabled={pending !== null}
              onCheckedChange={setIncludeQuota}
            />
            <Label htmlFor={`${id}-quota`}>{t('Include quota')}</Label>
          </div>
        )}
      </div>
    </Dialog>
  )
}
