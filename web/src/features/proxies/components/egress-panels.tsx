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
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  type EgressEndpoint,
  type EgressGroup,
  EGRESS_PROOF_ACTIONS,
  EgressIdError,
  proofIds,
  testEgressEndpoint,
  updateEgressEndpointDomain,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import {
  clusterEndpointDomain,
  validateClusterDomain,
} from '../lib/proxy-display'
import {
  egressUnavailableReasonLabel,
  refetchCatalog,
  useEgressCatalog,
} from './egress-catalog-select'
import { DeleteEgressGroupDialog } from './egress-delete-dialog'
import {
  EgressGroupMutateDialog,
  type EgressConflictState,
} from './egress-group-mutate-dialog'

/**
 * Region groups and cluster node tabs inside the Proxies page. Edit/create/
 * delete flows live here so the page keeps a single session boundary.
 */
export function EgressManagement() {
  const { t } = useTranslation()
  const session = useProxySession()
  const catalog = useEgressCatalog(true)
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState<EgressGroup | null>(null)
  const [expectedRevision, setExpectedRevision] = useState<number | undefined>(
    undefined
  )
  const [groupConflict, setGroupConflict] = useState<EgressConflictState>({
    status: 'idle',
  })
  const [deleting, setDeleting] = useState<EgressGroup | null>(null)
  const [deletingRevision, setDeletingRevision] = useState<number | undefined>(
    undefined
  )
  const [deleteConflict, setDeleteConflict] = useState<EgressConflictState>({
    status: 'idle',
  })
  const [testing, setTesting] = useState<string | null>(null)
  const [editingDomain, setEditingDomain] = useState<EgressEndpoint | null>(
    null
  )
  const [notice, setNotice] = useState<string | null>(null)
  // Follow-up after a reload finishes: the dialog waiting on `onConflict`.
  const conflictRefreshSeq = useRef(0)
  // Revision each open dialog last submitted: a 409 whose reload still shows
  // this revision is a business rejection, not a version conflict.
  const groupSentRevision = useRef<number | undefined>(undefined)
  const deleteSentRevision = useRef<number | undefined>(undefined)
  // Sequence of the currently open edit/delete dialog: a reload that returns
  // after the dialog closed or switched to another group is abandoned and
  // reported as `idle`, so its stale outcome never reopens the conflict.
  const groupDialogSeq = useRef(0)
  const deleteDialogSeq = useRef(0)

  const refresh = () => {
    catalog.refetch()
  }

  /**
   * After a 409 reload the catalog and report the outcome: the latest
   * revision is only usable once the refresh succeeded and still found the
   * group. A failed refresh or a group that disappeared keeps the old-version
   * action disabled instead of treating cached data as the latest revision.
   * `isCurrent` says whether the dialog that asked is still open on the same
   * group; otherwise the outcome is discarded (`idle`).
   */
  const handleConflict = (
    groupId: string,
    isCurrent: () => boolean,
    sentRevision?: number
  ): Promise<EgressConflictState> => {
    const seq = ++conflictRefreshSeq.current
    return refetchCatalog(catalog.refetch).then((result) => {
      if (seq !== conflictRefreshSeq.current || !isCurrent()) {
        return { status: 'idle' as const, seq }
      }
      if (!result.ok) return { status: 'failed' as const, seq }
      const latest = result.groups.find((group) => group.id === groupId)
      if (!latest) return { status: 'deleted' as const, seq }
      if (sentRevision !== undefined && latest.revision === sentRevision) {
        // The server kept the same revision: the 409 rejected this input
        // (binding protection, duplicate name) rather than a version race.
        return { status: 'rejected' as const, seq, revision: latest.revision }
      }
      return { status: 'ready' as const, seq }
    })
  }

  /** Invalidates any in-flight conflict reload of the edit dialog. */
  const abandonGroupConflict = () => {
    groupDialogSeq.current += 1
  }
  const abandonDeleteConflict = () => {
    deleteDialogSeq.current += 1
  }
  const runEndpointTest = async (endpoint: EgressEndpoint) => {
    if (testing) return
    setTesting(endpoint.id)
    setNotice(null)
    try {
      const authorized = await session.authorize(
        EGRESS_PROOF_ACTIONS.testEndpoint,
        proofIds([endpoint.id])
      )
      if (!authorized) return
      try {
        const result = await testEgressEndpoint(
          endpoint.id,
          authorized.proof,
          authorized.request.signal
        )
        if (!session.isCurrent()) return
        let message: string
        if (result.eligible) message = t('Endpoint reachable')
        else if (result.unavailable_reason) {
          message = t('Test failed: {{reason}}', {
            reason: egressUnavailableReasonLabel(result.unavailable_reason, t),
          })
        } else message = t('Endpoint unavailable')
        setNotice(message)
        refresh()
      } finally {
        authorized.request.finish()
      }
    } catch (caught: unknown) {
      setNotice(
        caught instanceof EgressIdError
          ? t('Egress ID exceeds the safe integer range')
          : getServerErrorMessage(caught, t('Operation failed'))
      )
    } finally {
      setTesting(null)
    }
  }

  return (
    <div className='flex min-h-0 flex-1 flex-col gap-3'>
      {notice && (
        <p role='status' className='text-muted-foreground shrink-0 text-sm'>
          {notice}
        </p>
      )}
      <EgressEndpointsPanel
        endpoints={catalog.endpoints}
        isPending={catalog.isLoading}
        isError={catalog.isError}
        isIncomplete={catalog.isIncomplete}
        loaded={catalog.loaded}
        onRetry={() => void catalog.refetch()}
        testingId={testing}
        onTest={(endpoint) => void runEndpointTest(endpoint)}
        onEditDomain={(endpoint) => setEditingDomain(endpoint)}
      />
      {editingDomain && (
        <EgressDomainDialog
          endpoint={editingDomain}
          onClose={() => setEditingDomain(null)}
          onSaved={() => {
            setEditingDomain(null)
            setNotice(t('Domain saved'))
            refresh()
          }}
        />
      )}
      <div className='flex min-h-0 flex-1 flex-col'>
        <div className='flex shrink-0 items-center justify-between gap-2'>
          <p className='text-sm font-medium'>{t('Region groups')}</p>
          <Button size='sm' onClick={() => setCreating(true)}>
            {t('Create region group')}
          </Button>
        </div>
        <EgressGroupsPanel
          groups={catalog.groups}
          isPending={catalog.isLoading}
          isError={catalog.isError}
          isIncomplete={catalog.isIncomplete}
          loaded={catalog.loaded}
          onRetry={() => void catalog.refetch()}
          onCreate={() => setCreating(true)}
          onEdit={(group) => {
            abandonGroupConflict()
            setExpectedRevision(undefined)
            setGroupConflict({ status: 'idle' })
            setEditing(group)
          }}
          onDelete={(group) => {
            abandonDeleteConflict()
            setDeletingRevision(undefined)
            setDeleteConflict({ status: 'idle' })
            setDeleting(group)
          }}
        />
      </div>
      {(creating || editing) && (
        <EgressGroupMutateDialog
          group={editing ?? undefined}
          endpoints={catalog.endpoints}
          groups={catalog.groups}
          directoryLoaded={catalog.loaded}
          expectedRevision={expectedRevision}
          onExpectedRevisionChange={(revision) => {
            setExpectedRevision(revision)
            groupSentRevision.current = revision
            // Accepting the latest revision ends the conflict: the dialog is
            // controlled by this parent state, so it must go back to idle.
            setGroupConflict({ status: 'idle' })
          }}
          onRevisionSubmit={(revision) => {
            groupSentRevision.current = revision
          }}
          conflict={groupConflict}
          onConflict={async () => {
            if (!editing) return { status: 'idle' } as const
            const seq = groupDialogSeq.current
            setGroupConflict({ status: 'refreshing', seq })
            const outcome = await handleConflict(
              editing.id,
              () => seq === groupDialogSeq.current,
              groupSentRevision.current
            )
            if (seq === groupDialogSeq.current) setGroupConflict(outcome)
            return outcome
          }}
          onClose={() => {
            abandonGroupConflict()
            setCreating(false)
            setEditing(null)
            setExpectedRevision(undefined)
            setGroupConflict({ status: 'idle' })
          }}
          onSaved={() => {
            abandonGroupConflict()
            setCreating(false)
            setEditing(null)
            setExpectedRevision(undefined)
            setGroupConflict({ status: 'idle' })
            refresh()
          }}
        />
      )}
      {deleting && (
        <DeleteEgressGroupDialog
          group={deleting}
          groups={catalog.groups}
          expectedRevision={deletingRevision}
          onExpectedRevisionChange={(revision) => {
            setDeletingRevision(revision)
            deleteSentRevision.current = revision
            setDeleteConflict({ status: 'idle' })
          }}
          onRevisionSubmit={(revision) => {
            deleteSentRevision.current = revision
          }}
          conflict={deleteConflict}
          onConflict={async () => {
            if (!deleting) return { status: 'idle' } as const
            const seq = deleteDialogSeq.current
            setDeleteConflict({ status: 'refreshing', seq })
            const outcome = await handleConflict(
              deleting.id,
              () => seq === deleteDialogSeq.current,
              deleteSentRevision.current
            )
            if (seq === deleteDialogSeq.current) setDeleteConflict(outcome)
            return outcome
          }}
          onClose={() => {
            abandonDeleteConflict()
            setDeleting(null)
            setDeletingRevision(undefined)
            setDeleteConflict({ status: 'idle' })
          }}
          onDeleted={() => {
            abandonDeleteConflict()
            setDeleting(null)
            setDeletingRevision(undefined)
            setDeleteConflict({ status: 'idle' })
            refresh()
          }}
        />
      )}
    </div>
  )
}

function endpointKindLabel(kind: string, t: (key: string) => string) {
  switch (kind) {
    case 'cluster_node':
      return t('Cluster node')
    case 'proxy':
      return t('External proxy')
    case 'mihomo_node':
      return t('Managed engine node')
    default:
      return kind
  }
}

/** Edits the relay domain of one cluster node endpoint. */
export function EgressDomainDialog(props: {
  endpoint: EgressEndpoint
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [value, setValue] = useState(clusterEndpointDomain(props.endpoint))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const submit = async () => {
    if (busy) return
    const checked = validateClusterDomain(value)
    if (!checked.ok) {
      setError(t(checked.error || 'Invalid domain'))
      return
    }
    setError('')
    setBusy(true)
    try {
      const authorized = await session.authorize(
        EGRESS_PROOF_ACTIONS.updateDomain,
        proofIds([props.endpoint.id])
      )
      if (!authorized) return
      try {
        await updateEgressEndpointDomain(
          props.endpoint.id,
          checked.domain,
          authorized.proof,
          authorized.request.signal
        )
        if (session.isCurrent()) props.onSaved()
      } finally {
        authorized.request.finish()
      }
    } catch (caught: unknown) {
      if (session.isCurrent()) {
        setError(
          caught instanceof EgressIdError
            ? t('Egress ID exceeds the safe integer range')
            : getServerErrorMessage(caught, t('Failed to save the domain'))
        )
      }
    } finally {
      if (session.isCurrent()) setBusy(false)
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) props.onClose()
      }}
      title={t('Edit domain {{name}}', {
        name: props.endpoint.source_key || props.endpoint.id,
      })}
      contentClassName='sm:max-w-md'
    >
      <form
        className='space-y-4'
        onSubmit={(event) => {
          event.preventDefault()
          void submit()
        }}
      >
        <div className='space-y-2'>
          <Label htmlFor='egress-domain'>{t('Domain')}</Label>
          <Input
            id='egress-domain'
            value={value}
            onChange={(event) => setValue(event.target.value)}
            placeholder='hk-1.example.com'
            maxLength={253}
            disabled={busy}
            aria-invalid={error ? true : undefined}
          />
        </div>
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
        <div className='flex flex-wrap justify-end gap-2'>
          <Button
            type='button'
            variant='outline'
            disabled={busy}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' disabled={busy}>
            {t(busy ? 'Saving...' : 'Save domain')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

/** Region groups list; data is supplied by EgressManagement's catalog hook. */
export function EgressGroupsPanel(props: {
  groups: EgressGroup[]
  isPending: boolean
  isError: boolean
  isIncomplete?: boolean
  /** True only after a complete directory was loaded. */
  loaded?: boolean
  onRetry: () => void
  onCreate: () => void
  onEdit: (group: EgressGroup) => void
  onDelete: (group: EgressGroup) => void
}) {
  const { t } = useTranslation()
  if (props.isError) {
    return (
      <ErrorState
        title={t('Failed to load egress groups')}
        onRetry={props.onRetry}
      />
    )
  }
  if (props.isPending) {
    return (
      <p className='text-muted-foreground p-4 text-sm'>{t('Loading...')}</p>
    )
  }
  // An empty list is only an authoritative empty directory after a complete
  // load; an incomplete or failed load keeps the warning visible.
  const loaded = props.loaded ?? !props.isIncomplete
  if (props.groups.length === 0 && loaded) {
    return (
      <div className='flex flex-col items-start gap-3 p-4 text-sm'>
        <p className='text-muted-foreground'>{t('No region groups yet.')}</p>
        <Button size='sm' onClick={props.onCreate}>
          {t('Create region group')}
        </Button>
      </div>
    )
  }
  return (
    <div className='flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto p-1'>
      {props.isIncomplete && (
        <p className='text-destructive text-xs' role='alert'>
          {t(
            'Egress catalog is incomplete: some nodes or groups were not loaded'
          )}
        </p>
      )}
      {!loaded && props.groups.length === 0 && (
        <p className='text-muted-foreground p-4 text-sm'>
          {t('Egress catalog is not loaded yet')}
        </p>
      )}
      {props.groups.map((group) => (
        <div
          key={group.id}
          className='flex flex-wrap items-center justify-between gap-2 rounded-md border p-3'
        >
          <div className='min-w-0 space-y-1'>
            <div className='flex flex-wrap items-center gap-2'>
              <span className='font-medium break-all'>{group.name}</span>
              <Badge variant='outline'>#{group.id}</Badge>
              {!group.enabled && (
                <Badge variant='secondary'>{t('Disabled')}</Badge>
              )}
            </div>
            {group.description && (
              <p className='text-muted-foreground text-xs break-words'>
                {group.description}
              </p>
            )}
            <p className='text-muted-foreground text-xs'>
              {t('{{eligible}} / {{total}} nodes available', {
                eligible: group.eligible_count,
                total: group.endpoint_ids.length,
              })}
              {' · '}
              {t('{{count}} channels bound', {
                count: group.bound_channel_count,
              })}
            </p>
          </div>
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              size='sm'
              variant='outline'
              aria-label={t('Edit group {{name}}', { name: group.name })}
              onClick={() => props.onEdit(group)}
            >
              {t('Edit')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              aria-label={t('Delete group {{name}}', { name: group.name })}
              onClick={() => props.onDelete(group)}
            >
              {t('Delete')}
            </Button>
          </div>
        </div>
      ))}
    </div>
  )
}

/** Cluster nodes list; data comes from EgressManagement's catalog hook. */
export function EgressEndpointsPanel(props: {
  endpoints: EgressEndpoint[]
  isPending: boolean
  isError: boolean
  isIncomplete?: boolean
  /** True only after a complete directory was loaded. */
  loaded?: boolean
  onRetry: () => void
  testingId?: string | null
  onTest?: (endpoint: EgressEndpoint) => void
  onEditDomain?: (endpoint: EgressEndpoint) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  if (props.isError) {
    return (
      <ErrorState
        title={t('Failed to load egress endpoints')}
        onRetry={props.onRetry}
      />
    )
  }
  const endpoints = props.endpoints
  const loaded = props.loaded ?? !props.isIncomplete
  if (!props.isPending && endpoints.length === 0) {
    return (
      <div className='space-y-1 p-4'>
        {props.isIncomplete && (
          <p className='text-destructive text-xs' role='alert'>
            {t(
              'Egress catalog is incomplete: some nodes or groups were not loaded'
            )}
          </p>
        )}
        <p className='text-muted-foreground text-sm'>
          {loaded
            ? t('No egress endpoints registered yet.')
            : t('Egress catalog is not loaded yet')}
        </p>
      </div>
    )
  }
  return (
    <div className='min-h-0 flex-1 overflow-auto'>
      {props.isIncomplete && (
        <p className='text-destructive p-2 text-xs' role='alert'>
          {t(
            'Egress catalog is incomplete: some nodes or groups were not loaded'
          )}
        </p>
      )}
      {props.isPending && (
        <p className='text-muted-foreground p-4 text-sm'>{t('Loading...')}</p>
      )}
      {!props.isPending && (
        <table className='w-full min-w-[720px] text-left text-xs'>
          <thead className='text-muted-foreground'>
            <tr>
              <th className='p-2 font-medium'>{t('Name')}</th>
              <th className='p-2 font-medium'>{t('Kind')}</th>
              <th className='p-2 font-medium'>{t('Status')}</th>
              <th className='p-2 font-medium'>{t('Relay address')}</th>
              <th className='p-2 font-medium'>{t('Exit IP')}</th>
              <th className='p-2 font-medium'>{t('Region')}</th>
              <th className='p-2 font-medium'>{t('Latency')}</th>
              <th className='p-2 font-medium'>{t('Region groups')}</th>
              {(props.onTest || props.onEditDomain) && (
                <th className='p-2 font-medium'>{t('Actions')}</th>
              )}
            </tr>
          </thead>
          <tbody>
            {endpoints.map((endpoint: EgressEndpoint) => (
              <tr key={endpoint.id} className='border-t'>
                <td className='p-2 break-all'>
                  <span className='font-mono text-[11px]'>
                    {endpoint.source_key}
                  </span>
                  <span className='sr-only'>{endpoint.name}</span>
                </td>
                <td className='p-2'>{endpointKindLabel(endpoint.kind, t)}</td>
                <td className='p-2'>
                  <Badge variant={endpoint.eligible ? 'default' : 'secondary'}>
                    {endpoint.eligible
                      ? t('Available')
                      : egressUnavailableReasonLabel(
                          endpoint.unavailable_reason || 'unknown',
                          t
                        )}
                  </Badge>
                </td>
                <td className='p-2 font-mono break-all'>
                  {endpoint.relay_url || '-'}
                </td>
                <td className='p-2 font-mono'>{endpoint.exit_ip ?? '-'}</td>
                <td className='p-2'>{endpoint.region ?? '-'}</td>
                <td className='p-2'>
                  {endpoint.latency_ms === null
                    ? '-'
                    : `${formatNumber(endpoint.latency_ms, locale)} ms`}
                </td>
                <td className='p-2'>
                  {endpoint.group_ids.length > 0
                    ? endpoint.group_ids.map((id) => `#${id}`).join(', ')
                    : '-'}
                </td>
                {(props.onTest || props.onEditDomain) && (
                  <td className='flex flex-wrap items-center gap-1 p-2'>
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={
                        !endpoint.enabled || props.testingId === endpoint.id
                      }
                      aria-label={t('Test {{name}}', {
                        name: endpoint.name || endpoint.source_key,
                      })}
                      onClick={() => props.onTest?.(endpoint)}
                    >
                      {t('Test')}
                    </Button>
                    {props.onEditDomain && (
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={
                          endpoint.kind !== 'cluster_node' ||
                          props.testingId === endpoint.id
                        }
                        aria-label={t('Edit domain {{name}}', {
                          name: endpoint.source_key || endpoint.id,
                        })}
                        onClick={() => props.onEditDomain?.(endpoint)}
                      >
                        {t('Domain')}
                      </Button>
                    )}
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  )
}
