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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import {
  type EgressEndpoint,
  EgressIdError,
  updateEgressEndpointDomain,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import {
  clusterEndpointDomain,
  validateClusterDomain,
} from '../lib/proxy-display'

interface BulkRowResult {
  ok: boolean
  message: string
}

/**
 * Batch edit dialog: one row per cluster node. Only rows whose input differs
 * from the stored domain are submitted; each row shows its own success or
 * failure and a failed row keeps its input for correction.
 */
export function EgressBulkDomainDialog(props: {
  endpoints: EgressEndpoint[]
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const nodes = props.endpoints.filter(
    (endpoint) => endpoint.kind === 'cluster_node'
  )
  const originals = new Map(
    props.endpoints.map((endpoint) => [
      endpoint.id,
      clusterEndpointDomain(endpoint),
    ])
  )
  const initialDraft = () => {
    const draft: Record<string, string> = {}
    for (const node of nodes) {
      draft[node.id] = originals.get(node.id) ?? ''
    }
    return draft
  }
  const [draft, setDraft] = useState<Record<string, string>>(initialDraft)
  const [results, setResults] = useState<Record<string, BulkRowResult>>({})
  const [busy, setBusy] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const changed = nodes.filter(
    (node) => (draft[node.id] ?? '') !== (originals.get(node.id) ?? '')
  )

  const submit = async () => {
    if (busy || changed.length === 0) return
    setBusy(true)
    setSubmitting(true)
    const next: Record<string, BulkRowResult> = {}
    for (const node of changed) {
      const raw = draft[node.id] ?? ''
      const checked = validateClusterDomain(raw)
      if (!checked.ok) {
        next[node.id] = {
          ok: false,
          message: t(checked.error || 'Invalid domain'),
        }
        setResults((previous) => ({ ...previous, ...next }))
        continue
      }
      try {
        const request = session.beginRequest()
        try {
          await updateEgressEndpointDomain(
            node.id,
            checked.domain,
            undefined,
            request.signal
          )
          if (!session.isCurrent()) return
          next[node.id] = { ok: true, message: t('Saved') }
        } finally {
          request.finish()
        }
      } catch (caught: unknown) {
        if (!session.isCurrent()) return
        next[node.id] = {
          ok: false,
          message:
            caught instanceof EgressIdError
              ? t('Egress ID exceeds the safe integer range')
              : getServerErrorMessage(caught, t('Failed to save the domain')),
        }
      }
      setResults((previous) => ({ ...previous, ...next }))
    }
    setResults(next)
    setBusy(false)
    setSubmitting(false)
    if (Object.values(next).every((item) => item.ok)) {
      props.onSaved()
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) props.onClose()
      }}
      title={t('Batch edit domains')}
      description={t(
        'Change the relay domain of several nodes at once. Only changed rows are submitted.'
      )}
      contentClassName='sm:max-w-2xl'
      footer={
        <div className='flex flex-wrap justify-end gap-2'>
          <Button variant='outline' disabled={busy} onClick={props.onClose}>
            {t('Close')}
          </Button>
          <Button
            disabled={busy || changed.length === 0}
            onClick={() => void submit()}
          >
            {submitting && (
              <Spinner className='size-3.5' aria-hidden='true' />
            )}
            {t('Save changes')}
          </Button>
        </div>
      }
    >
      <div className='space-y-3'>
        {nodes.length === 0 && (
          <p className='text-muted-foreground text-sm'>
            {t('No egress endpoints registered yet.')}
          </p>
        )}
        {nodes.map((node) => {
          const result = results[node.id]
          return (
            <div
              key={node.id}
              className='flex flex-col gap-1.5 sm:flex-row sm:items-start sm:gap-3'
            >
              <div className='w-full min-w-0 sm:w-44'>
                <div className='truncate text-sm font-medium'>
                  {node.name || node.source_key}
                </div>
                <div className='text-muted-foreground truncate font-mono text-[11px]'>
                  {originals.get(node.id) || '-'}
                </div>
              </div>
              <div className='min-w-0 flex-1 space-y-1'>
                <Input
                  value={draft[node.id] ?? ''}
                  onChange={(event) => {
                    const next = event.target.value
                    setDraft((previous) => ({ ...previous, [node.id]: next }))
                    setResults((previous) => {
                      if (!(node.id in previous)) return previous
                      const copy = { ...previous }
                      delete copy[node.id]
                      return copy
                    })
                  }}
                  placeholder={t('Leave empty to clear the domain')}
                  maxLength={253}
                  disabled={busy}
                  aria-label={t('Domain for {{name}}', {
                    name: node.name || node.source_key,
                  })}
                  aria-invalid={result && !result.ok ? true : undefined}
                  className='h-8 font-mono text-xs'
                />
                {result && (
                  <p
                    role={result.ok ? 'status' : 'alert'}
                    className={cn(
                      'text-xs',
                      result.ok ? 'text-emerald-600' : 'text-destructive'
                    )}
                  >
                    {result.message}
                  </p>
                )}
              </div>
            </div>
          )
        })}
      </div>
    </Dialog>
  )
}
